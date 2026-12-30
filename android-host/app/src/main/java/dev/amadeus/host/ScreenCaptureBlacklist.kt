package dev.amadeus.host

/**
 * Pure Kotlin registry for:
 *  1. Default tracked short-video apps (L0 UsageStats awareness).
 *  2. Hardcoded sensitive-app blacklist (L1 MediaProjection privacy guard).
 *  3. Pure pixel-array black-screen detector (FLAG_SECURE / DRM protection).
 *
 * Kept free of Android framework calls so all matching and pixel heuristics remain
 * deterministic and easily testable.
 */
object ScreenCaptureBlacklist {

    const val BLOCKED_USER_MESSAGE = "这个页面不方便看哦"

    data class VideoAppEntry(
        val packageName: String,
        val displayName: String,
    )

    data class SensitiveEntry(
        val packageName: String,
        val category: String,
        val label: String,
    )

    data class BlacklistMatch(
        val blocked: Boolean,
        val packageName: String,
        val category: String = "",
        val label: String = "",
        val userMessage: String = "",
    )

    /** Default short-video & video-feed apps recognized by L0 UsageStats watcher. */
    val DEFAULT_VIDEO_APPS: List<VideoAppEntry> = listOf(
        VideoAppEntry("com.ss.android.ugc.aweme", "抖音"),
        VideoAppEntry("com.ss.android.ugc.aweme.lite", "抖音极速版"),
        VideoAppEntry("com.smile.gifmaker", "快手"),
        VideoAppEntry("com.kuaishou.nebula", "快手极速版"),
        VideoAppEntry("tv.danmaku.bili", "哔哩哔哩"),
        VideoAppEntry("com.bilibili.app.in", "Bilibili"),
        VideoAppEntry("com.xingin.xhs", "小红书"),
        VideoAppEntry("com.google.android.youtube", "YouTube"),
        VideoAppEntry("com.instagram.android", "Instagram"),
        VideoAppEntry("com.zhiliaoapp.musically", "TikTok"),
        VideoAppEntry("com.ss.android.ugc.trill", "TikTok"),
        VideoAppEntry("com.tencent.weishi", "微视"),
    )

    private val defaultVideoNameByPkg: Map<String, String> =
        DEFAULT_VIDEO_APPS.associate { it.packageName.lowercase() to it.displayName }

