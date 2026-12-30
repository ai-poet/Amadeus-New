package main

import (
	"bytes"
	"fmt"
	"image"
	"image/draw"
	_ "image/jpeg"
	_ "image/png"
	"slices"
	"strings"

	"github.com/ai-poet/amadeus-system-new/core/host"
)

const sensitiveAppBlockedMessage = "这个页面不方便看哦"

// defaultShortVideoApps lists the built-in short-video apps monitored by L0 UsageStats.
var defaultShortVideoApps = []host.VideoWatchTrackedApp{
	{PackageName: "com.ss.android.ugc.aweme", DisplayName: "抖音"},
	{PackageName: "com.ss.android.ugc.aweme.lite", DisplayName: "抖音极速版"},
	{PackageName: "com.smile.gifmaker", DisplayName: "快手"},
	{PackageName: "com.kuaishou.nebula", DisplayName: "快手极速版"},
	{PackageName: "tv.danmaku.bili", DisplayName: "哔哩哔哩"},
	{PackageName: "com.bilibili.app.in", DisplayName: "Bilibili"},
	{PackageName: "com.xingin.xhs", DisplayName: "小红书"},
	{PackageName: "com.google.android.youtube", DisplayName: "YouTube"},
	{PackageName: "com.instagram.android", DisplayName: "Instagram"},
	{PackageName: "com.zhiliaoapp.musically", DisplayName: "TikTok"},
	{PackageName: "com.ss.android.ugc.trill", DisplayName: "TikTok"},
	{PackageName: "com.tencent.weishi", DisplayName: "微视"},
}

