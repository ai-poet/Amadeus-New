package dev.amadeus.host.permissions

import android.content.Context
import android.os.BatteryManager
import android.os.Build
import android.os.StatFs

object DeviceSummary {
    fun read(context: Context, fields: List<*>): Map<String, Any> = buildMap {
        val battery by lazy { context.getSystemService(BatteryManager::class.java) }
        for (field in fields) {
            val key = field as? String ?: continue
            val value: Any? = runCatching {
                when (key) {
                    "platform" -> "android"
                    "osMajor" -> Build.VERSION.RELEASE.substringBefore('.').toIntOrNull()
                    "batteryPct" -> battery?.getIntProperty(BatteryManager.BATTERY_PROPERTY_CAPACITY)?.takeIf { it in 0..100 }
                    "charging" -> when (battery?.getIntProperty(BatteryManager.BATTERY_PROPERTY_STATUS)) {
                        BatteryManager.BATTERY_STATUS_CHARGING, BatteryManager.BATTERY_STATUS_FULL -> true
                        BatteryManager.BATTERY_STATUS_DISCHARGING, BatteryManager.BATTERY_STATUS_NOT_CHARGING -> false
                        else -> null
                    }
                    "freeBytes" -> StatFs(context.dataDir.path).availableBytes.toString()
                    else -> null
                }
            }.getOrNull()
            if (value != null) put(key, value)
        }
    }
}
