package dev.amadeus.host.permissions

import android.Manifest
import android.app.AlarmManager
import android.app.AppOpsManager
import android.app.NotificationManager
import android.appwidget.AppWidgetManager
import android.content.Context
import android.content.pm.PackageManager
import android.os.Build
import android.os.Handler
import android.os.Looper
import android.os.PowerManager
import android.provider.Settings
import dev.amadeus.host.AmadeusApp
import dev.amadeus.host.ScreenProjectionService
import dev.amadeus.host.UsageStatsWatcher

enum class SystemStatus { READY, ACTION, DEGRADED, UNAVAILABLE }
enum class Grant { UNKNOWN, PROMPT, GRANTED, DENIED, BLOCKED, RESTRICTED, UNAVAILABLE, NOT_GATED, LIMITED, EXPIRED }
enum class Route { NONE, REQUEST, SPECIAL_SETTINGS, APP_INFO, MANUAL, RETRY, WAIT }
enum class Reason {
    OS_DENIED, REVOKED, RESTRICTED, SERVICE_UNBOUND, ATTACH_FAILED, PROBE_FAILED,
    UNAVAILABLE, MANUAL_CHECK, TIMEOUT, NO_TURN, REQUEST_FAILED, DIALOG_DENIED,
    LEVEL_NOT_ALLOWED, DENIED_BY_SESSION_CACHE, WAIT, NO_SAMPLE
}

data class ProbeResult(
    val key: String,
    val state: Grant,
    val systemStatus: SystemStatus,
    val route: Route,
    val revision: Long,
    val reason: Reason? = null,
    val checkedAt: Long = System.currentTimeMillis(),
) {
    fun wire(): Map<String, Any> = buildMap {
        put("key", key)
        put("state", state.name.lowercase().replace('_', '-'))
        put("systemStatus", systemStatus.name.lowercase())
        put("route", route.name.lowercase())
        put("checkedAt", checkedAt)
        put("revision", revision)
        reason?.let { put("reason", it.name.lowercase()) }
    }
}

// Lives with the application, never retains an Activity. Only dirty notifications
// are coalesced. Revocation runs before the UI refresh timer.
class PermissionProbe(private val app: AmadeusApp, private val notify: (Long) -> Unit) {
    private val main = Handler(Looper.getMainLooper())
    private val asked by lazy { app.getSharedPreferences("permission_requests", Context.MODE_PRIVATE) }
    private var revision = 1L
    private var scheduled = false
    private val watcher = AppOpsManager.OnOpChangedListener { op, _ ->
        main.post {
            if (op == AppOpsManager.OPSTR_GET_USAGE_STATS &&
                !runCatching { UsageStatsWatcher.hasUsageStatsPermission(app) }.getOrDefault(false)
            ) app.usageRevoked()
            dirty()
        }
    }

    init {
        val ops = app.getSystemService(AppOpsManager::class.java)
        listOf(AppOpsManager.OPSTR_GET_USAGE_STATS, AppOpsManager.OPSTR_SYSTEM_ALERT_WINDOW,
            AppOpsManager.OPSTR_CAMERA, AppOpsManager.OPSTR_RECORD_AUDIO, AppOpsManager.OPSTR_COARSE_LOCATION
        ).forEach { op -> runCatching { ops?.startWatchingMode(op, app.packageName, watcher) } }
    }

    fun dirty() {
        if (Looper.myLooper() != main.looper) {
            main.post { dirty() }
            return
        }
        revision++
        if (scheduled) return
        scheduled = true
        main.postDelayed({
            scheduled = false
            notify(revision)
        }, 250L)
    }

    fun runtime(key: String): String? = when (key) {
        "mic" -> Manifest.permission.RECORD_AUDIO
        "camera" -> Manifest.permission.CAMERA
        "location" -> Manifest.permission.ACCESS_COARSE_LOCATION
        "notification.post" -> if (Build.VERSION.SDK_INT >= 33) Manifest.permission.POST_NOTIFICATIONS else null
        else -> null
    }

    fun markAsked(key: String) = asked.edit().putBoolean(key, true).apply()

