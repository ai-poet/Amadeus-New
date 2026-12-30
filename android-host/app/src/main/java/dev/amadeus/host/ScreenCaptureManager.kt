package dev.amadeus.host

import android.app.Activity
import android.content.Context
import android.content.Intent
import android.os.Handler
import android.os.Looper
import androidx.core.content.ContextCompat
import java.lang.ref.WeakReference
import java.time.Instant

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
        val maxWidth: Int = 1280,
        val jpegQuality: Int = 70,
        val keepSession: Boolean = false,
        val sessionTtlSec: Int = 0,
    )

    private const val PENDING_CAPTURE_TIMEOUT_MS = 40_000L

    private val lock = Any()
    private val mainHandler = Handler(Looper.getMainLooper())

    private var appContext: Context? = null
    private var foregroundPkgProvider: (() -> String)? = null
    private var usagePermProvider: (() -> Boolean)? = null
    private var sessionEndedListener: ((String) -> Unit)? = null

    private var pendingCallback: ((Map<String, Any>) -> Unit)? = null
    private var pendingRequest: CaptureRequest? = null
    private var pendingForegroundPkg: String = ""
    private var pendingForegroundApp: String = ""
    private var pendingTimeoutRunnable: Runnable? = null
    private var activeConsentActivity: WeakReference<ScreenCapturePermissionActivity>? = null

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
        onSessionEnded: ((String) -> Unit)? = null,
    ) {
        synchronized(lock) {
            appContext = context.applicationContext
            foregroundPkgProvider = foregroundPackageProvider
            usagePermProvider = usagePermissionProvider
            sessionEndedListener = onSessionEnded
        }
    }

    internal fun registerConsentActivity(activity: ScreenCapturePermissionActivity) {
        synchronized(lock) {
            activeConsentActivity = WeakReference(activity)
        }
    }

    internal fun unregisterConsentActivity(activity: ScreenCapturePermissionActivity) {
        synchronized(lock) {
            if (activeConsentActivity?.get() === activity) {
                activeConsentActivity = null
            }
        }
    }

    private fun armPendingTimeoutLocked() {
        cancelPendingTimeoutLocked()
        val r = Runnable {
            val consentAct = synchronized(lock) {
                val act = activeConsentActivity?.get()
                activeConsentActivity = null
                act
            }
            consentAct?.finishFromTimeout()
            deliverCaptureError("timeout", "等待屏幕共享授权超时，请重试")
        }
        pendingTimeoutRunnable = r
        mainHandler.postDelayed(r, PENDING_CAPTURE_TIMEOUT_MS)
    }

    private fun cancelPendingTimeoutLocked() {
        pendingTimeoutRunnable?.let { mainHandler.removeCallbacks(it) }
        pendingTimeoutRunnable = null
    }

    fun captureOnce(
        request: CaptureRequest,
        callback: (Map<String, Any>) -> Unit,
    ) {
        val ctx: Context
        val hasUsagePerm: Boolean
        val fgPkg: String
        synchronized(lock) {
            ctx = appContext ?: run {
                callback(errorPayload("unsupported", "截屏管理器未初始化"))
                return
            }
            if (pendingCallback != null) {
                callback(errorPayload("internal", "正在处理上一次看屏请求，请稍候"))
                return
            }
            hasUsagePerm = runCatching {
                usagePermProvider?.invoke() ?: UsageStatsWatcher.hasUsageStatsPermission(ctx)
            }.getOrDefault(false)
            fgPkg = if (hasUsagePerm) {
                runCatching { foregroundPkgProvider?.invoke().orEmpty().trim() }.getOrDefault("")
            } else {
                ""
            }
        }

        // 1a. Fail-closed privacy gate: require UsageStats permission so the sensitive-app
        // blacklist can never be silently bypassed for WeChat/Alipay/banking/password apps.
        if (!hasUsagePerm) {
            val msg = "请先授予「使用情况访问权限」，启用隐私黑名单保护后再使用「看看这条」"
            recordFailure("usage_permission_required", msg, "", "")
            callback(errorPayload("usage_permission_required", msg))
            return
        }

        // 1b. Fail-closed when foreground package cannot be determined.
        if (fgPkg.isEmpty()) {
            val msg = "暂时无法确认当前前台应用，为保护隐私已拦截本次看屏，请切回视频页面后重试"
            recordFailure("blocked_sensitive", msg, "", "")
            callback(
                mapOf(
                    "ok" to false,
                    "code" to "blocked_sensitive",
                    "message" to msg,
                    "blockedPackage" to "",
                    "category" to "unknown_foreground",
                    "label" to "未知前台应用",
                    "sessionActive" to ScreenProjectionService.isSessionActive(),
                ),
            )
            return
        }

        // 1c. Sensitive-app blacklist check BEFORE requesting MediaProjection or reading any pixels.
        val match = ScreenCaptureBlacklist.isSensitivePackage(fgPkg)
        if (match.blocked) {
            recordFailure("blocked_sensitive", match.userMessage, fgPkg, match.label)
            callback(
                mapOf(
                    "ok" to false,
                    "code" to "blocked_sensitive",
                    "message" to match.userMessage,
                    "blockedPackage" to match.packageName,
                    "category" to match.category,
                    "label" to match.label,
                    "sessionActive" to ScreenProjectionService.isSessionActive(),
                ),
            )
            return
        }

        val fgName = if (fgPkg.isNotEmpty()) ScreenCaptureBlacklist.videoDisplayName(fgPkg) else ""

        synchronized(lock) {
            pendingCallback = callback
            pendingRequest = request
            pendingForegroundPkg = fgPkg
            pendingForegroundApp = fgName
            armPendingTimeoutLocked()
        }

        // 2. If an active short session already holds a valid MediaProjection, reuse it directly.
        if (ScreenProjectionService.isSessionActive()) {
            val reuseIntent = Intent(ctx, ScreenProjectionService::class.java).apply {
                action = ScreenProjectionService.ACTION_CAPTURE_REUSE
                putExtra(ScreenProjectionService.EXTRA_MAX_WIDTH, request.maxWidth)
                putExtra(ScreenProjectionService.EXTRA_JPEG_QUALITY, request.jpegQuality)
                putExtra(ScreenProjectionService.EXTRA_KEEP_SESSION, request.keepSession)
                putExtra(ScreenProjectionService.EXTRA_SESSION_TTL_SEC, request.sessionTtlSec)
            }
            runCatching { ctx.startService(reuseIntent) }.onFailure { err ->
                deliverCaptureError("internal", "复用投屏会话失败：${err.message}")
            }
            return
        }

        // 3. Otherwise request user consent via transparent trampoline Activity.
        val consentActivity = ScreenCapturePermissionActivity.createIntent(ctx)
        runCatching { ctx.startActivity(consentActivity) }.onFailure { err ->
            deliverCaptureError("denied", "无法启动屏幕共享授权：${err.message}")
        }
    }

    internal fun onConsentResult(resultCode: Int, data: Intent?, errorOverride: String?) {
        val ctx: Context?
        val req: CaptureRequest?
        synchronized(lock) {
            ctx = appContext
            req = pendingRequest
        }
        if (ctx == null || req == null) return

        if (errorOverride != null) {
            deliverCaptureError("denied", errorOverride)
            return
        }
        if (resultCode != Activity.RESULT_OK || data == null) {
            deliverCaptureError("cancelled", "已取消屏幕共享授权")
            return
        }

        val serviceIntent = Intent(ctx, ScreenProjectionService::class.java).apply {
            action = ScreenProjectionService.ACTION_START_AND_CAPTURE
            putExtra(ScreenProjectionService.EXTRA_RESULT_CODE, resultCode)
            putExtra(ScreenProjectionService.EXTRA_RESULT_DATA, data)
            putExtra(ScreenProjectionService.EXTRA_MAX_WIDTH, req.maxWidth)
            putExtra(ScreenProjectionService.EXTRA_JPEG_QUALITY, req.jpegQuality)
            putExtra(ScreenProjectionService.EXTRA_KEEP_SESSION, req.keepSession)
            putExtra(ScreenProjectionService.EXTRA_SESSION_TTL_SEC, req.sessionTtlSec)
        }
        runCatching { ContextCompat.startForegroundService(ctx, serviceIntent) }.onFailure { err ->
            deliverCaptureError("denied", "启动屏幕查看服务失败：${err.message}")
        }
    }

    internal fun deliverCaptureSuccess(
        imageBase64: String,
        width: Int,
        height: Int,
        bytes: Int,
        capturedAt: String,
        sessionActive: Boolean,
        sessionExpiresAtMs: Long,
    ): Boolean {
        val ctx: Context?
        val permProvider: (() -> Boolean)?
        val pkgProvider: (() -> String)?
        synchronized(lock) {
            ctx = appContext
            permProvider = usagePermProvider
            pkgProvider = foregroundPkgProvider
        }

        // M1: Post-capture live foreground re-check defeats authorization-window TOCTOU
        // (e.g., user switched to WeChat/Alipay/banking while consent dialog was open).
        val hasUsagePerm = if (ctx != null) {
            runCatching {
                permProvider?.invoke() ?: UsageStatsWatcher.hasUsageStatsPermission(ctx)
            }.getOrDefault(false)
        } else {
            false
        }
        if (!hasUsagePerm) {
            val msg = "使用情况访问权限已关闭，为保护隐私已丢弃本次画面"
            deliverCaptureError("usage_permission_required", msg)
            return false
        }

        val livePkg = runCatching { pkgProvider?.invoke().orEmpty().trim() }.getOrDefault("")
        if (livePkg.isEmpty()) {
            val msg = "抓帧后无法确认当前前台应用，为保护隐私已丢弃本次画面"
            deliverBlockedSensitive(msg, "", "unknown_foreground", "未知前台应用")
            return false
        }
        val liveMatch = ScreenCaptureBlacklist.isSensitivePackage(livePkg)
        if (liveMatch.blocked) {
            deliverBlockedSensitive(
                message = liveMatch.userMessage,
                blockedPackage = liveMatch.packageName,
                category = liveMatch.category,
                label = liveMatch.label,
            )
            return false
        }

        val liveApp = ScreenCaptureBlacklist.videoDisplayName(livePkg)
        val cb: ((Map<String, Any>) -> Unit)?
        synchronized(lock) {
            cancelPendingTimeoutLocked()
            cb = pendingCallback
            pendingCallback = null
            pendingRequest = null
            pendingForegroundPkg = ""
            pendingForegroundApp = ""
        }
        lastCapturedAt = capturedAt
        lastErrorCode = ""
        lastErrorMessage = ""
        lastPackage = livePkg
        lastAppName = liveApp

        cb?.invoke(
            mapOf(
                "ok" to true,
                "imageBase64" to imageBase64,
                "mime" to "image/jpeg",
                "width" to width,
                "height" to height,
                "bytes" to bytes,
                "capturedAt" to capturedAt,
                "display" to "android-main",
                "foregroundPackage" to livePkg,
                "foregroundAppName" to liveApp,
                "sessionActive" to sessionActive,
                "sessionExpiresAt" to formatEpochMs(sessionExpiresAtMs),
            ),
        )
        return true
    }

    private fun deliverBlockedSensitive(
        message: String,
        blockedPackage: String,
        category: String,
        label: String,
    ) {
        val cb: ((Map<String, Any>) -> Unit)?
        synchronized(lock) {
            cancelPendingTimeoutLocked()
            cb = pendingCallback
            pendingCallback = null
            pendingRequest = null
            pendingForegroundPkg = ""
            pendingForegroundApp = ""
        }
        recordFailure("blocked_sensitive", message, blockedPackage, label)
        cb?.invoke(
            mapOf(
                "ok" to false,
                "code" to "blocked_sensitive",
                "message" to message,
                "blockedPackage" to blockedPackage,
                "category" to category,
                "label" to label,
                "sessionActive" to ScreenProjectionService.isSessionActive(),
            ),
        )
    }

    internal fun deliverCaptureError(code: String, message: String) {
        val cb: ((Map<String, Any>) -> Unit)?
        val fgPkg: String
        val fgApp: String
        synchronized(lock) {
            cancelPendingTimeoutLocked()
            cb = pendingCallback
            fgPkg = pendingForegroundPkg
            fgApp = pendingForegroundApp
            pendingCallback = null
            pendingRequest = null
            pendingForegroundPkg = ""
            pendingForegroundApp = ""
        }
        recordFailure(code, message, fgPkg, fgApp)
        cb?.invoke(errorPayload(code, message))
    }

    internal fun onSessionEnded(reason: String) {
        val listener = synchronized(lock) { sessionEndedListener }
        listener?.invoke(reason)
    }

    fun stopSession(context: Context): Map<String, Any> {
        val staleCb: ((Map<String, Any>) -> Unit)?
        val consentAct: ScreenCapturePermissionActivity?
        synchronized(lock) {
            cancelPendingTimeoutLocked()
            staleCb = pendingCallback
            consentAct = activeConsentActivity?.get()
            activeConsentActivity = null
            pendingCallback = null
            pendingRequest = null
            pendingForegroundPkg = ""
            pendingForegroundApp = ""
        }
        consentAct?.finishFromTimeout()
        ScreenProjectionService.requestStop(context)
        staleCb?.invoke(errorPayload("cancelled", "投屏会话已手动停止"))
        return statusMap()
    }

    fun statusMap(): Map<String, Any> {
        return mapOf(
            "supported" to true,
            "sessionActive" to ScreenProjectionService.isSessionActive(),
            "sessionExpiresAt" to formatEpochMs(ScreenProjectionService.sessionExpiresAtMs()),
            "lastCapturedAt" to lastCapturedAt,
            "lastErrorCode" to lastErrorCode,
            "lastErrorMessage" to lastErrorMessage,
            "lastPackage" to lastPackage,
            "lastAppName" to lastAppName,
        )
    }

    private fun recordFailure(code: String, message: String, pkg: String, appName: String) {
        lastErrorCode = code
        lastErrorMessage = message
        if (pkg.isNotEmpty()) lastPackage = pkg
        if (appName.isNotEmpty()) lastAppName = appName
    }

    private fun errorPayload(code: String, message: String): Map<String, Any> = mapOf(
        "ok" to false,
        "code" to code,
        "message" to message,
        "sessionActive" to ScreenProjectionService.isSessionActive(),
        "sessionExpiresAt" to formatEpochMs(ScreenProjectionService.sessionExpiresAtMs()),
    )

    private fun formatEpochMs(ms: Long): String {
        if (ms <= 0L) return ""
        return runCatching { Instant.ofEpochMilli(ms).toString() }.getOrDefault("")
    }
}
