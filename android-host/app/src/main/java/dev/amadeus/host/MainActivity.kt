package dev.amadeus.host

import android.app.PictureInPictureParams
import android.app.PictureInPictureUiState
import android.content.Intent
import android.content.res.Configuration
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.util.Rational
import androidx.annotation.RequiresApi
import androidx.appcompat.app.AppCompatActivity
import dev.oneo.nsgo.NsgoView

/**
 * Embedded Android host Activity mounting NSGo's Amadeus.aar via the Application-scoped
 * NsgoEngine and primary NsgoView held by [AmadeusApp].
 *
 * Lifecycle guarantee:
 *   - onCreate attaches to the singleton NsgoEngine/NsgoView (reusing the running Go process).
 *   - onDestroy detaches the Activity without calling stop() or engine.destroy(), so
 *     floating overlays (mobile.OpenOverlay) and AudioBackgroundService stay alive when
 *     returning home or swiping MainActivity away.
 *   - Call Picture-in-Picture (PiP) automatically shrinks the active realtime call into a
 *     system PiP window when leaving the app and restores when tapped.
 */
class MainActivity : AppCompatActivity() {

    private lateinit var nsgoView: NsgoView

    private val amadeusApp: AmadeusApp
        get() = application as AmadeusApp

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)

        nsgoView = amadeusApp.attachPrimaryView(this)
        setContentView(nsgoView)

        syncCallPipState(enterNow = false)
        handleIncomingIntent(intent)
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        setIntent(intent)
        handleIncomingIntent(intent)
    }

    override fun onResume() {
        super.onResume()
        amadeusApp.onActivityResumed()
    }

    @Deprecated("Forwarded to NsgoView per NSGo embedding contract")
    override fun onActivityResult(requestCode: Int, resultCode: Int, data: Intent?) {
        super.onActivityResult(requestCode, resultCode, data)
        if (::nsgoView.isInitialized) {
            nsgoView.activityResult(requestCode, resultCode, data)
        }
    }

    override fun onUserLeaveHint() {
        super.onUserLeaveHint()
        if (::nsgoView.isInitialized) {
            nsgoView.onUserLeaveHint()
        }
        // Android 8-11 (API 26-30): autoEnterEnabled is API 31+, so enter PiP manually
        // when the user leaves the app during an active realtime call.
        if (Build.VERSION.SDK_INT in Build.VERSION_CODES.O until Build.VERSION_CODES.S) {
            if (amadeusApp.pipInCall && amadeusApp.pipEnabled && amadeusApp.isPipSupported() && !isInPictureInPictureMode) {
                runCatching { enterPictureInPictureMode(buildCallPipParams(autoEnter = false)) }
            }
        }
    }

    override fun onPictureInPictureModeChanged(
        isInPictureInPictureMode: Boolean,
        newConfig: Configuration,
    ) {
        super.onPictureInPictureModeChanged(isInPictureInPictureMode, newConfig)
        if (::nsgoView.isInitialized) {
            nsgoView.onPictureInPictureModeChanged(isInPictureInPictureMode)
            nsgoView.send("pip.modeChanged", mapOf("active" to isInPictureInPictureMode))
        }
    }

    @RequiresApi(Build.VERSION_CODES.S)
    override fun onPictureInPictureUiStateChanged(pipState: PictureInPictureUiState) {
        super.onPictureInPictureUiStateChanged(pipState)
        if (Build.VERSION.SDK_INT >= 35 && ::nsgoView.isInitialized) {
            nsgoView.onPictureInPictureTransition(pipState.isTransitioningToPip)
        }
    }

    override fun onDestroy() {
        amadeusApp.detachPrimaryView(this)
        super.onDestroy()
    }

    internal fun syncCallPipState(enterNow: Boolean) {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.O || !amadeusApp.isPipSupported()) return
        val shouldAuto = amadeusApp.pipInCall && amadeusApp.pipEnabled
        val params = buildCallPipParams(autoEnter = shouldAuto)
        runCatching { setPictureInPictureParams(params) }
        if (enterNow && shouldAuto && !isInPictureInPictureMode && !isFinishing && !isDestroyed) {
            runCatching { enterPictureInPictureMode(params) }
        } else if (!amadeusApp.pipInCall && isInPictureInPictureMode) {
            // The call ended while in PiP; dismiss PiP cleanly without killing the engine.
            runCatching { moveTaskToBack(true) }
        }
    }

    @RequiresApi(Build.VERSION_CODES.O)
    private fun buildCallPipParams(autoEnter: Boolean): PictureInPictureParams {
        // 9:14 portrait ratio stays comfortably inside Android's [1/2.39, 2.39] PiP bounds
        // while keeping Kurisu's portrait framed nicely in the PiP window.
        val builder = PictureInPictureParams.Builder()
            .setAspectRatio(Rational(9, 14))
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
            builder.setAutoEnterEnabled(autoEnter)
            builder.setSeamlessResizeEnabled(true)
        }
        return builder.build()
    }

    private fun handleIncomingIntent(intent: Intent?) {
        if (intent == null) return
        val dataUri: Uri? = intent.data
        if (dataUri != null && dataUri.scheme.equals("amadeus", ignoreCase = true)) {
            nsgoView.openLink(dataUri.toString())
            if (dataUri.host.equals("call", ignoreCase = true)) {
                nsgoView.send(
                    "amadeusIncomingCall",
                    mapOf(
                        "source" to (dataUri.getQueryParameter("source") ?: ""),
                        "alarmId" to (dataUri.getQueryParameter("alarmId") ?: ""),
                        "message" to (dataUri.getQueryParameter("message") ?: ""),
                    ),
                )
            }
            return
        }

        if (intent.getBooleanExtra(IncomingCallActivity.EXTRA_FROM_CALL, false)) {
            val source = intent.getStringExtra(IncomingCallActivity.EXTRA_SOURCE).orEmpty()
            val alarmId = intent.getStringExtra(IncomingCallActivity.EXTRA_ALARM_ID).orEmpty()
            val message = intent.getStringExtra(IncomingCallActivity.EXTRA_MESSAGE).orEmpty()
            val deepLink = Uri.Builder()
                .scheme("amadeus")
                .authority("call")
                .appendQueryParameter("source", source)
                .appendQueryParameter("alarmId", alarmId)
                .appendQueryParameter("message", message)
                .build()
                .toString()
            nsgoView.openLink(deepLink)
            nsgoView.send(
                "amadeusIncomingCall",
                mapOf("source" to source, "alarmId" to alarmId, "message" to message),
            )
        }
    }
}
