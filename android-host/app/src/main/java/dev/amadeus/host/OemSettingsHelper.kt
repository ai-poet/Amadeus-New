package dev.amadeus.host

import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import android.provider.Settings

/**
 * Normalizes Chinese & global Android OEM profiles (Xiaomi/MIUI/HyperOS, Huawei, Honor,
 * OPPO/Realme, OnePlus, vivo/iQOO, Meizu, Samsung) and checks vendor battery/autostart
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

    // Resolve only. A listed OEM component may be hidden by package visibility.
    internal fun candidates(context: Context, key: String): List<Intent> {
        val intents = when (key) {
            "oem.autostart" -> autostartIntents(context, normalizedVendor())
            "oem.backgroundActivity" -> popupIntents(context, normalizedVendor())
            else -> return emptyList()
        }
        return intents.filterNot { intent -> intent.component == null && !canResolve(context, intent) } +
            if (openAppDetails(context)) listOf(details(context)) else emptyList()
    }

    private fun details(context: Context) =
        Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, Uri.fromParts("package", context.packageName, null))

    // Whether a fallback to app details can be opened. Only SettingsRouter launches.
    private fun openAppDetails(context: Context): Boolean = canResolve(context, details(context))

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
}
