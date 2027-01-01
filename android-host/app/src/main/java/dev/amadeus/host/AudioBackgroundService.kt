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
import android.media.AudioManager
import android.media.AudioFormat
import android.media.AudioRecord
import android.media.MediaRecorder
import android.os.Build
import android.os.Handler
import android.os.IBinder
import android.os.Looper
import android.os.PowerManager
import android.os.SystemClock
import android.util.Base64
import androidx.core.app.NotificationCompat
import androidx.core.app.ServiceCompat
import androidx.core.content.ContextCompat
import dev.oneo.nsgo.NsgoView
import java.util.concurrent.Executors
import java.util.concurrent.atomic.AtomicBoolean

/**
 * Start a mediaPlayback FGS before promoting it to microphone capture. NSGo
 * host calls and service lifecycle run on main. Only the serial worker owns
 * AudioRecord; a bridge stop reply is a release barrier, not an intent receipt.
 */
class AudioBackgroundService : Service() {

    companion object {
        private const val CHANNEL_ID = "amadeus_audio_bg"
        private const val NOTIFICATION_ID = 41002
        private const val PREFS_NAME = "amadeus_audio_bg_prefs"
        private const val KEY_EXPECTED_RUNNING = "expected_running"

        private const val ACTION_START_STANDBY = "dev.amadeus.host.ACTION_START_STANDBY"

        private val main = Handler(Looper.getMainLooper())
        // Process-wide, including a service destroyed/recreated during a read.
        private val audioWorker = Executors.newSingleThreadExecutor { Thread(it, "amadeus-audio-capture") }
        private var service: AudioBackgroundService? = null
        private val standbyReplies = mutableListOf<NsgoView.HostReply>()

        private const val SAMPLE_RATE = 16000
        private const val FRAME_SAMPLES = 960 // 60ms @ 16kHz
        private const val FRAME_BYTES = FRAME_SAMPLES * 2 // Int16 LE

        private val running = AtomicBoolean(false)
        private val capturing = AtomicBoolean(false)
        private val released = AtomicBoolean(true)
        @Volatile private var epoch = 0L

        fun bindEpoch(data: Any?): Boolean {
            val next = ((data as? Map<*, *>)?.get("epoch") as? Number)?.toLong() ?: return false
            if (next <= epoch || !released.get() || service?.capture != null) return false
            epoch = next
            return true
        }

        fun matchesEpoch(data: Any?): Boolean {
            val expected = ((data as? Map<*, *>)?.get("epoch") as? Number)?.toLong() ?: 0L
            return expected == 0L || expected == epoch
        }

        @Volatile
        private var pcmListener: ((String, Int, Long) -> Unit)? = null

        @Volatile
        private var errorListener: ((String) -> Unit)? = null

        fun setListeners(
            onPcm: ((dataBase64: String, samples: Int, epoch: Long) -> Unit)?,
            onError: ((message: String) -> Unit)?,
        ) {
            pcmListener = onPcm
            errorListener = onError
        }

        fun startStandby(context: Context, reply: NsgoView.HostReply) {
            // Foreground/resume notifications are idempotent, never demote a call.
            if (running.get()) {
                reply.resolve(statusMap(context))
                return
            }
            standbyReplies.add(reply)
            if (standbyReplies.size > 1) return
            try {
                val intent = Intent(context, AudioBackgroundService::class.java).apply {
                    action = ACTION_START_STANDBY
                }
                ContextCompat.startForegroundService(context, intent)
            } catch (e: Exception) {
                finishStandby(context, "无法启动后台语音保活服务：${e.message}")
            }
        }

        private fun finishStandby(context: Context, error: String? = null) {
            val replies = standbyReplies.toList()
            standbyReplies.clear()
            for (reply in replies) {
                if (error == null) reply.resolve(statusMap(context)) else reply.reject(error)
            }
        }

        fun activateCapture(reply: NsgoView.HostReply) {
            val current = service
            if (current == null || !running.get()) {
                reply.reject("后台语音服务未启动")
                return
            }
            current.activate(reply)
        }

        fun deactivateCapture(context: Context, reply: NsgoView.HostReply, stop: Boolean = false) {
            val current = service
            if (stop) {
                finishStandby(context, "后台语音服务已停止")
                markExpectedRunning(context, false)
                if (current != null) current.shutdown()
                else runCatching { context.stopService(Intent(context, AudioBackgroundService::class.java)) }
            } else if (current?.capture != null) {
                current.stopCaptureLoop()
                current.restoreStandby()
            }
            // This runs after even a dying service's recorder.stop()/release().
            audioWorker.execute { main.post { reply.resolve(statusMap(context)) } }
        }

        fun isRunning(): Boolean = running.get()
        fun currentEpoch(): Long = epoch
        fun isCapturing(): Boolean = capturing.get()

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
                "epoch" to epoch,
                "released" to released.get(),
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

    private class Capture(val reply: NsgoView.HostReply) {
        val cancelled = AtomicBoolean(false)
        var started = false // main thread only
    }

    private var capture: Capture? = null

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        // START_STICKY recovery can only restore standby, never reopen a mic.
        service = this
        if (!running.get()) {
            if (!promoteForeground(withMic = false)) {
                finishStandby(this, "无法启动后台语音服务")
                shutdown()
                return START_NOT_STICKY
            }
            running.set(true)
            markExpectedRunning(this, true)
        }
        finishStandby(this)
        return START_STICKY
    }