    /**
     * Hardcoded sensitive-app blacklist (non-removable for user privacy).
     * Covers messaging/payment, banking/finance, password managers & 2FA,
     * SMS/OTP apps, and Android/OEM system settings & permission controllers.
     */
    val SENSITIVE_ENTRIES: List<SensitiveEntry> = listOf(
        // Messaging & Payments
        SensitiveEntry("com.tencent.mm", "payment_im", "微信"),
        SensitiveEntry("com.tencent.mobileqq", "payment_im", "QQ"),
        SensitiveEntry("com.tencent.tim", "payment_im", "TIM"),
        SensitiveEntry("com.eg.android.alipaygphone", "payment_im", "支付宝"),
        SensitiveEntry("com.unionpay", "payment_im", "云闪付"),
        SensitiveEntry("com.paypal.android.p2pmobile", "payment_im", "PayPal"),
        SensitiveEntry("org.telegram.messenger", "payment_im", "Telegram"),
        SensitiveEntry("com.whatsapp", "payment_im", "WhatsApp"),
        SensitiveEntry("org.thoughtcrime.securesms", "payment_im", "Signal"),

        // Banking & Brokerage
        SensitiveEntry("com.icbc", "banking", "中国工商银行"),
        SensitiveEntry("com.chinamworld.main", "banking", "中国建设银行"),
        SensitiveEntry("com.android.bankabc", "banking", "中国农业银行"),
        SensitiveEntry("com.chinamworld.bocmbci", "banking", "中国银行"),
        SensitiveEntry("cmb.pb", "banking", "招商银行"),
        SensitiveEntry("com.bankcomm.bankcomm", "banking", "交通银行"),
        SensitiveEntry("com.yitong.mbank.psbc", "banking", "邮储银行"),
        SensitiveEntry("com.pingan.paces.ccms", "banking", "平安口袋银行"),
        SensitiveEntry("com.pingan.lifeinsurance", "banking", "平安金管家"),
        SensitiveEntry("com.ecitic.bank.mobile", "banking", "中信银行"),
        SensitiveEntry("com.spdbccc.app", "banking", "浦大喜奔"),
        SensitiveEntry("cn.com.spdb.mobilebank.per", "banking", "浦发银行"),
        SensitiveEntry("com.cebbank.mobile.cemb", "banking", "光大银行"),
        SensitiveEntry("com.cib.cibmb", "banking", "兴业银行"),
        SensitiveEntry("cn.com.cmbc.newmbank", "banking", "民生银行"),
        SensitiveEntry("com.hexin.plat.android", "banking", "同花顺"),
        SensitiveEntry("com.eastmoney.android.berlin", "banking", "东方财富"),

        // Password Managers & 2FA
        SensitiveEntry("com.x8bit.bitwarden", "password_2fa", "Bitwarden"),
        SensitiveEntry("com.onepassword.android", "password_2fa", "1Password"),
        SensitiveEntry("com.agilebits.onepassword", "password_2fa", "1Password"),
        SensitiveEntry("keepass2android.keepass2android", "password_2fa", "KeePass2Android"),
        SensitiveEntry("com.kunzisoft.keepass.free", "password_2fa", "KeePassDX"),
        SensitiveEntry("com.kunzisoft.keepass.pro", "password_2fa", "KeePassDX Pro"),
        SensitiveEntry("com.lastpass.lpandroid", "password_2fa", "LastPass"),
        SensitiveEntry("com.dashlane", "password_2fa", "Dashlane"),
        SensitiveEntry("com.google.android.apps.authenticator2", "password_2fa", "Google Authenticator"),
        SensitiveEntry("com.azure.authenticator", "password_2fa", "Microsoft Authenticator"),
        SensitiveEntry("com.authy.authy", "password_2fa", "Authy"),
        SensitiveEntry("com.beemdevelopment.aegis", "password_2fa", "Aegis 2FA"),

        // SMS & Verification Codes
        SensitiveEntry("com.android.mms", "sms", "短信"),
        SensitiveEntry("com.google.android.apps.messaging", "sms", "Google 信息"),
        SensitiveEntry("com.samsung.android.messaging", "sms", "三星信息"),
        SensitiveEntry("com.miui.mms", "sms", "小米短信"),
        SensitiveEntry("com.huawei.message", "sms", "华为信息"),
        SensitiveEntry("com.hihonor.mms", "sms", "荣耀信息"),
        SensitiveEntry("com.oppo.mms", "sms", "OPPO 短信"),
        SensitiveEntry("com.coloros.mms", "sms", "OPPO 短信"),
        SensitiveEntry("com.vivo.message", "sms", "vivo 信息"),
        SensitiveEntry("com.oneplus.mms", "sms", "一加短信"),

        // System Settings, Permission Controllers & KeyChain
        SensitiveEntry("com.android.settings", "system_settings", "系统设置"),
        SensitiveEntry("com.android.permissioncontroller", "system_settings", "权限管理"),
        SensitiveEntry("com.google.android.permissioncontroller", "system_settings", "权限管理"),
        SensitiveEntry("com.android.packageinstaller", "system_settings", "应用安装器"),
        SensitiveEntry("com.google.android.packageinstaller", "system_settings", "应用安装器"),
        SensitiveEntry("com.miui.securitycenter", "system_settings", "小米安全中心"),
        SensitiveEntry("com.huawei.systemmanager", "system_settings", "华为手机管家"),
        SensitiveEntry("com.hihonor.systemmanager", "system_settings", "荣耀手机管家"),
        SensitiveEntry("com.coloros.safecenter", "system_settings", "OPPO 安全中心"),
        SensitiveEntry("com.oplus.safecenter", "system_settings", "安全中心"),
        SensitiveEntry("com.iqoo.secure", "system_settings", "vivo 安全中心"),
        SensitiveEntry("com.vivo.permissionmanager", "system_settings", "vivo 权限管理"),
        SensitiveEntry("com.samsung.android.lool", "system_settings", "三星设备维护"),
        SensitiveEntry("com.android.keychain", "system_settings", "系统密钥链"),
    )

