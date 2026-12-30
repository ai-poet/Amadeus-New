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
        const val NOTIFICATION_ID = 41001
        private const val AUTO_DISMISS_MS = 60_000L
    }

    private var ringtone: Ringtone? = null
    private var vibrator: Vibrator? = null
    private val handler = Handler(Looper.getMainLooper())
    private val autoDismiss = Runnable { dismissCall() }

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

        val source = intent.getStringExtra(EXTRA_SOURCE).orEmpty().ifBlank { "alarm" }
        val alarmId = intent.getStringExtra(EXTRA_ALARM_ID).orEmpty()
        val callerName = intent.getStringExtra(EXTRA_TITLE).orEmpty().ifBlank { "牧瀬红莉栖" }
        val message = intent.getStringExtra(EXTRA_MESSAGE).orEmpty().ifBlank { "喂？到点了，接一下电话。" }

        setContentView(buildCallLayout(callerName, source, alarmId, message))
        startAlerting()
        handler.postDelayed(autoDismiss, AUTO_DISMISS_MS)
    }

    override fun onDestroy() {
        handler.removeCallbacks(autoDismiss)
        stopAlerting()
        super.onDestroy()
    }

    private fun buildCallLayout(callerName: String, source: String, alarmId: String, message: String): LinearLayout {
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
            setOnClickListener { answerCall(source, alarmId, message) }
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

    private fun answerCall(source: String, alarmId: String, message: String) {
        stopAlerting()
        cancelNotification()
        val launch = {
            val deepLink = Uri.Builder()
                .scheme("amadeus")
                .authority("call")
                .appendQueryParameter("source", source)
                .appendQueryParameter("alarmId", alarmId)
                .appendQueryParameter("message", message)
                .build()
            val intent = Intent(Intent.ACTION_VIEW, deepLink, this, MainActivity::class.java).apply {
                addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_SINGLE_TOP or Intent.FLAG_ACTIVITY_CLEAR_TOP)
                putExtra(EXTRA_FROM_CALL, true)
                putExtra(EXTRA_SOURCE, source)
                putExtra(EXTRA_ALARM_ID, alarmId)
                putExtra(EXTRA_MESSAGE, message)
            }
            startActivity(intent)
            finish()
        }

        val km = getSystemService(Context.KEYGUARD_SERVICE) as KeyguardManager
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O && km.isKeyguardLocked) {
            km.requestDismissKeyguard(
                this,
                object : KeyguardManager.KeyguardDismissCallback() {
                    override fun onDismissSucceeded() = launch()
                    override fun onDismissCancelled() = launch()
                    override fun onDismissError() = launch()
                },
            )
        } else {
            launch()
        }
    }

    private fun dismissCall() {
        stopAlerting()
        cancelNotification()
        finish()
    }

    private fun cancelNotification() {
        val nm = getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
        nm.cancel(NOTIFICATION_ID)
    }

    private fun startAlerting() {
        runCatching {
            val uri = RingtoneManager.getDefaultUri(RingtoneManager.TYPE_RINGTONE)
                ?: RingtoneManager.getDefaultUri(RingtoneManager.TYPE_ALARM)
            ringtone = RingtoneManager.getRingtone(this, uri)?.apply {
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) {
                    isLooping = true
                }
                audioAttributes = AudioAttributes.Builder()
                    .setUsage(AudioAttributes.USAGE_NOTIFICATION_RINGTONE)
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
