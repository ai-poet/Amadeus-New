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
    private var applyingCallPipParams = false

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

    override fun onStart() {
        super.onStart()
        amadeusApp.onActivityForegroundChanged(!isInPictureInPictureMode)
    }

    override fun onResume() {
        super.onResume()
        amadeusApp.onActivityForegroundChanged(!isInPictureInPictureMode)
        amadeusApp.onActivityResumed()
        syncCallPipParamsOnly()
        window?.decorView?.post { syncCallPipParamsOnly() }
    }

    override fun onStop() {
        amadeusApp.onActivityForegroundChanged(false)
        super.onStop()
    }

    @Deprecated("Forwarded to NsgoView per NSGo embedding contract for API 28-32")
    @Suppress("DEPRECATION")
    override fun onBackPressed() {
        if (::nsgoView.isInitialized && nsgoView.back()) return
        super.onBackPressed()
    }

    override fun onWindowFocusChanged(hasFocus: Boolean) {
        super.onWindowFocusChanged(hasFocus)
        // Re-assert call PiP params after NsgoView.onWindowFocusChanged triggers
        // VideoPictureInPicture.updateAutomatic() (which sets autoEnterEnabled=false
        // when no native VideoNode is playing).
        if (hasFocus) {
            syncCallPipParamsOnly()
            window?.decorView?.post { syncCallPipParamsOnly() }
        }
    }

    override fun setPictureInPictureParams(params: PictureInPictureParams) {
        val app = application as? AmadeusApp
        if (!applyingCallPipParams && app != null && app.pipInCall && app.pipEnabled && app.isPipSupported()) {
            super.setPictureInPictureParams(buildCallPipParams(autoEnter = true))
            return
        }
        super.setPictureInPictureParams(params)
    }

    @Deprecated("Forwarded to NsgoView per NSGo embedding contract")
    override fun onActivityResult(requestCode: Int, resultCode: Int, data: Intent?) {
        super.onActivityResult(requestCode, resultCode, data)
        if (::nsgoView.isInitialized) {
            nsgoView.activityResult(requestCode, resultCode, data)
        }
    }

    override fun onRequestPermissionsResult(
        requestCode: Int,
        permissions: Array<out String>,
        grantResults: IntArray,
    ) {
        super.onRequestPermissionsResult(requestCode, permissions, grantResults)
        if (::nsgoView.isInitialized) {
            nsgoView.permissionResult(requestCode, permissions, grantResults)
        }
    }

    override fun onUserLeaveHint() {
        super.onUserLeaveHint()
        if (::nsgoView.isInitialized) {
            nsgoView.onUserLeaveHint()
        }
        // Android 9-11 (API 28-30): autoEnterEnabled is API 31+, so enter PiP manually
        // when the user leaves the app during an active realtime call.
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.S) {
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
        amadeusApp.onActivityForegroundChanged(!isInPictureInPictureMode)
        if (::nsgoView.isInitialized) {
            nsgoView.onPictureInPictureModeChanged(isInPictureInPictureMode)
            nsgoView.send("pip.modeChanged", mapOf("active" to isInPictureInPictureMode))
        }
        // Restore autoEnterEnabled after leaving PiP if the call is still ongoing.
        if (!isInPictureInPictureMode) {
            syncCallPipParamsOnly()
            window?.decorView?.post { syncCallPipParamsOnly() }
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

    internal fun syncCallPipParamsOnly() {
        if (!amadeusApp.isPipSupported() || isFinishing || isDestroyed) return
        val shouldAuto = amadeusApp.pipInCall && amadeusApp.pipEnabled
        applyCallPipParams(autoEnter = shouldAuto)
    }

    internal fun syncCallPipState(enterNow: Boolean) {
        if (!amadeusApp.isPipSupported()) return
        val shouldAuto = amadeusApp.pipInCall && amadeusApp.pipEnabled
        val params = buildCallPipParams(autoEnter = shouldAuto)
        applyCallPipParams(autoEnter = shouldAuto)
        if (enterNow && amadeusApp.pipInCall && !isInPictureInPictureMode && !isFinishing && !isDestroyed) {
            runCatching { enterPictureInPictureMode(params) }
        } else if (!amadeusApp.pipInCall && isInPictureInPictureMode) {
            // The call ended while in PiP; dismiss PiP cleanly without killing the engine.
            runCatching { moveTaskToBack(true) }
        }
    }

    private fun applyCallPipParams(autoEnter: Boolean) {
        applyingCallPipParams = true
        try {
            runCatching { super.setPictureInPictureParams(buildCallPipParams(autoEnter = autoEnter)) }
        } finally {
            applyingCallPipParams = false
        }
    }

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
            // Single dispatch via openLink (carries source/alarmId/message in amadeus://call query)
            // to avoid double-delivering incoming calls alongside NsgoView.send("amadeusIncomingCall").
            nsgoView.openLink(dataUri.toString())
            return
        }

        if (intent.getBooleanExtra(IncomingCallActivity.EXTRA_FROM_CALL, false)) {
            val source = intent.getStringExtra(IncomingCallActivity.EXTRA_SOURCE).orEmpty()
            val alarmId = intent.getStringExtra(IncomingCallActivity.EXTRA_ALARM_ID).orEmpty()
            val message = intent.getStringExtra(IncomingCallActivity.EXTRA_MESSAGE).orEmpty()
            val answered = intent.getBooleanExtra(IncomingCallActivity.EXTRA_ANSWERED, false)
            val builder = Uri.Builder()
                .scheme("amadeus")
                .authority("call")
                .appendQueryParameter("source", source)
                .appendQueryParameter("alarmId", alarmId)
                .appendQueryParameter("message", message)
            if (answered) {
                builder.appendQueryParameter("answered", "1")
            }
            nsgoView.openLink(builder.build().toString())
        }
    }
}