    private val exactSensitiveMap: Map<String, SensitiveEntry> =
        SENSITIVE_ENTRIES.associateBy { it.packageName.lowercase() }

    private val bankingTokens = setOf(
        "bank", "ebank", "mbank", "mobilebank", "banking",
        "wallet", "alipay", "unionpay", "wechatpay", "payment",
        "securities", "broker",
    )

    private val passwordTokens = setOf(
        "keepass", "password", "passman", "authenticator",
        "bitwarden", "onepassword", "lastpass", "dashlane",
    )

    private val settingsTokens = setOf(
        "permissioncontroller", "keychain", "securitycenter",
    )

    fun videoDisplayName(packageName: String): String {
        val key = packageName.trim().lowercase()
        return defaultVideoNameByPkg[key] ?: packageName.trim()
    }

    /**
     * Checks whether [rawPackage] belongs to the hardcoded sensitive-app blacklist.
     * Matches exact known package IDs first, then checks dot-separated package tokens
     * so regional banking/password/permission apps are also caught safely.
     */
    fun isSensitivePackage(rawPackage: String?): BlacklistMatch {
        val pkg = rawPackage?.trim()?.lowercase().orEmpty()
        if (pkg.isEmpty()) {
            return BlacklistMatch(blocked = false, packageName = "")
        }
        exactSensitiveMap[pkg]?.let { entry ->
            return BlacklistMatch(
                blocked = true,
                packageName = pkg,
                category = entry.category,
                label = entry.label,
                userMessage = BLOCKED_USER_MESSAGE,
            )
        }
        val segments = pkg.split('.')
        for (seg in segments) {
            if (seg in passwordTokens) {
                return BlacklistMatch(
                    blocked = true,
                    packageName = pkg,
                    category = "password_2fa",
                    label = "密码/验证应用",
                    userMessage = BLOCKED_USER_MESSAGE,
                )
            }
            if (seg in bankingTokens) {
                return BlacklistMatch(
                    blocked = true,
                    packageName = pkg,
                    category = "banking",
                    label = "银行/支付应用",
                    userMessage = BLOCKED_USER_MESSAGE,
                )
            }
            if (seg in settingsTokens) {
                return BlacklistMatch(
                    blocked = true,
                    packageName = pkg,
                    category = "system_settings",
                    label = "系统设置/权限页",
                    userMessage = BLOCKED_USER_MESSAGE,
                )
            }
        }
        return BlacklistMatch(blocked = false, packageName = pkg)
    }

