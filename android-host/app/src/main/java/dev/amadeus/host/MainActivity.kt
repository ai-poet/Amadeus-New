package dev.amadeus.host

import android.app.PictureInPictureParams
import android.app.PictureInPictureUiState
import android.content.Intent
import android.content.res.Configuration
import android.graphics.Color
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.util.Rational
import android.view.Gravity
import android.view.ViewGroup
import android.view.WindowInsets
import android.view.WindowManager
import android.widget.Button
import android.widget.FrameLayout
import android.widget.LinearLayout
import android.widget.TextView
import androidx.annotation.RequiresApi
import androidx.appcompat.app.AppCompatActivity
import androidx.core.view.ViewCompat
import androidx.core.view.WindowCompat
import androidx.core.view.WindowInsetsCompat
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

    companion object {
        private const val EXTRA_INTENT_CONSUMED = "amadeus_intent_consumed"
        private const val KEY_LAST_HANDLED_INTENT = "amadeus_last_handled_intent"
    }

    private lateinit var nsgoView: NsgoView
    private var applyingCallPipParams = false
    private var callPipParamsApplied = false
    private var lastHandledIntentKey: String = ""

    private val amadeusApp: AmadeusApp
        get() = application as AmadeusApp

    private var recoveryCard: LinearLayout? = null

    internal fun clearOverlayCard() {
        recoveryCard?.let { (it.parent as? ViewGroup)?.removeView(it) }
        recoveryCard = null
    }

    // An ordinary in-activity view also works when Android denies overlays or notifications.
    internal fun overlayCard(message: String, primary: String, action: () -> Unit, help: (() -> Unit)? = null) {
        clearOverlayCard()
        val pad = (12 * resources.displayMetrics.density).toInt()
        val card = object : LinearLayout(this@MainActivity) {
            override fun onApplyWindowInsets(insets: WindowInsets): WindowInsets {
                val bars = WindowInsetsCompat.toWindowInsetsCompat(insets, this)
                    .getInsets(WindowInsetsCompat.Type.systemBars() or WindowInsetsCompat.Type.ime())
                setPadding(pad + bars.left, pad, pad + bars.right, pad + bars.bottom)
                return insets
            }
        }.apply {
            orientation = LinearLayout.VERTICAL
            setBackgroundColor(Color.rgb(33, 27, 45))
            addView(TextView(context).apply {
                text = message
                setTextColor(Color.WHITE)
                accessibilityLiveRegion = android.view.View.ACCESSIBILITY_LIVE_REGION_POLITE
            })
            addView(LinearLayout(context).apply {
                fun button(label: String, click: () -> Unit) {
                    addView(Button(context).apply {
                        text = label
                        setOnClickListener { click() }
                    }, LinearLayout.LayoutParams(0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f))
                }
                button(primary, action)
                if (help != null) button("设置帮助", help)
                button("收起") { clearOverlayCard() }
            })
            setPadding(pad, pad, pad, pad)
        }
        recoveryCard = card
        addContentView(card, FrameLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT,
            ViewGroup.LayoutParams.WRAP_CONTENT, Gravity.BOTTOM))
        ViewCompat.requestApplyInsets(card)
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        lastHandledIntentKey = savedInstanceState?.getString(KEY_LAST_HANDLED_INTENT).orEmpty()

        configureNsgoWindow()
        nsgoView = amadeusApp.attachPrimaryView(this)
        setContentView(nsgoView)

        syncCallPipState(enterNow = false)
        // N3: Guard against Activity recreation / Recents relaunch replaying a previously
        // consumed amadeus://call or deep-link Intent.
        if (savedInstanceState == null) {
            handleIncomingIntent(intent)
        }
    }

    // Match NsgoActivity: adjustResize delivers IME insets to the full-size
    // NsgoView (including the legacy stable inset path on API 28–29). It owns
    // the system bars and keyboard animation; don't fit or pad the decor too.
    @Suppress("DEPRECATION")
    private fun configureNsgoWindow() {
        window.attributes = window.attributes.apply {
            layoutInDisplayCutoutMode = WindowManager.LayoutParams.LAYOUT_IN_DISPLAY_CUTOUT_MODE_SHORT_EDGES
        }
        window.setSoftInputMode(WindowManager.LayoutParams.SOFT_INPUT_ADJUST_RESIZE)
        window.statusBarColor = Color.TRANSPARENT
        window.navigationBarColor = Color.TRANSPARENT
        WindowCompat.setDecorFitsSystemWindows(window, false)
    }

    override fun onSaveInstanceState(outState: Bundle) {
        super.onSaveInstanceState(outState)
        if (lastHandledIntentKey.isNotEmpty()) {
            outState.putString(KEY_LAST_HANDLED_INTENT, lastHandledIntentKey)
        }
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
        amadeusApp.overlayControls.foreground(true)
        syncCallPipParamsOnly()
        window?.decorView?.post { syncCallPipParamsOnly() }
    }

    override fun onPause() {
        amadeusApp.overlayControls.foreground(false)
        super.onPause()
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
        amadeusApp.requests.foregroundChanged()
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
        amadeusApp.requests.result(requestCode, grantResults)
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
        amadeusApp.overlayControls.foreground(!isInPictureInPictureMode && hasWindowFocus())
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
        // N4: Only assert/override Activity PiP params during an active realtime call
        // (or once when transitioning out of a call to clear our autoEnter=true), so
        // non-call scenarios never clobber user/system/NSGo VideoPictureInPicture params.
        if (amadeusApp.pipInCall) {
            applyCallPipParams(autoEnter = amadeusApp.pipEnabled)
            callPipParamsApplied = true
        } else if (callPipParamsApplied) {
            applyCallPipParams(autoEnter = false)
            callPipParamsApplied = false
        }
    }

    internal fun syncCallPipState(enterNow: Boolean) {
        if (!amadeusApp.isPipSupported()) return
        if (amadeusApp.pipInCall) {
            val shouldAuto = amadeusApp.pipEnabled
            val params = buildCallPipParams(autoEnter = shouldAuto)
            applyCallPipParams(autoEnter = shouldAuto)
            callPipParamsApplied = true
            if (enterNow && !isInPictureInPictureMode && !isFinishing && !isDestroyed) {
                runCatching { enterPictureInPictureMode(params) }
            }
            return
        }
        if (callPipParamsApplied || isInPictureInPictureMode) {
            applyCallPipParams(autoEnter = false)
            callPipParamsApplied = false
        }
        if (isInPictureInPictureMode) {
            // Android has no exitPictureInPictureMode() API; moving the PiP task back
            // dismisses the floating call window cleanly without killing the Go engine
            // or interrupting whichever app the user was viewing during PiP (L7 note).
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

    private fun intentReplayKey(intent: Intent): String {
        val dataStr = intent.data?.toString().orEmpty()
        val fromCall = intent.getBooleanExtra(IncomingCallActivity.EXTRA_FROM_CALL, false)
        val dispatchId = intent.getStringExtra(IncomingCallActivity.EXTRA_CALL_DISPATCH_ID).orEmpty()
        val source = intent.getStringExtra(IncomingCallActivity.EXTRA_SOURCE).orEmpty()
        val alarmId = intent.getStringExtra(IncomingCallActivity.EXTRA_ALARM_ID).orEmpty()
        val answered = intent.getBooleanExtra(IncomingCallActivity.EXTRA_ANSWERED, false)
        return "$dataStr|$fromCall|$dispatchId|$source|$alarmId|$answered"
    }

    private fun markIntentConsumed(intent: Intent) {
        intent.putExtra(EXTRA_INTENT_CONSUMED, true)
        intent.data = null
        intent.removeExtra(IncomingCallActivity.EXTRA_FROM_CALL)
        intent.removeExtra(IncomingCallActivity.EXTRA_SOURCE)
        intent.removeExtra(IncomingCallActivity.EXTRA_ALARM_ID)
        intent.removeExtra(IncomingCallActivity.EXTRA_MESSAGE)
        intent.removeExtra(IncomingCallActivity.EXTRA_ANSWERED)
        intent.removeExtra("appointmentId")
        intent.removeExtra(IncomingCallActivity.EXTRA_CALL_DISPATCH_ID)
        setIntent(intent)
    }

    private fun handleIncomingIntent(intent: Intent?) {
        if (intent == null) return
        // N3: Ignore intents restored from Recents history or already consumed once.
        if ((intent.flags and Intent.FLAG_ACTIVITY_LAUNCHED_FROM_HISTORY) != 0) return
        if (intent.getBooleanExtra(EXTRA_INTENT_CONSUMED, false)) return
        if (amadeusApp.overlayControls.consume(intent)) return

        val dataUri: Uri? = intent.data
        val isAmadeusUri = dataUri != null && dataUri.scheme.equals("amadeus", ignoreCase = true)
        val isFromCall = intent.getBooleanExtra(IncomingCallActivity.EXTRA_FROM_CALL, false)
        if (!isAmadeusUri && !isFromCall) return

        val key = intentReplayKey(intent)
        if (key.isNotEmpty() && key == lastHandledIntentKey) {
            markIntentConsumed(intent)
            return
        }

        val appointmentId = intent.getStringExtra("appointmentId")
        if (appointmentId != null && (!isAmadeusUri || dataUri?.host != "chat" ||
                !Appointments.openNotification(this, appointmentId, intent.getStringExtra(IncomingCallActivity.EXTRA_CALL_DISPATCH_ID).orEmpty()))) {
            markIntentConsumed(intent)
            return
        }
        val targetLink = if (isAmadeusUri) {
            // Single dispatch via openLink (carries source/alarmId/answered in amadeus://call query)
            // to avoid double-delivering incoming calls alongside NsgoView.send("amadeusIncomingCall").
            dataUri!!.toString()
        } else {
            val source = intent.getStringExtra(IncomingCallActivity.EXTRA_SOURCE).orEmpty()
            val alarmId = intent.getStringExtra(IncomingCallActivity.EXTRA_ALARM_ID).orEmpty()
            val answered = intent.getBooleanExtra(IncomingCallActivity.EXTRA_ANSWERED, false)
            val builder = Uri.Builder()
                .scheme("amadeus")
                .authority("call")
                .appendQueryParameter("source", source)
                .appendQueryParameter("alarmId", alarmId)
            if (answered) {
                builder.appendQueryParameter("answered", "1")
            }
            builder.build().toString()
        }

        if (isFromCall || dataUri?.host == "call") amadeusApp.overlayControls.interruptGesture()
        lastHandledIntentKey = key
        markIntentConsumed(intent)
        nsgoView.openLink(targetLink)
    }
}
