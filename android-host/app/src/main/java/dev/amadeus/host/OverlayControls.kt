package dev.amadeus.host

import android.Manifest
import android.app.Notification
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.os.Build
import android.os.Handler
import android.os.Looper
import android.os.SystemClock
import android.widget.Toast
import dev.amadeus.host.permissions.SettingsRouter
import dev.oneo.nsgo.NsgoView
import dev.oneo.nsgo.OverlayService
import java.util.UUID
import java.util.concurrent.Executors

/** Actions only. NSGo owns the window and its single foreground service. */
internal class OverlayControls(private val app: AmadeusApp) {
    private val main = Handler(Looper.getMainLooper())
    private val worker = Executors.newSingleThreadExecutor()
    private val notifications get() = app.getSystemService(NotificationManager::class.java)
    private val actions = mutableMapOf<String, String>()
    private var pendingVoice: String? = null
    private var resumed = false
    private var voiceClicked = false
    private var voiceRequest: String? = null
    private var engineView: NsgoView? = null

    private val prefs by lazy { app.getSharedPreferences("overlay_help", Context.MODE_PRIVATE) }
    private fun newRecovery() = OverlayRecovery(System::currentTimeMillis,
        { key -> if (prefs.contains(key)) prefs.getLong(key, 0) else null },
        { key, time -> prefs.edit().putLong(key, time).apply() })
    private var recovery = newRecovery()
    private var restoreIntent: PendingIntent? = null
    private val timeout = Runnable { checkPassive() }
    private var trace: Runnable? = null