    /**
     * Detects FLAG_SECURE / DRM black frames using tiered luminance & spread statistics
     * over a 64x64 interior grid (cropping out top status bar ~8%, bottom navigation
     * bar ~7%, and side edges ~3% when >= 64px so system bars never defeat detection).
     *
     * Tiered criteria (N8, bit-for-bit aligned with Go isLikelyBlackImage):
     *   - Tier 1 (pure/near-pure FLAG_SECURE black): >=98% interior samples have peak<=4,
     *     mean luma <=3, p99 peak <=12, and <0.5% clearly visible pixels (peak>=24).
     *   - Tier 2 (FLAG_SECURE black with minor dim watermark/edge bleed): >=95% peak<=4,
     *     >=98% peak<=10, mean luma <=3, p98<=10, p99<=20, and flat dark floor (p95-p10 <=4).
     *
     * Preserves reliable FLAG_SECURE black detection while avoiding false positives on
     * very dark night videos (nonzero floor/gradient) or OLED dark-mode pages with sparse text.
     */
    fun isLikelyBlackScreen(pixels: IntArray, width: Int, height: Int): Boolean {
        if (width <= 0 || height <= 0 || pixels.size < width * height) return true

        val xMin = if (width >= 64) (width * 3) / 100 else 0
        val xMax = if (width >= 64) width - (width * 3) / 100 else width
        val yMin = if (height >= 64) (height * 8) / 100 else 0
        val yMax = if (height >= 64) height - (height * 7) / 100 else height
        val cropW = maxOf(1, xMax - xMin)
        val cropH = maxOf(1, yMax - yMin)

        val cols = minOf(64, cropW)
        val rows = minOf(64, cropH)
        val total = cols * rows
        if (total == 0) return true

        val peaks = IntArray(total)
        var idx = 0
        var nearZeroCount = 0
        var darkCount = 0
        var visibleCount = 0
        var sumLuma = 0L
        for (ry in 0 until rows) {
            val y = (yMin + ((ry + 0.5) * cropH / rows).toInt()).coerceIn(0, height - 1)
            val rowOff = y * width
            for (rx in 0 until cols) {
                val x = (xMin + ((rx + 0.5) * cropW / cols).toInt()).coerceIn(0, width - 1)
                val argb = pixels[rowOff + x]
                val r = (argb ushr 16) and 0xFF
                val g = (argb ushr 8) and 0xFF
                val b = argb and 0xFF
                val peak = maxOf(r, maxOf(g, b))
                val luma = (299 * r + 587 * g + 114 * b) / 1000
                peaks[idx++] = peak
                sumLuma += luma
                if (peak <= 4) nearZeroCount++
                if (peak <= 10) darkCount++
                if (peak >= 24) visibleCount++
            }
        }
        peaks.sort()
        val p10Peak = peaks[((total - 1) * 10) / 100]
        val p95Peak = peaks[((total - 1) * 95) / 100]
        val p98Peak = peaks[((total - 1) * 98) / 100]
        val p99Peak = peaks[((total - 1) * 99) / 100]

        val lowMeanLuma = sumLuma <= total.toLong() * 3L
        val tier1PureBlack = nearZeroCount * 100 >= total * 98 &&
            lowMeanLuma &&
            p99Peak <= 12 &&
            visibleCount * 1000 < total * 5
        val tier2FlatBlack = nearZeroCount * 100 >= total * 95 &&
            darkCount * 100 >= total * 98 &&
            lowMeanLuma &&
            p98Peak <= 10 &&
            p99Peak <= 20 &&
            (p95Peak - p10Peak) <= 4
        return tier1PureBlack || tier2FlatBlack
    }
}

/**
 * Pure JVM-testable L1 live foreground privacy evaluator shared by pre-capture,
 * post-consent Service pre-frame checks, and post-capture TOCTOU verification (N1).
 */
object ScreenCapturePrivacyGuard {

    data class LiveForegroundCheck(
        val allowed: Boolean,
        val code: String = "",
        val message: String = "",
        val packageName: String = "",
        val appName: String = "",
        val category: String = "",
        val label: String = "",
    )

    fun evaluateLiveForeground(hasUsagePerm: Boolean, rawPackage: String?): LiveForegroundCheck {
        if (!hasUsagePerm) {
            return LiveForegroundCheck(
                allowed = false,
                code = "usage_permission_required",
                message = "请先授予「使用情况访问权限」，启用隐私黑名单保护后再使用「看看这条」",
            )
        }
        val pkg = rawPackage?.trim().orEmpty()
        if (pkg.isEmpty()) {
            return LiveForegroundCheck(
                allowed = false,
                code = "blocked_sensitive",
                message = "暂时无法确认当前前台应用，为保护隐私已拦截本次看屏，请切回视频页面后重试",
                category = "unknown_foreground",
                label = "未知前台应用",
            )
        }
        val match = ScreenCaptureBlacklist.isSensitivePackage(pkg)
        if (match.blocked) {
            return LiveForegroundCheck(
                allowed = false,
                code = "blocked_sensitive",
                message = match.userMessage,
                packageName = match.packageName,
                category = match.category,
                label = match.label,
            )
        }
        return LiveForegroundCheck(
            allowed = true,
            packageName = pkg,
            appName = ScreenCaptureBlacklist.videoDisplayName(pkg),
        )
    }
}
