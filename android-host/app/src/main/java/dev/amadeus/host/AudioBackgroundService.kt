package dev.amadeus.host

import android.Manifest
import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.content.pm.ServiceInfo
import android.media.AudioFormat
import android.media.AudioRecord
import android.media.MediaRecorder
import android.os.Build
import android.os.IBinder
import android.os.PowerManager
import android.util.Base64
import androidx.core.app.NotificationCompat
import androidx.core.app.ServiceCompat
import androidx.core.content.ContextCompat
import java.util.concurrent.atomic.AtomicBoolean

/**
 * Android 15 compliant two-step background audio keep-alive foreground service
 * with 16kHz / 60ms mono PCM16 AudioRecord capture pushed to the NSGo WebView bridge:
 *   1. ACTION_START_STANDBY      -> mediaPlayback FGS (persistent standby icon, no microphone)
 *   2. ACTION_ACTIVATE_CAPTURE   -> promotes to microphone|mediaPlayback FGS and streams 16kHz PCM
 *   3. ACTION_DEACTIVATE_CAPTURE -> stops AudioRecord and drops back to standby
 *   4. ACTION_STOP               -> stops foreground service cleanly
 */
class AudioBackgroundService : Service() {

    companion object {
        private const val CHANNEL_ID = "amadeus_audio_bg"
        private const val NOTIFICATION_ID = 41002
        private const val PREFS_NAME = "amadeus_audio_bg_prefs"
        private const val KEY_EXPECTED_RUNNING = "expected_running"

        private const val ACTION_START_STANDBY = "dev.amadeus.host.ACTION_START_STANDBY"
        private const val ACTION_ACTIVATE_CAPTURE = "dev.amadeus.host.ACTION_ACTIVATE_CAPTURE"
        private const val ACTION_DEACTIVATE_CAPTURE = "dev.amadeus.host.ACTION_DEACTIVATE_CAPTURE"
        private const val ACTION_STOP = "dev.amadeus.host.ACTION_STOP"

        private const val SAMPLE_RATE = 16000
        private const val FRAME_SAMPLES = 960 // 60ms @ 16kHz
        private const val FRAME_BYTES = FRAME_SAMPLES * 2 // Int16 LE

        private val running = AtomicBoolean(false)
        private val capturing = AtomicBoolean(false)

        @Volatile
        private var pcmListener: ((String, Int) -> Unit)? = null

        @Volatile
        private var errorListener: ((String) -> Unit)? = null

        fun setListeners(
            onPcm: ((dataBase64: String, samples: Int) -> Unit)?,
            onError: ((message: String) -> Unit)?,
        ) {
            pcmListener = onPcm
            errorListener = onError
        }

        fun startStandby(context: Context) {
            val intent = Intent(context, AudioBackgroundService::class.java).apply {
                action = ACTION_START_STANDBY
            }
            try {
                ContextCompat.startForegroundService(context, intent)
                markExpectedRunning(context, true)
            } catch (e: Exception) {
                markExpectedRunning(context, false)
                errorListener?.invoke("无法启动后台语音保活服务：${e.message}")
                throw e
            }
        }

        fun activateCapture(context: Context) {
            val intent = Intent(context, AudioBackgroundService::class.java).apply {
                action = ACTION_ACTIVATE_CAPTURE
            }
            try {
                ContextCompat.startForegroundService(context, intent)
                markExpectedRunning(context, true)
            } catch (e: Exception) {
                markExpectedRunning(context, false)
                errorListener?.invoke("无法启动后台录音前台服务：${e.message}")
                throw e
            }
        }

        fun deactivateCapture(context: Context) {
            if (!running.get()) return
            val intent = Intent(context, AudioBackgroundService::class.java).apply {
                action = ACTION_DEACTIVATE_CAPTURE
            }
            context.startService(intent)
        }

        fun stop(context: Context) {
            markExpectedRunning(context, false)
            val intent = Intent(context, AudioBackgroundService::class.java).apply {
                action = ACTION_STOP
            }
            runCatching { context.stopService(intent) }
            running.set(false)
            capturing.set(false)
        }

        fun isRunning(): Boolean = running.get()

        fun wasServiceKilled(context: Context): Boolean {
            val expected = context.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
                .getBoolean(KEY_EXPECTED_RUNNING, false)
            return expected && !running.get()
        }

        fun isBatteryOptimizationExempt(context: Context): Boolean {
            val pm = context.getSystemService(Context.POWER_SERVICE) as PowerManager
            return pm.isIgnoringBatteryOptimizations(context.packageName)
        }

        fun statusMap(context: Context): Map<String, Any> {
            return mapOf(
                "running" to running.get(),
                "capturing" to capturing.get(),
                "batteryOptimizationExempt" to isBatteryOptimizationExempt(context),
                "manufacturer" to Build.MANUFACTURER,
            )
        }

        private fun markExpectedRunning(context: Context, expected: Boolean) {
            context.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
                .edit()
                .putBoolean(KEY_EXPECTED_RUNNING, expected)
                .apply()
        }
    }