// sensitiveAppBlacklist is the hardcoded, non-removable privacy guard mirrored in
// Android ScreenCaptureBlacklist.kt. Checked before capture (Kotlin) and again
// in Go as defense-in-depth.
var sensitiveAppBlacklist = []host.SensitiveAppEntry{
	// 即时通讯与支付
	{PackageName: "com.tencent.mm", Category: "payment_im", Label: "微信"},
	{PackageName: "com.tencent.mobileqq", Category: "payment_im", Label: "QQ"},
	{PackageName: "com.tencent.tim", Category: "payment_im", Label: "TIM"},
	{PackageName: "com.eg.android.alipaygphone", Category: "payment_im", Label: "支付宝"},
	{PackageName: "com.unionpay", Category: "payment_im", Label: "云闪付"},
	{PackageName: "com.paypal.android.p2pmobile", Category: "payment_im", Label: "PayPal"},
	{PackageName: "org.telegram.messenger", Category: "payment_im", Label: "Telegram"},
	{PackageName: "com.whatsapp", Category: "payment_im", Label: "WhatsApp"},
	{PackageName: "org.thoughtcrime.securesms", Category: "payment_im", Label: "Signal"},

	// 银行与证券金融
	{PackageName: "com.icbc", Category: "banking", Label: "中国工商银行"},
	{PackageName: "com.chinamworld.main", Category: "banking", Label: "中国建设银行"},
	{PackageName: "com.android.bankabc", Category: "banking", Label: "中国农业银行"},
	{PackageName: "com.chinamworld.bocmbci", Category: "banking", Label: "中国银行"},
	{PackageName: "cmb.pb", Category: "banking", Label: "招商银行"},
	{PackageName: "com.bankcomm.bankcomm", Category: "banking", Label: "交通银行"},
	{PackageName: "com.yitong.mbank.psbc", Category: "banking", Label: "邮储银行"},
	{PackageName: "com.pingan.paces.ccms", Category: "banking", Label: "平安口袋银行"},
	{PackageName: "com.pingan.lifeinsurance", Category: "banking", Label: "平安金管家"},
	{PackageName: "com.ecitic.bank.mobile", Category: "banking", Label: "中信银行"},
	{PackageName: "com.spdbccc.app", Category: "banking", Label: "浦大喜奔"},
	{PackageName: "cn.com.spdb.mobilebank.per", Category: "banking", Label: "浦发银行"},
	{PackageName: "com.cebbank.mobile.cemb", Category: "banking", Label: "光大银行"},
	{PackageName: "com.cib.cibmb", Category: "banking", Label: "兴业银行"},
	{PackageName: "cn.com.cmbc.newmbank", Category: "banking", Label: "民生银行"},
	{PackageName: "com.hexin.plat.android", Category: "banking", Label: "同花顺"},
	{PackageName: "com.eastmoney.android.berlin", Category: "banking", Label: "东方财富"},

	// 密码管理器与双重验证（2FA）
	{PackageName: "com.x8bit.bitwarden", Category: "password_2fa", Label: "Bitwarden"},
	{PackageName: "com.onepassword.android", Category: "password_2fa", Label: "1Password"},
	{PackageName: "com.agilebits.onepassword", Category: "password_2fa", Label: "1Password"},
	{PackageName: "keepass2android.keepass2android", Category: "password_2fa", Label: "KeePass2Android"},
	{PackageName: "com.kunzisoft.keepass.free", Category: "password_2fa", Label: "KeePassDX"},
	{PackageName: "com.kunzisoft.keepass.pro", Category: "password_2fa", Label: "KeePassDX Pro"},
	{PackageName: "com.lastpass.lpandroid", Category: "password_2fa", Label: "LastPass"},
	{PackageName: "com.dashlane", Category: "password_2fa", Label: "Dashlane"},
	{PackageName: "com.google.android.apps.authenticator2", Category: "password_2fa", Label: "Google Authenticator"},
	{PackageName: "com.azure.authenticator", Category: "password_2fa", Label: "Microsoft Authenticator"},
	{PackageName: "com.authy.authy", Category: "password_2fa", Label: "Authy"},
	{PackageName: "com.beemdevelopment.aegis", Category: "password_2fa", Label: "Aegis 2FA"},

	// 短信与验证码
	{PackageName: "com.android.mms", Category: "sms", Label: "短信"},
	{PackageName: "com.google.android.apps.messaging", Category: "sms", Label: "Google 信息"},
	{PackageName: "com.samsung.android.messaging", Category: "sms", Label: "三星信息"},
	{PackageName: "com.miui.mms", Category: "sms", Label: "小米短信"},
	{PackageName: "com.huawei.message", Category: "sms", Label: "华为信息"},
	{PackageName: "com.hihonor.mms", Category: "sms", Label: "荣耀信息"},
	{PackageName: "com.oppo.mms", Category: "sms", Label: "OPPO 短信"},
	{PackageName: "com.coloros.mms", Category: "sms", Label: "OPPO 短信"},
	{PackageName: "com.vivo.message", Category: "sms", Label: "vivo 信息"},
	{PackageName: "com.oneplus.mms", Category: "sms", Label: "一加短信"},

	// 系统设置、权限控制与密钥链
	{PackageName: "com.android.settings", Category: "system_settings", Label: "系统设置"},
	{PackageName: "com.android.permissioncontroller", Category: "system_settings", Label: "权限管理"},
	{PackageName: "com.google.android.permissioncontroller", Category: "system_settings", Label: "权限管理"},
	{PackageName: "com.android.packageinstaller", Category: "system_settings", Label: "应用安装器"},
	{PackageName: "com.google.android.packageinstaller", Category: "system_settings", Label: "应用安装器"},
	{PackageName: "com.miui.securitycenter", Category: "system_settings", Label: "小米安全中心"},
	{PackageName: "com.huawei.systemmanager", Category: "system_settings", Label: "华为手机管家"},
	{PackageName: "com.hihonor.systemmanager", Category: "system_settings", Label: "荣耀手机管家"},
	{PackageName: "com.coloros.safecenter", Category: "system_settings", Label: "OPPO 安全中心"},
	{PackageName: "com.oplus.safecenter", Category: "system_settings", Label: "安全中心"},
	{PackageName: "com.iqoo.secure", Category: "system_settings", Label: "vivo 安全中心"},
	{PackageName: "com.vivo.permissionmanager", Category: "system_settings", Label: "vivo 权限管理"},
	{PackageName: "com.samsung.android.lool", Category: "system_settings", Label: "三星设备维护"},
	{PackageName: "com.android.keychain", Category: "system_settings", Label: "系统密钥链"},
}

