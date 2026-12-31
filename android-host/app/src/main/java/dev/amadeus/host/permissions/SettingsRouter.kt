package dev.amadeus.host.permissions

import android.app.Activity
import android.content.Intent
import android.net.Uri
import android.os.Build
import android.provider.Settings
import dev.amadeus.host.OemSettingsHelper

object SettingsRouter {
    fun open(activity: Activity, key: String): Boolean {
        val pkg = Uri.fromParts("package", activity.packageName, null)
        fun launch(intent: Intent): Boolean = runCatching {
            if (intent.resolveActivity(activity.packageManager) == null) return false
            activity.startActivity(intent)
            true
        }.getOrDefault(false)
        val opened = runCatching {
            when (key) {
                "overlay" -> OemSettingsHelper.openOverlaySettings(activity)
                "usage" -> OemSettingsHelper.openUsageAccessSettings(activity)
                "notification.post", "notification.channel" -> launch(
                    Intent(Settings.ACTION_APP_NOTIFICATION_SETTINGS).putExtra(Settings.EXTRA_APP_PACKAGE, activity.packageName)
                )
                "alarm.exact" -> Build.VERSION.SDK_INT >= 31 && launch(Intent(Settings.ACTION_REQUEST_SCHEDULE_EXACT_ALARM, pkg))
                "alarm.fullScreen" -> Build.VERSION.SDK_INT >= 34 && launch(Intent(Settings.ACTION_MANAGE_APP_USE_FULL_SCREEN_INTENT, pkg))
                "battery.exempt" -> launch(Intent(Settings.ACTION_IGNORE_BATTERY_OPTIMIZATION_SETTINGS))
                "mic", "camera", "location" -> false
                else -> return false
            }
        }.getOrDefault(false)
        return opened || launch(Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, pkg))
    }
}