    override fun onDestroy() {
        if (service === this) {
            val interrupted = capture != null
            stopCaptureLoop()
            service = null
            running.set(false)
            if (interrupted) errorListener?.invoke("后台录音服务已停止")
        }
        (application as? AmadeusApp)?.permissions?.dirty()
        super.onDestroy()
    }

    private fun shutdown() {
        stopCaptureLoop()
        running.set(false)
        markExpectedRunning(this, false)
        runCatching { stopForeground(STOP_FOREGROUND_REMOVE) }
        stopSelf()
    }

    private fun restoreStandby() {
        if (!promoteForeground(withMic = false)) shutdown()
    }

    private fun activate(reply: NsgoView.HostReply) {
        if (capture != null) {
            reply.reject("录音已启动")
            return
        }
        if (ContextCompat.checkSelfPermission(this, Manifest.permission.RECORD_AUDIO)
            != PackageManager.PERMISSION_GRANTED
        ) {
            reply.reject("缺少麦克风权限，无法启动后台录音")
            return
        }
        if (promoteForeground(withMic = true)) {
            startCaptureLoop(Capture(reply))
        } else {
            restoreStandby()
            reply.reject("无法启动麦克风前台服务")
        }
    }

    private fun startCaptureLoop(session: Capture) {
        capture = session
        val captureEpoch = epoch
        released.set(false)
        audioWorker.execute {
            var recorder: AudioRecord? = null
            var error = "录音已停止"
            try {
                if (session.cancelled.get()) return@execute
                val minBuf = AudioRecord.getMinBufferSize(
                    SAMPLE_RATE, AudioFormat.CHANNEL_IN_MONO, AudioFormat.ENCODING_PCM_16BIT,
                )
                check(minBuf > 0) { "设备不支持 16kHz PCM16 录音" }
                recorder = AudioRecord(
                    MediaRecorder.AudioSource.VOICE_COMMUNICATION,
                    SAMPLE_RATE, AudioFormat.CHANNEL_IN_MONO, AudioFormat.ENCODING_PCM_16BIT,
                    maxOf(minBuf * 2, FRAME_BYTES * 4),
                )
                check(recorder.state == AudioRecord.STATE_INITIALIZED) { "AudioRecord 初始化失败" }
                if (session.cancelled.get()) return@execute
                val manager = getSystemService(AudioManager::class.java)
                recorder.startRecording()
                // Sample only while this explicit capture owns AudioRecord.
                // A route change can otherwise splice two devices into one frame.
                val initialRoute = recorder.routedDevice?.id
                fun checkInput(record: AudioRecord) {
                    val mode = manager.mode
                    val silenced = Build.VERSION.SDK_INT >= 29 && record.activeRecordingConfiguration?.isClientSilenced == true
                    check(inputStillOwned(initialRoute, record.routedDevice?.id,
                        mode == AudioManager.MODE_IN_CALL || mode == AudioManager.MODE_RINGTONE, silenced)) {
                        "音频输入已切换或中断"
                    }
                }
                checkInput(recorder)
                check(recorder.recordingState == AudioRecord.RECORDSTATE_RECORDING) { "麦克风未开始录音" }
                main.post {
                    if (capture === session) {
                        setCapturing(true)
                        session.started = true
                        session.reply.resolve(statusMap(this))
                    }
                }
                // A blocking read cannot reliably be interrupted on every device.
                val frame = ByteArray(FRAME_BYTES)
                var offset = 0
                var lastRead = SystemClock.elapsedRealtime()
                while (!session.cancelled.get()) {
                    val read = recorder.read(frame, offset, FRAME_BYTES - offset, AudioRecord.READ_NON_BLOCKING)
                    check(read >= 0) { "录音读取异常（code=$read）" }
                    if (read == 0) {
                        check(SystemClock.elapsedRealtime() - lastRead < 5_000L) { "录音读取超时" }
                        Thread.sleep(10)
                        continue
                    }
                    lastRead = SystemClock.elapsedRealtime()
                    offset += read
                    if (offset == FRAME_BYTES && !session.cancelled.get()) {
                        checkInput(recorder)
                        if (session.cancelled.get()) break
                        pcmListener?.invoke(Base64.encodeToString(frame, Base64.NO_WRAP), FRAME_SAMPLES, captureEpoch)
                        offset = 0
                    }
                }
            } catch (e: Exception) {
                error = "后台录音中断：${e.message}"
            } finally {
                runCatching { recorder?.stop() }
                released.set(runCatching { recorder?.release() }.isSuccess)
                main.post {
                    if (capture === session) {
                        capture = null
                        setCapturing(false)
                        restoreStandby()
                        if (!session.started) session.reply.reject(error)
                        errorListener?.invoke(error)
                    }
                }
            }
        }
    }