var (
	sensitiveExactLookup = func() map[string]host.SensitiveAppEntry {
		m := make(map[string]host.SensitiveAppEntry, len(sensitiveAppBlacklist))
		for _, e := range sensitiveAppBlacklist {
			m[strings.ToLower(e.PackageName)] = e
		}
		return m
	}()
	videoNameLookup = func() map[string]string {
		m := make(map[string]string, len(defaultShortVideoApps))
		for _, e := range defaultShortVideoApps {
			m[strings.ToLower(e.PackageName)] = e.DisplayName
		}
		return m
	}()
	sensitiveBankingTokens = map[string]struct{}{
		"bank": {}, "ebank": {}, "mbank": {}, "mobilebank": {}, "banking": {},
		"wallet": {}, "alipay": {}, "unionpay": {}, "wechatpay": {}, "payment": {},
		"securities": {}, "broker": {},
	}
	sensitivePasswordTokens = map[string]struct{}{
		"keepass": {}, "password": {}, "passman": {}, "authenticator": {},
		"bitwarden": {}, "onepassword": {}, "lastpass": {}, "dashlane": {},
	}
	sensitiveSettingsTokens = map[string]struct{}{
		"permissioncontroller": {}, "keychain": {}, "securitycenter": {},
	}
)

// checkSensitivePackage checks whether rawPkg matches the hardcoded sensitive-app
// blacklist (exact package IDs + dot-separated token guard).
func checkSensitivePackage(rawPkg string) (bool, host.SensitiveAppEntry) {
	pkg := strings.ToLower(strings.TrimSpace(rawPkg))
	if pkg == "" {
		return false, host.SensitiveAppEntry{}
	}
	if entry, ok := sensitiveExactLookup[pkg]; ok {
		return true, entry
	}
	for _, seg := range strings.Split(pkg, ".") {
		if _, ok := sensitivePasswordTokens[seg]; ok {
			return true, host.SensitiveAppEntry{
				PackageName: pkg,
				Category:    "password_2fa",
				Label:       "密码/验证应用",
			}
		}
		if _, ok := sensitiveBankingTokens[seg]; ok {
			return true, host.SensitiveAppEntry{
				PackageName: pkg,
				Category:    "banking",
				Label:       "银行/支付应用",
			}
		}
		if _, ok := sensitiveSettingsTokens[seg]; ok {
			return true, host.SensitiveAppEntry{
				PackageName: pkg,
				Category:    "system_settings",
				Label:       "系统设置/权限页",
			}
		}
	}
	return false, host.SensitiveAppEntry{}
}

func videoAppDisplayName(rawPkg string) string {
	pkg := strings.ToLower(strings.TrimSpace(rawPkg))
	if pkg == "" {
		return ""
	}
	if name, ok := videoNameLookup[pkg]; ok {
		return name
	}
	return strings.TrimSpace(rawPkg)
}

func trackedVideoAppsList(customPackages []string) []host.VideoWatchTrackedApp {
	if len(customPackages) == 0 {
		out := make([]host.VideoWatchTrackedApp, len(defaultShortVideoApps))
		copy(out, defaultShortVideoApps)
		return out
	}
	out := make([]host.VideoWatchTrackedApp, 0, len(customPackages))
	for _, raw := range customPackages {
		pkg := strings.ToLower(strings.TrimSpace(raw))
		if pkg == "" {
			continue
		}
		out = append(out, host.VideoWatchTrackedApp{
			PackageName: pkg,
			DisplayName: videoAppDisplayName(pkg),
		})
	}
	if len(out) == 0 {
		out = make([]host.VideoWatchTrackedApp, len(defaultShortVideoApps))
		copy(out, defaultShortVideoApps)
	}
	return out
}

func sensitiveBlacklistSnapshot() host.SensitiveBlacklistResult {
	entries := make([]host.SensitiveAppEntry, len(sensitiveAppBlacklist))
	copy(entries, sensitiveAppBlacklist)
	return host.SensitiveBlacklistResult{
		Message: sensitiveAppBlockedMessage,
		Total:   len(entries),
		Entries: entries,
	}
}

