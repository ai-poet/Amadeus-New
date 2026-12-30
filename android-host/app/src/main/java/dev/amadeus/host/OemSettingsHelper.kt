package dev.amadeus.host

import android.annotation.SuppressLint
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import android.provider.Settings

/**
 * Normalizes Chinese & global Android OEM profiles (Xiaomi/MIUI/HyperOS, Huawei, Honor,
 * OPPO/Realme, OnePlus, vivo/iQOO, Meizu, Samsung) and opens vendor battery/autostart
 * and background-popup permission settings with safe fallbacks.
 */
object OemSettingsHelper {

    fun normalizedVendor(): String {
        val m = "${Build.MANUFACTURER} ${Build.BRAND}".lowercase()
        return when {
            m.contains("xiaomi") || m.contains("redmi") || m.contains("poco") -> "xiaomi"
            m.contains("honor") -> "honor"
            m.contains("huawei") -> "huawei"
            m.contains("oneplus") -> "oneplus"
            m.contains("oppo") || m.contains("realme") -> "oppo"
            m.contains("vivo") || m.contains("iqoo") -> "vivo"
            m.contains("meizu") -> "meizu"
            m.contains("samsung") -> "samsung"
            else -> "other"
        }
    }

    fun profileMap(context: Context): Map<String, Any> {
        val vendor = normalizedVendor()
        val hasAutostart = autostartIntents(context, vendor).any { canResolve(context, it) }
        val hasPopup = popupIntents(context, vendor).any { canResolve(context, it) }
        return mapOf(
            "vendor" to vendor,
            "hasAutostartPage" to hasAutostart,
            "hasPopupPage" to hasPopup,
        )
    }

    @SuppressLint("BatteryLife")
    fun requestBatteryOptimizationExemption(context: Context) {
        val intent = Intent(Settings.ACTION_REQUEST_IGNORE_BATTERY_OPTIMIZATIONS).apply {
            data = Uri.parse("package:${context.packageName}")
            addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
        }
        if (!tryStart(context, intent)) {
            openAppDetails(context)
        }
    }

    fun openManufacturerBatterySettings(context: Context) {
        for (intent in autostartIntents(context, normalizedVendor())) {
            if (tryStart(context, intent)) return
        }
        openAppDetails(context)
    }

    fun openBackgroundPopupSettings(context: Context) {
        for (intent in popupIntents(context, normalizedVendor())) {
            if (tryStart(context, intent)) return
        }
        openAppDetails(context)
    }

    /**
     * Opens the floating-window / SYSTEM_ALERT_WINDOW grant page.
     * Prefers Android's standard package-targeted ACTION_MANAGE_OVERLAY_PERMISSION
     * by default (L3) so Settings.canDrawOverlays matches the toggled switch directly,
     * falling back to OEM permission editors and app details. Pass [preferSystem]=false
     * to try OEM popup editors first.
     */
    fun openOverlaySettings(context: Context, preferSystem: Boolean = true): Boolean {
        val systemOverlay = Intent(
            Settings.ACTION_MANAGE_OVERLAY_PERMISSION,
            Uri.parse("package:${context.packageName}"),
        ).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)

