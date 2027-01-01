package dev.amadeus.host

import dev.amadeus.host.permissions.DeviceSummary
import dev.amadeus.host.permissions.PermissionProbe
import dev.amadeus.host.permissions.SystemRequestQueue
import dev.amadeus.host.permissions.SettingsRouter
import android.app.Application
import android.appwidget.AppWidgetManager
import android.content.BroadcastReceiver
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.content.MutableContextWrapper
import android.content.pm.PackageManager
import android.os.Build
import android.os.Handler
import android.os.Looper
import android.provider.Settings
import android.view.ContextThemeWrapper
import android.view.ViewGroup
import android.widget.FrameLayout
import androidx.core.content.ContextCompat
import dev.oneo.nsgo.NsgoEngine
import dev.oneo.nsgo.NsgoView
import java.io.File
import java.lang.ref.WeakReference

/**
 * Application-scoped owner of Amadeus's embedded NSGo engine and primary view.
 *
 * Keeping NsgoEngine at Application scope (instead of tearing it down inside
 * MainActivity.onDestroy) guarantees that:
 *   1. Android floating companion overlays (NSGo mobile.OpenOverlay + OverlayService)
 *      and background voice capture survive when the user returns home or swipes
 *      MainActivity out of Recents.
 *   2. Recreating MainActivity (from launcher, widget deep link, incoming call,
 *      or overlay tap) cleanly reattaches to the live Go runtime without leaks.
 */
class AmadeusApp : Application() {
    internal val overlayControls by lazy { OverlayControls(this) }

    companion object {
        // M10: Grace window before detaching surface 0 after MainActivity.onDestroy or
        // overlay.state(false), eliminating races with in-flight async overlay.state(true).
        private const val SURFACE_DETACH_GRACE_MS = 1500L
    }

    private val mainHandler = Handler(Looper.getMainLooper())
    private var pendingDetachRunnable: Runnable? = null

    private var engineInstance: NsgoEngine? = null
    private var engineHasRun = false
    private var primaryContext: MutableContextWrapper? = null
    private var primaryView: NsgoView? = null
    private var primaryAttached = false

    private var activeActivity: WeakReference<MainActivity>? = null
    private var usageWatcher: UsageStatsWatcher? = null

    @Volatile
    var overlayActive: Boolean = false
        private set

    @Volatile
    var pipInCall: Boolean = false
        private set

    @Volatile
    var pipEnabled: Boolean = true
        private set

    @Volatile
    private var activityForeground: Boolean = false

    val permissions by lazy {
        PermissionProbe(this) { revision ->
            primaryView?.send("permissions.changed/v1", mapOf("revision" to revision))
        }
    }
    val requests by lazy {
        SystemRequestQueue(permissions) {
            currentActivity()?.takeIf { activityForeground && it.hasWindowFocus() && !it.isInPictureInPictureMode }
        }
    }

    override fun onCreate() {
        super.onCreate()
        ContextCompat.registerReceiver(this, object : BroadcastReceiver() {
            override fun onReceive(context: Context, intent: Intent) {
                if (intent.action == Intent.ACTION_SCREEN_OFF) stopScreenCapture("screen_off")
            }
        }, IntentFilter(Intent.ACTION_SCREEN_OFF), ContextCompat.RECEIVER_NOT_EXPORTED)
    }

    private fun stopScreenCapture(reason: String) {
        // Consent or a RAM-only one-shot can still exist without a live service.
        val active = ScreenProjectionService.isSessionActive()
        val receipt = ScreenCaptureManager.stopSession(applicationContext)
        if (!active || receipt["released"] != true) {
            primaryView?.send("screen.sessionEnded", mapOf(
                "reason" to reason,
                "epoch" to receipt["epoch"],
                "released" to receipt["released"],
            ))
        }
    }

    fun usageRevoked() {
        usageWatcher?.stopAndDestroy()
        ScreenCaptureManager.stopSession(applicationContext)
        primaryView?.send("permissions.revoked/v1", mapOf("key" to "usage"))
    }

