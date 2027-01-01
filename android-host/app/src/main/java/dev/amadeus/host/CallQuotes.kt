package dev.amadeus.host

import android.app.NotificationManager
import android.content.Context
import android.os.Handler
import android.os.Looper
import java.util.UUID

// Main-thread only. Never reconstitute a live invitation from an Intent.
// Process loss and account transitions invalidate all action IDs.
internal object CallQuotes {
    data class Entry(
        val subject: String, val occurrenceId: String, val invitationId: String, val actionId: String,
        val revision: Long, val bindingRevision: Long, val text: String, val expiresAt: Long, val notificationId: Int,
    )

    private val active = mutableMapOf<Int, Entry>()
    private var subject = ""
    private var revision = 0L
    private var bindingRevision = 0L
    private var alarmSequence = 0L
    private var until = 0L
    private var redacted = true
    private val main = Handler(Looper.getMainLooper())
    var changed: (() -> Unit)? = null
    var ended: ((Entry, Boolean) -> Unit)? = null
    var started: ((Entry) -> Unit)? = null
    var shown: ((Entry) -> Unit)? = null

    fun owns(owner: String): Boolean = owner.isNotBlank() && owner == subject && until > System.currentTimeMillis()

    fun alarmText(owner: String, message: String): String =
        if (owns(owner) && !redacted) plainCallText(message) else "有一通来电"

    fun sync(context: Context, data: Map<*, *>) {
        val next = (data["revision"] as? Number)?.toLong() ?: return
        if (next <= revision) return
        revision = next
        bindingRevision = next
        subject = data["subject"] as? String ?: ""
        Appointments.bind(context, data["profile"] as? String ?: "", (data["expiresAt"] as? Number)?.toLong() ?: 0)
        redacted = data["redacted"] != false
        until = (data["expiresAt"] as? Number)?.toLong() ?: 0
        // Same-profile local appointments have neutral copy and independent IDs.
        // A subtitle clear must not dismiss a ringing appointment.
        val keep = Appointments.liveNotifications(context)
        active.values.toList().filterNot { it.notificationId in keep }.forEach { finish(context, it, false) }
        val nm = context.getSystemService(NotificationManager::class.java)
        nm.activeNotifications.filter { it.notification.channelId == AlarmScheduler.CHANNEL_CALL || it.notification.channelId == AlarmScheduler.CHANNEL_REMINDER }
            .filterNot { it.id in keep }.forEach { nm.cancel(it.id) }
    }

    fun create(context: Context, id: Int, owner: String, message: String, projection: Map<*, *>?, appointment: Map<String, Any>? = null): Entry? {
        val now = System.currentTimeMillis()
        val current = subject.isNotBlank() && subject == owner && now < until
        val remoteRevision = (projection?.get("revision") as? Number)?.toLong()
        if (projection != null && (!current || remoteRevision == null || remoteRevision <= revision ||
                listOf("occurrenceId", "invitationId", "actionId").any { (projection[it] as? String).isNullOrBlank() } ||
                (projection["expiresAt"] as? Number)?.toLong()?.let { it > now } != true)) return null
        if (remoteRevision != null) revision = remoteRevision
        val occurrence = appointment?.get("occurrenceId") as? String ?: projection?.get("occurrenceId")?.toString()?.ifBlank { null } ?: UUID.randomUUID().toString()
        val expiry = if (current) minOf(until, now + 60_000, (projection?.get("expiresAt") as? Number)?.toLong() ?: Long.MAX_VALUE) else now + 60_000
        if (expiry <= now) return null
        val line = if (current && !redacted) plainCallText(projection?.get("text") as? String ?: message) else ""
        val entry = Entry(if (current) subject else "", occurrence,
            appointment?.get("invitationId") as? String ?: projection?.get("invitationId") as? String ?: UUID.randomUUID().toString(),
            appointment?.get("actionId") as? String ?: projection?.get("actionId") as? String ?: UUID.randomUUID().toString(),
            remoteRevision ?: ++alarmSequence, bindingRevision, line.ifBlank { "有一通来电" }, expiry, id)
        active[id]?.let { finish(context, it, false) }
        active[id] = entry
        if (current && projection == null) started?.invoke(entry)
        main.postDelayed({ finish(context, entry, false) }, expiry - now)
        return entry
    }

    fun current(id: Int, occurrence: String): Entry? = active[id]?.takeIf {
        it.occurrenceId == occurrence && (it.subject.isEmpty() || it.subject == subject) &&
            it.expiresAt > System.currentTimeMillis()
    }

    fun finish(context: Context, entry: Entry, answer: Boolean): Boolean {
        if (active[entry.notificationId] != entry) return false
        if (answer && current(entry.notificationId, entry.occurrenceId) != entry) return false
        if (answer && !Appointments.event(context, entry, "accepted")) return false
        active.remove(entry.notificationId)
        if (!answer) Appointments.event(context, entry, "missed")
        context.getSystemService(NotificationManager::class.java).cancel(entry.notificationId)
        ended?.invoke(entry, answer)
        changed?.invoke()
        return true
    }

    fun cancel(context: Context, id: Int) {
        active[id]?.let { finish(context, it, false) }
    }
}
