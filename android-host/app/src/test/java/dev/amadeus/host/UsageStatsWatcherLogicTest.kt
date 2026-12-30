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
                        ForegroundPackageResolver.UsageStatSample("com.android.systemui", 9_999_999L, 50_000L),
                        ForegroundPackageResolver.UsageStatSample("com.bg.only", 8_888_888L, 0L),
                        ForegroundPackageResolver.UsageStatSample("tv.danmaku.bili", 1_500_000L, 60_000L),
                        ForegroundPackageResolver.UsageStatSample("com.ss.android.ugc.aweme", 2_500_000L, 120_000L),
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
    fun resolveMostCredible_enforcesCacheMaxAgeAndPrefersForegroundGrowth() {
        val now = 10_000_000L
        val maxAge = ForegroundPackageResolver.DEFAULT_CACHE_MAX_AGE_MS // 2 min

        // N2: Cache within 2 minutes is allowed when explicitly permitted, without claiming OS observation.
        val (freshCachePkg, freshFromOS) = ForegroundPackageResolver.resolveMostCredible(
            eventCandidate = null,
            usageStatCandidate = null,
            cachedPackage = "tv.danmaku.bili",
            cachedAtMs = now - 60_000L,
            nowMs = now,
            allowCachedFallback = true,
            cacheMaxAgeMs = maxAge,
        )
        assertEquals("tv.danmaku.bili", freshCachePkg)
        assertFalse(freshFromOS)

        // N2: Cache older than 2 minutes MUST be treated as unknown (empty).
        val (staleCachePkg, staleFromOS) = ForegroundPackageResolver.resolveMostCredible(
            eventCandidate = null,
            usageStatCandidate = null,
            cachedPackage = "tv.danmaku.bili",
            cachedAtMs = now - maxAge - 1_000L,
            nowMs = now,
            allowCachedFallback = true,
            cacheMaxAgeMs = maxAge,
        )
        assertEquals("", staleCachePkg)
        assertFalse(staleFromOS)

        // N1/N2: Strict TOCTOU mode (allowCachedFallback = false) rejects even fresh cache when OS is empty.
        val (strictPkg, _) = ForegroundPackageResolver.resolveMostCredible(
            eventCandidate = null,
            usageStatCandidate = null,
            cachedPackage = "tv.danmaku.bili",
            cachedAtMs = now - 5_000L,
            nowMs = now,
            allowCachedFallback = false,
            cacheMaxAgeMs = maxAge,
        )
        assertEquals("", strictPkg)

        // N2: Growing totalTimeInForeground beats older lastTimeUsed during long single-Activity dwell.
        val growthCand = ForegroundPackageResolver.resolveFromUsageStatsWithDetail(
            stats = listOf(
                ForegroundPackageResolver.UsageStatSample("tv.danmaku.bili", now - 600_000L, 420_000L),
                ForegroundPackageResolver.UsageStatSample("com.other.app", now - 300_000L, 10_000L),
            ),
            ignoredPackages = setOf("com.android.systemui", "android"),
            minLastTimeUsedMs = 0L,
            nowMs = now,
            previousTotalForegroundMs = mapOf("tv.danmaku.bili" to 390_000L, "com.other.app" to 10_000L),
        )
        assertEquals("tv.danmaku.bili", growthCand?.packageName)
        assertTrue(growthCand?.fromForegroundGrowth == true)
    }

    @Test
    fun evaluateLiveForeground_enforcesFailClosedForToctou() {
        val noPerm = ScreenCapturePrivacyGuard.evaluateLiveForeground(false, "com.ss.android.ugc.aweme")
        assertFalse(noPerm.allowed)
        assertEquals("usage_permission_required", noPerm.code)

        val unknown = ScreenCapturePrivacyGuard.evaluateLiveForeground(true, "")
        assertFalse(unknown.allowed)
        assertEquals("blocked_sensitive", unknown.code)
        assertEquals("unknown_foreground", unknown.category)

        val wechat = ScreenCapturePrivacyGuard.evaluateLiveForeground(true, "com.tencent.mm")
        assertFalse(wechat.allowed)
        assertEquals("blocked_sensitive", wechat.code)

        val douyin = ScreenCapturePrivacyGuard.evaluateLiveForeground(true, "com.ss.android.ugc.aweme")
        assertTrue(douyin.allowed)
        assertEquals("com.ss.android.ugc.aweme", douyin.packageName)
        assertEquals("抖音", douyin.appName)
    }

    @Test
    fun isLikelyBlackScreen_distinguishesFlagSecureFromDarkNightAndOledPages() {
        val w = 320
        val h = 640

        // 1. Pure black FLAG_SECURE with bright top status bar & bottom nav bar -> true.
        val flagSecure = IntArray(w * h) { idx ->
            val y = idx / w
            if (y < (h * 6) / 100 || y > (h * 94) / 100) 0xFFFFFFFF.toInt() else 0xFF000000.toInt()
        }
        assertTrue(ScreenCaptureBlacklist.isLikelyBlackScreen(flagSecure, w, h))

        // 2. Very dark night video scene (nonzero floor 7..16 gradient) -> false (allowed).
        val darkNight = IntArray(w * h) { idx ->
            val x = idx % w
            val y = idx / w
            val r = 6 + (x * 8) / w
            val g = 7 + (y * 8) / h
            val b = 10 + ((x + y) * 6) / (w + h)
            (0xFF shl 24) or (r shl 16) or (g shl 8) or b
        }
        assertFalse(ScreenCaptureBlacklist.isLikelyBlackScreen(darkNight, w, h))

        // 3. OLED pure-black page with sparse (~1.5%) white text -> false (allowed).
        val oledSparseText = IntArray(w * h) { idx ->
            val x = idx % w
            val y = idx / w
            if (y in 200..210 && x in 40..280) 0xFFE8E8E8.toInt() else 0xFF000000.toInt()
        }
        assertFalse(ScreenCaptureBlacklist.isLikelyBlackScreen(oledSparseText, w, h))

        // 4. Normal colorful video frame -> false (allowed).
        val normal = IntArray(w * h) { 0xFF336699.toInt() }
        assertFalse(ScreenCaptureBlacklist.isLikelyBlackScreen(normal, w, h))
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
