package dev.amadeus.host.permissions

import android.app.Activity
import android.content.pm.PackageManager
import android.os.Handler
import android.os.Looper
import android.os.SystemClock

// Serialized on the main looper. A shared OS answer never authorizes a
// business action. The broker keeps a separate continuation for each task.
class SystemRequestQueue(
    private val probe: PermissionProbe,
    private val visible: () -> Activity?,
) {
    private class Turn(val key: String, val settings: Boolean) {
        val replies = mutableListOf<Pair<String, (ProbeResult, Boolean) -> Unit>>()
        var deadline = SystemClock.elapsedRealtime() + 60_000
        var code = 0
        var opened = false
        var left = false
    }

    private val main = Handler(Looper.getMainLooper())
    private val waiting = mutableListOf<Turn>()
    private val seen = linkedSetOf<String>()
    private var active: Turn? = null
    val inProgress get() = active != null
    private var serial = 0x5100

    fun submit(key: String, id: String, settings: Boolean, reply: (ProbeResult, Boolean) -> Unit) {
        val identity = "$key/$id"
        if (id.isBlank() || id.length > 128 || key.isBlank()) {
            reply(read(key).copy(reason = Reason.REQUEST_FAILED), false)
            return
        }
        val shared = active?.takeIf { it.key == key } ?: waiting.find { it.key == key }
        if (shared != null) {
            seen.add(identity)
            shared.replies.add(identity to reply)
            return
        }
        if (!seen.add(identity)) {
            reply(read(key), false)
            return
        }
        if (seen.size > 512) seen.remove(seen.first())
        val turn = Turn(key, settings)
        turn.replies.add(identity to reply)
        waiting.add(turn)
        main.postDelayed({ if (turn in waiting) finish(turn, Reason.NO_TURN) }, 60_000)
        pump()
    }

    fun cancel(key: String, id: String) {
        val identity = "$key/$id"
        seen.add(identity)
        if (seen.size > 512) seen.remove(seen.first())
        val turn = (waiting + listOfNotNull(active)).find { t -> t.replies.any { it.first == identity } } ?: return
        val detached = turn.replies.filter { it.first == identity }
        turn.replies.removeAll(detached.toSet())
        // Android owns an already visible dialog. Keep its turn until the
        // callback, but never reopen it or deliver a grant to a detached task.
        if (turn.replies.isEmpty()) waiting.remove(turn)
        val result = read(key).copy(reason = Reason.REVOKED)
        detached.forEach { it.second(result, false) }
    }

    fun foregroundChanged() {
        probe.dirty()
        val t = active
        if (visible() == null) {
            t?.left = true
            return
        }
        if (t != null && t.opened && t.left) finish(t)
        pump()
    }

    private fun read(key: String) = probe.snapshot(setOf(key)).single()

    private fun pump() {
        val activity = visible() ?: return
        if (active != null) return
        val t = waiting.removeFirstOrNull() ?: return
        active = t
        if (SystemClock.elapsedRealtime() >= t.deadline) return finish(t, Reason.NO_TURN)
        val state = read(t.key)
        val route = RecoveryManager.next(state, true, false)
        t.deadline = SystemClock.elapsedRealtime() + 120_000
        main.postDelayed({ if (active === t) finish(t, Reason.TIMEOUT) }, 120_000)
        when {
            state.systemStatus == SystemStatus.READY -> finish(t)
            t.settings && route in setOf(Route.APP_INFO, Route.SPECIAL_SETTINGS) -> {
                t.opened = SettingsRouter.open(activity, t.key)
                if (!t.opened) finish(t, Reason.REQUEST_FAILED)
                else pollSettings(t)
            }
            !t.settings && route == Route.REQUEST -> {
                val permission = probe.runtime(t.key) ?: return finish(t, Reason.REQUEST_FAILED)
                t.code = serial++
                runCatching {
                    activity.requestPermissions(arrayOf(permission), t.code)
                    probe.markAsked(t.key)
                }.onFailure { finish(t, Reason.REQUEST_FAILED) }
            }
            else -> finish(t, Reason.REQUEST_FAILED)
        }
    }

    private fun pollSettings(t: Turn) {
        main.postDelayed({
            if (active !== t || visible() == null) return@postDelayed
            if (read(t.key).systemStatus == SystemStatus.READY) finish(t) else pollSettings(t)
        }, 500)
    }

    fun result(code: Int, grants: IntArray) {
        probe.dirty()
        val t = active?.takeIf { it.code == code && code != 0 } ?: return
        val granted = grants.firstOrNull() == PackageManager.PERMISSION_GRANTED
        fun recheck(left: Int) {
            if (active !== t) return
            if (granted && read(t.key).state != Grant.GRANTED && left > 0) {
                main.postDelayed({ recheck(left - 1) }, 500)
            } else finish(t, if (granted) null else Reason.OS_DENIED)
        }
        recheck(10)
    }

    private fun finish(t: Turn, failure: Reason? = null) {
        if (active === t) active = null else if (!waiting.remove(t)) return
        val reason = if (SystemClock.elapsedRealtime() >= t.deadline && failure != Reason.NO_TURN) Reason.TIMEOUT else failure
        val result = read(t.key)
        t.replies.forEach { it.second(if (reason == null) result else result.copy(reason = reason), t.opened) }
        probe.dirty()
        main.post { pump() }
    }
}
