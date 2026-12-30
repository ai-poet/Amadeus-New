package dev.amadeus.host

import android.Manifest
import android.app.AppOpsManager
import android.app.KeyguardManager
import android.app.usage.UsageEvents
import android.app.usage.UsageStatsManager
import android.content.Context
import android.content.pm.PackageManager
import android.os.Build
import android.os.Handler
import android.os.HandlerThread
import android.os.PowerManager
import android.os.Process
import org.json.JSONObject
import java.time.Instant
import java.time.LocalDate
import java.time.ZoneId

/**
 * Pure JVM-testable resolver for foreground package determination across
 * real-time UsageEvents (ACTIVITY_RESUMED), queryUsageStats (lastTimeUsed +
 * totalTimeInForeground), and freshness-bounded cached state.
 */
object ForegroundPackageResolver {
    const val DEFAULT_CACHE_MAX_AGE_MS = 2 * 60 * 1000L // 2 minutes freshness cap (N2)

    data class EventSample(
        val packageName: String,
        val className: String = "",
        val isForeground: Boolean,
        val timestampMs: Long,
    )

    data class UsageStatSample(
        val packageName: String,
        val lastTimeUsedMs: Long,
        val totalTimeInForegroundMs: Long = 0L,
    )

    data class ResolvedCandidate(
        val packageName: String,
        val timestampMs: Long,
        val totalTimeInForegroundMs: Long = 0L,
        val fromForegroundGrowth: Boolean = false,
    )

    fun resolveFromEventsWithTimestamp(
        events: List<EventSample>,
        ignoredPackages: Set<String>,
        ignoredClasses: Set<String> = emptySet(),
    ): ResolvedCandidate? {
        var latestPkg = ""
        var latestTs = Long.MIN_VALUE
        for (ev in events) {
            if (!ev.isForeground) continue
            val pkg = ev.packageName.trim()
            if (pkg.isEmpty() || pkg in ignoredPackages) continue
            val cls = ev.className.trim()
            if (cls.isNotEmpty() && cls in ignoredClasses) continue
            if (ev.timestampMs >= latestTs) {
                latestPkg = pkg
                latestTs = ev.timestampMs
            }
        }
        return if (latestPkg.isNotEmpty()) ResolvedCandidate(latestPkg, latestTs) else null
    }

    fun resolveFromEvents(
        events: List<EventSample>,
        ignoredPackages: Set<String>,
        ignoredClasses: Set<String> = emptySet(),
    ): String {
        return resolveFromEventsWithTimestamp(events, ignoredPackages, ignoredClasses)?.packageName.orEmpty()
    }

    /**
     * Selects the most credible foreground app from queryUsageStats entries using both
     * lastTimeUsed and totalTimeInForeground (requiring totalTimeInForeground > 0 by
     * default so background-only services never masquerade as the foreground app).
     * When [previousTotalForegroundMs] is supplied, an app whose totalTimeInForeground
     * strictly grew since the previous probe is treated as actively running right now.
     */
    fun resolveFromUsageStatsWithDetail(
        stats: List<UsageStatSample>,
        ignoredPackages: Set<String>,
        minLastTimeUsedMs: Long = 0L,
        nowMs: Long = 0L,
        previousTotalForegroundMs: Map<String, Long> = emptyMap(),
        requirePositiveForegroundTime: Boolean = true,
    ): ResolvedCandidate? {
        var growingPkg = ""
        var growingDelta = 0L
        var growingTs = Long.MIN_VALUE
        var growingTotal = 0L

        var latestPkg = ""
        var latestTs = minLastTimeUsedMs
        var latestTotal = -1L

        for (st in stats) {
            val pkg = st.packageName.trim()
            if (pkg.isEmpty() || pkg in ignoredPackages) continue
            if (requirePositiveForegroundTime && st.totalTimeInForegroundMs <= 0L) continue

            val prevTotal = previousTotalForegroundMs[pkg]
            if (prevTotal != null && st.totalTimeInForegroundMs > prevTotal) {
                val delta = st.totalTimeInForegroundMs - prevTotal
                if (delta > growingDelta || (delta == growingDelta && st.lastTimeUsedMs > growingTs)) {
                    growingPkg = pkg
                    growingDelta = delta
                    growingTs = maxOf(st.lastTimeUsedMs, nowMs)
                    growingTotal = st.totalTimeInForegroundMs
                }
            }

            if (st.lastTimeUsedMs > latestTs ||
                (st.lastTimeUsedMs == latestTs && latestPkg.isNotEmpty() && st.totalTimeInForegroundMs > latestTotal)
            ) {
                latestPkg = pkg
                latestTs = st.lastTimeUsedMs
                latestTotal = st.totalTimeInForegroundMs
            }
        }

        if (growingPkg.isNotEmpty()) {
            return ResolvedCandidate(
                packageName = growingPkg,
                timestampMs = growingTs,
                totalTimeInForegroundMs = growingTotal,
                fromForegroundGrowth = true,
            )
        }
        return if (latestPkg.isNotEmpty()) {
            ResolvedCandidate(
                packageName = latestPkg,
                timestampMs = latestTs,
                totalTimeInForegroundMs = maxOf(0L, latestTotal),
            )
        } else {
            null
        }
    }