    fun snapshot(keys: Set<String>): List<ProbeResult> = keys.map { key ->
        runCatching { read(key) }.getOrElse {
            ProbeResult(key, Grant.UNKNOWN, SystemStatus.DEGRADED, Route.RETRY, revision, Reason.PROBE_FAILED)
        }
    }

    private fun read(key: String): ProbeResult {
        fun ready(grant: Grant = Grant.GRANTED) = ProbeResult(key, grant, SystemStatus.READY, Route.NONE, revision)
        fun unsupported() = ProbeResult(key, Grant.UNAVAILABLE, SystemStatus.UNAVAILABLE, Route.NONE, revision, Reason.UNAVAILABLE)
        fun gated(allowed: Boolean) = if (allowed) ready() else
            ProbeResult(key, Grant.DENIED, SystemStatus.ACTION, Route.SPECIAL_SETTINGS, revision, Reason.OS_DENIED)
        val pm = app.packageManager
        if (key == "mic" && !pm.hasSystemFeature(PackageManager.FEATURE_MICROPHONE)) return unsupported()
        if (key == "camera" && !pm.hasSystemFeature(PackageManager.FEATURE_CAMERA_ANY)) return unsupported()
        if (key == "location" && !pm.hasSystemFeature(PackageManager.FEATURE_LOCATION)) return unsupported()
        runtime(key)?.let { perm ->
            if (app.checkSelfPermission(perm) != PackageManager.PERMISSION_GRANTED) {
                val act = app.currentActivity()
                val tried = asked.getBoolean(key, false)
                val blocked = tried && act != null && !act.shouldShowRequestPermissionRationale(perm)
                val grant = if (blocked) Grant.BLOCKED else if (tried) Grant.DENIED else Grant.PROMPT
                return ProbeResult(key, grant, SystemStatus.ACTION, if (blocked) Route.APP_INFO else Route.REQUEST,
                    revision, if (tried) Reason.OS_DENIED else null)
            }
            if (key != "notification.post") return ready()
        }
        return when (key) {
            "notification.post" -> gated(app.getSystemService(NotificationManager::class.java)!!.areNotificationsEnabled())
            "notification.channel" -> {
                // NSGo creates its default channel lazily on the first notification.
                val channel = app.getSystemService(NotificationManager::class.java)!!.getNotificationChannel("nsgo")
                if (channel == null) ready(Grant.NOT_GATED) else gated(channel.importance != NotificationManager.IMPORTANCE_NONE)
            }
            "overlay" -> gated(Settings.canDrawOverlays(app))
            "usage" -> gated(UsageStatsWatcher.hasUsageStatsPermission(app))
            "alarm.exact" -> if (Build.VERSION.SDK_INT >= 31)
                gated(app.getSystemService(AlarmManager::class.java)!!.canScheduleExactAlarms()) else ready(Grant.NOT_GATED)
            "alarm.fullScreen" -> if (Build.VERSION.SDK_INT >= 34)
                gated(app.getSystemService(NotificationManager::class.java)!!.canUseFullScreenIntent()) else ready(Grant.NOT_GATED)
            "battery.exempt" -> gated(app.getSystemService(PowerManager::class.java)!!.isIgnoringBatteryOptimizations(app.packageName))
            "oem.autostart", "oem.backgroundActivity" ->
                ProbeResult(key, Grant.UNKNOWN, SystemStatus.DEGRADED, Route.MANUAL, revision, Reason.MANUAL_CHECK)
            "screenRecording" -> if (ScreenProjectionService.isSessionActive()) ready() else
                ProbeResult(key, Grant.PROMPT, SystemStatus.ACTION, Route.MANUAL, revision)
            "pip" -> if (app.isPipSupported()) ready(Grant.NOT_GATED) else unsupported()
            "widget" -> if (AppWidgetManager.getInstance(app).isRequestPinAppWidgetSupported) ready(Grant.NOT_GATED) else unsupported()
            "notification.listen", "accessibility", "shizuku" -> unsupported()
            else -> unsupported()
        }
    }
}
