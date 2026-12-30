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
 * UsageEvents windows, queryUsageStats fallback (by lastTimeUsed), and cached state.
 */
object ForegroundPackageResolver {
    data class EventSample(
        val packageName: String,
        val className: String = "",
        val isForeground: Boolean,
        val timestampMs: Long,
    )

    data class UsageStatSample(
        val packageName: String,
        val lastTimeUsedMs: Long,
    )

    fun resolveFromEvents(
        events: List<EventSample>,
        ignoredPackages: Set<String>,
        ignoredClasses: Set<String> = emptySet(),
    ): String {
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
        return latestPkg
    }

    fun resolveFromUsageStats(
        stats: List<UsageStatSample>,
        ignoredPackages: Set<String>,
        minLastTimeUsedMs: Long = 0L,
    ): String {
        var latestPkg = ""
        var latestTs = minLastTimeUsedMs
        for (st in stats) {
            val pkg = st.packageName.trim()
            if (pkg.isEmpty() || pkg in ignoredPackages) continue
            if (st.lastTimeUsedMs > latestTs) {
                latestPkg = pkg
                latestTs = st.lastTimeUsedMs
            }
        }
        return latestPkg
    }

    /**
     * Resolves the foreground package with multi-tier fallback:
     *   1. Fresh UsageEvents across expanding lookback windows (first non-empty wins)
     *   2. queryUsageStats highest lastTimeUsed (covers >10m / >24h single-activity dwell)
     *   3. Recently cached foreground package (only when permission & interactive allow it)
     */
    fun resolveWithFallbacks(
        eventWindowResults: Sequence<String>,
        usageStatsFallback: () -> String,
        cachedPackage: String,
        allowCachedFallback: Boolean,
    ): String {
        for (candidate in eventWindowResults) {
            val trimmed = candidate.trim()
            if (trimmed.isNotEmpty()) return trimmed
        }
        val fromStats = usageStatsFallback().trim()
        if (fromStats.isNotEmpty()) return fromStats
        if (allowCachedFallback) {
            val cached = cachedPackage.trim()
            if (cached.isNotEmpty()) return cached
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
    private var lastTickMs: Long = 0L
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

        val deltaMs = if (lastTickMs > 0L && nowMs > lastTickMs) {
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
            10 * 60 * 1000L,
            60 * 60 * 1000L,
            24 * 60 * 60 * 1000L,
        )
        private val L1_LOOKBACK_WINDOWS_MS = longArrayOf(
            120_000L,
            30 * 60 * 1000L,
            24 * 60 * 60 * 1000L,
        )

        private val TRANSIENT_SYSTEM_PACKAGES = setOf(
            "com.android.systemui",
            "android",
        )

        // Exclude our transparent MediaProjection consent trampoline Activity so it never
        // masks the underlying app during L1 post-capture blacklist verification (M1).
        private val TRANSIENT_ACTIVITY_CLASSES = setOf(
            ScreenCapturePermissionActivity::class.java.name,
        )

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
         * Returns empty string when UsageStats permission is not granted or no event is found.
         */
        fun queryForegroundPackageNow(context: Context, lookbackMs: Long = 10 * 60 * 1000L): String {
            if (!hasUsageStatsPermission(context)) return ""
            val usm = context.getSystemService(Context.USAGE_STATS_SERVICE) as? UsageStatsManager
                ?: return ""
            val end = System.currentTimeMillis()
            val begin = maxOf(0L, end - lookbackMs)
            val events = runCatching { usm.queryEvents(begin, end) }.getOrNull() ?: return ""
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
            return ForegroundPackageResolver.resolveFromEvents(
                events = samples,
                ignoredPackages = TRANSIENT_SYSTEM_PACKAGES,
                ignoredClasses = TRANSIENT_ACTIVITY_CLASSES,
            )
        }

        /**
         * Fallback probe using UsageStatsManager.queryUsageStats() ordered by highest
         * lastTimeUsed. Handles long (>10m / >24h) continuous dwell in a single Activity
         * when UsageEvents no longer contains a recent ACTIVITY_RESUMED event.
         */
        fun queryForegroundPackageFromUsageStats(
            context: Context,
            lookbackMs: Long = 24 * 60 * 60 * 1000L,
        ): String {
            if (!hasUsageStatsPermission(context)) return ""
            val usm = context.getSystemService(Context.USAGE_STATS_SERVICE) as? UsageStatsManager
                ?: return ""
            val end = System.currentTimeMillis()
            val begin = maxOf(0L, end - lookbackMs)
            val stats = runCatching {
                usm.queryUsageStats(UsageStatsManager.INTERVAL_DAILY, begin, end)
            }.getOrNull() ?: return ""
            val samples = stats.mapNotNull { st ->
                val pkg = st?.packageName?.trim().orEmpty()
                if (pkg.isEmpty()) null else ForegroundPackageResolver.UsageStatSample(pkg, st.lastTimeUsed)
            }
            return ForegroundPackageResolver.resolveFromUsageStats(
                stats = samples,
                ignoredPackages = TRANSIENT_SYSTEM_PACKAGES,
                minLastTimeUsedMs = 0L,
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

    /**
     * Returns the most recent foreground package (preferring expanding UsageEvents
     * windows, falling back to queryUsageStats by lastTimeUsed, and finally cached
     * state so long single-app stays >10min never return empty).
     * Never returns stale cached packages when UsageStats permission is not granted.
     */
    fun currentForegroundPackage(): String {
        if (!hasUsageStatsPermission(appContext)) {
            lastObservedForegroundPkg = ""
            return ""
        }
        val cached = lastObservedForegroundPkg.ifEmpty {
            synchronized(lock) { tracker.currentPackageName() }
        }
        val resolved = ForegroundPackageResolver.resolveWithFallbacks(
            eventWindowResults = L1_LOOKBACK_WINDOWS_MS.asSequence().map { windowMs ->
                queryForegroundPackageNow(appContext, lookbackMs = windowMs)
            },
            usageStatsFallback = { queryForegroundPackageFromUsageStats(appContext) },
            cachedPackage = cached,
            allowCachedFallback = true,
        )
        if (resolved.isNotEmpty()) {
            lastObservedForegroundPkg = resolved
        }
        return resolved
    }

    fun statusMap(sampleNow: Boolean = true): Map<String, Any> {
        val granted = hasUsageStatsPermission(appContext)
        // Opportunistically sample when granted so status queries reflect the latest app.
        if (sampleNow && granted && enabled) {
            val fresh = currentForegroundPackage()
            if (fresh.isNotEmpty()) {
                lastObservedForegroundPkg = fresh
            }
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
            lastObservedForegroundPkg = ""
            synchronized(lock) { destroyLoopLocked() }
            return POLL_SCREEN_OFF_MS
        }

        val pm = appContext.getSystemService(Context.POWER_SERVICE) as? PowerManager
        val km = appContext.getSystemService(Context.KEYGUARD_SERVICE) as? KeyguardManager
        // M2: Treat locked keyguard (lit lock screen) as non-interactive so watch time never inflates.
        val interactive = (pm?.isInteractive ?: true) && !(km?.isKeyguardLocked ?: false)

        val fgPkg = if (interactive) {
            val cached = lastObservedForegroundPkg.ifEmpty {
                synchronized(lock) { tracker.currentPackageName() }
            }
            ForegroundPackageResolver.resolveWithFallbacks(
                eventWindowResults = L0_LOOKBACK_WINDOWS_MS.asSequence().map { windowMs ->
                    queryForegroundPackageNow(appContext, lookbackMs = windowMs)
                },
                usageStatsFallback = { queryForegroundPackageFromUsageStats(appContext) },
                cachedPackage = cached,
                allowCachedFallback = true,
            ).also {
                if (it.isNotEmpty()) lastObservedForegroundPkg = it
            }
        } else {
            lastObservedForegroundPkg = ""
            ""
        }

        val nowMs = System.currentTimeMillis()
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
