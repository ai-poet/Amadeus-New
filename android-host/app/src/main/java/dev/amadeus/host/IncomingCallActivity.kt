package dev.amadeus.host

import android.app.KeyguardManager
import android.app.NotificationManager
import android.content.Context
import android.content.Intent
import android.content.res.Configuration
import android.graphics.Typeface
import android.media.AudioAttributes
import android.media.Ringtone
import android.media.RingtoneManager
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.os.SystemClock
import android.os.VibrationEffect
import android.os.Vibrator
import android.os.VibratorManager
import android.util.TypedValue
import android.view.Gravity
import android.view.KeyEvent
import android.view.View
import android.view.ViewGroup
import android.view.WindowManager
import android.view.animation.DecelerateInterpolator
import android.widget.FrameLayout
import android.widget.LinearLayout
import android.widget.ScrollView
import android.widget.TextView
import androidx.appcompat.app.AppCompatActivity
import androidx.core.view.ViewCompat
import androidx.core.view.WindowInsetsCompat
import kotlin.math.ceil
import kotlin.math.max
import kotlin.math.min

/**
 * Lock-screen visible full-screen incoming call Activity launched via FullScreenIntent
 * by AlarmReceiver. Answering hands off amadeus://call?... directly to MainActivity (NsgoView).
 */
class IncomingCallActivity : AppCompatActivity() {

    companion object {
        const val EXTRA_FROM_CALL = "amadeus_from_call"
        const val EXTRA_SOURCE = "amadeus_source"
        const val EXTRA_ALARM_ID = "amadeus_alarm_id"
        const val EXTRA_TITLE = "amadeus_title"
        const val EXTRA_MESSAGE = "amadeus_message"
        const val EXTRA_ANSWERED = "amadeus_answered"
        const val EXTRA_CALL_DISPATCH_ID = "amadeus_call_dispatch_id"
        const val EXTRA_NOTIFICATION_ID = "amadeus_notification_id"
        const val NOTIFICATION_ID = 41001
        private const val AUTO_DISMISS_MS = 60_000L
        private const val COUNTDOWN_TICK_MS = 250L
    }

    private var ringtone: Ringtone? = null
    private var vibrator: Vibrator? = null
    private val handler = Handler(Looper.getMainLooper())
    private val autoDismiss = Runnable { entry?.let { Appointments.event(this, it, "missed") }; dismissCall() }
    private var ringStartedElapsedMs: Long = 0L

    private val countdownTick = object : Runnable {
        override fun run() {
            if (visualState != IncomingCallVisualState.RINGING || isFinishing || isDestroyed) {
                return
            }
            val elapsed = SystemClock.elapsedRealtime() - ringStartedElapsedMs
            val leftMs = max(0L, AUTO_DISMISS_MS - elapsed)
            val leftSeconds = ceil(leftMs / 1000.0).toInt()
            countdownBarView?.setProgress(leftMs.toFloat() / AUTO_DISMISS_MS.toFloat())
            countdownTextView?.text = "${leftSeconds}s 后自动挂断"
            if (leftMs > 0L) {
                handler.postDelayed(this, COUNTDOWN_TICK_MS)
            }
        }
    }

    private var currentSource: String = "alarm"
    private var currentAlarmId: String = ""
    private var currentTitle: String = "牧濑红莉栖"
    private var currentMessage: String = "喂？到点了，接一下电话。"
    private var currentNotificationId: Int = NOTIFICATION_ID
    private var entry: CallQuotes.Entry? = null
    private val invalidated: () -> Unit = {
        val old = entry
        if (old != null && CallQuotes.current(old.notificationId, old.occurrenceId) != old) {
            stopTimers()
            stopAlerting()
            currentMessage = ""
            setContentView(View(this))
            finish()
        }
    }
    private var answered: Boolean = false
    private var visualState: IncomingCallVisualState = IncomingCallVisualState.RINGING

