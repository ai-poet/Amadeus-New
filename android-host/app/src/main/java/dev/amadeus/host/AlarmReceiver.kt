package dev.amadeus.host

import android.app.AlarmManager
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.os.Build
import android.provider.Settings
import androidx.core.app.NotificationCompat
import org.json.JSONArray
import org.json.JSONObject
import java.util.Calendar

data class AlarmRecord(
    val id: String,
    val hour: Int,
    val minute: Int,
    val repeatDays: String,
    val message: String,
    val enabled: Boolean,
    val subject: String = "",
)

/**
 * Exact alarm scheduler with honest API 31+ exact-alarm & API 34+ FullScreenIntent
 * capability reporting, SharedPreferences persistence across reboots, and automatic
 * fallback to setAndAllowWhileIdle when exact-alarm permission is withheld.
 */
object AlarmScheduler {
    private const val PREFS = "amadeus_alarms_v1"
    private const val KEY_JSON = "alarms_json"
    private const val PROACTIVE_PREFS = "amadeus_proactive_call_v1"
    private const val KEY_PROACTIVE_JSON = "proactive_call_json"
    private const val PROACTIVE_REQUEST_CODE = 41099
    const val PROACTIVE_ALARM_ID = "amadeus:callme"
    const val EXTRA_PROACTIVE = "amadeus_proactive"
    const val CHANNEL_REMINDER = "amadeus_appointment"
    const val CHANNEL_CALL = "amadeus_incoming_call"
    const val ACTION_USER_ALARM = "dev.amadeus.host.ACTION_USER_ALARM"
    const val ACTION_PROACTIVE_CALL = "dev.amadeus.host.ACTION_PROACTIVE_CALL"
    const val ACTION_INCOMING_CALL_UI = "dev.amadeus.host.ACTION_INCOMING_CALL_UI"

    /**
     * Isolates user alarm notifications from the proactive incoming call notification
     * (41001) so concurrent alerts neither overwrite nor cancel each other (M4).
     */
    fun notificationIdFor(alarmId: String): Int {
        val clean = alarmId.trim()
        if (clean.isEmpty() || clean == PROACTIVE_ALARM_ID) {
            return IncomingCallActivity.NOTIFICATION_ID
        }
        if (clean.startsWith("appointment:")) return 0x40000000 or (clean.hashCode() and 0x3fffffff)
        return 41100 + (clean.hashCode() and 0x7fff)
    }

