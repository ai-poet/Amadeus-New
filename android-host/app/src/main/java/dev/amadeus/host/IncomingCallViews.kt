package dev.amadeus.host

import android.animation.ValueAnimator
import android.content.Context
import android.graphics.Canvas
import android.graphics.Color
import android.graphics.LinearGradient
import android.graphics.Paint
import android.graphics.RadialGradient
import android.graphics.Rect
import android.graphics.RectF
import android.graphics.Shader
import android.graphics.Typeface
import android.graphics.drawable.Drawable
import android.graphics.drawable.GradientDrawable
import android.provider.Settings
import android.util.TypedValue
import android.view.Gravity
import android.view.View
import android.view.animation.DecelerateInterpolator
import android.view.animation.LinearInterpolator
import android.widget.LinearLayout
import android.widget.TextView
import androidx.core.content.ContextCompat
import kotlin.math.PI
import kotlin.math.max
import kotlin.math.min
import kotlin.math.roundToInt
import kotlin.math.sin

internal enum class IncomingCallVisualState {
    RINGING,
    CONNECTING,
    DISMISSED,
}

internal object AmadeusCallPalette {
    val BG: Int = Color.parseColor("#000000")
    val BG_OLIVE_TOP: Int = Color.parseColor("#1D1909")
    val BG_OLIVE_MID: Int = Color.parseColor("#080804")
    val CARD_BG: Int = Color.parseColor("#D815130E")
    val CARD_STROKE: Int = Color.parseColor("#544828")
    val GOLD: Int = Color.parseColor("#FFD700")
    val GOLD_HI: Int = Color.parseColor("#FFE455")
    val GOLD_LO: Int = Color.parseColor("#C9A227")
    val GOLD_DIM: Int = Color.parseColor("#D4AF37")
    val AMBER: Int = Color.parseColor("#FFC412")
    val TEAL: Int = Color.parseColor("#03D5B7")
    val CRIMSON: Int = Color.parseColor("#DC143C")
    val CRIMSON_TEXT: Int = Color.parseColor("#F5C6A8")
    val TEXT_HI: Int = Color.parseColor("#FFFFFF")
    val TEXT: Int = Color.parseColor("#EFEFEF")
    val TEXT_2: Int = Color.parseColor("#A59F90")
    val TEXT_3: Int = Color.parseColor("#837D6D")
    val LINE: Int = Color.parseColor("#2C2B28")
}

internal fun Context.dpF(dp: Float): Float =
    TypedValue.applyDimension(TypedValue.COMPLEX_UNIT_DIP, dp, resources.displayMetrics)

internal fun Context.dpToPx(dp: Float): Int = dpF(dp).roundToInt()

internal fun Context.animationsEnabled(): Boolean =
    runCatching {
        Settings.Global.getFloat(contentResolver, Settings.Global.ANIMATOR_DURATION_SCALE, 1f) > 0f
    }.getOrDefault(true)

internal fun createAmadeusCardBackground(context: Context): GradientDrawable =
    GradientDrawable().apply {
        shape = GradientDrawable.RECTANGLE
        cornerRadius = context.dpF(8f)
        setColor(AmadeusCallPalette.CARD_BG)
        setStroke(max(1, context.dpToPx(1f)), AmadeusCallPalette.CARD_STROKE)
    }

internal fun createStatusPillBackground(context: Context, strokeColor: Int): GradientDrawable =
    GradientDrawable().apply {
        shape = GradientDrawable.RECTANGLE
        cornerRadius = context.dpF(16f)
        setColor(Color.parseColor("#CC14120D"))
        setStroke(max(1, context.dpToPx(1f)), strokeColor)
    }

/**
 * Full-bleed dark-olive / warm-gold atmospheric backdrop for [IncomingCallActivity].
 * Draws an off-center top-left warm glow, subtle CRT scanlines, and an edge vignette
 * scaled dynamically to any portrait, landscape, or tablet viewport.
 */
internal class AmadeusCallBackdropView(context: Context) : View(context) {