    private var backdropView: AmadeusCallBackdropView? = null
    private var emblemView: AmadeusEmblemHaloView? = null
    private var promptTextView: TextView? = null
    private var statusBadgeView: TextView? = null
    private var acceptButtonView: AmadeusGlowPillButton? = null
    private var declineButtonView: AmadeusGlowPillButton? = null
    private var countdownBarView: AmadeusCountdownBarView? = null
    private var countdownTextView: TextView? = null

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        (application as? AmadeusApp)?.overlayControls?.interruptGesture()

        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O_MR1) {
            setShowWhenLocked(true)
            setTurnScreenOn(true)
        } else {
            @Suppress("DEPRECATION")
            window.addFlags(
                WindowManager.LayoutParams.FLAG_SHOW_WHEN_LOCKED or
                    WindowManager.LayoutParams.FLAG_TURN_SCREEN_ON or
                    WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON,
            )
        }
        window.addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON)

        bindIncomingIntent(intent)
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        if (entry != null && entry?.occurrenceId == intent.getStringExtra("occurrenceId")) return
        setIntent(intent)
        bindIncomingIntent(intent)
    }

    private fun bindIncomingIntent(incoming: Intent?) {
        stopTimers()
        stopVisualAnimations()
        stopAlerting()

        answered = false
        visualState = IncomingCallVisualState.RINGING
        currentSource = incoming?.getStringExtra(EXTRA_SOURCE).orEmpty().ifBlank { "alarm" }
        currentAlarmId = incoming?.getStringExtra(EXTRA_ALARM_ID).orEmpty()
        currentTitle = incoming?.getStringExtra(EXTRA_TITLE).orEmpty().ifBlank { "牧濑红莉栖" }

        currentNotificationId = incoming?.getIntExtra(
            EXTRA_NOTIFICATION_ID,
            AlarmScheduler.notificationIdFor(currentAlarmId),
        ) ?: NOTIFICATION_ID

        val owned = CallQuotes.current(currentNotificationId, incoming?.getStringExtra("occurrenceId").orEmpty())
        if (owned == null) { finish(); return }
        if (Appointments.busy(this)) { CallQuotes.finish(this, owned, false); finish(); return }
        if (!Appointments.event(this, owned, "shown")) { finish(); return }
        CallQuotes.shown?.invoke(owned)
        entry = owned
        CallQuotes.changed = invalidated
        currentMessage = owned.text
        setContentView(buildCallLayout(currentTitle, currentSource, currentMessage))
        updateCallState(IncomingCallVisualState.RINGING, playFlicker = true)
        backdropView?.startAmbientAnimation()

        startAlerting()
        startTimers()
    }

    override fun onDestroy() {
        if (CallQuotes.changed === invalidated) CallQuotes.changed = null
        stopTimers()
        stopVisualAnimations()
        stopAlerting()
        super.onDestroy()
    }

    override fun onKeyDown(keyCode: Int, event: KeyEvent?): Boolean {
        return when (keyCode) {
            KeyEvent.KEYCODE_CALL,
            KeyEvent.KEYCODE_HEADSETHOOK,
            -> {
                answerCall()
                true
            }

            KeyEvent.KEYCODE_ENDCALL,
            KeyEvent.KEYCODE_ESCAPE,
            -> {
                dismissCall()
                true
            }

            KeyEvent.KEYCODE_ENTER,
            KeyEvent.KEYCODE_NUMPAD_ENTER,
            -> {
                if (currentFocus !== declineButtonView) {
                    answerCall()
                    true
                } else {
                    super.onKeyDown(keyCode, event)
                }
            }

            KeyEvent.KEYCODE_VOLUME_UP,
            KeyEvent.KEYCODE_VOLUME_DOWN,
            -> {
                stopAlerting()
                true
            }

            else -> super.onKeyDown(keyCode, event)
        }
    }

    @Deprecated("Deprecated in Java")
    override fun onBackPressed() {
        // Back on the incoming-call screen acts as hang-up so the full-screen
        // notification is cancelled instead of lingering after the activity closes.
        if (visualState == IncomingCallVisualState.RINGING) {
            dismissCall()
        } else {
            super.onBackPressed()
        }
    }

    private fun startTimers() {
        stopTimers()
        ringStartedElapsedMs = SystemClock.elapsedRealtime()
        countdownBarView?.setProgress(1f)
        countdownTextView?.text = "${(AUTO_DISMISS_MS / 1000L)}s 后自动挂断"
        handler.postDelayed(autoDismiss, AUTO_DISMISS_MS)
        handler.postDelayed(countdownTick, COUNTDOWN_TICK_MS)
    }

    private fun stopTimers() {
        handler.removeCallbacks(autoDismiss)
        handler.removeCallbacks(countdownTick)
    }

    private fun stopVisualAnimations() {
        backdropView?.stopAmbientAnimation()
        emblemView?.stopAnimations()
    }

    private fun formatSourceMeta(rawSource: String): Pair<String, String> {
        val clean = rawSource.trim()
        val lower = clean.lowercase()
        return when {
            clean.isEmpty() || lower == "alarm" || clean == "闹钟" -> "定时闹钟" to "ALARM"
            clean.contains("闹钟") -> clean to "ALARM"
            lower == "amadeus" || lower == "proactive" || lower == "llm" -> "主动来电" to "AMADEUS"
            lower == "reminder" || clean.contains("提醒") -> {
                (if (lower == "reminder") "日程提醒" else clean) to "REMINDER"
            }
            else -> clean to "INCOMING"
        }
    }

    private fun updateCallState(newState: IncomingCallVisualState, playFlicker: Boolean = false) {
        visualState = newState
        emblemView?.setVisualState(newState, playFlicker = playFlicker)

        when (newState) {
            IncomingCallVisualState.RINGING -> {
                promptTextView?.text = "Connect to Kurisu?"
                statusBadgeView?.apply {
                    text = "● 来电中…"
                    setTextColor(AmadeusCallPalette.GOLD)
                    background = createStatusPillBackground(this@IncomingCallActivity, AmadeusCallPalette.CARD_STROKE)
                }
                acceptButtonView?.apply {
                    isEnabled = true
                    isActivated = false
                    setLabels("CONNECT", "接听")
                }
                declineButtonView?.apply {
                    isEnabled = true
                    isActivated = false
                    setLabels("CANCEL", "挂断")
                }
            }

            IncomingCallVisualState.CONNECTING -> {
                promptTextView?.text = "Connecting…"
                statusBadgeView?.apply {
                    text = "● 正在接通…"
                    setTextColor(AmadeusCallPalette.TEAL)
                    background = createStatusPillBackground(this@IncomingCallActivity, AmadeusCallPalette.TEAL)
                }
                acceptButtonView?.apply {
                    isEnabled = false
                    isActivated = true
                    setLabels("CONNECTING", "正在接通")
                }
                declineButtonView?.apply {
                    isEnabled = false
                    isActivated = false
                }
                countdownTextView?.text = "正在接通…"
            }

            IncomingCallVisualState.DISMISSED -> {
                promptTextView?.text = "Disconnected."
                statusBadgeView?.apply {
                    text = "● 已挂断"
                    setTextColor(AmadeusCallPalette.TEXT_2)
                    background = createStatusPillBackground(this@IncomingCallActivity, AmadeusCallPalette.LINE)
                }
                acceptButtonView?.apply {
                    isEnabled = false
                    isActivated = false
                }
                declineButtonView?.apply {
                    isEnabled = false
                    isActivated = true
                }
                countdownTextView?.text = "已挂断"
            }
        }
    }

    private fun buildCallLayout(callerName: String, source: String, message: String): View {
        val config = resources.configuration
        val isLandscape = config.orientation == Configuration.ORIENTATION_LANDSCAPE
        val isCompact = config.screenHeightDp in 1..619
        val (sourceLabel, sourceTag) = formatSourceMeta(source)

        val root = FrameLayout(this).apply {
            layoutParams = ViewGroup.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT,
                ViewGroup.LayoutParams.MATCH_PARENT,
            )
            setBackgroundColor(AmadeusCallPalette.BG)
        }

        val backdrop = AmadeusCallBackdropView(this).also { backdropView = it }
        root.addView(
            backdrop,
            FrameLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT,
                ViewGroup.LayoutParams.MATCH_PARENT,
            ),
        )

        val scrollView = ScrollView(this).apply {
            isFillViewport = true
            isVerticalScrollBarEnabled = false
            overScrollMode = View.OVER_SCROLL_IF_CONTENT_SCROLLS
            clipToPadding = false
        }

        val basePadH = dpToPx(if (isLandscape) 28f else 24f)
        val basePadV = dpToPx(if (isCompact || isLandscape) 16f else 28f)
        scrollView.setPadding(basePadH, basePadV, basePadH, basePadV)

        ViewCompat.setOnApplyWindowInsetsListener(scrollView) { view, insets ->
            val bars = insets.getInsets(
                WindowInsetsCompat.Type.systemBars() or WindowInsetsCompat.Type.displayCutout(),
            )
            view.setPadding(
                bars.left + basePadH,
                bars.top + basePadV,
                bars.right + basePadH,
                bars.bottom + basePadV,
            )
            insets
        }

        val headerView = TextView(this).apply {
            text = "AMADEUS SYSTEM · INCOMING"
            typeface = Typeface.MONOSPACE
            setTextColor(AmadeusCallPalette.GOLD_DIM)
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 11f)
            letterSpacing = 0.22f
            gravity = Gravity.CENTER
        }

        val emblemWidth = dpToPx(if (isLandscape || isCompact) 196f else 244f)
        val emblemHeight = dpToPx(if (isLandscape || isCompact) 124f else 158f)
        val emblem = AmadeusEmblemHaloView(this).also { emblemView = it }

        val prompt = TextView(this).apply {
            text = "Connect to Kurisu?"
            typeface = Typeface.MONOSPACE
            setTextColor(AmadeusCallPalette.GOLD_HI)
            setTextSize(TypedValue.COMPLEX_UNIT_SP, if (isCompact) 13f else 14.5f)
            letterSpacing = 0.08f
            gravity = Gravity.CENTER
        }.also { promptTextView = it }

        val nameView = TextView(this).apply {
            text = callerName
            typeface = Typeface.create(Typeface.SANS_SERIF, Typeface.BOLD)
            setTextColor(AmadeusCallPalette.TEXT_HI)
            setTextSize(TypedValue.COMPLEX_UNIT_SP, if (isCompact) 22f else 25f)
            gravity = Gravity.CENTER
        }

        val subView = TextView(this).apply {
            text = "Amadeus System · 实时通话"
            setTextColor(AmadeusCallPalette.TEXT_2)
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 12f)
            letterSpacing = 0.06f
            gravity = Gravity.CENTER
        }

        val statusBadge = TextView(this).apply {
            text = "● 来电中…"
            typeface = Typeface.MONOSPACE
            setTextColor(AmadeusCallPalette.GOLD)
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 11.5f)
            letterSpacing = 0.1f
            gravity = Gravity.CENTER
            background = createStatusPillBackground(this@IncomingCallActivity, AmadeusCallPalette.CARD_STROKE)
            setPadding(dpToPx(14f), dpToPx(5f), dpToPx(14f), dpToPx(5f))
            accessibilityLiveRegion = View.ACCESSIBILITY_LIVE_REGION_POLITE
        }.also { statusBadgeView = it }

        val cardView = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            background = createAmadeusCardBackground(this@IncomingCallActivity)
            setPadding(dpToPx(18f), dpToPx(14f), dpToPx(18f), dpToPx(16f))
            contentDescription = "来电来源 $sourceLabel，留言：$message"
        }

        val cardHeader = LinearLayout(this).apply {
            orientation = LinearLayout.HORIZONTAL
            gravity = Gravity.CENTER_VERTICAL
        }
        val sourceLabelView = TextView(this).apply {
            text = sourceLabel
            typeface = Typeface.create(Typeface.SANS_SERIF, Typeface.BOLD)
            setTextColor(AmadeusCallPalette.AMBER)
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 11.5f)
        }
        val sourceTagView = TextView(this).apply {
            text = sourceTag
            typeface = Typeface.MONOSPACE
            setTextColor(AmadeusCallPalette.TEXT_3)
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 10f)
            letterSpacing = 0.16f
            gravity = Gravity.END
        }
        cardHeader.addView(
            sourceLabelView,
            LinearLayout.LayoutParams(0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f),
        )
        cardHeader.addView(
            sourceTagView,
            LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.WRAP_CONTENT,
                ViewGroup.LayoutParams.WRAP_CONTENT,
            ),
        )

        val msgView = TextView(this).apply {
            text = "「$message」"
            setTextColor(AmadeusCallPalette.TEXT)
            setTextSize(TypedValue.COMPLEX_UNIT_SP, if (isCompact) 14f else 15f)
            setLineSpacing(dpF(5f), 1f)
            setPadding(0, dpToPx(8f), 0, 0)
        }
        cardView.addView(
            cardHeader,
            LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT,
                ViewGroup.LayoutParams.WRAP_CONTENT,
            ),
        )
        cardView.addView(
            msgView,
            LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT,
                ViewGroup.LayoutParams.WRAP_CONTENT,
            ),
        )

        val screenWidthPx = resources.displayMetrics.widthPixels
        val availWidthPx = max(dpToPx(200f), screenWidthPx - basePadH * 2)
        val columnWidth = min(dpToPx(400f), availWidthPx)
        val maxPillWidth = if (isLandscape) {
            min(dpToPx(248f), max(dpToPx(176f), (availWidthPx - dpToPx(24f)) / 2))
        } else {
            min(dpToPx(264f), max(dpToPx(180f), columnWidth - dpToPx(16f)))
        }

        val acceptBtn = AmadeusGlowPillButton(this, primary = true).apply {
            setLabels("CONNECT", "接听")
            contentDescription = "接通实时通话"
            setOnClickListener { answerCall() }
        }.also { acceptButtonView = it }

        val declineBtn = AmadeusGlowPillButton(this, primary = false).apply {
            setLabels("CANCEL", "挂断")
            contentDescription = "稍后，挂断来电"
            setOnClickListener { dismissCall() }
        }.also { declineButtonView = it }

        val actionsBox = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            gravity = Gravity.CENTER_HORIZONTAL
        }
        actionsBox.addView(
            acceptBtn,
            LinearLayout.LayoutParams(maxPillWidth, ViewGroup.LayoutParams.WRAP_CONTENT),
        )
        actionsBox.addView(
            declineBtn,
            LinearLayout.LayoutParams(maxPillWidth, ViewGroup.LayoutParams.WRAP_CONTENT).apply {
                topMargin = dpToPx(if (isCompact) 10f else 14f)
            },
        )

        val countdownBar = AmadeusCountdownBarView(this).also { countdownBarView = it }
        val countdownText = TextView(this).apply {
            text = "${(AUTO_DISMISS_MS / 1000L)}s 后自动挂断"
            typeface = Typeface.MONOSPACE
            setTextColor(AmadeusCallPalette.TEXT_3)
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 11f)
            letterSpacing = 0.12f
            gravity = Gravity.CENTER
        }.also { countdownTextView = it }

        val countdownBox = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            gravity = Gravity.CENTER_HORIZONTAL
        }
        countdownBox.addView(
            countdownBar,
            LinearLayout.LayoutParams(min(maxPillWidth, dpToPx(196f)), dpToPx(3f)),
        )
        countdownBox.addView(
            countdownText,
            LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.WRAP_CONTENT,
                ViewGroup.LayoutParams.WRAP_CONTENT,
            ).apply {
                topMargin = dpToPx(8f)
            },
        )

        val contentRoot = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            gravity = Gravity.CENTER
        }

        val animatedGroups: List<View>
        if (isLandscape) {
            val splitRow = LinearLayout(this).apply {
                orientation = LinearLayout.HORIZONTAL
                gravity = Gravity.CENTER
            }
            val leftCol = LinearLayout(this).apply {
                orientation = LinearLayout.VERTICAL
                gravity = Gravity.CENTER
            }
            leftCol.addView(headerView)
            leftCol.addView(
                emblem,
                LinearLayout.LayoutParams(emblemWidth, emblemHeight).apply {
                    topMargin = dpToPx(8f)
                },
            )
            leftCol.addView(
                prompt,
                LinearLayout.LayoutParams(
                    ViewGroup.LayoutParams.WRAP_CONTENT,
                    ViewGroup.LayoutParams.WRAP_CONTENT,
                ).apply { topMargin = dpToPx(6f) },
            )
            leftCol.addView(
                nameView,
                LinearLayout.LayoutParams(
                    ViewGroup.LayoutParams.WRAP_CONTENT,
                    ViewGroup.LayoutParams.WRAP_CONTENT,
                ).apply { topMargin = dpToPx(4f) },
            )
            leftCol.addView(
                subView,
                LinearLayout.LayoutParams(
                    ViewGroup.LayoutParams.WRAP_CONTENT,
                    ViewGroup.LayoutParams.WRAP_CONTENT,
                ).apply { topMargin = dpToPx(3f) },
            )
            leftCol.addView(
                statusBadge,
                LinearLayout.LayoutParams(
                    ViewGroup.LayoutParams.WRAP_CONTENT,
                    ViewGroup.LayoutParams.WRAP_CONTENT,
                ).apply { topMargin = dpToPx(8f) },
            )

            val rightCol = LinearLayout(this).apply {
                orientation = LinearLayout.VERTICAL
                gravity = Gravity.CENTER_HORIZONTAL
            }
            rightCol.addView(
                cardView,
                LinearLayout.LayoutParams(
                    ViewGroup.LayoutParams.MATCH_PARENT,
                    ViewGroup.LayoutParams.WRAP_CONTENT,
                ),
            )
            rightCol.addView(
                actionsBox,
                LinearLayout.LayoutParams(
                    ViewGroup.LayoutParams.WRAP_CONTENT,
                    ViewGroup.LayoutParams.WRAP_CONTENT,
                ).apply { topMargin = dpToPx(16f) },
            )
            rightCol.addView(
                countdownBox,
                LinearLayout.LayoutParams(
                    ViewGroup.LayoutParams.WRAP_CONTENT,
                    ViewGroup.LayoutParams.WRAP_CONTENT,
                ).apply { topMargin = dpToPx(12f) },
            )

            splitRow.addView(
                leftCol,
                LinearLayout.LayoutParams(0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f),
            )
            splitRow.addView(
                rightCol,
                LinearLayout.LayoutParams(0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f).apply {
                    marginStart = dpToPx(24f)
                },
            )
            contentRoot.addView(
                splitRow,
                LinearLayout.LayoutParams(
                    min(dpToPx(740f), availWidthPx),
                    ViewGroup.LayoutParams.WRAP_CONTENT,
                ),
            )
            animatedGroups = listOf(leftCol, cardView, actionsBox, countdownBox)
        } else {
            val column = LinearLayout(this).apply {
                orientation = LinearLayout.VERTICAL
                gravity = Gravity.CENTER_HORIZONTAL
            }

            column.addView(headerView)
            column.addView(
                emblem,
                LinearLayout.LayoutParams(emblemWidth, emblemHeight).apply {
                    topMargin = dpToPx(if (isCompact) 10f else 18f)
                },
            )

            val identityGroup = LinearLayout(this).apply {
                orientation = LinearLayout.VERTICAL
                gravity = Gravity.CENTER_HORIZONTAL
            }
            identityGroup.addView(prompt)
            identityGroup.addView(
                nameView,
                LinearLayout.LayoutParams(
                    ViewGroup.LayoutParams.WRAP_CONTENT,
                    ViewGroup.LayoutParams.WRAP_CONTENT,
                ).apply { topMargin = dpToPx(6f) },
            )
            identityGroup.addView(
                subView,
                LinearLayout.LayoutParams(
                    ViewGroup.LayoutParams.WRAP_CONTENT,
                    ViewGroup.LayoutParams.WRAP_CONTENT,
                ).apply { topMargin = dpToPx(4f) },
            )
            identityGroup.addView(
                statusBadge,
                LinearLayout.LayoutParams(
                    ViewGroup.LayoutParams.WRAP_CONTENT,
                    ViewGroup.LayoutParams.WRAP_CONTENT,
                ).apply { topMargin = dpToPx(if (isCompact) 8f else 12f) },
            )

            column.addView(
                identityGroup,
                LinearLayout.LayoutParams(
                    ViewGroup.LayoutParams.MATCH_PARENT,
                    ViewGroup.LayoutParams.WRAP_CONTENT,
                ).apply { topMargin = dpToPx(if (isCompact) 6f else 10f) },
            )

            column.addView(
                cardView,
                LinearLayout.LayoutParams(
                    ViewGroup.LayoutParams.MATCH_PARENT,
                    ViewGroup.LayoutParams.WRAP_CONTENT,
                ).apply { topMargin = dpToPx(if (isCompact) 14f else 22f) },
            )

            column.addView(
                actionsBox,
                LinearLayout.LayoutParams(
                    ViewGroup.LayoutParams.WRAP_CONTENT,
                    ViewGroup.LayoutParams.WRAP_CONTENT,
                ).apply { topMargin = dpToPx(if (isCompact) 18f else 28f) },
            )

            column.addView(
                countdownBox,
                LinearLayout.LayoutParams(
                    ViewGroup.LayoutParams.WRAP_CONTENT,
                    ViewGroup.LayoutParams.WRAP_CONTENT,
                ).apply { topMargin = dpToPx(if (isCompact) 12f else 18f) },
            )

            contentRoot.addView(
                column,
                LinearLayout.LayoutParams(columnWidth, ViewGroup.LayoutParams.WRAP_CONTENT),
            )
            animatedGroups = listOf(headerView, identityGroup, cardView, actionsBox)
        }

        scrollView.addView(
            contentRoot,
            FrameLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT,
                ViewGroup.LayoutParams.WRAP_CONTENT,
            ),
        )
        root.addView(
            scrollView,
            FrameLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT,
                ViewGroup.LayoutParams.MATCH_PARENT,
            ),
        )

        scrollView.post { ViewCompat.requestApplyInsets(scrollView) }
        runStaggeredEntrance(animatedGroups)
        return root
    }

    private fun runStaggeredEntrance(groups: List<View>) {
        if (!animationsEnabled()) return
        val offsetPx = dpF(12f)
        val interpolator = DecelerateInterpolator()
        groups.forEachIndexed { index, view ->
            view.alpha = 0f
            view.translationY = offsetPx
            view.animate()
                .alpha(1f)
                .translationY(0f)
                .setStartDelay(index * 85L)
                .setDuration(280L)
                .setInterpolator(interpolator)
                .start()
        }
    }

    private fun answerCall() {
        if (answered) return
        if (visualState != IncomingCallVisualState.RINGING) return

        triggerConfirmHaptic()
        updateCallState(IncomingCallVisualState.CONNECTING)

        val source = currentSource
        val alarmId = currentAlarmId
        val owned = entry ?: return
        val dispatchId = owned.actionId
        val launch = {
            if (!answered && entry === owned && CallQuotes.finish(this, owned, true)) {
                answered = true
                stopTimers()
                stopVisualAnimations()
                stopAlerting()

                val deepLink = Uri.Builder()
                    .scheme("amadeus")
                    .authority(if (alarmId.startsWith("appointment:")) "chat" else "call")
                    .apply {
                        if (!alarmId.startsWith("appointment:")) {
                            appendQueryParameter("source", source)
                            appendQueryParameter("alarmId", alarmId)
                            appendQueryParameter("answered", "1")
                        }
                    }
                    .build()
                val intent = Intent(Intent.ACTION_VIEW, deepLink, this, MainActivity::class.java).apply {
                    addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_SINGLE_TOP or Intent.FLAG_ACTIVITY_CLEAR_TOP)
                    putExtra(EXTRA_FROM_CALL, true)
                    putExtra(EXTRA_SOURCE, source)
                    putExtra(EXTRA_ALARM_ID, alarmId)

                    putExtra(EXTRA_ANSWERED, true)
                    putExtra(EXTRA_CALL_DISPATCH_ID, dispatchId)
                }
                startActivity(intent)
                finish()
            }
        }

        val km = getSystemService(Context.KEYGUARD_SERVICE) as KeyguardManager
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O && km.isKeyguardLocked) {
            // Pause ringtone and timers while the system unlock prompt is shown; resume if user cancels.
            stopTimers()
            stopAlerting()
            km.requestDismissKeyguard(
                this,
                object : KeyguardManager.KeyguardDismissCallback() {
                    override fun onDismissSucceeded() {
                        launch()
                    }

                    override fun onDismissCancelled() {
                        // M3: User explicitly cancelled unlocking — keep incoming call screen active
                        // instead of launching MainActivity in the background.
                        if (entry === owned && !isFinishing && !isDestroyed) {
                            updateCallState(IncomingCallVisualState.RINGING)
                            startTimers()
                            startAlerting()
                        }
                    }

                    override fun onDismissError() {
                        // M3: Keyguard dismiss failed — dismiss cleanly instead of launching MainActivity.
                        if (entry === owned) dismissCall()
                    }
                },
            )
        } else {
            launch()
        }
    }

    private fun dismissCall() {
        if (visualState == IncomingCallVisualState.DISMISSED) return
        entry?.let { Appointments.event(this, it, "declined") }
        updateCallState(IncomingCallVisualState.DISMISSED)
        stopTimers()
        stopVisualAnimations()
        stopAlerting()
        cancelNotification()
        finish()
    }

    private fun cancelNotification() {
        entry?.let { CallQuotes.finish(this, it, false) }
        entry = null
    }

    private fun triggerConfirmHaptic() {
        runCatching {
            val v = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
                (getSystemService(Context.VIBRATOR_MANAGER_SERVICE) as VibratorManager).defaultVibrator
            } else {
                @Suppress("DEPRECATION")
                getSystemService(Context.VIBRATOR_SERVICE) as Vibrator
            }
            v.vibrate(VibrationEffect.createOneShot(28L, VibrationEffect.DEFAULT_AMPLITUDE))
        }
    }

    private fun startAlerting() {
        // An appointment's notification is its sole audible alert. Reopening
        // the activity (including keyguard retries) must not start another.
        if (currentAlarmId.startsWith("appointment:")) return
        runCatching {
            // L11: Match system alert stream/sound to source: scheduled alarms use TYPE_ALARM
            // + USAGE_ALARM while proactive incoming calls use TYPE_RINGTONE + USAGE_NOTIFICATION_RINGTONE.
            val isAlarm = currentSource.equals("alarm", ignoreCase = true)
            val uri = if (isAlarm) {
                RingtoneManager.getDefaultUri(RingtoneManager.TYPE_ALARM)
                    ?: RingtoneManager.getDefaultUri(RingtoneManager.TYPE_RINGTONE)
            } else {
                RingtoneManager.getDefaultUri(RingtoneManager.TYPE_RINGTONE)
                    ?: RingtoneManager.getDefaultUri(RingtoneManager.TYPE_ALARM)
            }
            val usage = if (isAlarm) {
                AudioAttributes.USAGE_ALARM
            } else {
                AudioAttributes.USAGE_NOTIFICATION_RINGTONE
            }
            ringtone = RingtoneManager.getRingtone(this, uri)?.apply {
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) {
                    isLooping = true
                }
                audioAttributes = AudioAttributes.Builder()
                    .setUsage(usage)
                    .setContentType(AudioAttributes.CONTENT_TYPE_SONIFICATION)
                    .build()
                play()
            }
        }
        runCatching {
            vibrator = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
                (getSystemService(Context.VIBRATOR_MANAGER_SERVICE) as VibratorManager).defaultVibrator
            } else {
                @Suppress("DEPRECATION")
                getSystemService(Context.VIBRATOR_SERVICE) as Vibrator
            }
            val pattern = longArrayOf(0, 600, 400, 600, 1200)
            vibrator?.vibrate(VibrationEffect.createWaveform(pattern, 0))
        }
    }

    private fun stopAlerting() {
        runCatching { ringtone?.stop() }
        ringtone = null
        runCatching { vibrator?.cancel() }
        vibrator = null
    }
}