    private fun setCapturing(active: Boolean) {
        if (capturing.getAndSet(active) != active) {
            (application as? AmadeusApp)?.overlayControls?.recording(active)
        }
    }

    private fun stopCaptureLoop() {
        val old = capture
        capture = null
        setCapturing(false)
        old?.cancelled?.set(true)
        if (old != null && !old.started) old.reply.reject("录音已取消")
        // No join on the UI thread: the next start and stop reply both queue
        // behind the old worker's finally, even if a driver is slow to close.
    }

    private fun promoteForeground(withMic: Boolean): Boolean {
        val text = if (withMic) "实时语音通话进行中（锁屏保活）" else "Amadeus 待机连接保持中"
        val type = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
            if (withMic && Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
                ServiceInfo.FOREGROUND_SERVICE_TYPE_MEDIA_PLAYBACK or
                    ServiceInfo.FOREGROUND_SERVICE_TYPE_MICROPHONE
            } else {
                ServiceInfo.FOREGROUND_SERVICE_TYPE_MEDIA_PLAYBACK
            }
        } else {
            0
        }
        return try {
            ensureChannel()
            ServiceCompat.startForeground(this, NOTIFICATION_ID, buildNotification(text), type)
            true
        } catch (e: SecurityException) {
            if (withMic) {
                setCapturing(false)
                errorListener?.invoke("后台麦克风前台服务受系统限制，已降级待机：${e.message}")
            } else {
                errorListener?.invoke("后台语音前台服务受系统限制：${e.message}")
            }
            false
        } catch (e: Exception) {
            if (withMic) {
                setCapturing(false)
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
            .setSmallIcon(R.drawable.ic_stat_amadeus)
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

internal fun inputStillOwned(initial: Int?, current: Int?, phoneCall: Boolean, silenced: Boolean): Boolean =
    !phoneCall && !silenced && initial == current
