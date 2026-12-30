package dev.amadeus.host

import android.app.Activity
import android.content.Context
import android.content.Intent
import android.os.Handler
import android.os.Looper
import androidx.core.content.ContextCompat
import java.lang.ref.WeakReference
import java.time.Instant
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
    private var sessionEndedListener: ((String) -> Unit)? = null

    private var pendingCallback: ((Map<String, Any>) -> Unit)? = null
    private var pendingRequest: CaptureRequest? = null
    // Diagnostics-only initial package before consent; NEVER used for success delivery (N1).
    private var pendingDiagnosticPkg: String = ""
    private var pendingDiagnosticApp: String = ""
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

    internal fun failFromLiveCheck(check: ScreenCapturePrivacyGuard.LiveForegroundCheck) {
        if (check.code == "blocked_sensitive") {
            deliverBlockedSensitive(
                message = check.message,
                blockedPackage = check.packageName,
                category = check.category,
                label = check.label,
            )
        } else {
            deliverCaptureError(
                code = check.code.ifBlank { "blocked_sensitive" },
                message = check.message.ifBlank { "为保护隐私已拦截本次看屏" },
            )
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
        val permProvider: (() -> Boolean)?
        val pkgProvider: (() -> String)?
        // N6: Claim the pending slot under [lock] without doing UsageEvents/UsageStats IPC
        // inside the lock or on the UI thread.
        synchronized(lock) {
            ctx = appContext ?: run {
                callback(errorPayload("unsupported", "截屏管理器未初始化"))
                return
            }
            if (pendingCallback != null) {
                callback(errorPayload("internal", "正在处理上一次看屏请求，请稍候"))
                return
            }
            permProvider = usagePermProvider
            pkgProvider = foregroundPkgProvider
            pendingCallback = callback
            pendingRequest = request
            pendingDiagnosticPkg = ""
            pendingDiagnosticApp = ""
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

            // Guard against stopSession/timeout having already cancelled this request while probing.
            val stillOwner = synchronized(lock) { pendingCallback === callback }
            if (!stillOwner) return@execute

            // 1. Fail-closed pre-capture gate (UsageStats permission, non-empty foreground, blacklist).
            val preCheck = ScreenCapturePrivacyGuard.evaluateLiveForeground(hasUsagePerm, fgPkg)
            if (!preCheck.allowed) {
                failFromLiveCheck(preCheck)
                return@execute
            }

            val acquired = synchronized(lock) {
                if (pendingCallback !== callback) {
                    false
                } else {
                    pendingDiagnosticPkg = preCheck.packageName
                    pendingDiagnosticApp = preCheck.appName
                    true
                }
            }
            if (!acquired) return@execute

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
                return@execute
            }

            // 3. Otherwise request user consent via transparent trampoline Activity.
            val consentActivity = ScreenCapturePermissionActivity.createIntent(ctx)
            runCatching { ctx.startActivity(consentActivity) }.onFailure { err ->
                deliverCaptureError("denied", "无法启动屏幕共享授权：${err.message}")
            }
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
        verifiedLivePackage: String = "",
        verifiedLiveAppName: String = "",
    ): Boolean {
        // N1: Verify the frame's live capture-time package AND re-verify post-capture live
        // foreground so authorization-window or mid-capture TOCTOU switches to WeChat/banks
        // are always rejected and never reported with stale pre-consent package names.
        val servicePkg = verifiedLivePackage.trim()
        if (servicePkg.isNotEmpty()) {
            val serviceMatch = ScreenCaptureBlacklist.isSensitivePackage(servicePkg)
            if (serviceMatch.blocked) {
                deliverBlockedSensitive(
                    message = serviceMatch.userMessage,
                    blockedPackage = serviceMatch.packageName,
                    category = serviceMatch.category,
                    label = serviceMatch.label,
                )
                return false
            }
        }

        val liveCheck = verifyLiveForegroundForCapture()
        if (!liveCheck.allowed) {
            failFromLiveCheck(liveCheck)
            return false
        }

        val livePkg = liveCheck.packageName
        val liveApp = if (livePkg == servicePkg && verifiedLiveAppName.isNotBlank()) {
            verifiedLiveAppName.trim()
        } else {
            liveCheck.appName
        }

        val cb: ((Map<String, Any>) -> Unit)?
        synchronized(lock) {
            cancelPendingTimeoutLocked()
            cb = pendingCallback
            pendingCallback = null
            pendingRequest = null
            pendingDiagnosticPkg = ""
            pendingDiagnosticApp = ""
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
            pendingDiagnosticPkg = ""
            pendingDiagnosticApp = ""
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
            fgPkg = pendingDiagnosticPkg
            fgApp = pendingDiagnosticApp
            pendingCallback = null
            pendingRequest = null
            pendingDiagnosticPkg = ""
            pendingDiagnosticApp = ""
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
            pendingDiagnosticPkg = ""
            pendingDiagnosticApp = ""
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