    fun resolveFromUsageStats(
        stats: List<UsageStatSample>,
        ignoredPackages: Set<String>,
        minLastTimeUsedMs: Long = 0L,
        requirePositiveForegroundTime: Boolean = true,
    ): String {
        return resolveFromUsageStatsWithDetail(
            stats = stats,
            ignoredPackages = ignoredPackages,
            minLastTimeUsedMs = minLastTimeUsedMs,
            requirePositiveForegroundTime = requirePositiveForegroundTime,
        )?.packageName.orEmpty()
    }

    /**
     * Picks the single most trustworthy foreground candidate by combining:
     *   1. Real-time ACTIVITY_RESUMED event candidate (exact timestamp, ignores trampoline classes)
     *   2. queryUsageStats candidate (by totalTimeInForeground growth and lastTimeUsed)
     *   3. Freshness-bounded cached package (ONLY when allowed AND age <= [cacheMaxAgeMs])
     *
     * Returns pair of (packageName, observedFromOS). Callers MUST only refresh cache
     * timestamps when observedFromOS == true so stale caches naturally expire.
     */
    fun resolveMostCredible(
        eventCandidate: ResolvedCandidate?,
        usageStatCandidate: ResolvedCandidate?,
        cachedPackage: String,
        cachedAtMs: Long,
        nowMs: Long,
        allowCachedFallback: Boolean,
        cacheMaxAgeMs: Long = DEFAULT_CACHE_MAX_AGE_MS,
    ): Pair<String, Boolean> {
        val chosen: ResolvedCandidate? = when {
            eventCandidate != null && usageStatCandidate != null -> {
                when {
                    usageStatCandidate.fromForegroundGrowth &&
                        usageStatCandidate.timestampMs > eventCandidate.timestampMs -> usageStatCandidate
                    eventCandidate.timestampMs >= usageStatCandidate.timestampMs -> eventCandidate
                    else -> usageStatCandidate
                }
            }
            eventCandidate != null -> eventCandidate
            usageStatCandidate != null -> usageStatCandidate
            else -> null
        }
        if (chosen != null && chosen.packageName.isNotBlank()) {
            return chosen.packageName.trim() to true
        }
        if (allowCachedFallback) {
            val cached = cachedPackage.trim()
            val ageMs = nowMs - cachedAtMs
            if (cached.isNotEmpty() && cachedAtMs > 0L && ageMs in 0L..cacheMaxAgeMs) {
                return cached to false
            }
        }
        return "" to false
    }

    /**
     * Resolves the foreground package with multi-tier fallback:
     *   1. Fresh UsageEvents across expanding lookback windows (first non-empty wins)
     *   2. queryUsageStats highest lastTimeUsed / totalTimeInForeground
     *   3. Freshness-capped cached foreground package (only when allowed and within cacheMaxAgeMs)
     */
    fun resolveWithFallbacks(
        eventWindowResults: Sequence<String>,
        usageStatsFallback: () -> String,
        cachedPackage: String,
        allowCachedFallback: Boolean,
        cachedAtMs: Long = 0L,
        nowMs: Long = 0L,
        cacheMaxAgeMs: Long = DEFAULT_CACHE_MAX_AGE_MS,
    ): String {
        for (candidate in eventWindowResults) {
            val trimmed = candidate.trim()
            if (trimmed.isNotEmpty()) return trimmed
        }
        val fromStats = usageStatsFallback().trim()
        if (fromStats.isNotEmpty()) return fromStats
        if (allowCachedFallback) {
            val cached = cachedPackage.trim()
            if (cached.isNotEmpty()) {
                if (nowMs <= 0L) return cached
                val ageMs = nowMs - cachedAtMs
                if (cachedAtMs > 0L && ageMs in 0L..cacheMaxAgeMs) {
                    return cached
                }
            }
        }
        return ""
    }
}