// isLikelyBlackImage checks whether an image is a FLAG_SECURE / DRM black surface
// using tiered luminance & spread statistics over a 64x64 interior grid (cropping
// out top status bar ~8%, bottom navigation bar ~7%, and side edges ~3% when >= 64px).
//
// Tiered criteria (N8, bit-for-bit aligned with Kotlin ScreenCaptureBlacklist.isLikelyBlackScreen):
//   - Tier 1 (pure/near-pure FLAG_SECURE black): >=98% interior samples have peak<=4,
//     mean luma <=3, p99 peak <=12, and <0.5% clearly visible pixels (peak>=24).
//   - Tier 2 (FLAG_SECURE black with minor dim watermark/edge bleed): >=95% peak<=4,
//     >=98% peak<=10, mean luma <=3, p98<=10, p99<=20, and flat dark floor (p95-p10 <=4).
//
// Preserves reliable FLAG_SECURE black detection while avoiding false positives on
// very dark night videos (nonzero floor/gradient) or OLED dark-mode pages with sparse text.
func isLikelyBlackImage(img image.Image) bool {
	if img == nil {
		return true
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return true
	}
	xMin := b.Min.X
	xMax := b.Max.X
	yMin := b.Min.Y
	yMax := b.Max.Y
	if w >= 64 {
		padX := (w * 3) / 100
		xMin += padX
		xMax -= padX
	}
	if h >= 64 {
		yMin += (h * 8) / 100
		yMax -= (h * 7) / 100
	}
	cropW := max(1, xMax-xMin)
	cropH := max(1, yMax-yMin)

	cols := min(64, cropW)
	rows := min(64, cropH)
	total := cols * rows
	if total == 0 {
		return true
	}
	peaks := make([]int, 0, total)
	nearZeroCount := 0
	darkCount := 0
	visibleCount := 0
	var sumLuma int64
	for ry := 0; ry < rows; ry++ {
		y := yMin + int((float64(ry)+0.5)*float64(cropH)/float64(rows))
		if y >= b.Max.Y {
			y = b.Max.Y - 1
		}
		for rx := 0; rx < cols; rx++ {
			x := xMin + int((float64(rx)+0.5)*float64(cropW)/float64(cols))
			if x >= b.Max.X {
				x = b.Max.X - 1
			}
			r16, g16, b16, _ := img.At(x, y).RGBA()
			r := int(r16 >> 8)
			g := int(g16 >> 8)
			bl := int(b16 >> 8)
			peak := max(r, max(g, bl))
			luma := (299*r + 587*g + 114*bl) / 1000
			peaks = append(peaks, peak)
			sumLuma += int64(luma)
			if peak <= 4 {
				nearZeroCount++
			}
			if peak <= 10 {
				darkCount++
			}
			if peak >= 24 {
				visibleCount++
			}
		}
	}
	slices.Sort(peaks)
	p10Peak := peaks[((total-1)*10)/100]
	p95Peak := peaks[((total-1)*95)/100]
	p98Peak := peaks[((total-1)*98)/100]
	p99Peak := peaks[((total-1)*99)/100]

	lowMeanLuma := sumLuma <= int64(total)*3
	tier1PureBlack := nearZeroCount*100 >= total*98 &&
		lowMeanLuma &&
		p99Peak <= 12 &&
		visibleCount*1000 < total*5
	tier2FlatBlack := nearZeroCount*100 >= total*95 &&
		darkCount*100 >= total*98 &&
		lowMeanLuma &&
		p98Peak <= 10 &&
		p99Peak <= 20 &&
		(p95Peak-p10Peak) <= 4
	return tier1PureBlack || tier2FlatBlack
}

// encodeImageBytesAsJPEGUnderLimit decodes JPEG/PNG bytes, runs FLAG_SECURE black-screen
// detection, and guarantees output JPEG fits within maxWidth and maxBytes (default 190 KiB).
func encodeImageBytesAsJPEGUnderLimit(raw []byte, maxWidth, initialQuality, maxBytes int) ([]byte, int, int, error) {
	if len(raw) == 0 {
		return nil, 0, 0, fmt.Errorf("empty screenshot payload")
	}
	if maxWidth <= 0 {
		maxWidth = defaultScreenCaptureMaxWidth
	}
	if initialQuality <= 0 || initialQuality > 100 {
		initialQuality = defaultScreenCaptureJPEGQuality
	}
	if maxBytes <= 0 {
		maxBytes = screenCaptureMaxBytes
	}

	img, format, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, 0, 0, fmt.Errorf("decode screenshot image: %w", err)
	}
	if isLikelyBlackImage(img) {
		return nil, 0, 0, &host.ScreenCaptureError{
			Code:    host.ScreenCaptureErrBlackScreen,
			Message: "当前画面受版权或隐私保护（黑屏），我看不到内容哦",
		}
	}

	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	// Fast pass-through when Android already delivered a valid JPEG within width and byte budget.
	if strings.EqualFold(format, "jpeg") && w <= maxWidth && len(raw) <= maxBytes {
		out := make([]byte, len(raw))
		copy(out, raw)
		return out, w, h, nil
	}

	rgba := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(rgba, rgba.Bounds(), img, b.Min, draw.Src)
	return encodeRGBAAsJPEGUnderLimit(rgba, maxWidth, initialQuality, maxBytes)
}
