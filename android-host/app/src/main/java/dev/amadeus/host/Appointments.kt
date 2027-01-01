package dev.amadeus.host

import android.app.NotificationManager
import android.content.Context
import android.media.AudioManager
import org.json.JSONObject
import java.util.UUID

// All calls run on the host main thread. Stable opaque profile keys scope only
// the schedule. A fresh CallQuotes binding is still required for any quote.
internal fun appointmentDue(state: String, due: Long, broadcast: Long, now: Long, busy: Boolean): String {
    if (state != "scheduled" || due != broadcast) return "ignore"
    val late = now - due
    return if (busy || late !in 0L until 300_000L) "expired" else "posted"
}

internal fun canConsumeAppointment(state: String, consumed: Boolean, accepted: Long, now: Long): Boolean =
    state == "accepted" && !consumed && now - accepted in 0L until 60_000L

internal fun appointmentClickAllowed(state: String, owner: String, current: String, action: String,
    supplied: String, posted: Long, now: Long): Boolean =
    state in listOf("posted", "shown") && current.isNotBlank() && owner == current &&
        action.isNotBlank() && action == supplied && now - posted in 0L until 60_000L

internal object Appointments {
    private const val PREFIX = "appointment:"
    private fun store(c: Context) = c.getSharedPreferences("appointments_v1", Context.MODE_PRIVATE)
    private fun read(c: Context, id: String) = store(c).getString(PREFIX + id, null)?.let { JSONObject(it) }
    private fun save(c: Context, row: JSONObject): Boolean =
        store(c).edit().putString(PREFIX + row.getString("occurrenceId"), row.toString()).commit()

    private fun rows(c: Context) = store(c).all.filterKeys { it.startsWith(PREFIX) }
        .values.mapNotNull { runCatching { JSONObject(it as String) }.getOrNull() }

    private val ids = listOf("occurrenceId", "invitationId", "actionId")
    private fun fields(row: JSONObject) =
        (ids + listOf("triggerAt", "zone", "method", "state")).associateWith { row.get(it) }

    private fun transition(c: Context, row: JSONObject, state: String): Boolean {
        row.put("state", state).put(state, System.currentTimeMillis())
        return save(c, row)
    }

    fun bind(c: Context, profile: String, until: Long) {
        store(c).edit().putString("profile", profile).putLong("until", until).commit()
    }

    private fun profile(c: Context): String {
        val prefs = store(c)
        return if (prefs.getLong("until", 0) > System.currentTimeMillis()) prefs.getString("profile", "").orEmpty() else ""
    }

    fun busy(c: Context): Boolean {
        val app = c.applicationContext as? AmadeusApp
        return c.getSystemService(NotificationManager::class.java).currentInterruptionFilter != NotificationManager.INTERRUPTION_FILTER_ALL ||
            c.getSystemService(AudioManager::class.java).mode != AudioManager.MODE_NORMAL ||
            app?.pipInCall == true || app?.requests?.inProgress == true ||
            AudioBackgroundService.isCapturing() || ScreenProjectionService.isSessionActive() || ScreenCaptureManager.contactBusy() ||
            store(c).getBoolean("busy", false)
    }

    fun setBusy(c: Context, value: Boolean) {
        store(c).edit().putBoolean("busy", value).commit()
    }

    fun liveNotifications(c: Context): Set<Int> {
        val owner = profile(c)
        if (owner.isBlank()) return emptySet()
        return rows(c).filter { it.optString("owner") == owner && it.optString("state") in listOf("posted", "shown") &&
            System.currentTimeMillis() - it.optLong("posted") in 0L until 60_000L }
            .map { AlarmScheduler.notificationIdFor(PREFIX + it.getString("occurrenceId")) }.toSet()
    }

    fun list(c: Context): List<Map<String, Any>> {
        val owner = profile(c)
        val now = System.currentTimeMillis()
        val visible = rows(c).filter { owner.isNotBlank() && it.optString("owner") == owner }.map {
            when (it.optString("state")) {
                "scheduled" -> if (it.getLong("triggerAt") + 300_000 <= now) transition(c, it, "expired")
                "posted", "shown" -> if (it.optLong("posted") + 60_000 <= now)
                    transition(c, it, if (it.optBoolean("notificationOnly")) "expired" else "missed")
            }
            fields(it)
        }.sortedByDescending { (it["triggerAt"] as Number).toLong() }
        val (live, history) = visible.partition { it["state"] in listOf("scheduled", "posted", "shown") ||
            it["state"] == "accepted" && (it["triggerAt"] as Number).toLong() + 420_000 > now }
        // Bound historical replies. Old occurrences cannot be booked again in the past.
        if (history.size > 64) {
            val edit = store(c).edit()
            history.drop(64).filter { (it["triggerAt"] as Number).toLong() < now - 8 * 86_400_000L }
                .forEach { edit.remove(PREFIX + it["occurrenceId"]) }
            edit.apply()
        }
        return live + history.take(64)
    }