    private val basePaint = Paint(Paint.ANTI_ALIAS_FLAG)
    private val cornerGlowPaint = Paint(Paint.ANTI_ALIAS_FLAG)
    private val centerGlowPaint = Paint(Paint.ANTI_ALIAS_FLAG)
    private val scanlinePaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        color = Color.argb(12, 255, 215, 0)
        strokeWidth = context.dpF(1f)
    }
    private val vignettePaint = Paint(Paint.ANTI_ALIAS_FLAG)
    private val scanStepPx = max(3f, context.dpF(4f))

    private var ambientAnimator: ValueAnimator? = null
    private var ambientBreath: Float = 0.5f

    init {
        importantForAccessibility = IMPORTANT_FOR_ACCESSIBILITY_NO
    }

    override fun onSizeChanged(w: Int, h: Int, oldw: Int, oldh: Int) {
        super.onSizeChanged(w, h, oldw, oldh)
        if (w <= 0 || h <= 0) return

        val wf = w.toFloat()
        val hf = h.toFloat()
        val maxDim = max(wf, hf)
        val minDim = min(wf, hf)

        basePaint.shader = LinearGradient(
            0f,
            0f,
            wf * 0.85f,
            hf,
            intArrayOf(
                AmadeusCallPalette.BG_OLIVE_TOP,
                AmadeusCallPalette.BG_OLIVE_MID,
                AmadeusCallPalette.BG,
            ),
            floatArrayOf(0f, 0.42f, 1f),
            Shader.TileMode.CLAMP,
        )

        cornerGlowPaint.shader = RadialGradient(
            wf * 0.08f,
            hf * 0.03f,
            max(1f, maxDim * 0.84f),
            intArrayOf(
                Color.argb(112, 168, 136, 26),
                Color.argb(48, 96, 76, 14),
                Color.TRANSPARENT,
            ),
            floatArrayOf(0f, 0.44f, 1f),
            Shader.TileMode.CLAMP,
        )

        centerGlowPaint.shader = RadialGradient(
            wf * 0.50f,
            hf * 0.24f,
            max(1f, minDim * 0.68f),
            intArrayOf(
                Color.argb(38, 255, 215, 0),
                Color.argb(14, 212, 175, 55),
                Color.TRANSPARENT,
            ),
            floatArrayOf(0f, 0.48f, 1f),
            Shader.TileMode.CLAMP,
        )

        vignettePaint.shader = RadialGradient(
            wf * 0.50f,
            hf * 0.42f,
            max(1f, maxDim * 0.78f),
            intArrayOf(
                Color.TRANSPARENT,
                Color.argb(44, 0, 0, 0),
                Color.argb(190, 0, 0, 0),
            ),
            floatArrayOf(0.40f, 0.74f, 1f),
            Shader.TileMode.CLAMP,
        )
    }

    override fun onDraw(canvas: Canvas) {
        super.onDraw(canvas)
        val wf = width.toFloat()
        val hf = height.toFloat()
        if (wf <= 0f || hf <= 0f) return

        canvas.drawRect(0f, 0f, wf, hf, basePaint)

        cornerGlowPaint.alpha = (212 + (43f * ambientBreath).roundToInt()).coerceIn(0, 255)
        canvas.drawRect(0f, 0f, wf, hf, cornerGlowPaint)

        centerGlowPaint.alpha = (180 + (75f * ambientBreath).roundToInt()).coerceIn(0, 255)
        canvas.drawRect(0f, 0f, wf, hf, centerGlowPaint)

        var y = 0f
        while (y < hf) {
            canvas.drawLine(0f, y, wf, y, scanlinePaint)
            y += scanStepPx
        }

        canvas.drawRect(0f, 0f, wf, hf, vignettePaint)
    }

    fun startAmbientAnimation() {
        stopAmbientAnimation()
        if (!context.animationsEnabled()) {
            ambientBreath = 0.6f
            invalidate()
            return
        }
        ambientAnimator = ValueAnimator.ofFloat(0f, 1f).apply {
            duration = 5_200L
            repeatCount = ValueAnimator.INFINITE
            interpolator = LinearInterpolator()
            addUpdateListener { anim ->
                val t = anim.animatedValue as Float
                ambientBreath = (0.5f + 0.5f * sin(t * 2.0 * PI).toFloat())
                invalidate()
            }
            start()
        }
    }

    fun stopAmbientAnimation() {
        ambientAnimator?.cancel()
        ambientAnimator = null
    }

    override fun onDetachedFromWindow() {
        stopAmbientAnimation()
        super.onDetachedFromWindow()
    }
}

