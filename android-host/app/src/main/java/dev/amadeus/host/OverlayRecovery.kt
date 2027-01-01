package dev.amadeus.host

/** Process-local task state. Only cooldown timestamps survive process death. */
internal class OverlayRecovery(
    private val now: () -> Long,
    private val lastHelp: (String) -> Long?,
    private val rememberHelp: (String, Long) -> Unit,
) {
    enum class Failure(val message: String, val route: String) {
        PERMISSION("未获悬浮窗权限，请核对设置后重试", "overlay"),
        REMOVED("系统已停止悬浮窗，可检查后台限制", "oem.autostart"),
        WINDOW("系统未能显示悬浮窗，可检查后台弹出限制", "oem.backgroundActivity"),
        NOTIFICATION("恢复通知不可用，已隐藏悬浮窗", "notification.overlay"),
        UNAVAILABLE("当前设备暂不支持系统悬浮窗", ""),
    }

    var epoch = 0L
        private set
    var failure: Failure? = null
        private set
    var passive = false
        private set

    private var awaitingFrame = false
    private var expires = 0L

    fun opening(next: Long): Boolean {
        if (next <= epoch || !update(next)) return false
        awaitingFrame = true
        return true
    }

    fun present(next: Long, passive: Boolean, elapsed: Long): Boolean {
        if (next == epoch && !awaitingFrame) return false
        if (!update(next)) return false
        this.passive = passive
        if (passive) expires = elapsed + PASSIVE_MS
        return true
    }

    fun remaining(elapsed: Long) = if (passive) (expires - elapsed).coerceIn(0L, PASSIVE_MS) else 0L

    fun update(next: Long, failure: Failure? = null): Boolean {
        if (next <= 0 || next < epoch) return false
        epoch = next
        this.failure = failure
        awaitingFrame = false
        passive = false
        expires = 0
        return true
    }

    fun canHelp(reason: Failure): Boolean {
        if (reason != failure || reason.route.isEmpty()) return false
        val last = lastHelp(reason.name) ?: return true
        return now() - last >= WEEK_MS
    }

    fun helpClicked(task: Long, reason: Failure, open: (String) -> Boolean): Boolean {
        if (task != epoch || !canHelp(reason)) return false
        rememberHelp(reason.name, now())
        return open(reason.route)
    }

    companion object {
        const val PASSIVE_MS = 30_000L
        const val WEEK_MS = 7 * 24 * 60 * 60 * 1000L

        fun reason(code: String?) = when (code) {
            "revoked", "denied" -> Failure.PERMISSION
            "removed" -> Failure.REMOVED
            "notification" -> Failure.NOTIFICATION
            "unavailable" -> Failure.UNAVAILABLE
            else -> Failure.WINDOW
        }
    }
}
