package dev.amadeus.host

import android.Manifest
import android.app.Notification
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Intent
import android.content.pm.PackageManager
import android.os.Handler
import android.os.Looper
import android.widget.Toast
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

    private fun available() = notifications.areNotificationsEnabled() &&
        (notifications.getNotificationChannel("nsgo.overlay")?.importance ?: 0) > NotificationManager.IMPORTANCE_NONE

    private fun launch() = Intent(app, MainActivity::class.java).apply {
        addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_SINGLE_TOP or Intent.FLAG_ACTIVITY_REORDER_TO_FRONT)
    }

    private fun intent(action: String, code: Int): PendingIntent {
        // MainActivity is exported. Accept only tokens issued in this process.
        val id = UUID.randomUUID().toString()
        actions[action] = id
        return PendingIntent.getActivity(
            app, code, launch().putExtra("overlayAction", action).putExtra("overlayToken", id),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
        )
    }

    fun consume(intent: Intent): Boolean {
        val action = intent.getStringExtra("overlayAction") ?: return false
        val id = intent.getStringExtra("overlayToken") ?: return false
        if (id != actions[action]) return false
        actions.remove(action)
        intent.removeExtra("overlayToken")
        if (action != "voice") {
            engineView?.send("overlay.control", mapOf("action" to action, "requestId" to id))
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
        if (active) deliverVoice()
    }

    fun unbind() {
        closed()
        engineView = null
        OverlayService.customize = null
    }

    fun closed() {
        actions.clear()
        cancelVoice()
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

    fun bind(view: NsgoView) {
        engineView = view
        OverlayService.customize = java.util.function.Consumer { builder ->
            builder.setContentText("可在此恢复交互或关闭悬浮窗")
                .addAction(Notification.Action.Builder(null, "恢复交互", intent("restore", 701)).build())
                .addAction(Notification.Action.Builder(null, "关闭", intent("close", 702)).build())
        }
        view.handle("overlay.mode") { data, reply ->
            cancelVoice()
            val passive = (data as? Map<*, *>)?.get("mode") == "passive"
            val recovery = available() && actions.containsKey("restore")
            if (passive) {
                val hint = if (recovery) "可从通知或系统能力页恢复交互" else "30 秒后自动恢复，也可从系统能力页恢复"
                Toast.makeText(app, "悬浮窗已穿透，$hint", Toast.LENGTH_LONG).show()
            }
            reply.resolve(mapOf("recovery" to recovery, "recording" to AudioBackgroundService.isCapturing()))
        }
        view.handle("overlay.failure") { data, reply ->
            val message = (data as? Map<*, *>)?.get("message") as? String ?: "悬浮窗未能显示"
            Toast.makeText(app, "$message。请从系统能力页重新开启", Toast.LENGTH_LONG).show()
            reply.resolve(true)
        }
        view.handle("overlay.voice") { data, reply ->
            voice((data as? Map<*, *>)?.get("requestId") as? String ?: "", reply)
        }
        view.handle("overlay.captureCheck") { _, reply ->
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