    private var captureThread: Thread? = null
    @Volatile
    private var stopCaptureFlag = false

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        ensureChannel()
        when (intent?.action) {
            ACTION_STOP -> {
                stopCaptureLoop()
                running.set(false)
                capturing.set(false)
                markExpectedRunning(applicationContext, false)
                stopForeground(STOP_FOREGROUND_REMOVE)
                stopSelf()
                return START_NOT_STICKY
            }
            ACTION_ACTIVATE_CAPTURE -> {
                // H2: Only mark capturing=true and start AudioRecord after microphone FGS promotion succeeds.
                if (promoteForeground(withMic = true)) {
                    running.set(true)
                    capturing.set(true)
                    startCaptureLoop()
                } else {
                    stopCaptureLoop()
                    capturing.set(false)
                    // Gracefully degrade to mediaPlayback standby FGS if allowed; otherwise stop cleanly.
                    if (promoteForeground(withMic = false)) {
                        running.set(true)
                    } else {
                        running.set(false)
                        markExpectedRunning(applicationContext, false)
                        runCatching { stopForeground(STOP_FOREGROUND_REMOVE) }
                        stopSelf()
                        return START_NOT_STICKY
                    }
                }
            }
            ACTION_DEACTIVATE_CAPTURE -> {
                stopCaptureLoop()
                capturing.set(false)
                if (promoteForeground(withMic = false)) {
                    running.set(true)
                } else {
                    running.set(false)
                    markExpectedRunning(applicationContext, false)
                    runCatching { stopForeground(STOP_FOREGROUND_REMOVE) }
                    stopSelf()
                    return START_NOT_STICKY
                }
            }
            else -> {
                stopCaptureLoop()
                capturing.set(false)
                if (promoteForeground(withMic = false)) {
                    running.set(true)
                } else {
                    running.set(false)
                    markExpectedRunning(applicationContext, false)
                    runCatching { stopForeground(STOP_FOREGROUND_REMOVE) }
                    stopSelf()
                    return START_NOT_STICKY
                }
            }
        }
        return START_STICKY
    }

    override fun onDestroy() {
        stopCaptureLoop()
        running.set(false)
        capturing.set(false)
        super.onDestroy()
    }

    private fun startCaptureLoop() {
        if (captureThread?.isAlive == true) return
        if (ContextCompat.checkSelfPermission(this, Manifest.permission.RECORD_AUDIO)
            != PackageManager.PERMISSION_GRANTED
        ) {
            capturing.set(false)
            errorListener?.invoke("缺少麦克风权限，无法启动后台录音")
            return
        }

        stopCaptureFlag = false
        val worker = Thread({
            val minBuf = AudioRecord.getMinBufferSize(
                SAMPLE_RATE,
                AudioFormat.CHANNEL_IN_MONO,
                AudioFormat.ENCODING_PCM_16BIT,
            )
            if (minBuf <= 0) {
                capturing.set(false)
                errorListener?.invoke("设备不支持 16kHz PCM16 录音")
                return@Thread
            }
            val bufSize = maxOf(minBuf * 2, FRAME_BYTES * 4)
            val recorder = try {
                AudioRecord(
                    MediaRecorder.AudioSource.VOICE_COMMUNICATION,
                    SAMPLE_RATE,
                    AudioFormat.CHANNEL_IN_MONO,
                    AudioFormat.ENCODING_PCM_16BIT,
                    bufSize,
                )
            } catch (e: SecurityException) {
                capturing.set(false)
                errorListener?.invoke("麦克风权限受限：${e.message}")
                return@Thread
            }
            if (recorder.state != AudioRecord.STATE_INITIALIZED) {
                recorder.release()
                capturing.set(false)
                errorListener?.invoke("AudioRecord 初始化失败")
                return@Thread
            }

            val frame = ByteArray(FRAME_BYTES)
            try {
                recorder.startRecording()
                while (!stopCaptureFlag && !Thread.currentThread().isInterrupted) {
                    var offset = 0
                    while (offset < FRAME_BYTES && !stopCaptureFlag) {
                        val read = recorder.read(frame, offset, FRAME_BYTES - offset)
                        if (read < 0) {
                            errorListener?.invoke("录音读取异常（code=$read）")
                            return@Thread
                        }
                        if (read == 0) break
                        offset += read
                    }
                    if (offset == FRAME_BYTES && !stopCaptureFlag) {
                        val b64 = Base64.encodeToString(frame, Base64.NO_WRAP)
                        pcmListener?.invoke(b64, FRAME_SAMPLES)
                    }
                }
            } catch (e: Exception) {
                if (!stopCaptureFlag) {
                    errorListener?.invoke("后台录音中断：${e.message}")
                }
            } finally {
                runCatching { recorder.stop() }
                runCatching { recorder.release() }
            }
        }, "amadeus-audio-capture")
        worker.isDaemon = true
        captureThread = worker
        worker.start()
    }

    private fun stopCaptureLoop() {
        stopCaptureFlag = true
        captureThread?.interrupt()
        captureThread = null
    }

    private fun promoteForeground(withMic: Boolean): Boolean {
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
        return try {
            ServiceCompat.startForeground(this, NOTIFICATION_ID, notif, type)
            true
        } catch (e: SecurityException) {
            if (withMic) {
                capturing.set(false)
                errorListener?.invoke("后台麦克风前台服务受系统限制，已降级待机：${e.message}")
            } else {
                errorListener?.invoke("后台语音前台服务受系统限制：${e.message}")
            }
            false
        } catch (e: Exception) {
            if (withMic) {
                capturing.set(false)
                errorListener?.invoke("提升后台录音前台服务失败：${e.message}")
            } else {
                errorListener?.invoke("启动后台语音前台服务失败：${e.message}")
            }
            false
        }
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
            .setContentTitle("Amadeus · 后台语音")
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
