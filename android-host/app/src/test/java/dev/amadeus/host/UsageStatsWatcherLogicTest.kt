package dev.amadeus.host

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/**
 * Pure JVM unit tests for UsageStatsWatcher's foreground package resolution
 * (long >10min dwell fallback via UsageStats & cache, transient class filtering)
 * and VideoUsageTracker (thresholds, lock-screen non-interactive handling, multi-threshold L2).
 */
class UsageStatsWatcherLogicTest {

    @Test
    fun resolveFromEvents_skipsTransientSystemPackagesAndConsentTrampoline() {
        val ignoredPkgs = setOf("com.android.systemui", "android")
        val ignoredClasses = setOf("dev.amadeus.host.ScreenCapturePermissionActivity")
        val events = listOf(
            ForegroundPackageResolver.EventSample("com.ss.android.ugc.aweme", "MainActivity", true, 1000L),
            ForegroundPackageResolver.EventSample("com.android.systemui", "SystemUI", true, 2000L),
            ForegroundPackageResolver.EventSample(
                "com.amadeus.system",
                "dev.amadeus.host.ScreenCapturePermissionActivity",
                true,
                3000L,
            ),
        )
        assertEquals(
            "com.ss.android.ugc.aweme",
            ForegroundPackageResolver.resolveFromEvents(events, ignoredPkgs, ignoredClasses),
        )
    }

    @Test
    fun resolveFromEvents_detectsSwitchToSensitiveAppAfterConsent() {
        val ignoredPkgs = setOf("com.android.systemui", "android")
        val ignoredClasses = setOf("dev.amadeus.host.ScreenCapturePermissionActivity")
        val events = listOf(
            ForegroundPackageResolver.EventSample("com.ss.android.ugc.aweme", "FeedActivity", true, 1000L),
            ForegroundPackageResolver.EventSample(
                "com.amadeus.system",
                "dev.amadeus.host.ScreenCapturePermissionActivity",
                true,
                2000L,
            ),
            ForegroundPackageResolver.EventSample("com.eg.android.AlipayGphone", "PayActivity", true, 3000L),
        )
        val pkg = ForegroundPackageResolver.resolveFromEvents(events, ignoredPkgs, ignoredClasses)
        assertEquals("com.eg.android.AlipayGphone", pkg)
        assertTrue(ScreenCaptureBlacklist.isSensitivePackage(pkg).blocked)
    }

    @Test
    fun resolveWithFallbacks_usesUsageStatsWhenEventsEmptyAfterLongDwell() {
        val resolved = ForegroundPackageResolver.resolveWithFallbacks(
            eventWindowResults = sequenceOf("", "", ""),
            usageStatsFallback = {
                ForegroundPackageResolver.resolveFromUsageStats(
                    stats = listOf(
                        ForegroundPackageResolver.UsageStatSample("com.android.systemui", 9_999_999L),
                        ForegroundPackageResolver.UsageStatSample("tv.danmaku.bili", 1_500_000L),
                        ForegroundPackageResolver.UsageStatSample("com.ss.android.ugc.aweme", 2_500_000L),
                    ),
                    ignoredPackages = setOf("com.android.systemui", "android"),
                )
            },
            cachedPackage = "",
            allowCachedFallback = true,
        )
        assertEquals("com.ss.android.ugc.aweme", resolved)
    }

    @Test
    fun resolveWithFallbacks_usesCacheOnlyWhenAllowed() {
        val withCache = ForegroundPackageResolver.resolveWithFallbacks(
            eventWindowResults = sequenceOf("", ""),
            usageStatsFallback = { "" },
            cachedPackage = "tv.danmaku.bili",
            allowCachedFallback = true,
        )
        assertEquals("tv.danmaku.bili", withCache)

        val withoutCache = ForegroundPackageResolver.resolveWithFallbacks(
            eventWindowResults = sequenceOf("", ""),
            usageStatsFallback = { "" },
            cachedPackage = "tv.danmaku.bili",
            allowCachedFallback = false,
        )
        assertEquals("", withoutCache)
    }

    @Test
    fun tracker_longDwellTriggers5_15_30MinThresholdsAndMultiThresholdInSingleTick() {
        val tracker = VideoUsageTracker(initialThresholds = listOf(5, 15, 30))
        var t = 1_000_000L
        val day = "2026-12-30"

        // Sample every 60s for 31 minutes continuously in Douyin.
        val fired = mutableListOf<Int>()
        for (minute in 0..31) {
            val res = tracker.onSample(t, day, "com.ss.android.ugc.aweme", screenInteractive = true)
            fired.addAll(res.triggeredThresholdsMinutes)
            t += 60_000L
        }
        assertEquals(listOf(5, 15, 30), fired)

        // L2: Crossing multiple close thresholds in one 120s tick preserves all of them in order.
        val tightTracker = VideoUsageTracker(initialThresholds = listOf(1, 2))
        tightTracker.onSample(0L, day, "com.ss.android.ugc.aweme", screenInteractive = true)
        val jump = tightTracker.onSample(120_000L, day, "com.ss.android.ugc.aweme", screenInteractive = true)
        assertEquals(listOf(1, 2), jump.triggeredThresholdsMinutes)
        assertEquals(2, jump.triggeredThresholdMinutes)
    }

    @Test
    fun tracker_lockScreenOrEmptyForegroundDoesNotInflateDuration() {
        val tracker = VideoUsageTracker(initialThresholds = listOf(5, 15, 30))
        val day = "2026-12-30"

        tracker.onSample(0L, day, "com.ss.android.ugc.aweme", screenInteractive = true)
        val active = tracker.onSample(60_000L, day, "com.ss.android.ugc.aweme", screenInteractive = true)
        assertEquals(60L, active.continuousSeconds)

        // M2: Keyguard locked (screenInteractive = false) must stop counting and not inherit old package.
        val locked = tracker.onSample(120_000L, day, "com.ss.android.ugc.aweme", screenInteractive = false)
        assertFalse(locked.isVideoApp)
        assertEquals("", locked.currentPackage)
        assertEquals(60L, locked.continuousSeconds)
        assertNull(locked.triggeredThresholdMinutes)

        // Empty foreground even while interactive must not silently inherit stale video package.
        val emptyFg = tracker.onSample(180_000L, day, "", screenInteractive = true)
        assertFalse(emptyFg.isVideoApp)
        assertEquals("", emptyFg.currentPackage)
        assertEquals(60L, emptyFg.continuousSeconds)

        // After >= 3 minutes away, continuous streak resets cleanly.
        val reset = tracker.onSample(360_000L, day, "", screenInteractive = false)
        assertEquals(0L, reset.continuousSeconds)
    }
}
