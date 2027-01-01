package dev.amadeus.host

import android.app.Activity
import android.content.Context
import android.content.Intent
import android.os.Handler
import android.os.Looper
import android.os.SystemClock
import androidx.core.content.ContextCompat
import java.lang.ref.WeakReference
import java.time.Instant
import java.util.UUID
import java.util.concurrent.Executors

/**
 * Coordinates Android L1 on-demand single-frame screen capture ("看看这条"):
 *   1. Pre-capture sensitive-app blacklist check (WeChat, Alipay, banks, password managers,
 *      SMS, system settings/permissions) -> refuses immediately without touching MediaProjection.
 *   2. Reuses an active short MediaProjection session when enabled, or opens translucent
 *      ScreenCapturePermissionActivity for one-tap system consent right over the current app.
 *   3. Tracks last capture result / error for SystemView status reporting.
 *   4. Never persists captured frames to disk.
 */
object ScreenCaptureManager {

    data class CaptureRequest(
        val epoch: Long = 0,
        val maxWidth: Int = 1280,
        val jpegQuality: Int = 70,
        val keepSession: Boolean = false,
        val sessionTtlSec: Int = 0,
    )

    private const val PENDING_CAPTURE_TIMEOUT_MS = 40_000L

    private val lock = Any()
    private val mainHandler by lazy { Handler(Looper.getMainLooper()) }
    // N6: Run UsageStats/UsageEvents binder IPC off the main thread and outside [lock].
    private val probeExecutor = Executors.newSingleThreadExecutor { r ->
        Thread(r, "amadeus-capture-probe").apply { isDaemon = true }
    }

    private var appContext: Context? = null
    private var foregroundPkgProvider: (() -> String)? = null
    private var liveForegroundPkgProvider: (() -> String)? = null
    private var usagePermProvider: (() -> Boolean)? = null
    private var sessionEndedListener: ((Map<String, Any>) -> Unit)? = null

    // A short projection may be reused, but consent, worker callbacks and
    // service intents are single-use and bound to one capture within it.
    internal class Pending(val request: CaptureRequest, val callback: (Map<String, Any>) -> Unit) {
        val generation = UUID.randomUUID().toString()
        val started = SystemClock.elapsedRealtime()
        var activity: WeakReference<ScreenCapturePermissionActivity>? = null
        var targetPackage = ""
        var consentUsed = false
        var dispatched = false
    }

    private var pending: Pending? = null
    private var epoch = 0L
    private var stoppedThrough = 0L
    private var stopping = false
    private var unconfirmed = false
    private var pendingTimeoutRunnable: Runnable? = null

    // Last capture metadata (RAM only; no image data is ever stored here).
    @Volatile private var lastCapturedAt: String = ""
    @Volatile private var lastErrorCode: String = ""
    @Volatile private var lastErrorMessage: String = ""
    @Volatile private var lastPackage: String = ""
    @Volatile private var lastAppName: String = ""

    fun init(
        context: Context,
        foregroundPackageProvider: () -> String,
        usagePermissionProvider: (() -> Boolean)? = null,
        onSessionEnded: ((Map<String, Any>) -> Unit)? = null,
        liveForegroundPackageProvider: (() -> String)? = null,
    ) {
        synchronized(lock) {
            appContext = context.applicationContext
            foregroundPkgProvider = foregroundPackageProvider
            liveForegroundPkgProvider = liveForegroundPackageProvider ?: foregroundPackageProvider
            usagePermProvider = usagePermissionProvider
            sessionEndedListener = onSessionEnded
        }
    }

    /**
     * N1: Live foreground verification invoked inside ScreenProjectionService AFTER
     * MediaProjection consent succeeds and BEFORE reading/encoding any pixels.
     * Queries UsageStats strictly outside [lock] with no stale cache fallback.
     */
    internal fun verifyLiveForegroundForCapture(): ScreenCapturePrivacyGuard.LiveForegroundCheck {
        val ctx: Context?
        val permProvider: (() -> Boolean)?
        val livePkgProvider: (() -> String)?
        synchronized(lock) {
            ctx = appContext
            permProvider = usagePermProvider
            livePkgProvider = liveForegroundPkgProvider ?: foregroundPkgProvider
        }
        val hasUsagePerm = if (ctx != null) {
            runCatching {
                permProvider?.invoke() ?: UsageStatsWatcher.hasUsageStatsPermission(ctx)
            }.getOrDefault(false)
        } else {
            false
        }
        val livePkg = if (hasUsagePerm) {
            runCatching { livePkgProvider?.invoke().orEmpty().trim() }.getOrDefault("")
        } else {
            ""
        }
        return ScreenCapturePrivacyGuard.evaluateLiveForeground(hasUsagePerm, livePkg)
    }

