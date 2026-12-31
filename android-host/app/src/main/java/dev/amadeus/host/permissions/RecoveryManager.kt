package dev.amadeus.host.permissions

object RecoveryManager {
    fun next(probe: ProbeResult, foreground: Boolean, userDisabled: Boolean): Route = when {
        userDisabled || probe.systemStatus == SystemStatus.UNAVAILABLE -> Route.NONE
        probe.systemStatus == SystemStatus.READY -> Route.NONE
        !foreground -> Route.WAIT
        else -> probe.route
    }

    fun hint(route: Route): String = when (route) {
        Route.WAIT -> "返回应用后复查"
        Route.RETRY -> "暂时无法核对，请重试"
        Route.MANUAL -> "请在系统设置中核对"
        Route.APP_INFO, Route.SPECIAL_SETTINGS -> "去设置，返回后重新检查"
        Route.REQUEST -> "仅在本次任务需要时申请"
        Route.NONE -> ""
    }
}
