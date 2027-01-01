package dev.amadeus.host

import android.app.Activity
import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.graphics.Bitmap
import android.graphics.PixelFormat
import android.hardware.display.DisplayManager
import android.hardware.display.VirtualDisplay
import android.media.Image
import android.media.ImageReader
import android.media.projection.MediaProjection
import android.media.projection.MediaProjectionManager
import android.os.Build
import android.os.Handler
import android.os.HandlerThread
import android.os.IBinder
import android.os.SystemClock
import android.util.Base64
import android.util.DisplayMetrics
import android.view.WindowManager
import androidx.core.app.NotificationCompat
import androidx.core.app.ServiceCompat
import java.io.ByteArrayOutputStream
import java.time.Instant
import java.util.concurrent.atomic.AtomicBoolean

/**
 * Android 14/15 compliant FOREGROUND_SERVICE_TYPE_MEDIA_PROJECTION service for
 * on-demand single-frame screen capture (L1「看看这条」).
 *
 * Strict lifecycle ordering:
 *   1. User grants MediaProjection consent via ScreenCapturePermissionActivity.
 *   2. Service calls ServiceCompat.startForeground(..., FOREGROUND_SERVICE_TYPE_MEDIA_PROJECTION)
 *      BEFORE invoking MediaProjectionManager.getMediaProjection().
 *   3. MediaProjection.Callback is registered BEFORE createVirtualDisplay() (Android 14+).
 *   4. In single-shot mode (default), VirtualDisplay + ImageReader + MediaProjection + this
 *      service are stopped and destroyed immediately after delivering the single frame so
 *      the status bar cast/recording indicator vanishes right away.
 *   5. In optional short-session mode, the session auto-expires after sessionTtlSec or stops
 *      immediately via the notification "立即停止" action / bridge stopSession call.
 */
class ScreenProjectionService : Service() {

    companion object {
        private const val CHANNEL_ID = "amadeus_screen_projection"
        private const val NOTIFICATION_ID = 41009

        const val ACTION_START_AND_CAPTURE = "dev.amadeus.host.ACTION_SCREEN_START_CAPTURE"
        const val ACTION_CAPTURE_REUSE = "dev.amadeus.host.ACTION_SCREEN_CAPTURE_REUSE"
        const val ACTION_STOP = "dev.amadeus.host.ACTION_SCREEN_STOP"

        const val EXTRA_GENERATION = "capture_generation"
        private const val EXTRA_EPOCH = "projection_epoch"
        private const val MAX_TASK_MS = 90_000L
        private const val MAX_CAPTURE_MS = 45_000L
        const val EXTRA_RESULT_CODE = "result_code"
        const val EXTRA_RESULT_DATA = "result_data"
        const val EXTRA_MAX_WIDTH = "max_width"
        const val EXTRA_JPEG_QUALITY = "jpeg_quality"
        const val EXTRA_KEEP_SESSION = "keep_session"
        const val EXTRA_SESSION_TTL_SEC = "session_ttl_sec"

        private const val MAX_JPEG_BYTES = 190 * 1024
        private const val CAPTURE_SETTLE_DELAY_MS = 220L
        private const val CAPTURE_FRAME_TIMEOUT_MS = 3500L

        @Volatile
        private var instance: ScreenProjectionService? = null

        fun isSessionActive(): Boolean = instance?.hasActiveProjection() == true

        fun sessionExpiresAtMs(): Long = instance?.sessionExpiresAtMs ?: 0L

        fun requestStop(context: Context): Boolean {
            instance?.let { return it.teardownAndStop("stopped") }
            context.stopService(Intent(context, ScreenProjectionService::class.java))
            return instance == null
        }
    }

    @Volatile private var terminating = false
    private var released = false
    private var epoch = 0L
    @Volatile private var generation = ""
    private var taskDeadline = 0L
    private var sessionDeadline = 0L
    @Volatile private var captureDeadline = 0L
    private var targetPackage = ""

    private var workerThread: HandlerThread? = null
    private var workerHandler: Handler? = null

    @Volatile private var mediaProjection: MediaProjection? = null
    @Volatile private var virtualDisplay: VirtualDisplay? = null
    @Volatile private var imageReader: ImageReader? = null
    private var captureWidth: Int = 0
    private var captureHeight: Int = 0
    private var captureDpi: Int = DisplayMetrics.DENSITY_DEFAULT