    fun currentActivity(): MainActivity? {
        val act = activeActivity?.get() ?: return null
        return if (act.isFinishing || act.isDestroyed) null else act
    }

    fun currentActivityOrApp(): Context = currentActivity() ?: applicationContext

    fun isPipSupported(): Boolean {
        return packageManager.hasSystemFeature(PackageManager.FEATURE_PICTURE_IN_PICTURE)
    }

    private fun resetEngineState() {
        overlayControls.unbind()
        cancelPendingDetach()
        primaryView = null
        primaryContext = null
        primaryAttached = false
        engineInstance = null
        engineHasRun = false
    }

    private fun shouldKeepSurfaceAttached(): Boolean =
        overlayActive || AudioBackgroundService.isRunning() || ScreenProjectionService.isSessionActive()

    private fun cancelPendingDetach() {
        pendingDetachRunnable?.let { mainHandler.removeCallbacks(it) }
        pendingDetachRunnable = null
    }

    private fun scheduleDeferredDetachIfIdle() {
        cancelPendingDetach()
        if (!primaryAttached || currentActivity() != null || shouldKeepSurfaceAttached()) return
        val r = Runnable {
            pendingDetachRunnable = null
            if (primaryAttached && currentActivity() == null && !shouldKeepSurfaceAttached()) {
                runCatching { primaryView?.detachFromEngine() }
                primaryAttached = false
            }
        }
        pendingDetachRunnable = r
        mainHandler.postDelayed(r, SURFACE_DETACH_GRACE_MS)
    }

    private fun ensureEngine(): NsgoEngine {
        val existing = engineInstance
        if (existing != null) {
            if (existing.isAlive()) {
                engineHasRun = true
                return existing
            }
            if (!engineHasRun) {
                return existing
            }
        }
        val created = NsgoEngine(applicationContext).apply {
            setStateCheckpointingEnabled(true)
        }
        engineInstance = created
        engineHasRun = false
        return created
    }

    /**
     * Attaches (or reattaches) the singleton primary NsgoView to [activity] on the UI thread.
     */
    fun ensureUsageWatcher(): UsageStatsWatcher {
        val existing = usageWatcher
        if (existing != null) return existing
        val created = UsageStatsWatcher(
            appContext = applicationContext,
            isOverlayActive = { overlayActive },
            isSelfForeground = { activityForeground && currentActivity() != null },
        )
        usageWatcher = created
        return created
    }

    fun onActivityForegroundChanged(foreground: Boolean) {
        activityForeground = foreground
        if (!foreground && !overlayActive && ScreenProjectionService.isSessionActive()) {
            stopScreenCapture("background")
        }
        requests.foregroundChanged()
    }

    fun onActivityResumed() {
        requests.foregroundChanged()
        usageWatcher?.reconcile()
    }