/**
 * Centered glowing Amadeus wordmark with soft concentric pulse rings and entrance flicker.
 * Reuses the existing [R.drawable.ic_launcher_foreground] asset without introducing new files.
 */
internal class AmadeusEmblemHaloView(context: Context) : View(context) {

    private val logoDrawable: Drawable? =
        ContextCompat.getDrawable(context, R.drawable.ic_launcher_foreground)?.mutate()
    private val coreGlowPaint = Paint(Paint.ANTI_ALIAS_FLAG)
    private val connectingGlowPaint = Paint(Paint.ANTI_ALIAS_FLAG)
    private val ringPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        style = Paint.Style.STROKE
        strokeWidth = context.dpF(1.3f)
        color = AmadeusCallPalette.GOLD
    }

    private var state: IncomingCallVisualState = IncomingCallVisualState.RINGING
    private var pulsePhase: Float = 0f
    private var flickerFactor: Float = 1f
    private var pulseAnimator: ValueAnimator? = null
    private var flickerAnimator: ValueAnimator? = null

    init {
        importantForAccessibility = IMPORTANT_FOR_ACCESSIBILITY_NO
    }

    override fun onSizeChanged(w: Int, h: Int, oldw: Int, oldh: Int) {
        super.onSizeChanged(w, h, oldw, oldh)
        if (w <= 0 || h <= 0) return

        val cx = w * 0.5f
        val cy = h * 0.5f
        val radius = max(1f, min(w, h) * 0.50f)

        coreGlowPaint.shader = RadialGradient(
            cx,
            cy,
            radius,
            intArrayOf(
                Color.argb(72, 255, 215, 0),
                Color.argb(28, 212, 175, 55),
                Color.TRANSPARENT,
            ),
            floatArrayOf(0f, 0.52f, 1f),
            Shader.TileMode.CLAMP,
        )

        connectingGlowPaint.shader = RadialGradient(
            cx,
            cy,
            radius * 1.05f,
            intArrayOf(
                Color.argb(92, 255, 228, 85),
                Color.argb(38, 3, 213, 183),
                Color.TRANSPARENT,
            ),
            floatArrayOf(0f, 0.56f, 1f),
            Shader.TileMode.CLAMP,
        )
    }

    override fun onDraw(canvas: Canvas) {
        super.onDraw(canvas)
        val wf = width.toFloat()
        val hf = height.toFloat()
        if (wf <= 0f || hf <= 0f) return

        val cx = wf * 0.5f
        val cy = hf * 0.5f
        val minDim = min(wf, hf)
        val breath = 0.5f + 0.5f * sin(pulsePhase * 2.0 * PI).toFloat()

        when (state) {
            IncomingCallVisualState.RINGING -> {
                coreGlowPaint.alpha = (180 + (75f * breath).roundToInt()).coerceIn(0, 255)
                canvas.drawCircle(cx, cy, minDim * 0.50f, coreGlowPaint)

                if (context.animationsEnabled()) {
                    drawPulseRing(canvas, cx, cy, minDim, pulsePhase)
                    drawPulseRing(canvas, cx, cy, minDim, (pulsePhase + 0.5f) % 1f)
                }
            }

            IncomingCallVisualState.CONNECTING -> {
                connectingGlowPaint.alpha = 240
                canvas.drawCircle(cx, cy, minDim * 0.52f, connectingGlowPaint)
            }

            IncomingCallVisualState.DISMISSED -> {
                coreGlowPaint.alpha = 64
                canvas.drawCircle(cx, cy, minDim * 0.44f, coreGlowPaint)
            }
        }

        val drawable = logoDrawable ?: return
        // ic_launcher_foreground.png (432x432) has an adaptive-icon safe margin around
        // the 264x191 visible wordmark; scaling the square bounds up trims excess dead space.
        val baseScale = when (state) {
            IncomingCallVisualState.RINGING -> 0.985f + 0.018f * breath
            IncomingCallVisualState.CONNECTING -> 1.025f
            IncomingCallVisualState.DISMISSED -> 0.96f
        }
        val drawSquare = min(wf * 1.08f, hf * 1.46f) * baseScale
        val half = (drawSquare * 0.5f).roundToInt()
        val cxi = cx.roundToInt()
        val cyi = cy.roundToInt()
        drawable.setBounds(cxi - half, cyi - half, cxi + half, cyi + half)

        val baseAlpha = when (state) {
            IncomingCallVisualState.RINGING -> (224 + (31f * breath).roundToInt())
            IncomingCallVisualState.CONNECTING -> 255
            IncomingCallVisualState.DISMISSED -> 140
        }
        drawable.alpha = (baseAlpha * flickerFactor).roundToInt().coerceIn(0, 255)
        drawable.draw(canvas)
    }

    private fun drawPulseRing(
        canvas: Canvas,
        cx: Float,
        cy: Float,
        minDim: Float,
        phase: Float,
    ) {
        val eased = 1f - (1f - phase) * (1f - phase)
        val radius = minDim * (0.28f + 0.21f * eased)
        val alpha = ((1f - phase) * (1f - phase) * 92f).roundToInt().coerceIn(0, 255)
        if (alpha <= 0) return
        ringPaint.alpha = alpha
        canvas.drawCircle(cx, cy, radius, ringPaint)
    }

    fun setVisualState(newState: IncomingCallVisualState, playFlicker: Boolean = false) {
        state = newState
        if (state == IncomingCallVisualState.RINGING) {
            startAnimations(playFlicker = playFlicker)
        } else {
            stopAnimations()
            flickerFactor = 1f
            invalidate()
        }
    }

    fun startAnimations(playFlicker: Boolean = true) {
        stopAnimations()
        if (!context.animationsEnabled()) {
            flickerFactor = 1f
            pulsePhase = 0.25f
            invalidate()
            return
        }

        if (playFlicker) {
            flickerAnimator = ValueAnimator.ofFloat(0f, 1f).apply {
                duration = 520L
                interpolator = LinearInterpolator()
                addUpdateListener { anim ->
                    val t = anim.animatedValue as Float
                    flickerFactor = when {
                        t < 0.22f -> (t / 0.22f) * 0.88f
                        t < 0.36f -> 0.44f
                        t < 0.58f -> 0.96f
                        t < 0.72f -> 0.74f
                        else -> 0.74f + ((t - 0.72f) / 0.28f) * 0.26f
                    }
                    invalidate()
                }
                start()
            }
        } else {
            flickerFactor = 1f
        }

        pulseAnimator = ValueAnimator.ofFloat(0f, 1f).apply {
            duration = 2_800L
            repeatCount = ValueAnimator.INFINITE
            interpolator = LinearInterpolator()
            addUpdateListener { anim ->
                pulsePhase = anim.animatedValue as Float
                invalidate()
            }
            start()
        }
    }

    fun stopAnimations() {
        flickerAnimator?.cancel()
        flickerAnimator = null
        pulseAnimator?.cancel()
        pulseAnimator = null
    }

    override fun onDetachedFromWindow() {
        stopAnimations()
        super.onDetachedFromWindow()
    }
}