    internal fun registerConsentActivity(activity: ScreenCapturePermissionActivity, generation: String): Boolean =
        synchronized(lock) {
            val p = currentLocked(generation) ?: return false
            if (p.consentUsed || p.activity != null) return false
            p.activity = WeakReference(activity)
            true
        }

    private fun currentLocked(generation: String): Pending? = pending?.takeIf {
        it.generation == generation && SystemClock.elapsedRealtime() < it.started + PENDING_CAPTURE_TIMEOUT_MS
    }

    internal fun claimServiceIntent(generation: String): Pending? = synchronized(lock) {
        val p = currentLocked(generation) ?: return null
        if (p.dispatched) return null
        p.dispatched = true
        p
    }

    internal fun contactBusy(): Boolean = synchronized(lock) { pending != null || stopping || unconfirmed }
    internal fun isCurrent(generation: String): Boolean = synchronized(lock) { currentLocked(generation) != null }

    private fun clearPendingLocked(): Pending? {
        pendingTimeoutRunnable?.let { mainHandler.removeCallbacks(it) }
        pendingTimeoutRunnable = null
        return pending.also { pending = null }
    }

    private fun armPendingTimeoutLocked() {
        val p = pending ?: return
        val r = Runnable { stopSession(appContext ?: return@Runnable, p.request.epoch, p.generation) }
        pendingTimeoutRunnable = r
        mainHandler.postDelayed(r, PENDING_CAPTURE_TIMEOUT_MS)
    }

    fun captureOnce(request: CaptureRequest, callback: (Map<String, Any>) -> Unit) {
        val ctx: Context
        val permProvider: (() -> Boolean)?
        val pkgProvider: (() -> String)?
        val p = Pending(request, callback)
        synchronized(lock) {
            ctx = appContext ?: return callback(errorPayload("unsupported", "截屏管理器未初始化"))
            if (pending != null || stopping || unconfirmed ||
                (request.epoch > 0 && request.epoch <= stoppedThrough) ||
                (ScreenProjectionService.isSessionActive() && epoch != request.epoch)
            ) {
                return callback(errorPayload("interrupted", "上一次投屏尚未释放或请求已失效"))
            }
            epoch = request.epoch
            permProvider = usagePermProvider
            pkgProvider = foregroundPkgProvider
            pending = p
            armPendingTimeoutLocked()
        }

        probeExecutor.execute {
            val hasUsagePerm = runCatching {
                permProvider?.invoke() ?: UsageStatsWatcher.hasUsageStatsPermission(ctx)
            }.getOrDefault(false)
            val fgPkg = if (hasUsagePerm) {
                runCatching { pkgProvider?.invoke().orEmpty().trim() }.getOrDefault("")
            } else {
                ""
            }
            val preCheck = ScreenCapturePrivacyGuard.evaluateLiveForeground(hasUsagePerm, fgPkg)
            if (!preCheck.allowed) {
                failFromLiveCheck(p.generation, preCheck)
                return@execute
            }
            mainHandler.post {
                synchronized(lock) {
                    if (currentLocked(p.generation) !== p) return@post
                    p.targetPackage = preCheck.packageName
                }
                if (ScreenProjectionService.isSessionActive()) {
                    val reuse = serviceIntent(ctx, p).apply { action = ScreenProjectionService.ACTION_CAPTURE_REUSE }
                    runCatching { ctx.startService(reuse) }.onFailure {
                        deliverCaptureError(p.generation, "internal", "复用投屏会话失败：${it.message}")
                    }
                } else {
                    val consent = ScreenCapturePermissionActivity.createIntent(ctx, p.generation)
                    runCatching { ctx.startActivity(consent) }.onFailure {
                        deliverCaptureError(p.generation, "denied", "无法启动屏幕共享授权：${it.message}")
                    }
                }
            }
        }
    }

