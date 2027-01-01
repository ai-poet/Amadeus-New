package dev.amadeus.host

import android.os.Handler
import android.util.Log
import dev.oneo.nsgo.NsgoView

/** amadeus.2 exposes pre-fence counts only in its optional debug instrumentation.
 * Read two integers on the UI thread. Never install a listener on a native input,
 * change a fence, read logcat, or keep a detached view alive. */
internal object OverlayTrace {
    fun observe(main: Handler, view: NsgoView, surface: Int, epoch: Long): Runnable? {
        if (surface <= 0 || !Log.isLoggable("NsgoOverlay", Log.DEBUG)) return null
        return runCatching {
            val type = NsgoView::class.java
            val overlays = type.getDeclaredField("overlays").apply { isAccessible = true }.get(view)
            val lookup = overlays.javaClass.getDeclaredMethod("view", Int::class.javaPrimitiveType)
                .apply { isAccessible = true }
            val down = type.getDeclaredField("downCount").apply { isAccessible = true }
            val sent = type.getDeclaredField("sentEvents").apply { isAccessible = true }
            val task = object : Runnable {
                var previous = 0
                var baseline = 0
                override fun run() {
                    runCatching {
                        val window = lookup.invoke(overlays, surface) ?: return
                        val count = down.getInt(window)
                        val total = sent.getInt(window)
                        if (count == 0) baseline = total
                        if (count > previous) {
                            previous = count
                            view.send("overlay.control", mapOf("action" to "trace", "epoch" to epoch.toString(),
                                "down" to count, "event" to (total - baseline).coerceAtLeast(0)))
                        }
                        main.postDelayed(this, 500L)
                    }
                }
            }
            main.post(task)
            task
        }.getOrNull()
    }
}
