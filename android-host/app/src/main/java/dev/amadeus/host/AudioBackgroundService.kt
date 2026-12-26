package dev.amadeus.host

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.os.Build
import android.os.IBinder
import android.os.PowerManager
import androidx.core.app.NotificationCompat
import androidx.core.app.ServiceCompat
import androidx.core.content.ContextCompat
import java.util.concurrent.atomic.AtomicBoolean

/**
 * Android 15 compliant two-step background audio keep-alive foreground service:
 *   1. ACTION_START_STANDBY    -> mediaPlayback FGS (persistent standby icon, no microphone)
 *   2. ACTION_ACTIVATE_CAPTURE -> promotes to microphone|mediaPlayback FGS while app is visible
 *   3. ACTION_DEACTIVATE_CAPTURE -> drops microphone FGS back to standby
 *   4. ACTION_STOP             -> stops foreground service cleanly
 */
class AudioBackgroundService : Service() {

    companion object {
        private const val CHANNEL_ID = "amadeus_audio_bg"
        private const val NOTIFICATION_ID = 41002
        private const val ACTION_START_STANDBY = "dev.amadeus.host.ACTION_START_STANDBY"
        private const val ACTION_ACTIVATE_CAPTURE = "dev.amadeus.host.ACTION_ACTIVATE_CAPTURE"
        private const val ACTION_DEACTIVATE_CAPTURE = "dev.amadeus.host.ACTION_DEACTIVATE_CAPTURE"
        private const val ACTION_STOP = "dev.amadeus.host.ACTION_STOP"

        private val running = AtomicBoolean(false)
        private val capturing = AtomicBoolean(false)

        fun startStandby(context: Context) {
            val intent = Intent(context, AudioBackgroundService::class.java).apply {
                action = ACTION_START_STANDBY
            }
            ContextCompat.startForegroundService(context, intent)
        }

        fun activateCapture(context: Context) {
            val intent = Intent(context, AudioBackgroundService::class.java).apply {
                action = ACTION_ACTIVATE_CAPTURE
            }
            ContextCompat.startForegroundService(context, intent)
        }

        fun deactivateCapture(context: Context) {
            if (!running.get()) return
            val intent = Intent(context, AudioBackgroundService::class.java).apply {
                action = ACTION_DEACTIVATE_CAPTURE
            }
            context.startService(intent)
        }

        fun stop(context: Context) {
            val intent = Intent(context, AudioBackgroundService::class.java).apply {
                action = ACTION_STOP
            }
            runCatching { context.stopService(intent) }
            running.set(false)
            capturing.set(false)
        }

        fun statusMap(context: Context): Map<String, Any> {
            val pm = context.getSystemService(Context.POWER_SERVICE) as PowerManager
            val exempt = pm.isIgnoringBatteryOptimizations(context.packageName)
            return mapOf(
                "running" to running.get(),
                "capturing" to capturing.get(),
                "batteryOptimizationExempt" to exempt,
                "manufacturer" to Build.MANUFACTURER,
            )
        }
    }

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        ensureChannel()
        when (intent?.action) {
            ACTION_STOP -> {
                running.set(false)
                capturing.set(false)
                stopForeground(STOP_FOREGROUND_REMOVE)
                stopSelf()
                return START_NOT_STICKY
            }
            ACTION_ACTIVATE_CAPTURE -> {
                running.set(true)
                capturing.set(true)
                promoteForeground(withMic = true)
            }
            ACTION_DEACTIVATE_CAPTURE -> {
                running.set(true)
                capturing.set(false)
                promoteForeground(withMic = false)
            }
            else -> {
                running.set(true)
                capturing.set(false)
                promoteForeground(withMic = false)
            }
        }
        return START_STICKY
    }

    override fun onDestroy() {
        running.set(false)
        capturing.set(false)
        super.onDestroy()
    }

    private fun promoteForeground(withMic: Boolean) {
        val text = if (withMic) "实时语音通话进行中（锁屏保活）" else "Amadeus 待机连接保持中"
        val notif = buildNotification(text)
        val type = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
            if (withMic) {
                ServiceInfo.FOREGROUND_SERVICE_TYPE_MEDIA_PLAYBACK or
                    ServiceInfo.FOREGROUND_SERVICE_TYPE_MICROPHONE
            } else {
                ServiceInfo.FOREGROUND_SERVICE_TYPE_MEDIA_PLAYBACK
            }
        } else {
            0
        }
        ServiceCompat.startForeground(this, NOTIFICATION_ID, notif, type)
    }

    private fun buildNotification(content: String): Notification {
        val openPi = PendingIntent.getActivity(
            this,
            0,
            Intent(this, MainActivity::class.java).apply {
                addFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP)
            },
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
        )
        return NotificationCompat.Builder(this, CHANNEL_ID)
            .setSmallIcon(android.R.drawable.ic_btn_speak_now)
            .setContentTitle("Amadeus")
            .setContentText(content)
            .setOngoing(true)
            .setSilent(true)
            .setContentIntent(openPi)
            .build()
    }

    private fun ensureChannel() {
        val nm = getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
        val ch = NotificationChannel(
            CHANNEL_ID,
            "Amadeus 后台语音保活",
            NotificationManager.IMPORTANCE_LOW,
        ).apply {
            description = "锁屏语音通话与常驻连接状态栏通知"
        }
        nm.createNotificationChannel(ch)
    }
}
