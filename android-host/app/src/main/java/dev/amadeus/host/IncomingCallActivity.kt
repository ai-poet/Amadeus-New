package dev.amadeus.host

import android.app.KeyguardManager
import android.app.NotificationManager
import android.content.Context
import android.content.Intent
import android.graphics.Color
import android.media.AudioAttributes
import android.media.Ringtone
import android.media.RingtoneManager
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.os.VibrationEffect
import android.os.Vibrator
import android.os.VibratorManager
import android.view.Gravity
import android.view.WindowManager
import android.widget.Button
import android.widget.LinearLayout
import android.widget.TextView
import androidx.appcompat.app.AppCompatActivity

/**
 * Lock-screen visible full-screen incoming call Activity launched via FullScreenIntent
 * by AlarmReceiver. Answering hands off amadeus://call?... directly to MainActivity (NsgoView).
 */
class IncomingCallActivity : AppCompatActivity() {

    companion object {
        const val EXTRA_FROM_CALL = "amadeus_from_call"
        const val EXTRA_SOURCE = "amadeus_source"
        const val EXTRA_ALARM_ID = "amadeus_alarm_id"
        const val EXTRA_TITLE = "amadeus_title"
        const val EXTRA_MESSAGE = "amadeus_message"
        const val EXTRA_ANSWERED = "amadeus_answered"
        const val EXTRA_CALL_DISPATCH_ID = "amadeus_call_dispatch_id"
        const val EXTRA_NOTIFICATION_ID = "amadeus_notification_id"
        const val NOTIFICATION_ID = 41001
        private const val AUTO_DISMISS_MS = 60_000L
    }

    private var ringtone: Ringtone? = null
    private var vibrator: Vibrator? = null
    private val handler = Handler(Looper.getMainLooper())
    private val autoDismiss = Runnable { dismissCall() }