    fun capabilitiesMap(context: Context): Map<String, Boolean> {
        val am = context.getSystemService(Context.ALARM_SERVICE) as AlarmManager
        val nm = context.getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
        val exact = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
            am.canScheduleExactAlarms()
        } else {
            true
        }
        val fullScreen = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
            nm.canUseFullScreenIntent()
        } else {
            true
        }
        return mapOf("exactAlarm" to exact, "fullScreenIntent" to fullScreen)
    }

    fun sync(context: Context, alarms: List<AlarmRecord>) {
        val prev = loadAll(context)
        val delivered = context.getSharedPreferences("alarm_deliveries_v1", Context.MODE_PRIVATE)
        val changed = delivered.edit()
        for (old in prev) {
            val next = alarms.find { it.id == old.id }
            if (next == null || !next.enabled || old.hour != next.hour || old.minute != next.minute ||
                old.repeatDays != next.repeatDays) changed.remove(old.id)
        }
        changed.commit()
        for (old in prev) {
            cancelOne(context, old.id)
            if (alarms.none { it == old }) CallQuotes.cancel(context, notificationIdFor(old.id))
        }
        saveAll(context, alarms)
        for (alarm in alarms) {
            if (alarm.enabled) {
                scheduleOne(context, alarm)
            }
        }
    }

    fun rescheduleAll(context: Context) {
        for (alarm in loadAll(context)) {
            if (alarm.enabled) {
                scheduleOne(context, alarm)
            }
        }
    }

    fun scheduleOne(context: Context, alarm: AlarmRecord, fixed: Long? = null) {
        if (fixed == null && alarm.repeatDays.isBlank() &&
            context.getSharedPreferences("alarm_deliveries_v1", Context.MODE_PRIVATE).contains(alarm.id)) return
        val triggerAt = fixed ?: computeNextTriggerMillis(alarm) ?: return
        val am = context.getSystemService(Context.ALARM_SERVICE) as AlarmManager
        val pi = buildBroadcastPendingIntent(context, alarm, triggerAt)
        val canExact = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
            am.canScheduleExactAlarms()
        } else {
            true
        }

        if (canExact) {
            val showIntent = PendingIntent.getActivity(
                context,
                requestCode(alarm.id),
                Intent(context, MainActivity::class.java),
                PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
            )
            try {
                am.setAlarmClock(AlarmManager.AlarmClockInfo(triggerAt, showIntent), pi)
            } catch (_: SecurityException) {
                am.setAndAllowWhileIdle(AlarmManager.RTC_WAKEUP, triggerAt, pi)
            }
        } else {
            // Android 12+ requires SCHEDULE_EXACT_ALARM for both setAlarmClock and
            // setExactAndAllowWhileIdle; when withheld, setAndAllowWhileIdle is the only
            // safe non-throwing fallback (Doze may defer delivery by several minutes; M11).
            am.setAndAllowWhileIdle(AlarmManager.RTC_WAKEUP, triggerAt, pi)
        }
    }

    fun cancelOne(context: Context, alarmId: String) {
        val am = context.getSystemService(Context.ALARM_SERVICE) as AlarmManager
        val pi = PendingIntent.getBroadcast(
            context,
            requestCode(alarmId),
            userAlarmBaseIntent(context, alarmId),
            PendingIntent.FLAG_NO_CREATE or PendingIntent.FLAG_IMMUTABLE,
        )
        if (pi != null) {
            am.cancel(pi)
            pi.cancel()
        }
    }

    /**
     * Schedules a single one-shot proactive incoming call ("她主动来电") in an
     * isolated SharedPreferences bucket so user alarm syncs never clear it.
     */
    fun scheduleProactiveCall(
        context: Context,
        triggerAtMs: Long,
        title: String,
        message: String,
        source: String = "amadeus",
    ) {
        if (triggerAtMs <= System.currentTimeMillis() || message.isBlank()) {
            cancelProactiveCall(context)
            return
        }
        val cleanTitle = title.ifBlank { "牧瀬红莉栖" }
        val cleanSource = source.ifBlank { "amadeus" }
        val payload = JSONObject().apply {
            put("triggerAtMs", triggerAtMs)
            put("title", cleanTitle)
            put("message", message)
            put("source", cleanSource)
        }
        context.getSharedPreferences(PROACTIVE_PREFS, Context.MODE_PRIVATE)
            .edit()
            .putString(KEY_PROACTIVE_JSON, payload.toString())
            .apply()

        val am = context.getSystemService(Context.ALARM_SERVICE) as AlarmManager
        val intent = proactiveBaseIntent(context).apply {
            putExtra(IncomingCallActivity.EXTRA_ALARM_ID, PROACTIVE_ALARM_ID)
            putExtra(IncomingCallActivity.EXTRA_TITLE, cleanTitle)
            putExtra(IncomingCallActivity.EXTRA_MESSAGE, message)
            putExtra(IncomingCallActivity.EXTRA_SOURCE, cleanSource)
            putExtra(EXTRA_PROACTIVE, true)
        }
        val pi = PendingIntent.getBroadcast(
            context,
            PROACTIVE_REQUEST_CODE,
            intent,
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
        )
        val canExact = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
            am.canScheduleExactAlarms()
        } else {
            true
        }
        if (canExact) {
            val showIntent = PendingIntent.getActivity(
                context,
                PROACTIVE_REQUEST_CODE,
                Intent(context, MainActivity::class.java),
                PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
            )
            try {
                am.setAlarmClock(AlarmManager.AlarmClockInfo(triggerAtMs, showIntent), pi)
            } catch (_: SecurityException) {
                am.setAndAllowWhileIdle(AlarmManager.RTC_WAKEUP, triggerAtMs, pi)
            }
        } else {
            // Without SCHEDULE_EXACT_ALARM, Android 12+ rejects setExactAndAllowWhileIdle
            // as well; fall back to setAndAllowWhileIdle (may defer in Doze; UI guides user, M11).
            am.setAndAllowWhileIdle(AlarmManager.RTC_WAKEUP, triggerAtMs, pi)
        }
    }

    fun cancelProactiveCall(context: Context) {
        val am = context.getSystemService(Context.ALARM_SERVICE) as AlarmManager
        val pi = PendingIntent.getBroadcast(
            context,
            PROACTIVE_REQUEST_CODE,
            proactiveBaseIntent(context),
            PendingIntent.FLAG_NO_CREATE or PendingIntent.FLAG_IMMUTABLE,
        )
        if (pi != null) {
            am.cancel(pi)
            pi.cancel()
        }
        context.getSharedPreferences(PROACTIVE_PREFS, Context.MODE_PRIVATE)
            .edit()
            .remove(KEY_PROACTIVE_JSON)
            .apply()
    }

    fun rescheduleProactiveCall(context: Context) {
        val raw = context.getSharedPreferences(PROACTIVE_PREFS, Context.MODE_PRIVATE)
            .getString(KEY_PROACTIVE_JSON, null) ?: return
        runCatching {
            val o = JSONObject(raw)
            val triggerAtMs = o.optLong("triggerAtMs", 0L)
            val title = o.optString("title", "牧瀬红莉栖")
            val message = o.optString("message", "")
            val source = o.optString("source", "amadeus")
            if (triggerAtMs > System.currentTimeMillis() && message.isNotBlank()) {
                scheduleProactiveCall(context, triggerAtMs, title, message, source)
            } else {
                cancelProactiveCall(context)
            }
        }
    }

    fun showIncomingCallNotification(
        context: Context,
        alarmId: String,
        title: String,
        message: String,
        source: String,
        subject: String = "",
        projection: Map<*, *>? = null,
        appointment: Map<String, Any>? = null,
        fullScreen: Boolean = true,
    ) {
        if (Appointments.busy(context) || !context.getSystemService(NotificationManager::class.java).areNotificationsEnabled()) return
        ensureCallChannel(context)
        val entry = CallQuotes.create(context, notificationIdFor(alarmId), subject, message, projection, appointment) ?: return
        val cleanTitle = if (entry.subject.isEmpty()) "Amadeus" else plainCallText(title).ifBlank { "牧瀬红莉栖" }
        val cleanMessage = if (fullScreen) entry.text else "预约提醒，点按回到聊天"
        val cleanSource = source.ifBlank { "alarm" }

        val notifId = notificationIdFor(alarmId)
        val fullScreenIntent = Intent(context, IncomingCallActivity::class.java).apply {
            action = ACTION_INCOMING_CALL_UI
            data = Uri.parse("amadeus-incoming://call/${Uri.encode(entry.occurrenceId)}")
            addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_CLEAR_TOP)
            putExtra(IncomingCallActivity.EXTRA_ALARM_ID, alarmId)
            putExtra(IncomingCallActivity.EXTRA_TITLE, cleanTitle)
            putExtra("occurrenceId", entry.occurrenceId)
            putExtra(IncomingCallActivity.EXTRA_SOURCE, cleanSource)
            putExtra(IncomingCallActivity.EXTRA_NOTIFICATION_ID, notifId)
        }
        val fullScreenPi = PendingIntent.getActivity(
            context,
            (alarmId.hashCode() and 0x7fffffff) + 1000,
            fullScreenIntent,
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
        )

        val notifTitle = if (cleanTitle.contains("Amadeus", ignoreCase = true)) {
            cleanTitle
        } else {
            "Amadeus · $cleanTitle"
        }
        val notif = NotificationCompat.Builder(context, if (fullScreen) CHANNEL_CALL else CHANNEL_REMINDER)
            .setSmallIcon(R.drawable.ic_stat_amadeus)
            .setContentTitle(notifTitle)
            .setContentText(cleanMessage)
            .setPriority(if (fullScreen) NotificationCompat.PRIORITY_MAX else NotificationCompat.PRIORITY_DEFAULT)
            .setCategory(if (fullScreen) NotificationCompat.CATEGORY_CALL else NotificationCompat.CATEGORY_REMINDER)
            .setVisibility(NotificationCompat.VISIBILITY_PUBLIC)
            .setOngoing(fullScreen)
            .setOnlyAlertOnce(true)
            .apply { if (fullScreen) setFullScreenIntent(fullScreenPi, true) }
            .setTimeoutAfter((entry.expiresAt - System.currentTimeMillis()).coerceAtLeast(1L))
            .setContentIntent(PendingIntent.getActivity(context, notifId,
                Intent(Intent.ACTION_VIEW, Uri.parse("amadeus://chat"), context, MainActivity::class.java).apply {
                    if (appointment != null) {
                        putExtra("appointmentId", entry.occurrenceId)
                        putExtra(IncomingCallActivity.EXTRA_CALL_DISPATCH_ID, entry.actionId)
                    }
                },
                PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE))
            .build()

        val nm = context.getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
        try {
            nm.notify(notifId, notif)
        } catch (_: SecurityException) {
            Appointments.event(context, entry, "expired")
            CallQuotes.cancel(context, notifId)
        }
    }

    fun openExactAlarmSettings(context: Context) {
        val intent = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
            Intent(Settings.ACTION_REQUEST_SCHEDULE_EXACT_ALARM).apply {
                data = Uri.parse("package:${context.packageName}")
            }
        } else {
            Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS).apply {
                data = Uri.parse("package:${context.packageName}")
            }
        }
        intent.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
        runCatching { context.startActivity(intent) }
    }

    fun openFullScreenIntentSettings(context: Context) {
        val intent = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
            Intent(Settings.ACTION_MANAGE_APP_USE_FULL_SCREEN_INTENT).apply {
                data = Uri.parse("package:${context.packageName}")
            }
        } else {
            Intent(Settings.ACTION_APP_NOTIFICATION_SETTINGS).apply {
                putExtra(Settings.EXTRA_APP_PACKAGE, context.packageName)
            }
        }
        intent.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
        runCatching { context.startActivity(intent) }
    }

    fun ensureCallChannel(context: Context) {
        val nm = context.getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
        val ch = NotificationChannel(
            CHANNEL_CALL,
            "Amadeus 来电与闹钟",
            NotificationManager.IMPORTANCE_HIGH,
        ).apply {
            description = "锁屏全屏来电与定时提醒"
            enableVibration(true)
            setBypassDnd(false)
            lockscreenVisibility = android.app.Notification.VISIBILITY_PUBLIC
        }
        nm.createNotificationChannel(ch)
        nm.createNotificationChannel(NotificationChannel(CHANNEL_REMINDER, "Amadeus 预约提醒", NotificationManager.IMPORTANCE_DEFAULT))
    }

    private fun userAlarmBaseIntent(context: Context, alarmId: String): Intent =
        Intent(context, AlarmReceiver::class.java).apply {
            action = ACTION_USER_ALARM
            data = Uri.parse("amadeus-alarm://user/${Uri.encode(alarmId)}")
        }

    private fun proactiveBaseIntent(context: Context): Intent =
        Intent(context, AlarmReceiver::class.java).apply {
            action = ACTION_PROACTIVE_CALL
            data = Uri.parse("amadeus-alarm://proactive")
        }

    private fun buildBroadcastPendingIntent(context: Context, alarm: AlarmRecord, triggerAt: Long): PendingIntent {
        val intent = userAlarmBaseIntent(context, alarm.id).apply {
            putExtra(IncomingCallActivity.EXTRA_ALARM_ID, alarm.id)
            putExtra(IncomingCallActivity.EXTRA_MESSAGE, alarm.message)
            putExtra(IncomingCallActivity.EXTRA_SOURCE, "alarm")
            putExtra("triggerAt", triggerAt)
            putExtra("subject", alarm.subject)
            putExtra("repeatDays", alarm.repeatDays)
            putExtra("hour", alarm.hour)
            putExtra("minute", alarm.minute)
        }
        return PendingIntent.getBroadcast(
            context,
            requestCode(alarm.id),
            intent,
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
        )
    }

    private fun computeNextTriggerMillis(alarm: AlarmRecord): Long? {
        val now = Calendar.getInstance()
        val days = alarm.repeatDays
            .split(",")
            .mapNotNull { it.trim().toIntOrNull() }
            .filter { it in 1..7 }
            .toSet()

        if (days.isEmpty()) {
            val c = Calendar.getInstance().apply {
                set(Calendar.HOUR_OF_DAY, alarm.hour)
                set(Calendar.MINUTE, alarm.minute)
                set(Calendar.SECOND, 0)
                set(Calendar.MILLISECOND, 0)
            }
            if (!c.after(now)) c.add(Calendar.DAY_OF_YEAR, 1)
            return c.timeInMillis
        }

        for (offset in 0..7) {
            val c = Calendar.getInstance().apply {
                add(Calendar.DAY_OF_YEAR, offset)
                set(Calendar.HOUR_OF_DAY, alarm.hour)
                set(Calendar.MINUTE, alarm.minute)
                set(Calendar.SECOND, 0)
                set(Calendar.MILLISECOND, 0)
            }
            if (!c.after(now)) continue
            // Calendar: SUNDAY=1, MONDAY=2..SATURDAY=7 -> ISO 1=Mon..7=Sun
            val calDow = c.get(Calendar.DAY_OF_WEEK)
            val isoDow = if (calDow == Calendar.SUNDAY) 7 else calDow - 1
            if (isoDow in days) {
                return c.timeInMillis
            }
        }
        return null
    }

    private fun requestCode(id: String): Int = id.hashCode() and 0x7fffffff

    fun loadAll(context: Context): List<AlarmRecord> {
        val raw = context.getSharedPreferences(PREFS, Context.MODE_PRIVATE)
            .getString(KEY_JSON, null) ?: return emptyList()
        return runCatching {
            val arr = JSONArray(raw)
            buildList {
                for (i in 0 until arr.length()) {
                    val o = arr.getJSONObject(i)
                    add(
                        AlarmRecord(
                            id = o.optString("id"),
                            hour = o.optInt("hour", 7),
                            minute = o.optInt("minute", 0),
                            repeatDays = o.optString("repeatDays"),
                            message = o.optString("message", "到点了。"),
                            enabled = o.optBoolean("enabled", true),
                            subject = o.optString("subject"),
                        ),
                    )
                }
            }
        }.getOrDefault(emptyList())
    }

    private fun saveAll(context: Context, list: List<AlarmRecord>) {
        val arr = JSONArray()
        for (a in list) {
            arr.put(
                JSONObject().apply {
                    put("id", a.id)
                    put("hour", a.hour)
                    put("minute", a.minute)
                    put("repeatDays", a.repeatDays)
                    put("message", a.message)
                    put("enabled", a.enabled)
                    put("subject", a.subject)
                },
            )
        }
        context.getSharedPreferences(PREFS, Context.MODE_PRIVATE)
            .edit()
            .putString(KEY_JSON, arr.toString())
            .apply()
    }
}

class AlarmReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        val alarmId = intent.getStringExtra(IncomingCallActivity.EXTRA_ALARM_ID).orEmpty()
        val title = intent.getStringExtra(IncomingCallActivity.EXTRA_TITLE).orEmpty()
        val message = intent.getStringExtra(IncomingCallActivity.EXTRA_MESSAGE).orEmpty().ifBlank { "到点了。" }
        val source = intent.getStringExtra(IncomingCallActivity.EXTRA_SOURCE).orEmpty().ifBlank { "alarm" }
        val repeatDays = intent.getStringExtra("repeatDays").orEmpty()
        val proactive = intent.getBooleanExtra(AlarmScheduler.EXTRA_PROACTIVE, false)

        val subject = intent.getStringExtra("subject").orEmpty()
        val triggerAt = intent.getLongExtra("triggerAt", 0L)
        if (Appointments.receive(context, alarmId, triggerAt)) return
        if (!proactive && AlarmScheduler.loadAll(context).none {
                it.enabled && it.id == alarmId && it.subject == subject && it.message == message
            }) return
        if (proactive) {
            // Old releases may have left an unbudgeted backup alarm.
            AlarmScheduler.cancelProactiveCall(context)
            return
        }
        val prefs = context.getSharedPreferences("alarm_deliveries_v1", Context.MODE_PRIVATE)
        if (triggerAt <= prefs.getLong(alarmId, 0L) || !prefs.edit().putLong(alarmId, triggerAt).commit()) return
        if (repeatDays.isNotBlank() && alarmId.isNotBlank()) {
            // Reschedule repeating alarms immediately.
            AlarmScheduler.scheduleOne(
                context,
                AlarmRecord(
                    id = alarmId,
                    hour = intent.getIntExtra("hour", 7),
                    minute = intent.getIntExtra("minute", 0),
                    repeatDays = repeatDays,
                    message = message,
                    enabled = true,
                    subject = subject,
                ),
            )
        }

        AlarmScheduler.showIncomingCallNotification(context, alarmId, title, message, source, subject)
    }
}

class BootReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        AlarmScheduler.rescheduleAll(context)
        AlarmScheduler.cancelProactiveCall(context)
        Appointments.reboot(context)
    }
}
