package dev.amadeus.host

import android.app.Activity
import android.content.Context
import android.content.Intent
import android.media.projection.MediaProjectionManager
import android.os.Build
import android.os.Bundle

/**
 * Translucent trampoline Activity that invokes MediaProjectionManager.createScreenCaptureIntent()
 * on behalf of ScreenCaptureManager (for example when the user taps「看看这条」on the floating
 * overlay while browsing Douyin or Bilibili) without dragging MainActivity to the foreground.
 */
class ScreenCapturePermissionActivity : Activity() {

    companion object {
        private const val REQ_MEDIA_PROJECTION = 41071

        fun createIntent(context: Context, generation: String): Intent =
            Intent(context, ScreenCapturePermissionActivity::class.java).apply {
                putExtra(ScreenProjectionService.EXTRA_GENERATION, generation)
                addFlags(
                    Intent.FLAG_ACTIVITY_NEW_TASK or
                        Intent.FLAG_ACTIVITY_EXCLUDE_FROM_RECENTS or
                        Intent.FLAG_ACTIVITY_NO_ANIMATION,
                )
            }
    }

    private val generation by lazy { intent.getStringExtra(ScreenProjectionService.EXTRA_GENERATION).orEmpty() }
    private var deliveredResult = false

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        suppressTransition()
        if (savedInstanceState != null || !ScreenCaptureManager.registerConsentActivity(this, generation)) {
            deliveredResult = true
            finishQuietly()
            return
        }

        val mpm = getSystemService(Context.MEDIA_PROJECTION_SERVICE) as? MediaProjectionManager
        if (mpm == null) {
            deliveredResult = true
            ScreenCaptureManager.onConsentResult(this, generation, RESULT_CANCELED, null, "当前设备不支持 MediaProjection")
            finishQuietly()
            return
        }

        val consentIntent = mpm.createScreenCaptureIntent()
        try {
            @Suppress("DEPRECATION")
            startActivityForResult(consentIntent, REQ_MEDIA_PROJECTION)
        } catch (e: Exception) {
            deliveredResult = true
            ScreenCaptureManager.onConsentResult(
                this, generation, RESULT_CANCELED,
                null,
                "无法弹出系统录屏授权窗口：${e.message}",
            )
            finishQuietly()
        }
    }

    @Deprecated("Receives MediaProjection system consent result")
    override fun onActivityResult(requestCode: Int, resultCode: Int, data: Intent?) {
        super.onActivityResult(requestCode, resultCode, data)
        if (!deliveredResult && requestCode == REQ_MEDIA_PROJECTION) {
            deliveredResult = true
            ScreenCaptureManager.onConsentResult(this, generation, resultCode, data, null)
            finishQuietly()
        }
    }

    override fun onDestroy() {
        if (!deliveredResult) {
            deliveredResult = true
            ScreenCaptureManager.onConsentResult(this, generation, RESULT_CANCELED, null, null)
        }
        super.onDestroy()
    }

    internal fun finishFromTimeout() {
        runOnUiThread {
            deliveredResult = true
            if (!isFinishing && !isDestroyed) {
                finishQuietly()
            }
        }
    }

    private fun finishQuietly() {
        runCatching { finishAndRemoveTask() }.onFailure { finish() }
        suppressTransition()
    }

    private fun suppressTransition() {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
            overrideActivityTransition(OVERRIDE_TRANSITION_OPEN, 0, 0)
            overrideActivityTransition(OVERRIDE_TRANSITION_CLOSE, 0, 0)
        } else {
            @Suppress("DEPRECATION")
            overridePendingTransition(0, 0)
        }
    }
}