/**
 * Glowing Amadeus capsule action button drawn natively with Canvas (no extra assets).
 * Supports primary (gold CONNECT) and secondary (crimson-gold CANCEL) styling,
 * press-scale feedback (0.96), active connecting glow, and keyboard/D-pad focus ring.
 */
internal class AmadeusGlowPillButton(
    context: Context,
    private val primary: Boolean,
) : LinearLayout(context) {

    private val pillRect = RectF()
    private val glowRect = RectF()
    private val fillPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply { style = Paint.Style.FILL }
    private val borderPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        style = Paint.Style.STROKE
        strokeWidth = context.dpF(1.6f)
    }
    private val haloPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        style = Paint.Style.STROKE
    }
    private val focusPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        style = Paint.Style.STROKE
        strokeWidth = context.dpF(2f)
        color = AmadeusCallPalette.GOLD
    }

    private var normalFillShader: LinearGradient? = null
    private var activeFillShader: RadialGradient? = null
    private val glowInset = context.dpF(5f)
    private val pressInterpolator = DecelerateInterpolator()
    private val haloStepsNormal = floatArrayOf(1.2f, 2.6f)
    private val haloStepsActive = floatArrayOf(1.2f, 2.8f, 4.4f)
    private val haloAlphasNormal = intArrayOf(68, 30)
    private val haloAlphasActive = intArrayOf(110, 66, 34)

    private val enLabelView: TextView
    private val dotView: TextView
    private val zhLabelView: TextView

    init {
        orientation = HORIZONTAL
        gravity = Gravity.CENTER
        isClickable = true
        isFocusable = true
        minimumHeight = context.dpToPx(54f)
        setWillNotDraw(false)
        setPadding(
            context.dpToPx(22f),
            context.dpToPx(12f),
            context.dpToPx(22f),
            context.dpToPx(12f),
        )

        val textColor = if (primary) AmadeusCallPalette.GOLD_HI else AmadeusCallPalette.CRIMSON_TEXT
        val dotColor = if (primary) AmadeusCallPalette.GOLD_DIM else Color.parseColor("#A65B5B")

        enLabelView = TextView(context).apply {
            typeface = Typeface.create(Typeface.MONOSPACE, Typeface.BOLD)
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 15f)
            letterSpacing = 0.16f
            setTextColor(textColor)
        }
        dotView = TextView(context).apply {
            text = "·"
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 14f)
            setTextColor(dotColor)
            setPadding(context.dpToPx(8f), 0, context.dpToPx(8f), 0)
        }
        zhLabelView = TextView(context).apply {
            typeface = Typeface.SANS_SERIF
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 14f)
            setTextColor(textColor)
        }

        addView(enLabelView)
        addView(dotView)
        addView(zhLabelView)
    }

    fun setLabels(english: String, chinese: String) {
        enLabelView.text = english
        zhLabelView.text = chinese
    }

    override fun onSizeChanged(w: Int, h: Int, oldw: Int, oldh: Int) {
        super.onSizeChanged(w, h, oldw, oldh)
        if (w <= 0 || h <= 0) return

        val wf = w.toFloat()
        val hf = h.toFloat()
        pillRect.set(glowInset, glowInset, wf - glowInset, hf - glowInset)

        normalFillShader = if (primary) {
            LinearGradient(
                0f,
                pillRect.top,
                0f,
                pillRect.bottom,
                Color.parseColor("#241C08"),
                Color.parseColor("#0D0A04"),
                Shader.TileMode.CLAMP,
            )
        } else {
            LinearGradient(
                0f,
                pillRect.top,
                0f,
                pillRect.bottom,
                Color.parseColor("#210E11"),
                Color.parseColor("#0D0708"),
                Shader.TileMode.CLAMP,
            )
        }

        activeFillShader = RadialGradient(
            wf * 0.5f,
            hf * 0.5f,
            max(1f, wf * 0.58f),
            if (primary) {
                intArrayOf(
                    Color.parseColor("#6E1A08"),
                    Color.parseColor("#3E0E05"),
                    Color.parseColor("#180603"),
                )
            } else {
                intArrayOf(
                    Color.parseColor("#741222"),
                    Color.parseColor("#420912"),
                    Color.parseColor("#190408"),
                )
            },
            floatArrayOf(0f, 0.58f, 1f),
            Shader.TileMode.CLAMP,
        )
    }

    override fun onDraw(canvas: Canvas) {
        val wf = width.toFloat()
        val hf = height.toFloat()
        if (wf <= 0f || hf <= 0f) {
            super.onDraw(canvas)
            return
        }

        val highlighted = isPressed || isActivated
        val corner = pillRect.height() * 0.5f

        val baseHaloColor = when {
            primary && highlighted -> Color.rgb(255, 165, 24)
            primary -> Color.rgb(255, 185, 0)
            highlighted -> Color.rgb(228, 48, 72)
            else -> Color.rgb(198, 78, 56)
        }

        val haloSteps = if (highlighted) haloStepsActive else haloStepsNormal
        val haloAlphas = if (highlighted) haloAlphasActive else haloAlphasNormal

        for (i in haloSteps.indices) {
            val expand = context.dpF(haloSteps[i])
            glowRect.set(
                pillRect.left - expand * 0.5f,
                pillRect.top - expand * 0.5f,
                pillRect.right + expand * 0.5f,
                pillRect.bottom + expand * 0.5f,
            )
            haloPaint.color = Color.argb(
                haloAlphas[i],
                Color.red(baseHaloColor),
                Color.green(baseHaloColor),
                Color.blue(baseHaloColor),
            )
            haloPaint.strokeWidth = context.dpF(2.2f)
            canvas.drawRoundRect(glowRect, glowRect.height() * 0.5f, glowRect.height() * 0.5f, haloPaint)
        }

        fillPaint.shader = if (highlighted) activeFillShader else normalFillShader
        canvas.drawRoundRect(pillRect, corner, corner, fillPaint)

        borderPaint.color = when {
            primary && highlighted -> Color.parseColor("#FFF08A")
            primary -> AmadeusCallPalette.GOLD
            highlighted -> Color.parseColor("#FF687A")
            else -> Color.parseColor("#C76E3A")
        }
        canvas.drawRoundRect(pillRect, corner, corner, borderPaint)

        if (isFocused) {
            val focusExpand = context.dpF(3f)
            glowRect.set(
                pillRect.left - focusExpand,
                pillRect.top - focusExpand,
                pillRect.right + focusExpand,
                pillRect.bottom + focusExpand,
            )
            canvas.drawRoundRect(glowRect, glowRect.height() * 0.5f, glowRect.height() * 0.5f, focusPaint)
        }

        super.onDraw(canvas)
    }

    override fun setPressed(pressed: Boolean) {
        val changed = isPressed != pressed
        super.setPressed(pressed)
        if (changed) {
            updatePressScale()
            invalidate()
        }
    }

    override fun setActivated(activated: Boolean) {
        val changed = isActivated != activated
        super.setActivated(activated)
        if (changed) {
            updatePressScale()
            updateVisualAlpha()
            invalidate()
        }
    }

    override fun setEnabled(enabled: Boolean) {
        val changed = isEnabled != enabled
        super.setEnabled(enabled)
        if (changed) {
            updatePressScale()
            updateVisualAlpha()
            invalidate()
        }
    }

    override fun onFocusChanged(gainFocus: Boolean, direction: Int, previouslyFocusedRect: Rect?) {
        super.onFocusChanged(gainFocus, direction, previouslyFocusedRect)
        invalidate()
    }

    private fun updatePressScale() {
        val target = if (isEnabled && isPressed) 0.96f else 1f
        if (!context.animationsEnabled()) {
            scaleX = target
            scaleY = target
            return
        }
        animate()
            .scaleX(target)
            .scaleY(target)
            .setDuration(140L)
            .setInterpolator(pressInterpolator)
            .start()
    }

    private fun updateVisualAlpha() {
        alpha = if (isEnabled || isActivated) 1f else 0.42f
    }
}