    private val captureInFlight = AtomicBoolean(false)
    private var ttlRunnable: Runnable? = null

    @Volatile
    private var sessionExpiresAtMs: Long = 0L

    private val projectionCallback = object : MediaProjection.Callback() {
        override fun onStop() {
            teardownAndStop("system_stopped")
        }
    }

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onCreate() {
        super.onCreate()
        instance = this
        val ht = HandlerThread("amadeus-screen-capture")
        ht.start()
        workerThread = ht
        workerHandler = Handler(ht.looper)
    }

    @Synchronized
    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        if (intent?.action == ACTION_STOP) {
            if (intent.getLongExtra(EXTRA_EPOCH, -1) == epoch) teardownAndStop("user_stopped")
            else if (mediaProjection == null) stopSelf(startId)
            return START_NOT_STICKY
        }
        val token = intent?.getStringExtra(EXTRA_GENERATION).orEmpty()
        val pending = ScreenCaptureManager.claimServiceIntent(token)
        if (pending == null || intent == null) {
            if (mediaProjection == null) stopSelf(startId)
            return START_NOT_STICKY
        }
        if (terminating || !captureInFlight.compareAndSet(false, true)) {
            ScreenCaptureManager.deliverCaptureError(token, "interrupted", "上一次截屏尚未释放")
            return START_NOT_STICKY
        }
        generation = token
        targetPackage = pending.targetPackage
        if (taskDeadline == 0L) {
            epoch = pending.request.epoch
            taskDeadline = pending.started + MAX_TASK_MS
            sessionDeadline = taskDeadline
        }
        captureDeadline = minOf(sessionDeadline, pending.started + MAX_CAPTURE_MS)
        if (pending.request.epoch != epoch || !canCapture()) {
            ScreenCaptureManager.deliverCaptureError(generation, "timeout", "投屏会话已过期")
            teardownAndStop("ttl_expired")
            return START_NOT_STICKY
        }
        ensureChannel()
        when (intent.action) {
            ACTION_CAPTURE_REUSE -> {
                val maxWidth = intent.getIntExtra(EXTRA_MAX_WIDTH, 1280).coerceIn(160, 7680)
                val quality = intent.getIntExtra(EXTRA_JPEG_QUALITY, 70).coerceIn(1, 100)
                val keepSession = intent.getBooleanExtra(EXTRA_KEEP_SESSION, false)
                val ttlSec = intent.getIntExtra(EXTRA_SESSION_TTL_SEC, 0).coerceIn(0, 600)
                if (!hasActiveProjection()) {
                    ScreenCaptureManager.deliverCaptureError(
                        generation,
                        code = "interrupted",
                        message = "投屏会话已失效，请重新授权后再试",
                    )
                    teardownAndStop("expired")
                    return START_NOT_STICKY
                }
                // N5: Re-sync VirtualDisplay/ImageReader dimensions if screen rotated during short session.
                ensureVirtualDisplaySize(maxWidth)
                scheduleCapture(maxWidth, quality, keepSession, ttlSec, settleDelayMs = 60L, forceRedraw = true)
            }
            ACTION_START_AND_CAPTURE -> {
                val resultCode = intent.getIntExtra(EXTRA_RESULT_CODE, Activity.RESULT_CANCELED)
                val resultData: Intent? = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
                    intent.getParcelableExtra(EXTRA_RESULT_DATA, Intent::class.java)
                } else {
                    @Suppress("DEPRECATION")
                    intent.getParcelableExtra(EXTRA_RESULT_DATA)
                }
                val maxWidth = intent.getIntExtra(EXTRA_MAX_WIDTH, 1280).coerceIn(160, 7680)
                val quality = intent.getIntExtra(EXTRA_JPEG_QUALITY, 70).coerceIn(1, 100)
                val keepSession = intent.getBooleanExtra(EXTRA_KEEP_SESSION, false)
                val ttlSec = intent.getIntExtra(EXTRA_SESSION_TTL_SEC, 0).coerceIn(0, 600)

                if (resultCode != Activity.RESULT_OK || resultData == null) {
                    ScreenCaptureManager.deliverCaptureError(generation, "cancelled", "已取消屏幕共享授权")
                    teardownAndStop("cancelled")
                    return START_NOT_STICKY
                }

                // 1) Promote to FOREGROUND_SERVICE_TYPE_MEDIA_PROJECTION BEFORE getMediaProjection().
                try {
                    promoteForeground(keepSession && ttlSec > 0)
                } catch (e: Exception) {
                    ScreenCaptureManager.deliverCaptureError(
                        generation,
                        code = "denied",
                        message = "无法启动屏幕查看前台服务：${e.message}",
                    )
                    teardownAndStop("fgs_failed")
                    return START_NOT_STICKY
                }

                // N1: Post-consent TOCTOU check inside Service BEFORE creating MediaProjection /
                // VirtualDisplay if permission was revoked or user already switched to a sensitive app.
                val postConsentCheck = ScreenCaptureManager.verifyLiveForegroundForCapture()
                if (!postConsentCheck.allowed &&
                    (postConsentCheck.code == "usage_permission_required" || postConsentCheck.packageName.isNotEmpty())
                ) {
                    ScreenCaptureManager.failFromLiveCheck(generation, postConsentCheck)
                    teardownAndStop("privacy_blocked")
                    return START_NOT_STICKY
                }

                if (!canCapture()) {
                    teardownAndStop("expired")
                    return START_NOT_STICKY
                }
                // 2) Obtain MediaProjection and register callback BEFORE createVirtualDisplay().
                val mpm = getSystemService(Context.MEDIA_PROJECTION_SERVICE) as? MediaProjectionManager
                val mp = runCatching { mpm?.getMediaProjection(resultCode, resultData) }.getOrNull()
                if (mp == null) {
                    ScreenCaptureManager.deliverCaptureError(
                        generation,
                        code = "denied",
                        message = "获取屏幕捕获会话失败，请重新授权",
                    )
                    teardownAndStop("projection_null")
                    return START_NOT_STICKY
                }

                mediaProjection = mp
                val ready = runCatching {
                    mp.registerCallback(projectionCallback, workerHandler)
                    setupVirtualDisplay(maxWidth)
                }.getOrDefault(false)
                if (!ready) {
                    ScreenCaptureManager.deliverCaptureError(
                        generation,
                        code = "internal",
                        message = "创建虚拟显示画面失败",
                    )
                    teardownAndStop("vd_failed")
                    return START_NOT_STICKY
                }

                // Brief settle delay lets the system consent dialog animate away before grabbing frame 1.
                // forceRedraw=true nudges SurfaceFlinger even on paused videos or static article pages.
                scheduleCapture(maxWidth, quality, keepSession, ttlSec, settleDelayMs = CAPTURE_SETTLE_DELAY_MS, forceRedraw = true)
            }
            else -> {
                teardownAndStop("unknown_action")
            }
        }
        return START_NOT_STICKY
    }

    override fun onDestroy() {
        val complete = teardownAndStop("destroyed")
        workerThread?.quitSafely()
        workerThread = null
        workerHandler = null
        if (complete && instance === this) {
            instance = null
        }
        (application as? AmadeusApp)?.permissions?.dirty()
        super.onDestroy()
    }

    private fun hasActiveProjection(): Boolean =
        mediaProjection != null

    private fun canCapture(): Boolean =
        !terminating && SystemClock.elapsedRealtime() < captureDeadline && ScreenCaptureManager.isCurrent(generation)

    private fun promoteForeground(isShortSession: Boolean) {
        val text = if (isShortSession) {
            "短时看屏会话进行中 · 点通知按钮可随时停止"
        } else {
            "正在按需截取单帧画面（完成后立即停止）"
        }
        val notif = buildNotification(text)
        val fgsType = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
            ServiceInfo.FOREGROUND_SERVICE_TYPE_MEDIA_PROJECTION
        } else {
            0
        }
        ServiceCompat.startForeground(this, NOTIFICATION_ID, notif, fgsType)
    }

    private fun buildNotification(content: String): Notification {
        val openPi = PendingIntent.getActivity(
            this,
            1,
            Intent(this, MainActivity::class.java).apply {
                addFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP)
            },
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
        )
        val stopPi = PendingIntent.getService(
            this,
            epoch.toInt(),
            Intent(this, ScreenProjectionService::class.java).apply {
                action = ACTION_STOP
                putExtra(EXTRA_EPOCH, epoch)
            },
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
        )
        return NotificationCompat.Builder(this, CHANNEL_ID)
            .setSmallIcon(R.drawable.ic_stat_amadeus)
            .setContentTitle("Amadeus · 看看这条")
            .setContentText(content)
            .setOngoing(true)
            .setSilent(true)
            .setContentIntent(openPi)
            .addAction(0, "立即停止", stopPi)
            .build()
    }

    private fun ensureChannel() {
        val nm = getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
        val ch = NotificationChannel(
            CHANNEL_ID,
            "Amadeus 屏幕查看",
            NotificationManager.IMPORTANCE_LOW,
        ).apply {
            description = "仅在用户点击「看看这条」时短暂开启，用完即自动销毁"
        }
        nm.createNotificationChannel(ch)
    }

    private data class CaptureMetrics(val width: Int, val height: Int, val dpi: Int)

    private fun computeCaptureMetrics(maxWidth: Int): CaptureMetrics? {
        val wm = getSystemService(Context.WINDOW_SERVICE) as? WindowManager ?: return null
        val rawW: Int
        val rawH: Int
        val dpi: Int
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
            val bounds = wm.maximumWindowMetrics.bounds
            rawW = bounds.width()
            rawH = bounds.height()
            dpi = resources.displayMetrics.densityDpi
        } else {
            val dm = DisplayMetrics()
            @Suppress("DEPRECATION")
            wm.defaultDisplay.getRealMetrics(dm)
            rawW = dm.widthPixels
            rawH = dm.heightPixels
            dpi = dm.densityDpi
        }
        if (rawW <= 0 || rawH <= 0) return null

        val scale = if (rawW > maxWidth) maxWidth.toFloat() / rawW.toFloat() else 1f
        val targetW = maxOf(160, (rawW * scale).toInt() and 1.inv())
        val targetH = maxOf(160, (rawH * scale).toInt() and 1.inv())
        return CaptureMetrics(targetW, targetH, dpi.coerceAtLeast(DisplayMetrics.DENSITY_LOW))
    }

    /**
     * N5: Recomputes live display dimensions and resizes the VirtualDisplay + swaps
     * ImageReader when screen rotation/configuration changes during a short session
     * or before a redraw retry.
     */
    @Synchronized
    private fun ensureVirtualDisplaySize(
        maxWidth: Int,
        listener: ImageReader.OnImageAvailableListener? = null,
        handler: Handler? = null,
    ): Boolean {
        val vd = virtualDisplay ?: return false
        val metrics = computeCaptureMetrics(maxWidth) ?: return false
        if (metrics.width == captureWidth && metrics.height == captureHeight && metrics.dpi == captureDpi) {
            return false
        }
        val oldReader = imageReader
        val newReader = runCatching {
            ImageReader.newInstance(metrics.width, metrics.height, PixelFormat.RGBA_8888, 2)
        }.getOrNull() ?: return false

        if (listener != null && handler != null) {
            newReader.setOnImageAvailableListener(listener, handler)
        }
        captureWidth = metrics.width
        captureHeight = metrics.height
        captureDpi = metrics.dpi
        imageReader = newReader
        runCatching {
            vd.resize(metrics.width, metrics.height, metrics.dpi)
            vd.surface = newReader.surface
        }
        if (oldReader != null && oldReader !== newReader) {
            runCatching { oldReader.setOnImageAvailableListener(null, null) }
            runCatching { oldReader.close() }
        }
        return true
    }

    private fun setupVirtualDisplay(maxWidth: Int): Boolean {
        val metrics = computeCaptureMetrics(maxWidth) ?: return false
        captureWidth = metrics.width
        captureHeight = metrics.height
        captureDpi = metrics.dpi

        val reader = ImageReader.newInstance(metrics.width, metrics.height, PixelFormat.RGBA_8888, 2)
        val vd = runCatching {
            mediaProjection?.createVirtualDisplay(
                "amadeus-screen-once",
                metrics.width,
                metrics.height,
                captureDpi,
                DisplayManager.VIRTUAL_DISPLAY_FLAG_AUTO_MIRROR,
                reader.surface,
                null,
                workerHandler,
            )
        }.getOrNull() ?: run {
            reader.close()
            return false
        }
        imageReader = reader
        virtualDisplay = vd
        return true
    }

    private fun scheduleCapture(
        maxWidth: Int,
        jpegQuality: Int,
        keepSession: Boolean,
        ttlSec: Int,
        settleDelayMs: Long,
        forceRedraw: Boolean,
    ) {
        val h = workerHandler ?: run {
            ScreenCaptureManager.deliverCaptureError(generation, "internal", "截屏工作线程未就绪")
            teardownAndStop("no_handler")
            return
        }

        val token = generation
        h.postDelayed({
            if (!canCapture() || token != generation) return@postDelayed
            // N1: Re-verify live foreground package AFTER consent dialog settles and BEFORE
            // registering listener / nudging SurfaceFlinger / reading any pixels (unknown = reject).
            val preFrameCheck = ScreenCaptureManager.verifyLiveForegroundForCapture()
            if (!canCapture()) return@postDelayed
            if (!preFrameCheck.allowed) {
                ScreenCaptureManager.failFromLiveCheck(generation, preFrameCheck)
                teardownAndStop("privacy_blocked")
                return@postDelayed
            }

            if (targetPackage != preFrameCheck.packageName) {
                ScreenCaptureManager.deliverCaptureError(generation, "blocked_sensitive", "授权期间前台应用已切换，已取消截屏")
                teardownAndStop("privacy_blocked")
                return@postDelayed
            }
            // N5: Refresh VirtualDisplay/ImageReader size right before capture if rotated.
            ensureVirtualDisplaySize(maxWidth)

            val reader = imageReader
            val vd = virtualDisplay
            if (reader == null || vd == null) {
                ScreenCaptureManager.deliverCaptureError(generation, "interrupted", "投屏会话已结束")
                teardownAndStop("missing_reader")
                return@postDelayed
            }

            // Drain any stale frame queued from earlier playback or consent animation.
            while (true) {
                val stale = runCatching { reader.acquireLatestImage() }.getOrNull() ?: break
                stale.close()
            }

            val settled = AtomicBoolean(false)
            var imageListener: ImageReader.OnImageAvailableListener? = null
            val redrawRetryTask = Runnable {
                if (!settled.get() && token == generation && canCapture()) {
                    // N5: Second-chance SurfaceFlinger nudge using latest display metrics
                    // (resizing & swapping ImageReader if the screen rotated mid-capture).
                    runCatching {
                        val activeVd = virtualDisplay ?: return@runCatching
                        val resized = ensureVirtualDisplaySize(maxWidth, imageListener, h)
                        val liveReader = imageReader ?: return@runCatching
                        if (!resized) {
                            activeVd.resize(captureWidth, captureHeight, captureDpi)
                        }
                        activeVd.surface = null
                        activeVd.surface = liveReader.surface
                    }
                }
            }
            val timeoutTask = Runnable {
                if (token == generation && !terminating && settled.compareAndSet(false, true)) {
                    h.removeCallbacks(redrawRetryTask)
                    runCatching { imageReader?.setOnImageAvailableListener(null, null) }
                    ScreenCaptureManager.deliverCaptureError(generation, "timeout", "等待屏幕画面超时，请重试")
                    teardownAndStop("timeout")
                }
            }

            imageListener = ImageReader.OnImageAvailableListener { r ->
                if (token != generation || !canCapture()) return@OnImageAvailableListener
                val img = runCatching { r.acquireLatestImage() }.getOrNull() ?: return@OnImageAvailableListener
                if (!settled.compareAndSet(false, true)) {
                    img.close()
                    return@OnImageAvailableListener
                }
                h.removeCallbacks(redrawRetryTask)
                h.removeCallbacks(timeoutTask)
                try {
                    r.setOnImageAvailableListener(null, null)
                    processImageAndRespond(img, maxWidth, jpegQuality, keepSession, ttlSec)
                } catch (t: Throwable) {
                    // L8: Prevent uncaught Bitmap/OOM exceptions from crashing the HandlerThread.
                    ScreenCaptureManager.deliverCaptureError(generation, "internal", "屏幕帧处理异常：${t.message}")
                    teardownAndStop("exception")
                } finally {
                    runCatching { img.close() }
                    captureInFlight.set(false)
                }
            }

            // Register listener BEFORE nudging SurfaceFlinger so the immediately composited
            // static frame is never missed.
            synchronized(this) {
                if (!canCapture()) return@postDelayed
                reader.setOnImageAvailableListener(imageListener, h)
            }

            h.postDelayed(redrawRetryTask, 1200L)
            h.postDelayed(timeoutTask, CAPTURE_FRAME_TIMEOUT_MS)

            if (forceRedraw) {
                // Re-attaching the same surface nudges SurfaceFlinger to composite a fresh frame
                // even when the underlying video/page is paused or static.
                runCatching {
                    vd.surface = null
                    vd.surface = reader.surface
                }
            }
        }, settleDelayMs)
    }

    private fun processImageAndRespond(
        img: Image,
        maxWidth: Int,
        jpegQuality: Int,
        keepSession: Boolean,
        ttlSec: Int,
    ) {
        // N1: Re-query live foreground right at frame arrival BEFORE decoding any pixels or
        // encoding JPEG, ensuring a mid-capture app switch to WeChat/banks never leaks pixels.
        val liveCheck = ScreenCaptureManager.verifyLiveForegroundForCapture()
        if (!liveCheck.allowed) {
            ScreenCaptureManager.failFromLiveCheck(generation, liveCheck)
            teardownAndStop("privacy_blocked")
            return
        }

        if (liveCheck.packageName != targetPackage) {
            ScreenCaptureManager.deliverCaptureError(generation, "blocked_sensitive", "前台应用已切换，已丢弃画面")
            teardownAndStop("privacy_blocked")
            return
        }
        val bitmap = synchronized(this) {
            if (!canCapture()) return
            imageToBitmap(img)
        }
        if (bitmap == null) {
            ScreenCaptureManager.deliverCaptureError(generation, "internal", "屏幕帧解码失败")
            teardownAndStop("decode_failed")
            return
        }

        try {
            val w = bitmap.width
            val h = bitmap.height
            val pixels = IntArray(w * h)
            bitmap.getPixels(pixels, 0, w, 0, 0, w, h)
            if (ScreenCaptureBlacklist.isLikelyBlackScreen(pixels, w, h)) {
                ScreenCaptureManager.deliverCaptureError(
                    generation,
                    code = "black_screen",
                    message = "当前画面受版权或隐私保护（黑屏），我看不到内容哦",
                )
                teardownAndStop("black_screen")
                return
            }

            val encoded = encodeBitmapUnderLimit(bitmap, maxWidth, jpegQuality, MAX_JPEG_BYTES)
            if (encoded == null) {
                ScreenCaptureManager.deliverCaptureError(generation, "internal", "截屏压缩失败")
                teardownAndStop("encode_failed")
                return
            }

            if (!canCapture()) return
            val activeAfter = keepSession && ttlSec > 0
            if (activeAfter) {
                armSessionTtl(ttlSec)
            } else {
                sessionExpiresAtMs = 0L
            }

            val b64 = Base64.encodeToString(encoded.bytes, Base64.NO_WRAP)
            val delivered = ScreenCaptureManager.deliverCaptureSuccess(
                generation = generation,
                deadline = captureDeadline,
                imageBase64 = b64,
                width = encoded.width,
                height = encoded.height,
                bytes = encoded.bytes.size,
                capturedAt = Instant.now().toString(),
                sessionActive = activeAfter,
                sessionExpiresAtMs = sessionExpiresAtMs,
                verifiedLivePackage = liveCheck.packageName,
                verifiedLiveAppName = liveCheck.appName,
            )

            // Default single-shot mode or post-capture privacy block: release immediately so
            // the status bar recording indicator disappears right away.
            if (!delivered) {
                teardownAndStop("privacy_blocked")
            } else if (!activeAfter) {
                teardownAndStop("single_shot_done")
            }
        } finally {
            if (!bitmap.isRecycled) {
                bitmap.recycle()
            }
        }
    }

    private fun imageToBitmap(image: Image): Bitmap? {
        val plane = image.planes.firstOrNull() ?: return null
        val buffer = plane.buffer ?: return null
        val pixelStride = plane.pixelStride
        val rowStride = plane.rowStride
        val w = image.width
        val h = image.height
        if (w <= 0 || h <= 0 || pixelStride <= 0) return null
        val rowPadding = maxOf(0, rowStride - pixelStride * w)
        val paddedW = w + rowPadding / pixelStride
        val padded = Bitmap.createBitmap(paddedW, h, Bitmap.Config.ARGB_8888)
        buffer.rewind()
        padded.copyPixelsFromBuffer(buffer)
        if (paddedW <= w) {
            return padded
        }
        val cropped = Bitmap.createBitmap(padded, 0, 0, w, h)
        padded.recycle()
        return cropped
    }

    private data class EncodedJpeg(val bytes: ByteArray, val width: Int, val height: Int)

    private fun encodeBitmapUnderLimit(
        src: Bitmap,
        maxWidth: Int,
        initialQuality: Int,
        maxBytes: Int,
    ): EncodedJpeg? {
        val qualities = buildList {
            val start = initialQuality.coerceIn(15, 95)
            add(start)
            for (q in intArrayOf(75, 65, 55, 45, 35, 25, 15)) {
                if (q < start) add(q)
            }
        }
        var scale = if (src.width > maxWidth) maxWidth.toFloat() / src.width.toFloat() else 1f
        for (attempt in 0 until 8) {
            val dw = maxOf(64, (src.width * scale).toInt())
            val dh = maxOf(64, (src.height * scale).toInt())
            val target = if (dw == src.width && dh == src.height) {
                src
            } else {
                Bitmap.createScaledBitmap(src, dw, dh, true)
            }
            try {
                for (q in qualities) {
                    val out = ByteArrayOutputStream()
                    if (target.compress(Bitmap.CompressFormat.JPEG, q, out) && out.size() <= maxBytes) {
                        return EncodedJpeg(out.toByteArray(), dw, dh)
                    }
                }
            } finally {
                if (target !== src && !target.isRecycled) {
                    target.recycle()
                }
            }
            if (dw <= 128 && dh <= 128) break
            scale *= 0.75f
        }
        return null
    }

    @Synchronized
    private fun armSessionTtl(ttlSec: Int) {
        val h = workerHandler ?: return
        if (terminating) return
        ttlRunnable?.let { h.removeCallbacks(it) }
        val now = SystemClock.elapsedRealtime()
        sessionDeadline = minOf(taskDeadline, now + ttlSec * 1000L)
        val remaining = (sessionDeadline - now).coerceAtLeast(0L)
        // Wall time is only for the existing ISO-8601 display field.
        sessionExpiresAtMs = System.currentTimeMillis() + remaining
        val r = Runnable { teardownAndStop("ttl_expired") }
        ttlRunnable = r
        h.postDelayed(r, remaining)
    }

    // Keep failed handles for a retry. No release receipt until all required
    // calls returned successfully, including removal of the foreground service.
    @Synchronized
    private fun teardownAndStop(reason: String): Boolean {
        if (released) return true
        if (!terminating) {
            terminating = true
            if (generation.isNotEmpty()) ScreenCaptureManager.onTeardown(epoch)
        }
        workerHandler?.removeCallbacksAndMessages(null)
        ttlRunnable = null
        sessionExpiresAtMs = 0L
        runCatching { imageReader?.setOnImageAvailableListener(null, null) }
        runCatching { virtualDisplay?.release() }.onSuccess { virtualDisplay = null }
        runCatching { imageReader?.close() }.onSuccess { imageReader = null }
        val mp = mediaProjection
        if (mp != null) {
            runCatching { mp.unregisterCallback(projectionCallback) }
            runCatching { mp.stop() }.onSuccess { mediaProjection = null }
        }
        captureInFlight.set(false)
        val foregroundStopped = runCatching { stopForeground(STOP_FOREGROUND_REMOVE) }.isSuccess
        if (!foregroundStopped || mediaProjection != null || virtualDisplay != null || imageReader != null) {
            return false
        }
        if (runCatching { stopSelf() }.isFailure) return false
        released = true
        if (generation.isNotEmpty()) ScreenCaptureManager.onSessionEnded(epoch, reason, released)
        return true
    }
}
