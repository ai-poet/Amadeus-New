package dev.amadeus.host

import android.app.Activity
import android.content.Intent
import android.net.Uri

internal enum class PublicEntry(val action: String, val target: String) {
    MAPS(Intent.ACTION_VIEW, "geo:0,0?q="),
    DIALER(Intent.ACTION_DIAL, "tel:");

    companion object {
        fun bind(routes: HostBridge, foreground: () -> Activity?) {
            routes.handle("public.open/v1", "entryId") { data, reply ->
                val activity = foreground()
                val opened = activity != null && decode(data)?.open(activity) == true
                reply.resolve(mapOf("opened" to opened))
            }
        }

        fun decode(data: Any?): PublicEntry? {
            val fields = data as? Map<*, *> ?: return null
            if (fields.size != 1) return null
            return when (fields["entryId"]) {
                "maps" -> MAPS
                "dialer" -> DIALER
                else -> null
            }
        }
    }

    fun open(activity: Activity): Boolean {
        if (!activity.hasWindowFocus() || activity.isFinishing || activity.isDestroyed) return false
        return runCatching {
            activity.startActivity(Intent(action, Uri.parse(target)))
            true
        }.getOrDefault(false)
    }
}