/**
 * Pure state machine tracking continuous short-video watching streaks, grace resets,
 * daily per-app totals, and configurable minute thresholds (default 5/15/30 min).
 */
class VideoUsageTracker(
    initialPackages: Set<String> = ScreenCaptureBlacklist.DEFAULT_VIDEO_APPS.map { it.packageName.lowercase() }.toSet(),
    initialThresholds: List<Int> = listOf(5, 15, 30),
    private val graceResetMs: Long = DEFAULT_GRACE_RESET_MS,
) {
    companion object {
        const val DEFAULT_GRACE_RESET_MS = 3 * 60 * 1000L // 3 min away resets continuous streak
    }

    data class TickResult(
        val currentPackage: String,
        val currentAppName: String,
        val isVideoApp: Boolean,
        val continuousSeconds: Long,
        val todayVideoSeconds: Long,
        val todayPerAppSeconds: Map<String, Long>,
        val triggeredThresholdMinutes: Int?,
        val triggeredThresholdsMinutes: List<Int> = emptyList(),
        val stateChanged: Boolean,
    )

    private var trackedPackages: Set<String> = normalizePackages(initialPackages)
    private var thresholdsMin: List<Int> = normalizeThresholds(initialThresholds)

    private var dayKey: String = ""
    private var currentPackage: String = ""
    private var lastTickMs: Long = Long.MIN_VALUE
    private var awaySinceMs: Long = 0L
    private var continuousMs: Long = 0L
    private var todayTotalMs: Long = 0L
    private val todayPerAppMs: MutableMap<String, Long> = LinkedHashMap()
    private val firedThresholdsInStreak: MutableSet<Int> = HashSet()

    fun updateConfig(packages: Collection<String>?, thresholds: Collection<Int>?) {
        if (packages != null) {
            trackedPackages = normalizePackages(packages)
        }
        if (thresholds != null) {
            thresholdsMin = normalizeThresholds(thresholds)
        }
    }

    fun restoreToday(savedDayKey: String, totalSec: Long, perAppSec: Map<String, Long>) {
        dayKey = savedDayKey
        todayTotalMs = maxOf(0L, totalSec) * 1000L
        todayPerAppMs.clear()
        for ((pkg, sec) in perAppSec) {
            if (pkg.isNotBlank() && sec > 0L) {
                todayPerAppMs[pkg.lowercase()] = sec * 1000L
            }
        }
    }

    fun currentPackageName(): String = currentPackage

    fun thresholds(): List<Int> = thresholdsMin

    fun trackedPackageSet(): Set<String> = trackedPackages

    fun snapshotMap(): Map<String, Any> {
        val perAppSec = LinkedHashMap<String, Long>()
        for ((k, v) in todayPerAppMs) {
            val sec = v / 1000L
            if (sec > 0L) perAppSec[k] = sec
        }
        val pkg = currentPackage
        val isVideo = pkg.isNotEmpty() && pkg in trackedPackages
        return mapOf(
            "currentPackage" to pkg,
            "currentAppName" to if (pkg.isNotEmpty()) ScreenCaptureBlacklist.videoDisplayName(pkg) else "",
            "isVideoApp" to isVideo,
            "continuousSeconds" to (continuousMs / 1000L),
            "todayVideoSeconds" to (todayTotalMs / 1000L),
            "todayPerAppSeconds" to perAppSec,
            "thresholds" to thresholdsMin,
            "dayKey" to dayKey,
        )
    }

    /**
     * Advances the tracker by one sample at [nowMs] with [foregroundPackage] and [screenInteractive].
     */
    fun onSample(
        nowMs: Long,
        localDayKey: String,
        foregroundPackage: String?,
        screenInteractive: Boolean,
    ): TickResult {
        var changed = false
        if (dayKey.isEmpty()) {
            dayKey = localDayKey
        } else if (dayKey != localDayKey) {
            dayKey = localDayKey
            todayTotalMs = 0L
            todayPerAppMs.clear()
            continuousMs = 0L
            awaySinceMs = 0L
            firedThresholdsInStreak.clear()
            changed = true
        }

        val normPkg = foregroundPackage?.trim()?.lowercase().orEmpty()
        // M2: Do not infinitely inherit stale currentPackage when screen is non-interactive
        // (locked/off) or foreground package could not be determined by multi-tier lookup.
        val effectivePkg = if (screenInteractive && normPkg.isNotEmpty()) normPkg else ""

        if (effectivePkg != currentPackage) {
            currentPackage = effectivePkg
            changed = true
        }

        val deltaMs = if (lastTickMs != Long.MIN_VALUE && nowMs > lastTickMs) {
            // Clamp single sample delta to 120s so device sleep/clock jumps never inflate totals.
            minOf(nowMs - lastTickMs, 120_000L)
        } else {
            0L
        }
        lastTickMs = nowMs

        val isVideo = screenInteractive && effectivePkg.isNotEmpty() && effectivePkg in trackedPackages
        val newlyTriggered = mutableListOf<Int>()

        if (isVideo) {
            awaySinceMs = 0L
            if (deltaMs > 0L) {
                continuousMs += deltaMs
                todayTotalMs += deltaMs
                todayPerAppMs[effectivePkg] = (todayPerAppMs[effectivePkg] ?: 0L) + deltaMs
                changed = true
            }
            val continuousMin = (continuousMs / 60_000L).toInt()
            // L2: Preserve every threshold crossed on this tick in ascending order.
            for (th in thresholdsMin) {
                if (continuousMin >= th && th !in firedThresholdsInStreak) {
                    firedThresholdsInStreak.add(th)
                    newlyTriggered.add(th)
                }
            }
        } else {
            if (continuousMs > 0L) {
                if (awaySinceMs == 0L) {
                    awaySinceMs = nowMs
                } else if (nowMs - awaySinceMs >= graceResetMs) {
                    continuousMs = 0L
                    awaySinceMs = 0L
                    firedThresholdsInStreak.clear()
                    changed = true
                }
            }
        }

        val perAppSec = LinkedHashMap<String, Long>()
        for ((k, v) in todayPerAppMs) {
            val sec = v / 1000L
            if (sec > 0L) perAppSec[k] = sec
        }

        return TickResult(
            currentPackage = effectivePkg,
            currentAppName = if (effectivePkg.isNotEmpty()) ScreenCaptureBlacklist.videoDisplayName(effectivePkg) else "",
            isVideoApp = isVideo,
            continuousSeconds = continuousMs / 1000L,
            todayVideoSeconds = todayTotalMs / 1000L,
            todayPerAppSeconds = perAppSec,
            triggeredThresholdMinutes = newlyTriggered.lastOrNull(),
            triggeredThresholdsMinutes = newlyTriggered,
            stateChanged = changed,
        )
    }

    private fun normalizePackages(raw: Collection<String>): Set<String> {
        val cleaned = raw.mapNotNull { it.trim().lowercase().takeIf { s -> s.isNotEmpty() } }.toSet()
        return if (cleaned.isEmpty()) {
            ScreenCaptureBlacklist.DEFAULT_VIDEO_APPS.map { it.packageName.lowercase() }.toSet()
        } else {
            cleaned
        }
    }

    private fun normalizeThresholds(raw: Collection<Int>): List<Int> {
        val cleaned = raw.filter { it in 1..240 }.distinct().sorted()
        return if (cleaned.isEmpty()) listOf(5, 15, 30) else cleaned
    }
}