    private fun available() = runCatching {
        val channel = notifications.getNotificationChannel("nsgo.overlay") ?: return@runCatching false
        notifications.areNotificationsEnabled() &&
            (Build.VERSION.SDK_INT < 33 || app.checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) == PackageManager.PERMISSION_GRANTED) &&
            channel.importance > NotificationManager.IMPORTANCE_NONE &&
            channel.group?.let { notifications.getNotificationChannelGroup(it)?.isBlocked } != true
    }.getOrDefault(false)

    private fun deliverable() = available() && actions.containsKey("restore") && runCatching {
        notifications.activeNotifications.any {
            it.notification.channelId == "nsgo.overlay" &&
                it.notification.flags and Notification.FLAG_FOREGROUND_SERVICE != 0 &&
                it.notification.actions?.any { action -> action.actionIntent == restoreIntent && restoreIntent != null } == true
        }
    }.getOrDefault(false)

    private fun control(action: String, id: String = UUID.randomUUID().toString()) {
        engineView?.send("overlay.control", mapOf("action" to action, "requestId" to id,
            "epoch" to recovery.epoch.toString()))
    }

    fun interruptGesture() = control("interrupt")

    private fun checkPassive() {
        main.removeCallbacks(timeout)
        if (!recovery.passive) return
        val remaining = recovery.remaining(SystemClock.elapsedRealtime())
        when {
            !deliverable() -> control("unreachable")
            remaining == 0L -> control("timeout")
            else -> main.postDelayed(timeout, remaining)
        }
    }

    private fun clearCallbacks() {
        main.removeCallbacks(timeout)
        trace?.let { main.removeCallbacks(it) }
        trace = null
        cancelVoice()
    }

    fun showHelp(): Boolean {
        if (!visible()) return false
        if (recovery.failure == null) {
            Toast.makeText(app, "可在系统设置中查看后台限制。悬浮窗启动失败后，可在应用内点设置帮助", Toast.LENGTH_LONG).show()
            return false
        }
        renderCard()
        return true
    }

    private fun renderCard() {
        val activity = app.currentActivity() ?: return
        activity.clearOverlayCard()
        if (!visible()) return
        val epoch = recovery.epoch
        val reason = recovery.failure
        if (recovery.passive) {
            activity.overlayCard("悬浮窗正在穿透，30 秒后自动恢复", "立即恢复", {
                if (epoch == recovery.epoch && recovery.passive) control("restore")
            })
        } else if (reason != null) {
            val help = recovery.canHelp(reason)
            val manual = if (help || reason.route.isEmpty()) "" else "。可在系统设置中手动核对"
            activity.overlayCard(reason.message + manual, "重试", {
                if (epoch == recovery.epoch && reason == recovery.failure) control("retry")
            }, if (!help) null else ({
                if (visible() && activity === app.currentActivity()) {
                    val opened = recovery.helpClicked(epoch, reason) { SettingsRouter.open(activity, it) }
                    if (!opened) Toast.makeText(app, "请在系统设置中手动核对", Toast.LENGTH_LONG).show()
                    renderCard()
                }
            }))
        }
    }

    private fun launch() = Intent(app, MainActivity::class.java).apply {
        addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_SINGLE_TOP or Intent.FLAG_ACTIVITY_REORDER_TO_FRONT)
    }

    private fun intent(action: String, code: Int): PendingIntent {
        // MainActivity is exported. Accept only tokens issued in this process.
        val id = UUID.randomUUID().toString()
        actions[action] = id
        return PendingIntent.getActivity(
            app, code, launch().putExtra("overlayAction", action).putExtra("overlayToken", id)
                .putExtra("overlayEpoch", recovery.epoch),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_CANCEL_CURRENT,
        )
    }

    fun consume(intent: Intent): Boolean {
        val action = intent.getStringExtra("overlayAction") ?: return false
        val id = intent.getStringExtra("overlayToken") ?: return false
        if (id != actions[action]) return false
        if (intent.getLongExtra("overlayEpoch", -1L) != recovery.epoch) return false
        actions.remove(action)
        intent.removeExtra("overlayToken")
        if (action != "voice") {
            if (action == "restore") {
                if (!recovery.passive) return true
                main.removeCallbacks(timeout)
            }
            control(action, id)
        } else {
            voiceClicked = true
            deliverVoice()
        }
        return true
    }

    private fun visible() = resumed && app.currentActivity()?.isInPictureInPictureMode == false

    private fun voiceState() = when {
        !visible() -> "blocked"
        app.checkSelfPermission(Manifest.permission.RECORD_AUDIO) != PackageManager.PERMISSION_GRANTED -> "microphone"
        else -> "ready"
    }

    private fun deliverVoice() {
        val id = pendingVoice ?: return
        if (!voiceClicked || !visible()) return
        voiceClicked = false
        pendingVoice = null
        actions.remove("voice")
        notifications.cancel(VOICE_NOTICE)
        engineView?.send("overlay.control", mapOf("action" to "voice", "requestId" to id, "state" to voiceState()))
    }

    fun foreground(active: Boolean) {
        resumed = active
        if (active) {
            deliverVoice()
            if (visible()) checkPassive()
        }
        renderCard()
    }

    fun unbind() {
        recovery = newRecovery()
        clearWindow()
        engineView = null
        OverlayService.customize = null
    }

    private fun clearWindow() {
        actions.clear()
        restoreIntent = null
        clearCallbacks()
        renderCard()
    }

    private fun cancelVoice() {
        voiceRequest = null
        voiceClicked = false
        actions.remove("voice")
        pendingVoice = null
        notifications.cancel(VOICE_NOTICE)
    }

    private fun voice(id: String, reply: NsgoView.HostReply) {
        cancelVoice()
        if (visible() || id.isBlank()) {
            reply.resolve(mapOf("state" to if (id.isBlank()) "blocked" else voiceState()))
            return
        }
        voiceRequest = id
        runCatching { app.startActivity(launch()) }
        // startActivity may succeed without the Activity ever being resumed.
        main.postDelayed({
            if (voiceRequest != id) {
                reply.resolve(mapOf("state" to "blocked"))
                return@postDelayed
            }
            voiceRequest = null
            val state = if (visible()) voiceState() else if (available() && runCatching {
                val notice = Notification.Builder(app, "nsgo.overlay")
                    .setSmallIcon(app.applicationInfo.icon)
                    .setContentTitle("点击返回 Amadeus 继续通话")
                    .setContentIntent(intent("voice", 703))
                    .setTimeoutAfter(30_000L)
                    .setAutoCancel(true)
                    .build()
                notifications.notify(VOICE_NOTICE, notice)
            }.isSuccess) {
                pendingVoice = id
                main.postDelayed({ if (pendingVoice == id) cancelVoice() }, 30_000L)
                "pending"
            } else "blocked"
            reply.resolve(mapOf("state" to state))
        }, 700L)
    }

    private fun epochOf(data: Any?) = ((data as? Map<*, *>)?.get("epoch") as? Number)?.toLong() ?: 0L

    fun bind(view: NsgoView, routes: HostBridge) {
        engineView = view
        OverlayService.customize = java.util.function.Consumer { builder ->
            restoreIntent = intent("restore", 701)
            builder.setContentText("可在此恢复交互或关闭悬浮窗")
                .addAction(Notification.Action.Builder(null, "立即恢复交互", restoreIntent).build())
                .addAction(Notification.Action.Builder(null, "关闭", intent("close", 702)).build())
        }
        routes.handle("overlay.closed", "epoch", "reason") { data, reply ->
            if (recovery.update(epochOf(data))) clearWindow()
            reply.resolve(true)
        }
        routes.handle("overlay.opening", "epoch", "reason") { data, reply ->
            if (recovery.opening(epochOf(data))) {
                clearWindow()
            }
            reply.resolve(true)
        }
        routes.handle("overlay.mode", "mode", "epoch", "surfaceId") { data, reply ->
            val epoch = epochOf(data)
            val passive = (data as? Map<*, *>)?.get("mode") == "passive"
            if (!recovery.present(epoch, passive, SystemClock.elapsedRealtime())) {
                reply.resolve(false)
                return@handle
            }
            clearCallbacks()
            val surface = ((data as? Map<*, *>)?.get("surfaceId") as? Number)?.toInt() ?: 0
            trace = OverlayTrace.observe(main, view, surface, epoch)
            val reachable = deliverable()
            if (passive) {
                // The foreground service may still be publishing its first notification.
                main.postDelayed(timeout, if (reachable) OverlayRecovery.PASSIVE_MS else 500L)
                val hint = if (reachable) "可从通知或应用内立即恢复" else "可在应用内恢复，通知不可用时自动隐藏"
                Toast.makeText(app, "已开启 30 秒穿透，$hint", Toast.LENGTH_LONG).show()
            }
            renderCard()
            reply.resolve(mapOf("bound" to true, "recovery" to reachable, "recording" to AudioBackgroundService.isCapturing()))
        }
        routes.handle("overlay.failure", "epoch", "reason") { data, reply ->
            val reason = OverlayRecovery.reason((data as? Map<*, *>)?.get("reason") as? String)
            if (recovery.update(epochOf(data), failure = reason)) {
                clearWindow()
                Toast.makeText(app, reason.message + "。返回应用可重试", Toast.LENGTH_LONG).show()
            }
            reply.resolve(true)
        }
        routes.handle("overlay.voice", "requestId") { data, reply ->
            voice((data as? Map<*, *>)?.get("requestId") as? String ?: "", reply)
        }
        routes.handle("overlay.captureCheck") { _, reply ->
            worker.execute {
                val check = runCatching { ScreenCaptureManager.verifyLiveForegroundForCapture() }.getOrNull()
                main.post {
                    reply.resolve(mapOf("allowed" to (check?.allowed == true), "code" to check?.code,
                        "message" to check?.message))
                }
            }
        }
    }

    fun recording(active: Boolean) {
        engineView?.send("overlay.control", mapOf("action" to "recording", "active" to active))
    }

    private companion object {
        const val VOICE_NOTICE = 0x61f032
    }
}