/**
 * Hairline glowing gold countdown bar draining smoothly across the 60s auto-dismiss window.
 */
internal class AmadeusCountdownBarView(context: Context) : View(context) {

    private val trackRect = RectF()
    private val fillRect = RectF()
    private val trackPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        color = Color.argb(38, 255, 215, 0)
    }
    private val fillPaint = Paint(Paint.ANTI_ALIAS_FLAG)
    private var progress: Float = 1f

    init {
        importantForAccessibility = IMPORTANT_FOR_ACCESSIBILITY_NO
    }

    fun setProgress(value: Float) {
        val clamped = value.coerceIn(0f, 1f)
        if (clamped != progress) {
            progress = clamped
            invalidate()
        }
    }

    override fun onSizeChanged(w: Int, h: Int, oldw: Int, oldh: Int) {
        super.onSizeChanged(w, h, oldw, oldh)
        if (w <= 0 || h <= 0) return
        fillPaint.shader = LinearGradient(
            0f,
            0f,
            w.toFloat(),
            0f,
            AmadeusCallPalette.GOLD_LO,
            AmadeusCallPalette.GOLD_HI,
            Shader.TileMode.CLAMP,
        )
    }

    override fun onDraw(canvas: Canvas) {
        super.onDraw(canvas)
        val wf = width.toFloat()
        val hf = height.toFloat()
        if (wf <= 0f || hf <= 0f) return

        val radius = hf * 0.5f
        trackRect.set(0f, 0f, wf, hf)
        canvas.drawRoundRect(trackRect, radius, radius, trackPaint)

        if (progress > 0f) {
            fillRect.set(0f, 0f, wf * progress, hf)
            canvas.drawRoundRect(fillRect, radius, radius, fillPaint)
        }
    }
}

// TextView and NotificationCompat receive plain text, never markup.
internal fun plainCallText(value: String): String {
    val text = value.replace(Regex("[\\s\\p{Cc}\\p{Cf}]+"), " ").trim()
    return text.substring(0, text.offsetByCodePoints(0, minOf(160, text.codePointCount(0, text.length))))
}