    private fun serviceIntent(ctx: Context, p: Pending) = Intent(ctx, ScreenProjectionService::class.java).apply {
        putExtra(ScreenProjectionService.EXTRA_GENERATION, p.generation)
        putExtra(ScreenProjectionService.EXTRA_MAX_WIDTH, p.request.maxWidth)
        putExtra(ScreenProjectionService.EXTRA_JPEG_QUALITY, p.request.jpegQuality)
        putExtra(ScreenProjectionService.EXTRA_KEEP_SESSION, p.request.keepSession)
        putExtra(ScreenProjectionService.EXTRA_SESSION_TTL_SEC, p.request.sessionTtlSec)
    }

    internal fun onConsentResult(
        activity: ScreenCapturePermissionActivity,
        generation: String,
        resultCode: Int,
        data: Intent?,
        errorOverride: String?,
    ) {
        synchronized(lock) {
            val ctx = appContext ?: return
            val p = currentLocked(generation) ?: return
            if (p.consentUsed || p.activity?.get() !== activity) return
            p.consentUsed = true
            p.activity = null
            if (errorOverride != null) return deliverCaptureError(generation, "denied", errorOverride)
            if (resultCode != Activity.RESULT_OK || data == null) {
                return deliverCaptureError(generation, "cancelled", "已取消屏幕共享授权")
            }
            val intent = serviceIntent(ctx, p).apply {
                action = ScreenProjectionService.ACTION_START_AND_CAPTURE
                putExtra(ScreenProjectionService.EXTRA_RESULT_CODE, resultCode)
                putExtra(ScreenProjectionService.EXTRA_RESULT_DATA, data)
            }
            runCatching { ContextCompat.startForegroundService(ctx, intent) }.onFailure {
                deliverCaptureError(generation, "denied", "启动屏幕查看服务失败：${it.message}")
            }
        }
    }

    internal fun deliverCaptureSuccess(
        generation: String,
        imageBase64: String,
        width: Int,
        height: Int,
        bytes: Int,
        capturedAt: String,
        sessionActive: Boolean,
        sessionExpiresAtMs: Long,
        verifiedLivePackage: String,
        verifiedLiveAppName: String,
        deadline: Long,
    ): Boolean {
        val servicePkg = verifiedLivePackage.trim()
        val serviceMatch = ScreenCaptureBlacklist.isSensitivePackage(servicePkg)
        val liveCheck = verifyLiveForegroundForCapture()
        if (!liveCheck.allowed) {
            failFromLiveCheck(generation, liveCheck)
            return false
        }
        if (servicePkg.isEmpty() || serviceMatch.blocked || liveCheck.packageName != servicePkg) {
            deliverCaptureError(generation, "blocked_sensitive", "前台应用已切换或无法确认，已丢弃画面")
            return false
        }

        synchronized(lock) {
            val p = currentLocked(generation) ?: return false
            if (p.targetPackage != servicePkg) {
                deliverCaptureError(generation, "blocked_sensitive", "授权期间前台应用已切换，已丢弃画面")
                return false
            }
            if (SystemClock.elapsedRealtime() >= deadline) {
                deliverCaptureError(generation, "timeout", "画面已过期")
                return false
            }
            clearPendingLocked()
            lastCapturedAt = capturedAt
            lastErrorCode = ""
            lastErrorMessage = ""
            lastPackage = liveCheck.packageName
            lastAppName = verifiedLiveAppName.ifBlank { liveCheck.appName }
            p.callback(
                mapOf(
                    "ok" to true,
                    "epoch" to p.request.epoch,
                    "imageBase64" to imageBase64,
                    "mime" to "image/jpeg",
                    "width" to width,
                    "height" to height,
                    "bytes" to bytes,
                    "capturedAt" to capturedAt,
                    "display" to "android-main",
                    "foregroundPackage" to lastPackage,
                    "foregroundAppName" to lastAppName,
                    "sessionActive" to sessionActive,
                    "sessionExpiresAt" to formatEpochMs(sessionExpiresAtMs),
                ),
            )
        }
        return true
    }

    internal fun failFromLiveCheck(generation: String, check: ScreenCapturePrivacyGuard.LiveForegroundCheck) {
        deliverCaptureError(generation, check.code.ifBlank { "blocked_sensitive" },
            check.message.ifBlank { "为保护隐私已拦截本次看屏" }, check)
    }