    fun attachPrimaryView(activity: MainActivity): NsgoView {
        cancelPendingDetach()
        activeActivity = WeakReference(activity)
        // Reconcile UsageStats watcher whenever returning to MainActivity (e.g. after granting permission).
        usageWatcher?.reconcile()

        val existingEngine = engineInstance
        if (existingEngine != null) {
            if (existingEngine.isAlive()) {
                engineHasRun = true
            } else if (engineHasRun) {
                // The previous Go process ended while foreground or detached; recreate cleanly.
                resetEngineState()
            }
        }

        val existingView = primaryView
        val ctxWrapper = primaryContext
        val liveEngine = engineInstance
        if (existingView != null && ctxWrapper != null && liveEngine != null) {
            (existingView.parent as? ViewGroup)?.removeView(existingView)
            ctxWrapper.baseContext = activity
            if (!primaryAttached) {
                val reattached = runCatching {
                    existingView.attachToEngine(liveEngine, 0)
                    true
                }.getOrDefault(false)
                if (!reattached) {
                    // Engine process ended between checks; recreate engine and view cleanly.
                    resetEngineState()
                } else {
                    primaryAttached = true
                    return existingView
                }
            } else {
                return existingView
            }
        }

        val engine = ensureEngine()

        val wrapper = MutableContextWrapper(activity)
        val view = NsgoView(wrapper).apply {
            layoutParams = FrameLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT,
                ViewGroup.LayoutParams.MATCH_PARENT,
            )
            setStorageDirectory(File(filesDir, "nsgo"))
            setAppearance(NsgoView.APPEARANCE_DARK)
            setBackgroundAudioPlaybackEnabled(true)
            setParams(
                mapOf(
                    "host" to "android-host",
                    "permissionsV1" to true,
                    "bridgeV2" to true,
                    "publicEntryV1" to true,
                    "sdkInt" to Build.VERSION.SDK_INT,
                    "manufacturer" to Build.MANUFACTURER,
                ),
            )
        }
        registerBridgeHandlers(view)
        val watcher = ensureUsageWatcher()
        watcher.setListeners(
            onUpdate = { payload ->
                view.send("usageStats.update", payload)
            },
            onThreshold = { payload ->
                view.send("usageStats.threshold", payload)
            },
        )
        watcher.reconcile()
        ScreenCaptureManager.init(
            context = applicationContext,
            foregroundPackageProvider = { watcher.currentForegroundPackage(allowCachedFallback = true) },
            usagePermissionProvider = { UsageStatsWatcher.hasUsageStatsPermission(applicationContext) },
            onSessionEnded = { receipt ->
                permissions.dirty()
                view.send("screen.sessionEnded", receipt)
            },
            liveForegroundPackageProvider = { watcher.currentForegroundPackage(allowCachedFallback = false) },
        )
        AudioBackgroundService.setListeners(
            onPcm = { dataB64, samples, epoch ->
                view.send("audioBg.pcmFrame", mapOf("data" to dataB64, "samples" to samples, "epoch" to epoch))
            },
            onError = { message ->
                view.send("audioBg.captureError", mapOf("message" to message, "epoch" to AudioBackgroundService.currentEpoch()))
            },
        )
        view.attachToEngine(engine, 0)