        if (preferSystem && tryStart(context, systemOverlay)) {
            return true
        }
        for (intent in popupIntents(context, normalizedVendor())) {
            if (tryStart(context, intent)) return true
        }
        if (!preferSystem && tryStart(context, systemOverlay)) {
            return true
        }
        return openAppDetails(context)
    }

    /**
     * Opens Android's Usage Access settings page (PACKAGE_USAGE_STATS) for L0
     * short-video duration awareness. Tries package-targeted intent first (API 29+),
     * then falls back to the general Usage Access list and app details.
     */
    fun openUsageAccessSettings(context: Context): Boolean {
        val pkgIntent = Intent(
            Settings.ACTION_USAGE_ACCESS_SETTINGS,
            Uri.parse("package:${context.packageName}"),
        ).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
        if (tryStart(context, pkgIntent)) {
            return true
        }
        val listIntent = Intent(Settings.ACTION_USAGE_ACCESS_SETTINGS)
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
        if (tryStart(context, listIntent)) {
            return true
        }
        return openAppDetails(context)
    }

    private fun autostartIntents(context: Context, vendor: String): List<Intent> {
        val pkg = context.packageName
        return when (vendor) {
            "xiaomi" -> listOf(
                comp("com.miui.securitycenter", "com.miui.permcenter.autostart.AutoStartManagementActivity"),
                comp("com.miui.powerkeeper", "com.miui.powerkeeper.ui.HiddenAppsConfigActivity").apply {
                    putExtra("package_name", pkg)
                    putExtra("package_label", "Amadeus")
                },
            )
            "huawei", "honor" -> listOf(
                comp("com.huawei.systemmanager", "com.huawei.systemmanager.startupmgr.ui.StartupNormalAppListActivity"),
                comp("com.huawei.systemmanager", "com.huawei.systemmanager.optimize.process.ProtectActivity"),
                comp("com.hihonor.systemmanager", "com.hihonor.systemmanager.startupmgr.ui.StartupNormalAppListActivity"),
            )
            "oppo", "oneplus" -> listOf(
                comp("com.coloros.safecenter", "com.coloros.safecenter.permission.startup.StartupAppListActivity"),
                comp("com.oplus.safecenter", "com.oplus.safecenter.permission.startup.StartupAppListActivity"),
                comp("com.coloros.oppoguardelf", "com.coloros.powermanager.fuelgaue.PowerUsageModelActivity"),
            )
            "vivo" -> listOf(
                comp("com.iqoo.secure", "com.iqoo.secure.ui.phoneoptimize.BgStartUpManager"),
                comp("com.vivo.permissionmanager", "com.vivo.permissionmanager.activity.BgStartUpManagerActivity"),
            )
            "meizu" -> listOf(
                comp("com.meizu.safe", "com.meizu.safe.security.SHOW_APPSEC").apply {
                    putExtra("packageName", pkg)
                },
            )
            "samsung" -> listOf(
                comp("com.samsung.android.lool", "com.samsung.android.sm.battery.ui.BatteryActivity"),
                comp("com.samsung.android.sm", "com.samsung.android.sm.battery.ui.BatteryActivity"),
            )
            else -> emptyList()
        }
    }

    private fun popupIntents(context: Context, vendor: String): List<Intent> {
        val pkg = context.packageName
        return when (vendor) {
            "xiaomi" -> listOf(
                Intent("miui.intent.action.APP_PERM_EDITOR").apply {
                    setClassName("com.miui.securitycenter", "com.miui.permcenter.permissions.PermissionsEditorActivity")
                    putExtra("extra_pkgname", pkg)
                },
            )
            "vivo" -> listOf(
                comp("com.vivo.permissionmanager", "com.vivo.permissionmanager.activity.SoftPermissionDetailActivity").apply {
                    putExtra("packagename", pkg)
                },
            )
            "oppo", "oneplus" -> listOf(
                comp("com.coloros.safecenter", "com.coloros.safecenter.permission.floatwindow.FloatWindowListActivity"),
            )
            "huawei", "honor" -> listOf(
                comp("com.huawei.systemmanager", "com.huawei.systemmanager.addviewmonitor.AddViewMonitorActivity"),
            )
            else -> emptyList()
        }
    }

    private fun comp(pkg: String, cls: String): Intent =
        Intent().setComponent(ComponentName(pkg, cls)).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)

    private fun canResolve(context: Context, intent: Intent): Boolean {
        val pm = context.packageManager
        val list = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            pm.queryIntentActivities(intent, PackageManager.ResolveInfoFlags.of(0))
        } else {
            @Suppress("DEPRECATION")
            pm.queryIntentActivities(intent, 0)
        }
        return list.isNotEmpty()
    }

    private fun tryStart(context: Context, intent: Intent): Boolean {
        intent.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
        return runCatching {
            // M5: Explicit ComponentName intents bypass Android 11+ package-visibility
            // filtering on startActivity; do not block them behind queryIntentActivities.
            if (intent.component == null && !canResolve(context, intent)) return false
            context.startActivity(intent)
            true
        }.getOrDefault(false)
    }

    private fun openAppDetails(context: Context): Boolean {
        val intent = Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS).apply {
            data = Uri.parse("package:${context.packageName}")
            addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
        }
        return runCatching {
            context.startActivity(intent)
            true
        }.getOrDefault(false)
    }
}