    internal fun deliverCaptureError(
        generation: String,
        code: String,
        message: String,
        check: ScreenCapturePrivacyGuard.LiveForegroundCheck? = null,
    ) {
        val p = synchronized(lock) {
            if (pending?.generation != generation) return
            lastErrorCode = code
            lastErrorMessage = message
            if (check != null) {
                lastPackage = check.packageName
                lastAppName = check.label
            }
            clearPendingLocked() ?: return
        }
        val extra = if (check == null) emptyMap() else mapOf(
            "blockedPackage" to check.packageName, "category" to check.category, "label" to check.label,
        )
        p.callback(errorPayload(code, message) + extra)
    }

    // The notification stop, system callback and TTL bypass stopSession.
    // Invalidate their pending callback before closing any native handles.
    internal fun onTeardown(endedEpoch: Long) {
        val stale = synchronized(lock) {
            if (endedEpoch != epoch) return
            unconfirmed = true
            clearPendingLocked()
        }
        stale?.activity?.get()?.finishFromTimeout()
        runCatching { stale?.callback?.invoke(errorPayload("interrupted", "投屏会话已结束")) }
    }

    internal fun onSessionEnded(endedEpoch: Long, reason: String, released: Boolean) {
        val listener = synchronized(lock) {
            if (endedEpoch != epoch) return
            unconfirmed = !released
            if (released) stoppedThrough = maxOf(stoppedThrough, endedEpoch)
            sessionEndedListener
        }
        runCatching {
            listener?.invoke(mapOf("reason" to reason, "epoch" to endedEpoch, "released" to released))
        }
    }

    @Synchronized
    fun stopSession(context: Context, expectedEpoch: Long = 0, timeoutGeneration: String? = null): Map<String, Any> {
        val stale: Pending?
        val target: Long
        synchronized(lock) {
            if ((timeoutGeneration != null && pending?.generation != timeoutGeneration) ||
                (expectedEpoch > 0 && expectedEpoch < epoch)
            ) {
                return statusMap() + mapOf("released" to false, "reason" to "stale_request")
            }
            target = maxOf(epoch, expectedEpoch)
            if (!stopping && !unconfirmed && pending == null && !ScreenProjectionService.isSessionActive() &&
                target > 0 && target <= stoppedThrough
            ) {
                return statusMap() + mapOf("epoch" to target, "released" to true, "reason" to "stopped")
            }
            stoppedThrough = maxOf(stoppedThrough, target)
            stopping = true
            stale = clearPendingLocked()
        }
        stale?.activity?.get()?.finishFromTimeout()
        // Never hold the manager lock while waiting for the service resource lock.
        val completed = runCatching { ScreenProjectionService.requestStop(context) }.getOrDefault(false)
        val released = completed && !ScreenProjectionService.isSessionActive()
        val result = synchronized(lock) {
            stopping = false
            unconfirmed = !released
            statusMap() + mapOf(
                "epoch" to target,
                "released" to released,
                "reason" to if (released) "stopped" else "release_unconfirmed",
            )
        }
        stale?.callback?.invoke(
            if (timeoutGeneration != null) errorPayload("timeout", "等待屏幕共享授权超时，请重试")
            else errorPayload("cancelled", "投屏会话已手动停止"),
        )
        return result
    }

    fun statusMap(): Map<String, Any> = synchronized(lock) {
        mapOf(
            "supported" to true,
            "epoch" to epoch,
            "sessionActive" to (stopping || unconfirmed || ScreenProjectionService.isSessionActive()),
            "sessionExpiresAt" to formatEpochMs(ScreenProjectionService.sessionExpiresAtMs()),
            "lastCapturedAt" to lastCapturedAt,
            "lastErrorCode" to lastErrorCode,
            "lastErrorMessage" to lastErrorMessage,
            "lastPackage" to lastPackage,
            "lastAppName" to lastAppName,
        )
    }

    private fun errorPayload(code: String, message: String): Map<String, Any> = mapOf(
        "ok" to false,
        "code" to code,
        "message" to message,
        "sessionActive" to ScreenProjectionService.isSessionActive(),
        "sessionExpiresAt" to formatEpochMs(ScreenProjectionService.sessionExpiresAtMs()),
    )

    private fun formatEpochMs(ms: Long): String =
        if (ms <= 0L) "" else Instant.ofEpochMilli(ms).toString()
}