        primaryContext = wrapper
        primaryView = view
        primaryAttached = true
        return view
    }

    /**
     * Detaches [activity] from the primary NsgoView without stopping NsgoEngine.
     *
     * When a floating overlay or background audio capture is active, surface 0 stays
     * attached to NsgoEngine with its MutableContextWrapper swapped to a themed
     * ApplicationContext (preventing Activity leaks while keeping overlay batches
     * routed through surface 0). Otherwise detachFromEngine() releases the native view
     * tree while keeping the Go engine ready for fast reattach.
     */
    fun detachPrimaryView(activity: MainActivity) {
        if (activeActivity?.get() === activity) {
            activeActivity = null
            activityForeground = false
        }
        if (engineInstance?.isAlive() == true) {
            engineHasRun = true
        }
        val view = primaryView ?: return
        val ctxWrapper = primaryContext ?: return

        // Only detach if this activity still hosts primaryView.
        if (ctxWrapper.baseContext === activity) {
            (view.parent as? ViewGroup)?.removeView(view)
            ctxWrapper.baseContext = ContextThemeWrapper(applicationContext, R.style.Theme_AmadeusHost)
        }

        // M10: Activity reference is already released above; defer engine surface-0 detach
        // briefly so an in-flight async overlay.state(true) cancels detach instead of
        // starving newly opened overlay batches.
        if (shouldKeepSurfaceAttached()) {
            cancelPendingDetach()
        } else {
            scheduleDeferredDetachIfIdle()
        }
    }

    private fun registerBridgeHandlers(view: NsgoView) {
        val envelope = BridgeEnvelope { name -> assets.open(name).use { it.readBytes() } }
        val routes = HostBridge(envelope) { name, handler -> view.handle(name, handler) }
        overlayControls.bind(view, routes)
        routes.handle("permissions.probe/v1", "keys") { data, reply ->
            val keys = ((data as? Map<*, *>)?.get("keys") as? List<*>)?.filterIsInstance<String>().orEmpty()
            val items = if (keys.size in 1..32) permissions.snapshot(keys.toSet()) else emptyList()
            reply.resolve(mapOf("items" to items.map { it.wire() }))
        }
        routes.handle("permissions.request/v1", "key", "requestId") { data, reply ->
            val m = data as? Map<*, *>
            requests.submit(m?.get("key") as? String ?: "", m?.get("requestId") as? String ?: "", false) { state, _ ->
                reply.resolve(state.wire())
            }
        }
        routes.handle("permissions.cancel/v1", "key", "requestId") { data, reply ->
            val m = data as? Map<*, *>
            requests.cancel(m?.get("key") as? String ?: "", m?.get("requestId") as? String ?: "")
            reply.resolve(mapOf("ok" to true))
        }
        routes.handle("permissions.openSettings/v1", "key", "requestId") { data, reply ->
            val m = data as? Map<*, *>
            requests.submit(m?.get("key") as? String ?: "", m?.get("requestId") as? String ?: "", true) { state, opened ->
                reply.resolve(state.wire() + ("opened" to opened))
            }
        }
        routes.handle("device.summary/v1", "fields") { data, reply ->
            val fields = (data as? Map<*, *>)?.get("fields") as? List<*> ?: emptyList<String>()
            reply.resolve(DeviceSummary.read(this, fields))
        }
        view.handle("bridge.control/v2") { data, reply ->
            val result = runCatching { envelope.handshake((data as String).toByteArray()) }
            reply.resolve(result.getOrElse { mapOf("ok" to false) })
        }
        PublicEntry.bind(routes) { if (activityForeground) currentActivity() else null }
        view.handle("amadeus.bridge/v2") { data, reply -> routes.dispatch(data, reply) }
        view.handle("amadeus.ping") { _, reply ->
            reply.resolve(
                mapOf(
                    "ok" to true,
                    "host" to "android-host",
                    "permissionsV1" to true,
                    "bridgeV2" to true,
                    "publicEntryV1" to true,
                    "hostProtocol" to listOf(1, 2),
                    "hostInstance" to HostBridge.instance,
                    "handlers" to routes.handlers(),
                    "sdk" to Build.VERSION.SDK_INT,
                    "pipSupported" to isPipSupported(),
                ),
            )
        }

        routes.handle("host.bringToFront") { _, reply ->
            val launch = Intent(applicationContext, MainActivity::class.java).apply {
                addFlags(
                    Intent.FLAG_ACTIVITY_NEW_TASK or
                        Intent.FLAG_ACTIVITY_SINGLE_TOP or
                        Intent.FLAG_ACTIVITY_REORDER_TO_FRONT,
                )
            }
            val ok = runCatching {
                applicationContext.startActivity(launch)
                true
            }.getOrDefault(false)
            reply.resolve(mapOf("ok" to ok))
        }

        // Floating overlay keep-alive & permission helpers
        routes.handle("overlay.state", "active") { data, reply ->
            val m = data as? Map<*, *>
            val prevActive = overlayActive
            overlayActive = (m?.get("active") as? Boolean) ?: false
            if (overlayActive) {
                cancelPendingDetach()
            } else {
                // Only epoch-bound overlay.closed / overlay.failure retire notification actions.
                if (prevActive) stopScreenCapture("overlay_closed")
                // M10: If MainActivity was already destroyed while overlay ran, detach surface 0
                // cleanly after the grace window once no keep-live service remains.
                scheduleDeferredDetachIfIdle()
            }
            reply.resolve(mapOf("ok" to true, "active" to overlayActive))
        }

        // L0 UsageStats short-video duration awareness (no screenshots, no content reading)
        routes.handle("usageStats.status") { _, reply ->
            val watcher = ensureUsageWatcher()
            reply.resolve(watcher.statusMap())
        }

        routes.handle("usageStats.configure", "enabled", "leaseMs", "thresholds", "packages") { data, reply ->
            val m = data as? Map<*, *>
            val leaseMs = (m?.get("leaseMs") as? Number)?.toLong() ?: 0L
            val enabled = m?.get("enabled") == true && leaseMs in 1L..7_200_000L
            val thresholds = (m?.get("thresholds") as? List<*>)
                ?.mapNotNull { (it as? Number)?.toInt() }
            val packages = (m?.get("packages") as? List<*>)
                ?.mapNotNull { it?.toString()?.trim()?.takeIf { s -> s.isNotEmpty() } }
            val watcher = ensureUsageWatcher()
            reply.resolve(watcher.configure(enabled = enabled, leaseMs = leaseMs, thresholds = thresholds, packages = packages))
        }

        routes.handle("usageStats.openSettings") { _, reply ->
            val opened = currentActivity()?.let { SettingsRouter.open(it, "usage") } == true
            reply.resolve(
                mapOf(
                    "opened" to opened,
                    "granted" to UsageStatsWatcher.hasUsageStatsPermission(applicationContext),
                ),
            )
        }

        // L1 On-demand single-frame screen capture (MediaProjection, no AccessibilityService)
        routes.handle("screen.capture", "epoch", "maxWidth", "jpegQuality", "keepSession", "sessionTtlSec") { data, reply ->
            val m = data as? Map<*, *>
            val maxWidth = (m?.get("maxWidth") as? Number)?.toInt() ?: 1280
            val jpegQuality = (m?.get("jpegQuality") as? Number)?.toInt() ?: 70
            val keepSession = (m?.get("keepSession") as? Boolean) ?: false
            val sessionTtlSec = (m?.get("sessionTtlSec") as? Number)?.toInt() ?: 0
            ScreenCaptureManager.captureOnce(
                ScreenCaptureManager.CaptureRequest(
                    epoch = (m?.get("epoch") as? Number)?.toLong() ?: 0L,
                    maxWidth = maxWidth.coerceIn(160, 7680),
                    jpegQuality = jpegQuality.coerceIn(1, 100),
                    keepSession = keepSession,
                    sessionTtlSec = sessionTtlSec.coerceIn(0, 600),
                ),
            ) { result ->
                reply.resolve(result)
            }
        }

        routes.handle("screen.status") { _, reply ->
            reply.resolve(ScreenCaptureManager.statusMap())
        }

        routes.handle("screen.stopSession", "epoch") { data, reply ->
            val epoch = ((data as? Map<*, *>)?.get("epoch") as? Number)?.toLong() ?: 0L
            reply.resolve(ScreenCaptureManager.stopSession(applicationContext, epoch))
        }

        routes.handle("overlay.permission") { _, reply ->
            val granted = Settings.canDrawOverlays(applicationContext)
            reply.resolve(
                mapOf(
                    "status" to if (granted) "granted" else "denied",
                    "granted" to granted,
                    "supported" to true,
                ),
            )
        }

        routes.handle("overlay.openSettings", "preferSystem") { data, reply ->
            val m = data as? Map<*, *>
            // Permission requests use Android's grant page. OEM assistance is a
            // separate action on the current failure card.
            val opened = if (m?.get("preferSystem") == false) overlayControls.showHelp()
                else currentActivity()?.let { SettingsRouter.open(it, "overlay") } == true
            reply.resolve(
                mapOf(
                    "opened" to opened,
                    "granted" to Settings.canDrawOverlays(applicationContext),
                ),
            )
        }

        // Home-screen App Widget pin helpers (providers are merged from Amadeus.aar)
        routes.handle("widget.canPin", "kind") { data, reply ->
            val m = data as? Map<*, *>
            val kind = m?.get("kind")?.toString().orEmpty().ifBlank { "companion" }
            val comp = findWidgetComponent(applicationContext, kind)
            val supported = comp != null &&
                AppWidgetManager.getInstance(applicationContext).isRequestPinAppWidgetSupported
            reply.resolve(
                mapOf(
                    "supported" to supported,
                    "hasProvider" to (comp != null),
                    "kind" to kind,
                ),
            )
        }

        routes.handle("widget.pin", "kind") { data, reply ->
            val m = data as? Map<*, *>
            val kind = m?.get("kind")?.toString().orEmpty().ifBlank { "companion" }
            val comp = findWidgetComponent(applicationContext, kind)
            if (comp == null) {
                reply.resolve(
                    mapOf(
                        "supported" to false,
                        "requested" to false,
                        "reason" to "当前安装包尚未包含桌面小组件提供器，请在桌面长按空白处检查是否支持添加 Amadeus 小组件",
                    ),
                )
                return@handle
            }
            val mgr = AppWidgetManager.getInstance(applicationContext)
            if (!mgr.isRequestPinAppWidgetSupported) {
                reply.resolve(
                    mapOf(
                        "supported" to false,
                        "requested" to false,
                        "reason" to "当前桌面启动器不支持一键添加，请在手机桌面长按空白处 → 添加小组件 → 选择 Amadeus",
                    ),
                )
                return@handle
            }
            val requested = runCatching { mgr.requestPinAppWidget(comp, null, null) }.getOrDefault(false)
            reply.resolve(mapOf("supported" to true, "requested" to requested))
        }

        // Realtime call Picture-in-Picture coordination
        routes.handle("pip.status") { _, reply ->
            val act = currentActivity()
            reply.resolve(
                mapOf(
                    "supported" to isPipSupported(),
                    "enabled" to pipEnabled,
                    "inCall" to pipInCall,
                    "active" to (act?.isInPictureInPictureMode == true),
                ),
            )
        }

        routes.handle("pip.setState", "inCall", "enabled", "enter") { data, reply ->
            val m = data as? Map<*, *>
            (m?.get("inCall") as? Boolean)?.let { pipInCall = it }
            (m?.get("enabled") as? Boolean)?.let { pipEnabled = it }
            val enterNow = (m?.get("enter") as? Boolean) ?: false
            val act = currentActivity()
            act?.runOnUiThread {
                act.syncCallPipState(enterNow = enterNow)
            }
            reply.resolve(
                mapOf(
                    "ok" to true,
                    "supported" to isPipSupported(),
                    "enabled" to pipEnabled,
                    "inCall" to pipInCall,
                    "active" to (act?.isInPictureInPictureMode == true),
                ),
            )
        }

        // Exact alarms & proactive lock-screen incoming calls
        CallQuotes.started = { entry ->
            view.send("call.started", mapOf("subject" to entry.subject, "occurrenceId" to entry.occurrenceId,
                "invitationId" to entry.invitationId, "actionId" to entry.actionId, "revision" to entry.revision,
                "bindingRevision" to entry.bindingRevision, "expiresAt" to entry.expiresAt, "text" to entry.text))
        }
        CallQuotes.shown = { entry ->
            view.send("call.shown", mapOf("subject" to entry.subject, "occurrenceId" to entry.occurrenceId,
                "invitationId" to entry.invitationId, "actionId" to entry.actionId, "revision" to entry.revision))
        }
        CallQuotes.ended = { entry, answer ->
            view.send("call.ended", mapOf("subject" to entry.subject, "occurrenceId" to entry.occurrenceId,
                "invitationId" to entry.invitationId, "actionId" to entry.actionId, "revision" to entry.revision,
                "expiresAt" to entry.expiresAt, "answered" to answer, "missed" to (System.currentTimeMillis() >= entry.expiresAt)))
        }
        routes.handle("quote.sync", "subject", "profile", "redacted", "occurrenceId", "invitationId", "actionId", "revision", "text", "expiresAt", "kind", "contactBusy") { data, reply ->
            val m = data as? Map<*, *> ?: emptyMap<String, Any>()
            val busy = m["contactBusy"] as? Boolean
            if (busy != null) {
                if (CallQuotes.owns(m["subject"] as? String ?: "")) Appointments.setBusy(applicationContext, busy)
            } else CallQuotes.sync(applicationContext, m)
            reply.resolve(mapOf("ok" to true))
        }
        fun capabilities(owner: String): Map<String, Any> = AlarmScheduler.capabilitiesMap(applicationContext) + mapOf(
            "busy" to Appointments.busy(applicationContext),
            "notifications" to getSystemService(android.app.NotificationManager::class.java).areNotificationsEnabled(),
            "localAppointments" to true,
            "appointments" to if (CallQuotes.owns(owner)) Appointments.list(applicationContext) else emptyList(),
        )
        routes.handle("alarm.sync", "subject", "consumePending", "appointment", "alarms") { data, reply ->
            val owner = (data as? Map<*, *>)?.get("subject") as? String ?: ""
            if (owner.isNotEmpty() && !CallQuotes.owns(owner)) {
                reply.reject("闹钟所属会话已结束")
                return@handle
            }
            val m = data as? Map<*, *>
            if (m?.get("consumePending") == true) {
                if (CallQuotes.owns(owner)) reply.resolve(Appointments.consumePending(applicationContext))
                else reply.reject("会话已结束")
                return@handle
            }
            val appointment = m?.get("appointment") as? Map<*, *>
            if (appointment != null) {
                if (CallQuotes.owns(owner) && Appointments.sync(applicationContext, appointment)) reply.resolve(capabilities(owner))
                else reply.reject("本机预约未生效，请检查时间和会话")
                return@handle
            }
            if (m?.get("alarms") !is List<*>) {
                reply.reject("缺少闹钟列表")
                return@handle
            }
            val alarms = parseAlarmRecords(data)
            AlarmScheduler.sync(applicationContext, alarms)
            reply.resolve(AlarmScheduler.capabilitiesMap(applicationContext))
        }

        routes.handle("alarm.capabilities", "subject") { data, reply ->
            reply.resolve(capabilities((data as? Map<*, *>)?.get("subject") as? String ?: ""))
        }

        routes.handle("alarm.openExactSettings") { _, reply ->
            AlarmScheduler.openExactAlarmSettings(currentActivityOrApp())
            reply.resolve(mapOf("ok" to true))
        }

        routes.handle("alarm.openFullScreenSettings") { _, reply ->
            AlarmScheduler.openFullScreenIntentSettings(currentActivityOrApp())
            reply.resolve(mapOf("ok" to true))
        }

        routes.handle("call.scheduleProactive", "triggerAtMs", "title", "message", "source") { data, reply ->
            val m = data as? Map<*, *>
            val triggerAtMs = (m?.get("triggerAtMs") as? Number)?.toLong() ?: 0L
            val title = m?.get("title")?.toString().orEmpty()
            val message = m?.get("message")?.toString().orEmpty()
            val source = m?.get("source")?.toString().orEmpty().ifBlank { "amadeus" }
            if (triggerAtMs > 0L && message.isNotBlank()) {
                AlarmScheduler.scheduleProactiveCall(applicationContext, triggerAtMs, title, message, source)
            } else {
                AlarmScheduler.cancelProactiveCall(applicationContext)
            }
            reply.resolve(mapOf("ok" to true))
        }

        routes.handle("call.cancelProactive") { _, reply ->
            CallQuotes.cancel(applicationContext, IncomingCallActivity.NOTIFICATION_ID)
            AlarmScheduler.cancelProactiveCall(applicationContext)
            reply.resolve(mapOf("ok" to true))
        }

        routes.handle("call.triggerIncoming", "title", "message", "source", "alarmId", "projection") { data, reply ->
            val m = data as? Map<*, *>
            val title = m?.get("title")?.toString().orEmpty()
            val message = m?.get("message")?.toString().orEmpty()
            val source = m?.get("source")?.toString().orEmpty().ifBlank { "amadeus" }
            val alarmId = m?.get("alarmId")?.toString().orEmpty().ifBlank { AlarmScheduler.PROACTIVE_ALARM_ID }
            val projection = m?.get("projection") as? Map<*, *>
            AlarmScheduler.showIncomingCallNotification(applicationContext, alarmId, title, message, source,
                projection?.get("subject") as? String ?: "", projection)
            reply.resolve(mapOf("ok" to true))
        }

        // Background audio capture & OEM keep-alive
        routes.handle("audioBg.startBackground") { _, reply ->
            AudioBackgroundService.startStandby(applicationContext, reply)
        }

        routes.handle("audioBg.stopBackground", "owner", "sessionId", "epoch", "resources", "deadline") { data, reply ->
            if (!AudioBackgroundService.matchesEpoch(data)) {
                reply.reject("录音代次已失效")
                return@handle
            }
            AudioBackgroundService.deactivateCapture(applicationContext, reply, stop = true)
        }

        routes.handle("audioBg.activateCapture", "owner", "sessionId", "epoch", "resources", "deadline") { data, reply ->
            if (!AudioBackgroundService.bindEpoch(data)) {
                reply.reject("录音代次已失效")
                return@handle
            }
            AudioBackgroundService.activateCapture(reply)
        }

        routes.handle("audioBg.deactivateCapture", "owner", "sessionId", "epoch", "resources", "deadline", "requestId") { data, reply ->
            if (!AudioBackgroundService.matchesEpoch(data)) {
                reply.reject("录音代次已失效")
                return@handle
            }
            AudioBackgroundService.deactivateCapture(applicationContext, reply)
        }

        routes.handle("audioBg.getStatus") { _, reply ->
            reply.resolve(AudioBackgroundService.statusMap(applicationContext))
        }

        routes.handle("audioBg.wasServiceKilled") { _, reply ->
            reply.resolve(mapOf("killed" to AudioBackgroundService.wasServiceKilled(applicationContext)))
        }

        routes.handle("audioBg.isBatteryOptimizationExempt") { _, reply ->
            reply.resolve(mapOf("exempt" to AudioBackgroundService.isBatteryOptimizationExempt(applicationContext)))
        }

        routes.handle("audioBg.getOemProfile") { _, reply ->
            reply.resolve(OemSettingsHelper.profileMap(applicationContext))
        }

        routes.handle("audioBg.requestBatteryExemption") { _, reply ->
            currentActivity()?.let { SettingsRouter.open(it, "battery.request") }
            reply.resolve(AudioBackgroundService.statusMap(applicationContext))
        }

        routes.handle("audioBg.openManufacturerBattery") { _, reply ->
            reply.resolve(mapOf("ok" to overlayControls.showHelp()))
        }

        routes.handle("audioBg.openPopupSettings") { _, reply ->
            reply.resolve(mapOf("ok" to overlayControls.showHelp()))
        }
    }

    private fun findWidgetComponent(context: Context, kind: String): ComponentName? {
        val flags = (PackageManager.GET_RECEIVERS or PackageManager.GET_META_DATA).toLong()
        val info = runCatching {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
                context.packageManager.getPackageInfo(
                    context.packageName,
                    PackageManager.PackageInfoFlags.of(flags),
                )
            } else {
                @Suppress("DEPRECATION")
                context.packageManager.getPackageInfo(context.packageName, flags.toInt())
            }
        }.getOrNull() ?: return null

        val receivers = info.receivers ?: return null
        var firstNsgoWidget: ComponentName? = null
        for (receiver in receivers) {
            val receiverKind = receiver.metaData?.getString("dev.oneo.nsgo.widget.kind") ?: continue
            val comp = ComponentName(context.packageName, receiver.name)
            if (firstNsgoWidget == null) firstNsgoWidget = comp
            if (receiverKind == kind) return comp
        }
        return if (kind.isBlank()) firstNsgoWidget else null
    }

    private fun parseAlarmRecords(data: Any?): List<AlarmRecord> {
        val root = data as? Map<*, *> ?: return emptyList()
        val rawList = root["alarms"] as? List<*> ?: return emptyList()
        return rawList.mapNotNull { entry ->
            val m = entry as? Map<*, *> ?: return@mapNotNull null
            val id = m["id"]?.toString()?.takeIf { it.isNotBlank() } ?: return@mapNotNull null
            val hour = (m["hour"] as? Number)?.toInt() ?: 7
            val minute = (m["minute"] as? Number)?.toInt() ?: 0
            val repeatDays = m["repeatDays"]?.toString().orEmpty()
            val message = m["message"]?.toString().orEmpty().ifBlank { "到点了。" }
            val enabled = (m["enabled"] as? Boolean) ?: true
            AlarmRecord(
                id = id,
                hour = hour.coerceIn(0, 23),
                minute = minute.coerceIn(0, 59),
                repeatDays = repeatDays,
                message = CallQuotes.alarmText(root["subject"] as? String ?: "", message),
                enabled = enabled,
                subject = root["subject"] as? String ?: "",
            )
        }
    }
}
