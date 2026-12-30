package dev.amadeus.host

import android.content.Intent
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.view.ViewGroup
import android.widget.FrameLayout
import androidx.appcompat.app.AppCompatActivity
import dev.oneo.nsgo.NsgoView
import java.io.File

/**
 * Embedded Android host Activity mounting NSGo's Amadeus.aar via NsgoView.
 *
 * Bridges Android-only system capabilities (exact alarms, FullScreenIntent lock-screen
 * calls, Android 15 two-step AudioBackgroundService, OEM battery/autostart pages) to
 * internal/platform/bridge.go over NsgoView's native JSON CallHost / OnHostEvent / openLink channel.
 */
class MainActivity : AppCompatActivity() {

    private lateinit var nsgoView: NsgoView

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)

        nsgoView = NsgoView(this).apply {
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
                    "sdkInt" to Build.VERSION.SDK_INT,
                    "manufacturer" to Build.MANUFACTURER,
                ),
            )
        }

        registerBridgeHandlers(nsgoView)
        AudioBackgroundService.setListeners(
            onPcm = { dataB64, samples ->
                nsgoView.send("audioBg.pcmFrame", mapOf("data" to dataB64, "samples" to samples))
            },
            onError = { message ->
                nsgoView.send("audioBg.captureError", mapOf("message" to message))
            },
        )
        setContentView(nsgoView)

        handleIncomingIntent(intent)
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        setIntent(intent)
        handleIncomingIntent(intent)
    }

    @Deprecated("Forwarded to NsgoView per NSGo embedding contract")
    override fun onActivityResult(requestCode: Int, resultCode: Int, data: Intent?) {
        super.onActivityResult(requestCode, resultCode, data)
        nsgoView.activityResult(requestCode, resultCode, data)
    }

    override fun onDestroy() {
        AudioBackgroundService.setListeners(null, null)
        nsgoView.stop()
        super.onDestroy()
    }

    private fun handleIncomingIntent(intent: Intent?) {
        if (intent == null) return
        val dataUri: Uri? = intent.data
        if (dataUri != null && dataUri.scheme.equals("amadeus", ignoreCase = true)) {
            nsgoView.openLink(dataUri.toString())
            if (dataUri.host.equals("call", ignoreCase = true)) {
                nsgoView.send(
                    "amadeusIncomingCall",
                    mapOf(
                        "source" to (dataUri.getQueryParameter("source") ?: ""),
                        "alarmId" to (dataUri.getQueryParameter("alarmId") ?: ""),
                        "message" to (dataUri.getQueryParameter("message") ?: ""),
                    ),
                )
            }
            return
        }

        if (intent.getBooleanExtra(IncomingCallActivity.EXTRA_FROM_CALL, false)) {
            val source = intent.getStringExtra(IncomingCallActivity.EXTRA_SOURCE).orEmpty()
            val alarmId = intent.getStringExtra(IncomingCallActivity.EXTRA_ALARM_ID).orEmpty()
            val message = intent.getStringExtra(IncomingCallActivity.EXTRA_MESSAGE).orEmpty()
            val deepLink = Uri.Builder()
                .scheme("amadeus")
                .authority("call")
                .appendQueryParameter("source", source)
                .appendQueryParameter("alarmId", alarmId)
                .appendQueryParameter("message", message)
                .build()
                .toString()
            nsgoView.openLink(deepLink)
            nsgoView.send(
                "amadeusIncomingCall",
                mapOf("source" to source, "alarmId" to alarmId, "message" to message),
            )
        }
    }

    private fun registerBridgeHandlers(view: NsgoView) {
        view.handle("amadeus.ping") { _, reply ->
            reply.resolve(mapOf("ok" to true, "host" to "android-host", "sdk" to Build.VERSION.SDK_INT))
        }

        view.handle("alarm.sync") { data, reply ->
            val alarms = parseAlarmRecords(data)
            AlarmScheduler.sync(applicationContext, alarms)
            reply.resolve(AlarmScheduler.capabilitiesMap(applicationContext))
        }

        view.handle("alarm.capabilities") { _, reply ->
            reply.resolve(AlarmScheduler.capabilitiesMap(applicationContext))
        }

        view.handle("alarm.openExactSettings") { _, reply ->
            AlarmScheduler.openExactAlarmSettings(this)
            reply.resolve(mapOf("ok" to true))
        }

        view.handle("alarm.openFullScreenSettings") { _, reply ->
            AlarmScheduler.openFullScreenIntentSettings(this)
            reply.resolve(mapOf("ok" to true))
        }

        view.handle("call.scheduleProactive") { data, reply ->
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

        view.handle("call.cancelProactive") { _, reply ->
            AlarmScheduler.cancelProactiveCall(applicationContext)
            reply.resolve(mapOf("ok" to true))
        }

        view.handle("call.triggerIncoming") { data, reply ->
            val m = data as? Map<*, *>
            val title = m?.get("title")?.toString().orEmpty()
            val message = m?.get("message")?.toString().orEmpty()
            val source = m?.get("source")?.toString().orEmpty().ifBlank { "amadeus" }
            val alarmId = m?.get("alarmId")?.toString().orEmpty().ifBlank { AlarmScheduler.PROACTIVE_ALARM_ID }
            AlarmScheduler.showIncomingCallNotification(applicationContext, alarmId, title, message, source)
            reply.resolve(mapOf("ok" to true))
        }

        view.handle("audioBg.startBackground") { _, reply ->
            AudioBackgroundService.startStandby(applicationContext)
            reply.resolve(AudioBackgroundService.statusMap(applicationContext))
        }

        view.handle("audioBg.stopBackground") { _, reply ->
            AudioBackgroundService.stop(applicationContext)
            reply.resolve(AudioBackgroundService.statusMap(applicationContext))
        }

        view.handle("audioBg.activateCapture") { _, reply ->
            AudioBackgroundService.activateCapture(applicationContext)
            reply.resolve(AudioBackgroundService.statusMap(applicationContext))
        }

        view.handle("audioBg.deactivateCapture") { _, reply ->
            AudioBackgroundService.deactivateCapture(applicationContext)
            reply.resolve(AudioBackgroundService.statusMap(applicationContext))
        }

        view.handle("audioBg.getStatus") { _, reply ->
            reply.resolve(AudioBackgroundService.statusMap(applicationContext))
        }

        view.handle("audioBg.wasServiceKilled") { _, reply ->
            reply.resolve(mapOf("killed" to AudioBackgroundService.wasServiceKilled(applicationContext)))
        }

        view.handle("audioBg.isBatteryOptimizationExempt") { _, reply ->
            reply.resolve(mapOf("exempt" to AudioBackgroundService.isBatteryOptimizationExempt(applicationContext)))
        }

        view.handle("audioBg.getOemProfile") { _, reply ->
            reply.resolve(OemSettingsHelper.profileMap(applicationContext))
        }

        view.handle("audioBg.requestBatteryExemption") { _, reply ->
            OemSettingsHelper.requestBatteryOptimizationExemption(this)
            reply.resolve(AudioBackgroundService.statusMap(applicationContext))
        }

        view.handle("audioBg.openManufacturerBattery") { _, reply ->
            OemSettingsHelper.openManufacturerBatterySettings(this)
            reply.resolve(mapOf("ok" to true))
        }

        view.handle("audioBg.openPopupSettings") { _, reply ->
            OemSettingsHelper.openBackgroundPopupSettings(this)
            reply.resolve(mapOf("ok" to true))
        }
    }

    @Suppress("UNCHECKED_CAST")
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
                message = message,
                enabled = enabled,
            )
        }
    }
}