/**
 * Battery-friendly Android UsageStats watcher (L0).
 *
 * - Reads ONLY foreground package name & dwell duration via UsageStatsManager.queryEvents().
 * - Never reads screen content, accessibility trees, or takes screenshots.
 * - Adaptive 30s/60s/120s polling; completely destroys its HandlerThread when disabled.
 */
class UsageStatsWatcher(
    private val appContext: Context,
    private val isOverlayActive: () -> Boolean,
    private val isSelfForeground: () -> Boolean,
) {
    companion object {
        private const val PREFS_NAME = "amadeus_usage_watch_prefs"
        private const val KEY_DAY = "day_key"
        private const val KEY_TODAY_SEC = "today_video_sec"
        private const val KEY_PER_APP_JSON = "today_per_app_json"
        private const val KEY_ENABLED = "enabled"

        private const val POLL_ACTIVE_MS = 30_000L
        private const val POLL_SELF_FG_MS = 60_000L
        private const val POLL_SCREEN_OFF_MS = 120_000L

        private val L0_LOOKBACK_WINDOWS_MS = longArrayOf(
            2 * 60 * 1000L,
            10 * 60 * 1000L,
            60 * 60 * 1000L,
            24 * 60 * 60 * 1000L,
        )
        // N2: L1 strict privacy queries never fall back to a stale 24h event window.
        private val L1_LOOKBACK_WINDOWS_MS = longArrayOf(
            120_000L,
            30 * 60 * 1000L,
        )
        private const val L1_USAGE_STATS_MAX_AGE_MS = 30 * 60 * 1000L
        private const val CACHE_MAX_AGE_MS = ForegroundPackageResolver.DEFAULT_CACHE_MAX_AGE_MS

        private val TRANSIENT_SYSTEM_PACKAGES = setOf(
            "com.android.systemui",
            "android",
        )

        // Exclude our transparent MediaProjection consent trampoline Activity so it never
        // masks the underlying app during L1 post-capture blacklist verification (M1/N1).
        private val TRANSIENT_ACTIVITY_CLASSES = setOf(
            ScreenCapturePermissionActivity::class.java.name,
        )

        fun isScreenInteractiveAndUnlocked(context: Context): Boolean {
            val pm = context.getSystemService(Context.POWER_SERVICE) as? PowerManager
            val km = context.getSystemService(Context.KEYGUARD_SERVICE) as? KeyguardManager
            return (pm?.isInteractive ?: true) && !(km?.isKeyguardLocked ?: false)
        }

        fun hasUsageStatsPermission(context: Context): Boolean {
            val appOps = context.getSystemService(Context.APP_OPS_SERVICE) as? AppOpsManager
                ?: return false
            val mode = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
                appOps.unsafeCheckOpNoThrow(
                    AppOpsManager.OPSTR_GET_USAGE_STATS,
                    Process.myUid(),
                    context.packageName,
                )
            } else {
                @Suppress("DEPRECATION")
                appOps.checkOpNoThrow(
                    AppOpsManager.OPSTR_GET_USAGE_STATS,
                    Process.myUid(),
                    context.packageName,
                )
            }
            if (mode == AppOpsManager.MODE_DEFAULT) {
                return context.checkCallingOrSelfPermission(Manifest.permission.PACKAGE_USAGE_STATS) ==
                    PackageManager.PERMISSION_GRANTED
            }
            return mode == AppOpsManager.MODE_ALLOWED
        }

        /**
         * Performs an on-demand foreground package probe via UsageStatsManager.queryEvents().
         * Returns null when UsageStats permission is not granted or no event is found.
         */
        fun queryForegroundEventNow(
            context: Context,
            lookbackMs: Long = 10 * 60 * 1000L,
        ): ForegroundPackageResolver.ResolvedCandidate? {
            if (!hasUsageStatsPermission(context)) return null
            val usm = context.getSystemService(Context.USAGE_STATS_SERVICE) as? UsageStatsManager
                ?: return null
            val end = System.currentTimeMillis()
            val begin = maxOf(0L, end - lookbackMs)
            val events = runCatching { usm.queryEvents(begin, end) }.getOrNull() ?: return null
            val ev = UsageEvents.Event()
            val samples = ArrayList<ForegroundPackageResolver.EventSample>()
            while (events.hasNextEvent()) {
                events.getNextEvent(ev)
                val isForegroundEvent = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
                    ev.eventType == UsageEvents.Event.ACTIVITY_RESUMED
                } else {
                    @Suppress("DEPRECATION")
                    ev.eventType == UsageEvents.Event.MOVE_TO_FOREGROUND
                }
                if (isForegroundEvent && !ev.packageName.isNullOrBlank()) {
                    samples.add(
                        ForegroundPackageResolver.EventSample(
                            packageName = ev.packageName.trim(),
                            className = ev.className?.trim().orEmpty(),
                            isForeground = true,
                            timestampMs = ev.timeStamp,
                        ),
                    )
                }
            }
            return ForegroundPackageResolver.resolveFromEventsWithTimestamp(
                events = samples,
                ignoredPackages = TRANSIENT_SYSTEM_PACKAGES,
                ignoredClasses = TRANSIENT_ACTIVITY_CLASSES,
            )
        }

        fun queryForegroundPackageNow(context: Context, lookbackMs: Long = 10 * 60 * 1000L): String {
            return queryForegroundEventNow(context, lookbackMs)?.packageName.orEmpty()
        }

        fun queryUsageStatSamples(
            context: Context,
            lookbackMs: Long = 24 * 60 * 60 * 1000L,
        ): List<ForegroundPackageResolver.UsageStatSample> {
            if (!hasUsageStatsPermission(context)) return emptyList()
            val usm = context.getSystemService(Context.USAGE_STATS_SERVICE) as? UsageStatsManager
                ?: return emptyList()
            val end = System.currentTimeMillis()
            val begin = maxOf(0L, end - lookbackMs)
            val stats = runCatching {
                usm.queryUsageStats(UsageStatsManager.INTERVAL_DAILY, begin, end)
            }.getOrNull() ?: return emptyList()
            return stats.mapNotNull { st ->
                val pkg = st?.packageName?.trim().orEmpty()
                if (pkg.isEmpty()) {
                    null
                } else {
                    ForegroundPackageResolver.UsageStatSample(
                        packageName = pkg,
                        lastTimeUsedMs = st.lastTimeUsed,
                        totalTimeInForegroundMs = st.totalTimeInForeground,
                    )
                }
            }
        }

        /**
         * Fallback probe using UsageStatsManager.queryUsageStats() ordered by
         * totalTimeInForeground / lastTimeUsed. Handles long (>10m / >24h) continuous
         * dwell in a single Activity when UsageEvents no longer contains a recent
         * ACTIVITY_RESUMED event.
         */
        fun queryForegroundPackageFromUsageStats(
            context: Context,
            lookbackMs: Long = 24 * 60 * 60 * 1000L,
            minLastTimeUsedMs: Long = 0L,
        ): String {
            val samples = queryUsageStatSamples(context, lookbackMs)
            if (samples.isEmpty()) return ""
            return ForegroundPackageResolver.resolveFromUsageStats(
                stats = samples,
                ignoredPackages = TRANSIENT_SYSTEM_PACKAGES,
                minLastTimeUsedMs = minLastTimeUsedMs,
                requirePositiveForegroundTime = true,
            )
        }
    }

    private val lock = Any()
    private val tracker = VideoUsageTracker()
    private var thread: HandlerThread? = null
    private var handler: Handler? = null
    private var pollRunnable: Runnable? = null

    @Volatile
    private var enabled: Boolean = false

    @Volatile
    private var running: Boolean = false

    @Volatile
    private var lastObservedForegroundPkg: String = ""

    @Volatile
    private var lastObservedForegroundAtMs: Long = 0L

    @Volatile
    private var lastUsageTotalsByPkg: Map<String, Long> = emptyMap()

    @Volatile
    private var onUpdateListener: ((Map<String, Any>) -> Unit)? = null

    @Volatile
    private var onThresholdListener: ((Map<String, Any>) -> Unit)? = null

    init {
        loadPersistedState()
    }

    fun setListeners(
        onUpdate: ((Map<String, Any>) -> Unit)?,
        onThreshold: ((Map<String, Any>) -> Unit)?,
    ) {
        onUpdateListener = onUpdate
        onThresholdListener = onThreshold
    }

    fun configure(
        enabled: Boolean,
        thresholds: List<Int>?,
        packages: List<String>?,
    ): Map<String, Any> {
        synchronized(lock) {
            this.enabled = enabled
            persistEnabled(enabled)
            tracker.updateConfig(packages, thresholds)
            if (!enabled) {
                destroyLoopLocked()
            } else if (hasUsageStatsPermission(appContext)) {
                startLoopLocked()
            } else {
                destroyLoopLocked()
            }
        }
        return statusMap()
    }

    /**
     * Re-checks permission (for example when MainActivity returns from system Settings)
     * and starts/stops the watcher accordingly.
     */
    fun reconcile(): Map<String, Any> {
        synchronized(lock) {
            if (enabled && hasUsageStatsPermission(appContext)) {
                startLoopLocked()
            } else {
                destroyLoopLocked()
            }
        }
        return statusMap()
    }

    fun stopAndDestroy() {
        synchronized(lock) {
            destroyLoopLocked()
        }
    }

    private fun clearObservedCache() {
        lastObservedForegroundPkg = ""
        lastObservedForegroundAtMs = 0L
    }

    private fun queryLatestEventCandidate(windowsMs: LongArray): ForegroundPackageResolver.ResolvedCandidate? {
        for (windowMs in windowsMs) {
            val cand = queryForegroundEventNow(appContext, lookbackMs = windowMs)
            if (cand != null) return cand
        }
        return null
    }

    private fun snapshotTotalsMap(samples: List<ForegroundPackageResolver.UsageStatSample>): Map<String, Long> {
        val m = HashMap<String, Long>(samples.size)
        for (st in samples) {
            val prev = m[st.packageName] ?: 0L
            if (st.totalTimeInForegroundMs > prev) {
                m[st.packageName] = st.totalTimeInForegroundMs
            }
        }
        return m
    }

    /**
     * N2 strict L1 foreground package query:
     *   - Requires UsageStats permission AND an unlocked interactive screen.
     *   - Combines real-time ACTIVITY_RESUMED (<=30m, never stale 24h) and
     *     queryUsageStats (totalTimeInForeground > 0 + lastTimeUsed <= 30m).
     *   - Cached fallback (only when [allowCachedFallback] is true) is strictly capped
     *     at CACHE_MAX_AGE_MS (2 minutes) and never refreshed by cache hits.
     *   - Post-consent / post-capture TOCTOU checks pass [allowCachedFallback] = false
     *     so unknown foreground always fails closed (empty string -> blocked_sensitive).
     */
    fun currentForegroundPackage(allowCachedFallback: Boolean = false): String {
        if (!hasUsageStatsPermission(appContext) || !isScreenInteractiveAndUnlocked(appContext)) {
            clearObservedCache()
            return ""
        }
        val nowMs = System.currentTimeMillis()
        val eventCand = queryLatestEventCandidate(L1_LOOKBACK_WINDOWS_MS)
        val statsSamples = queryUsageStatSamples(appContext, lookbackMs = 24 * 60 * 60 * 1000L)
        val prevTotals = lastUsageTotalsByPkg
        val statCand = if (statsSamples.isNotEmpty()) {
            ForegroundPackageResolver.resolveFromUsageStatsWithDetail(
                stats = statsSamples,
                ignoredPackages = TRANSIENT_SYSTEM_PACKAGES,
                minLastTimeUsedMs = maxOf(0L, nowMs - L1_USAGE_STATS_MAX_AGE_MS),
                nowMs = nowMs,
                previousTotalForegroundMs = prevTotals,
                requirePositiveForegroundTime = true,
            )
        } else {
            null
        }
        if (statsSamples.isNotEmpty()) {
            lastUsageTotalsByPkg = snapshotTotalsMap(statsSamples)
        }

        val (resolved, observedFromOS) = ForegroundPackageResolver.resolveMostCredible(
            eventCandidate = eventCand,
            usageStatCandidate = statCand,
            cachedPackage = lastObservedForegroundPkg,
            cachedAtMs = lastObservedForegroundAtMs,
            nowMs = nowMs,
            allowCachedFallback = allowCachedFallback,
            cacheMaxAgeMs = CACHE_MAX_AGE_MS,
        )
        if (observedFromOS && resolved.isNotEmpty()) {
            lastObservedForegroundPkg = resolved
            lastObservedForegroundAtMs = nowMs
        } else if (resolved.isEmpty()) {
            clearObservedCache()
        }
        return resolved
    }

    fun statusMap(sampleNow: Boolean = true): Map<String, Any> {
        val granted = hasUsageStatsPermission(appContext)
        // Opportunistically sample when granted so status queries reflect the latest app.
        if (sampleNow && granted && enabled) {
            currentForegroundPackage(allowCachedFallback = true)
        }
        val base = synchronized(lock) { tracker.snapshotMap().toMutableMap() }
        base["supported"] = true
        base["enabled"] = enabled
        base["permission"] = if (granted) "granted" else "denied"
        base["permissionGranted"] = granted
        base["running"] = running && granted && enabled
        return base
    }

    private fun startLoopLocked() {
        if (running && thread?.isAlive == true && handler != null) return
        destroyLoopLocked()

        val ht = HandlerThread("amadeus-usage-watcher")
        ht.start()
        val h = Handler(ht.looper)
        val task = object : Runnable {
            override fun run() {
                if (!running) return
                val nextDelay = pollOnce()
                synchronized(lock) {
                    if (running) {
                        handler?.postDelayed(this, nextDelay)
                    }
                }
            }
        }
        thread = ht
        handler = h
        pollRunnable = task
        running = true
        h.post(task)
    }

    private fun destroyLoopLocked() {
        running = false
        val h = handler
        val r = pollRunnable
        if (h != null && r != null) {
            h.removeCallbacks(r)
        }
        pollRunnable = null
        handler = null
        thread?.quitSafely()
        thread = null
    }

    private fun pollOnce(): Long {
        if (!enabled || !hasUsageStatsPermission(appContext)) {
            clearObservedCache()
            synchronized(lock) { destroyLoopLocked() }
            return POLL_SCREEN_OFF_MS
        }

        // M2: Treat locked keyguard (lit lock screen) as non-interactive so watch time never inflates.
        val interactive = isScreenInteractiveAndUnlocked(appContext)
        val nowMs = System.currentTimeMillis()

        val fgPkg = if (interactive) {
            val eventCand = queryLatestEventCandidate(L0_LOOKBACK_WINDOWS_MS)
            val statsSamples = queryUsageStatSamples(appContext, lookbackMs = 24 * 60 * 60 * 1000L)
            val prevTotals = lastUsageTotalsByPkg
            // N2 (L0): Long continuous stays in a single app keep counting via queryUsageStats
            // (totalTimeInForeground growth and highest lastTimeUsed with totalTimeInForeground > 0)
            // without requiring fresh ACTIVITY_RESUMED events.
            val statCand = if (statsSamples.isNotEmpty()) {
                ForegroundPackageResolver.resolveFromUsageStatsWithDetail(
                    stats = statsSamples,
                    ignoredPackages = TRANSIENT_SYSTEM_PACKAGES,
                    minLastTimeUsedMs = 0L,
                    nowMs = nowMs,
                    previousTotalForegroundMs = prevTotals,
                    requirePositiveForegroundTime = true,
                )
            } else {
                null
            }
            if (statsSamples.isNotEmpty()) {
                lastUsageTotalsByPkg = snapshotTotalsMap(statsSamples)
            }
            val (resolved, observedFromOS) = ForegroundPackageResolver.resolveMostCredible(
                eventCandidate = eventCand,
                usageStatCandidate = statCand,
                cachedPackage = lastObservedForegroundPkg,
                cachedAtMs = lastObservedForegroundAtMs,
                nowMs = nowMs,
                allowCachedFallback = true,
                cacheMaxAgeMs = CACHE_MAX_AGE_MS,
            )
            if (observedFromOS && resolved.isNotEmpty()) {
                lastObservedForegroundPkg = resolved
                lastObservedForegroundAtMs = nowMs
            } else if (resolved.isEmpty()) {
                clearObservedCache()
            }
            resolved
        } else {
            clearObservedCache()
            ""
        }

        val dayKey = Instant.ofEpochMilli(nowMs).atZone(ZoneId.systemDefault()).toLocalDate().toString()

        val result = synchronized(lock) {
            tracker.onSample(
                nowMs = nowMs,
                localDayKey = dayKey,
                foregroundPackage = fgPkg,
                screenInteractive = interactive,
            )
        }

        if (result.stateChanged) {
            persistToday(dayKey, result.todayVideoSeconds, result.todayPerAppSeconds)
            val payload = statusMap(sampleNow = false)
            onUpdateListener?.invoke(payload)
        }

        for (thMin in result.triggeredThresholdsMinutes) {
            val event = statusMap(sampleNow = false).toMutableMap()
            event["thresholdMinutes"] = thMin
            event["packageName"] = result.currentPackage
            event["appName"] = result.currentAppName
            event["continuousMinutes"] = (result.continuousSeconds / 60L).toInt()
            onThresholdListener?.invoke(event)
        }

        return when {
            !interactive -> POLL_SCREEN_OFF_MS
            result.isVideoApp || isOverlayActive() -> POLL_ACTIVE_MS
            isSelfForeground() -> POLL_SELF_FG_MS
            else -> POLL_ACTIVE_MS
        }
    }

    private fun loadPersistedState() {
        val prefs = appContext.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
        // L6: Persist enabled preference (defaults to false until Go SyncConfig explicitly enables).
        enabled = prefs.getBoolean(KEY_ENABLED, false)
        val savedDay = prefs.getString(KEY_DAY, "").orEmpty()
        val today = LocalDate.now().toString()
        if (savedDay != today) return
        val totalSec = prefs.getLong(KEY_TODAY_SEC, 0L)
        val perApp = LinkedHashMap<String, Long>()
        val rawJson = prefs.getString(KEY_PER_APP_JSON, "").orEmpty()
        if (rawJson.isNotBlank()) {
            runCatching {
                val obj = JSONObject(rawJson)
                val keys = obj.keys()
                while (keys.hasNext()) {
                    val k = keys.next()
                    val v = obj.optLong(k, 0L)
                    if (v > 0L) perApp[k] = v
                }
            }
        }
        synchronized(lock) {
            tracker.restoreToday(today, totalSec, perApp)
        }
    }

    private fun persistEnabled(value: Boolean) {
        appContext.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
            .edit()
            .putBoolean(KEY_ENABLED, value)
            .apply()
    }

    private fun persistToday(dayKey: String, totalSec: Long, perApp: Map<String, Long>) {
        val obj = JSONObject()
        for ((k, v) in perApp) {
            obj.put(k, v)
        }
        appContext.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
            .edit()
            .putString(KEY_DAY, dayKey)
            .putLong(KEY_TODAY_SEC, totalSec)
            .putString(KEY_PER_APP_JSON, obj.toString())
            .apply()
    }
}