    fun sync(c: Context, a: Map<*, *>): Boolean {
        val owner = profile(c)
        if (owner.isBlank() || ids.any { key -> runCatching { UUID.fromString(a[key] as String) }.isFailure }) return false
        val id = a["occurrenceId"] as String
        val existing = read(c, id)
        if (existing != null && (existing.optString("owner") != owner || ids.any { existing.optString(it) != a[it] })) return false
        when (a["op"]) {
            "book" -> {
                val at = (a["triggerAt"] as? Number)?.toLong() ?: return false
                if (existing != null) return existing.optLong("triggerAt") == at && existing.optString("state") == "scheduled" &&
                    existing.optString("method") == a["method"] && existing.optString("zone") == a["zone"]
                if (at <= System.currentTimeMillis() || a["method"] !in listOf("call", "notification")) return false
                val row = JSONObject().put("owner", owner).put("triggerAt", at).put("zone", a["zone"]).put("method", a["method"])
                for (key in ids) row.put(key, a[key])
                if (!transition(c, row, "scheduled")) return false
                return runCatching { schedule(c, row) }.onFailure { transition(c, row, "failed") }.isSuccess
            }
            "cancel" -> {
                if (existing == null || existing.optString("state") !in listOf("scheduled", "posted", "shown", "accepted", "cancelled") || !transition(c, existing, "cancelled")) return false
                AlarmScheduler.cancelOne(c, PREFIX + id)
                val notification = AlarmScheduler.notificationIdFor(PREFIX + id)
                CallQuotes.cancel(c, notification)
                c.getSystemService(NotificationManager::class.java).cancel(notification)
                return true
            }
            "connected" -> return existing != null && existing.optString("state") == "accepted" &&
                existing.optBoolean("consumed") && System.currentTimeMillis() - existing.optLong("accepted") in 0L until 60_000L &&
                transition(c, existing, "connected")
        }
        return false
    }

    private fun schedule(c: Context, row: JSONObject) {
        val id = row.getString("occurrenceId")
        AlarmScheduler.scheduleOne(c, AlarmRecord(PREFIX + id, 0, 0, "", "预约提醒", true), row.getLong("triggerAt"))
    }

    fun reboot(c: Context) {
        for (r in rows(c)) if (r.optString("state") == "scheduled") {
            if (r.getLong("triggerAt") > System.currentTimeMillis()) {
                runCatching { schedule(c, r) }.onFailure { transition(c, r, "failed") }
            } else transition(c, r, "expired")
        }
    }

    fun receive(c: Context, alarmId: String, triggerAt: Long): Boolean {
        if (!alarmId.startsWith(PREFIX)) return false
        val r = read(c, alarmId.removePrefix(PREFIX)) ?: return true
        val result = appointmentDue(r.optString("state"), r.getLong("triggerAt"), triggerAt, System.currentTimeMillis(),
            profile(c) != r.optString("owner") || busy(c) ||
                !c.getSystemService(NotificationManager::class.java).areNotificationsEnabled())
        if (result == "ignore") return true
        if (result == "expired") { transition(c, r, "expired"); return true }
        // Commit before crossing into NotificationManager. A replay cannot ring again.
        if (!transition(c, r, "posted")) return true
        val call = r.optString("method") == "call" && AlarmScheduler.capabilitiesMap(c)["fullScreenIntent"] == true
        // A downgraded call is now a normal notification. Preserve the
        // requested method for the list while settling it as a notification.
        if (!call) save(c, r.put("notificationOnly", true))
        AlarmScheduler.showIncomingCallNotification(c, alarmId, "Amadeus", "预约提醒", "alarm",
            appointment = fields(r), fullScreen = call)
        return true
    }

    fun event(c: Context, entry: CallQuotes.Entry, state: String): Boolean {
        val row = read(c, entry.occurrenceId) ?: return true
        if (row.optString("actionId") != entry.actionId || row.optString("invitationId") != entry.invitationId ||
            row.optString("state") !in listOf("posted", "shown") || row.optString("state") == state) return false
        if (state in listOf("shown", "accepted") && (row.optString("owner") != profile(c) ||
                System.currentTimeMillis() - row.optLong("posted") !in 0L until 60_000L)) return false
        return transition(c, row, if (state == "missed" && row.optBoolean("notificationOnly")) "expired" else state)
    }

    // The public chat URL alone never accepts a call. Verify the immutable
    // notification action against the private row, including after process loss.
    fun openNotification(c: Context, id: String, action: String): Boolean {
        val row = read(c, id) ?: return false
        if (!appointmentClickAllowed(row.optString("state"), row.optString("owner"), profile(c),
                row.optString("actionId"), action, row.optLong("posted"), System.currentTimeMillis())) return false
        if (!row.has("shown")) row.put("shown", System.currentTimeMillis())
        if (!transition(c, row, "accepted")) return false
        val notification = AlarmScheduler.notificationIdFor(PREFIX + id)
        CallQuotes.cancel(c, notification)
        c.getSystemService(NotificationManager::class.java).cancel(notification)
        return true
    }

    fun consumePending(c: Context): Map<String, Any> {
        val owner = profile(c)
        for (row in rows(c)) {
            if (owner.isBlank() || row.optString("owner") != owner || row.optString("state") != "accepted" ||
                row.optBoolean("consumed")) continue
            val expires = row.getLong("accepted") + 60_000
            if (!canConsumeAppointment(row.getString("state"), row.optBoolean("consumed"), row.getLong("accepted"), System.currentTimeMillis())) {
                transition(c, row, "expired")
                continue
            }
            if (save(c, row.put("consumed", true))) return fields(row) + mapOf(
                "pending" to true, "source" to "alarm", "local" to true, "answered" to true, "expiresAt" to expires)
        }
        return mapOf("pending" to false)
    }
}