    private var currentSource: String = "alarm"
    private var currentAlarmId: String = ""
    private var currentTitle: String = "牧瀬红莉栖"
    private var currentMessage: String = "喂？到点了，接一下电话。"
    private var currentNotificationId: Int = NOTIFICATION_ID
    private var answered: Boolean = false

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)

        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O_MR1) {
            setShowWhenLocked(true)
            setTurnScreenOn(true)
        } else {
            @Suppress("DEPRECATION")
            window.addFlags(
                WindowManager.LayoutParams.FLAG_SHOW_WHEN_LOCKED or
                    WindowManager.LayoutParams.FLAG_TURN_SCREEN_ON or
                    WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON,
            )
        }
        window.addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON)

        bindIncomingIntent(intent)
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        setIntent(intent)
        bindIncomingIntent(intent)
    }

    private fun bindIncomingIntent(incoming: Intent?) {
        answered = false
        currentSource = incoming?.getStringExtra(EXTRA_SOURCE).orEmpty().ifBlank { "alarm" }
        currentAlarmId = incoming?.getStringExtra(EXTRA_ALARM_ID).orEmpty()
        currentTitle = incoming?.getStringExtra(EXTRA_TITLE).orEmpty().ifBlank { "牧瀬红莉栖" }
        currentMessage = incoming?.getStringExtra(EXTRA_MESSAGE).orEmpty().ifBlank { "喂？到点了，接一下电话。" }
        currentNotificationId = incoming?.getIntExtra(
            EXTRA_NOTIFICATION_ID,
            AlarmScheduler.notificationIdFor(currentAlarmId),
        ) ?: NOTIFICATION_ID

        setContentView(buildCallLayout(currentTitle, currentSource, currentMessage))
        handler.removeCallbacks(autoDismiss)
        stopAlerting()
        startAlerting()
        handler.postDelayed(autoDismiss, AUTO_DISMISS_MS)
    }

    override fun onDestroy() {
        handler.removeCallbacks(autoDismiss)
        stopAlerting()
        super.onDestroy()
    }

    private fun buildCallLayout(callerName: String, source: String, message: String): LinearLayout {
        val gold = Color.parseColor("#FFB900")
        val bg = Color.parseColor("#000000")
        val surface = Color.parseColor("#1A1A1A")
        val crimson = Color.parseColor("#E53935")
        val textHi = Color.parseColor("#F5F5F5")
        val textMuted = Color.parseColor("#B59E5C")

        val root = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            gravity = Gravity.CENTER
            setBackgroundColor(bg)
            setPadding(64, 120, 64, 120)
        }

        val header = TextView(this).apply {
            text = "AMADEUS SYSTEM · INCOMING CALL"
            setTextColor(gold)
            textSize = 13f
            letterSpacing = 0.2f
            gravity = Gravity.CENTER
        }
        val title = TextView(this).apply {
            text = callerName
            setTextColor(textHi)
            textSize = 28f
            gravity = Gravity.CENTER
            setPadding(0, 24, 0, 12)
        }
        val msgCard = TextView(this).apply {
            text = message
            setTextColor(textHi)
            setBackgroundColor(surface)
            textSize = 17f
            gravity = Gravity.CENTER
            setPadding(40, 36, 40, 36)
        }
        val srcLabel = TextView(this).apply {
            text = if (source.equals("amadeus", ignoreCase = true)) {
                "来源：主动来电"
            } else {
                "来源：$source"
            }
            setTextColor(textMuted)
            textSize = 12f
            gravity = Gravity.CENTER
            setPadding(0, 16, 0, 64)
        }

        val btnRow = LinearLayout(this).apply {
            orientation = LinearLayout.HORIZONTAL
            gravity = Gravity.CENTER
        }
        val declineBtn = Button(this).apply {
            text = "挂断 CANCEL"
            setTextColor(Color.WHITE)
            setBackgroundColor(crimson)
            setPadding(44, 28, 44, 28)
            setOnClickListener { dismissCall() }
        }
        val spacer = TextView(this).apply { width = 48 }
        val acceptBtn = Button(this).apply {
            text = "接听 CONNECT"
            setTextColor(Color.BLACK)
            setBackgroundColor(gold)
            setPadding(44, 28, 44, 28)
            setOnClickListener { answerCall() }
        }
        btnRow.addView(declineBtn)
        btnRow.addView(spacer)
        btnRow.addView(acceptBtn)

        root.addView(header)
        root.addView(title)
        root.addView(msgCard)
        root.addView(srcLabel)
        root.addView(btnRow)
        return root
    }

    private fun answerCall() {
        if (answered) return
        val source = currentSource
        val alarmId = currentAlarmId
        val message = currentMessage
        val dispatchId = "${System.currentTimeMillis()}-${alarmId.ifBlank { source }}"
        val launch = {
            if (!answered) {
                answered = true
                handler.removeCallbacks(autoDismiss)
                stopAlerting()
                cancelNotification()
                val deepLink = Uri.Builder()
                    .scheme("amadeus")
                    .authority("call")
                    .appendQueryParameter("source", source)
                    .appendQueryParameter("alarmId", alarmId)
                    .appendQueryParameter("message", message)
                    .appendQueryParameter("answered", "1")
                    .build()
                val intent = Intent(Intent.ACTION_VIEW, deepLink, this, MainActivity::class.java).apply {
                    addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_SINGLE_TOP or Intent.FLAG_ACTIVITY_CLEAR_TOP)
                    putExtra(EXTRA_FROM_CALL, true)
                    putExtra(EXTRA_SOURCE, source)
                    putExtra(EXTRA_ALARM_ID, alarmId)
                    putExtra(EXTRA_MESSAGE, message)
                    putExtra(EXTRA_ANSWERED, true)
                    putExtra(EXTRA_CALL_DISPATCH_ID, dispatchId)
                }
                startActivity(intent)
                finish()
            }
        }

        val km = getSystemService(Context.KEYGUARD_SERVICE) as KeyguardManager
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O && km.isKeyguardLocked) {
            // Pause ringtone while the system unlock prompt is shown; resume if user cancels.
            stopAlerting()
            km.requestDismissKeyguard(
                this,
                object : KeyguardManager.KeyguardDismissCallback() {
                    override fun onDismissSucceeded() {
                        launch()
                    }

                    override fun onDismissCancelled() {
                        // M3: User explicitly cancelled unlocking — keep incoming call screen active
                        // instead of launching MainActivity in the background.
                        if (!isFinishing && !isDestroyed) {
                            handler.removeCallbacks(autoDismiss)
                            handler.postDelayed(autoDismiss, AUTO_DISMISS_MS)
                            startAlerting()
                        }
                    }

                    override fun onDismissError() {
                        // M3: Keyguard dismiss failed — dismiss cleanly instead of launching MainActivity.
                        dismissCall()
                    }
                },
            )
        } else {
            launch()
        }
    }

    private fun dismissCall() {
        handler.removeCallbacks(autoDismiss)
        stopAlerting()
        cancelNotification()
        finish()
    }

    private fun cancelNotification() {
        val nm = getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
        nm.cancel(currentNotificationId)
    }

    private fun startAlerting() {
        runCatching {
            // L11: Match system alert stream/sound to source: scheduled alarms use TYPE_ALARM
            // + USAGE_ALARM while proactive incoming calls use TYPE_RINGTONE + USAGE_NOTIFICATION_RINGTONE.
            val isAlarm = currentSource.equals("alarm", ignoreCase = true)
            val uri = if (isAlarm) {
                RingtoneManager.getDefaultUri(RingtoneManager.TYPE_ALARM)
                    ?: RingtoneManager.getDefaultUri(RingtoneManager.TYPE_RINGTONE)
            } else {
                RingtoneManager.getDefaultUri(RingtoneManager.TYPE_RINGTONE)
                    ?: RingtoneManager.getDefaultUri(RingtoneManager.TYPE_ALARM)
            }
            val usage = if (isAlarm) {
                AudioAttributes.USAGE_ALARM
            } else {
                AudioAttributes.USAGE_NOTIFICATION_RINGTONE
            }
            ringtone = RingtoneManager.getRingtone(this, uri)?.apply {
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) {
                    isLooping = true
                }
                audioAttributes = AudioAttributes.Builder()
                    .setUsage(usage)
                    .setContentType(AudioAttributes.CONTENT_TYPE_SONIFICATION)
                    .build()
                play()
            }
        }
        runCatching {
            vibrator = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
                (getSystemService(Context.VIBRATOR_MANAGER_SERVICE) as VibratorManager).defaultVibrator
            } else {
                @Suppress("DEPRECATION")
                getSystemService(Context.VIBRATOR_SERVICE) as Vibrator
            }
            val pattern = longArrayOf(0, 600, 400, 600, 1200)
            vibrator?.vibrate(VibrationEffect.createWaveform(pattern, 0))
        }
    }

    private fun stopAlerting() {
        runCatching { ringtone?.stop() }
        ringtone = null
        runCatching { vibrator?.cancel() }
        vibrator = null
    }
}
