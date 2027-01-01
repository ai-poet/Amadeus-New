package main

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"strings"
	"sync"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/companion"
	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/host"
	"github.com/ai-poet/amadeus-system-new/internal/platform"
	"github.com/google/uuid"
)

type videoWatchTier string

const (
	videoWatchTierMild   videoWatchTier = "mild"   // < 15 min (e.g. 5 min)
	videoWatchTierMedium videoWatchTier = "medium" // 15-29 min
	videoWatchTierHeavy  videoWatchTier = "heavy"  // >= 30 min

	videoWatchOverlayBubbleDur = 7 * time.Second
)

func classifyVideoWatchTier(minutes int) videoWatchTier {
	switch {
	case minutes >= 30:
		return videoWatchTierHeavy
	case minutes >= 15:
		return videoWatchTierMedium
	default:
		return videoWatchTierMild
	}
}

func classifyVideoAppFamily(pkg string) string {
	p := strings.ToLower(strings.TrimSpace(pkg))
	switch {
	case strings.Contains(p, "aweme") || strings.Contains(p, "musically") || strings.Contains(p, "trill") || strings.Contains(p, "weishi"):
		return "douyin"
	case strings.Contains(p, "bili"):
		return "bilibili"
	case strings.Contains(p, "gifmaker") || strings.Contains(p, "kuaishou"):
		return "kuaishou"
	case strings.Contains(p, "xingin.xhs"):
		return "xhs"
	case strings.Contains(p, "youtube") || strings.Contains(p, "instagram"):
		return "youtube"
	default:
		return "generic"
	}
}

func isLateNightWatchHour(t time.Time) bool {
	h := t.Hour()
	return h >= 23 || h < 6
}

// videoWatchQuoteBank holds Kurisu-voiced L0 short-video nudge lines keyed by
// "<family>:<tier>" and "<late>:<tier>", with %d filled by continuous minutes.
var videoWatchQuoteBank = map[string][]string{
	// 抖音 / TikTok
	"douyin:mild": {
		"抖音已经刷了 %d 分钟了哦，手速挺快嘛，助手。",
		"刷到第 %d 分钟啦——遇到有意思的视频记得点「看看」叫我一起吐槽。",
		"哼，刚打开抖音就沉迷 %d 分钟了？多巴胺回路被拿捏得死死的。",
	},
	"douyin:medium": {
		"喂，抖音都连刷 %d 分钟了，正事做完了没有？",
		"已经刷了 %d 分钟短视频了哦，再划下去眼睛和大脑都要抗议了。",
		"才、才不是吃短视频的醋！只是 %d 分钟一直低头对颈椎很不好。",
	},
	"douyin:heavy": {
		"整整 %d 分钟都在刷抖音？！快把手机放下来活动一下，笨蛋助手！",
		"警告：连续刷视频已达 %d 分钟，再不停手我可要扣你实验学分了。",
		"已经 %d 分钟了！多巴胺阈值都要被刷坏了，歇五分钟喝口水吧。",
	},

	// B 站
	"bilibili:mild": {
		"B 站看了 %d 分钟啦，是在看硬核科普还是在摸鱼？",
		"哔哩哔哩连刷 %d 分钟了哦，有好玩的一键点「看看」分享给我呀。",
		"已经看 %d 分钟 B 站了，记得眨眨眼，别盯着弹幕发呆。",
	},
	"bilibili:medium": {
		"B 站都连看 %d 分钟了，推荐算法又把你拐去哪个分区了？",
		"喂，已经看了 %d 分钟视频啦，实验报告或待办事项还记得吗？",
		"连看 %d 分钟了哦，稍微抬起头看看远处，别把时间全交给出自动连播。",
	},
	"bilibili:heavy": {
		"B 站居然连刷了 %d 分钟！快暂停一下，起来伸个懒腰再继续。",
		"连续看了 %d 分钟视频，海马体都要装不下这么多碎片信息了，休息一下吧。",
		"已经 %d 分钟了！再看下去今天的计划可要彻底泡汤了哦，助手。",
	},

	// 快手
	"kuaishou:mild": {
		"快手已经刷了 %d 分钟了哦，看到什么离谱的段子了？",
		"刷到第 %d 分钟啦，有意思的可以点「看看」让我评价一句。",
		"哼，刚刷 %d 分钟就笑得停不下来了？也别忘了休息眼睛。",
	},
	"kuaishou:medium": {
		"快手连刷 %d 分钟了呢，差不多该收收心了吧，助手？",
		"已经 %d 分钟了哦，手指一直往上划不累吗？",
		"连刷 %d 分钟短视频了，歇一会儿喝杯水吧，就当听我一句劝。",
	},
	"kuaishou:heavy": {
		"整整 %d 分钟都在刷快手！快停下来活动一下肩膀和眼睛吧。",
		"已经连续刷了 %d 分钟了，再刷下去时间就要被黑洞吞掉了！",
		"警告：%d 分钟超时啦！立刻休息五分钟，这不是商量。",
	},

	// 小红书
	"xhs:mild": {
		"小红书已经逛了 %d 分钟啦，又在种草什么奇奇怪怪的东西？",
		"刷了 %d 分钟笔记了哦，有好玩的图片可以点「看看」让我参谋。",
		"小红书连看 %d 分钟了，可别冲动消费把实验经费花光了。",
	},
	"xhs:medium": {
		"小红书都刷了 %d 分钟了，信息流是永远刷不到底的哦。",
		"已经连续逛 %d 分钟了，稍微歇一下眼睛，别总盯着屏幕。",
		"喂，都 %d 分钟了还没找到想看的内容吗？该干点正事了吧。",
	},
	"xhs:heavy": {
		"小红书居然连续刷了 %d 分钟！放下手机歇会儿吧，笨蛋。",
		"已经 %d 分钟了，攻略看再多也要回到现实行动才行啊，助手。",
		"连续刷了 %d 分钟了！再不休息眼睛可要抗议了。",
	},

	// YouTube / Instagram
	"youtube:mild": {
		"视频已经看了 %d 分钟了哦，遇到有趣的片段可以点「看看」叫我。",
		"连看 %d 分钟了，算法推荐的下一个视频永远看起来很好看呢。",
		"已经刷了 %d 分钟啦，记得保持坐姿，别越看离屏幕越近。",
	},
	"youtube:medium": {
		"视频连看了 %d 分钟了哦，时间过得比你想象得快吧？",
		"已经 %d 分钟了，稍微暂停一下让眼睛和大脑透透气吧。",
		"连刷 %d 分钟了，待会儿别又感叹今天什么都没做成哦。",
	},
	"youtube:heavy": {
		"已经连看 %d 分钟视频了！快按下暂停键去喝口水、伸个懒腰。",
		"连续 %d 分钟沉浸在视频里，再不停下来我可要生气了哦，助手。",
		"整整 %d 分钟了！先离开屏幕几分钟，听我的准没错。",
	},

	// 通用兜底
	"generic:mild": {
		"已经连续刷了 %d 分钟视频了哦，看到好玩的可以点「看看」叫我。",
		"短视频刷到第 %d 分钟啦，别忘了偶尔眨眨眼。",
		"哼，又刷了 %d 分钟手机，有事随时叫我聊两句嘛。",
	},
	"generic:medium": {
		"都刷了 %d 分钟视频了，手边的正事进度怎么样了？",
		"连续刷了 %d 分钟啦，差不多该暂停一下歇歇眼睛吧。",
		"已经 %d 分钟了哦，再划下去时间又要悄悄溜走了。",
	},
	"generic:heavy": {
		"连续刷了 %d 分钟视频了！快放下手机活动一下，笨蛋助手。",
		"整整 %d 分钟了！再不停下来休息，明天精神肯定要垮掉的。",
		"警告：刷视频已达 %d 分钟，现在立刻喝口水、看远处十秒钟。",
	},

	// 深夜特供（23:00–05:59）
	"late:mild": {
		"都这么晚了还在刷视频（已经 %d 分钟），不打算睡觉了吗？",
		"深夜刷了 %d 分钟手机了哦，蓝光会抑制褪黑素分泌的。",
		"喂，夜深了还连刷 %d 分钟，明天黑眼圈我可不管。",
	},
	"late:medium": {
		"已经深夜连刷 %d 分钟了！再看下去海马体记忆巩固效率要大跌的。",
		"都熬到这个点还刷了 %d 分钟视频，差不多该关灯睡觉了吧，助手？",
		"深夜 %d 分钟短视频……快把手机放远点，乖乖去睡啦。",
	},
	"late:heavy": {
		"深夜居然连续刷了 %d 分钟？！立刻锁屏睡觉，这是强制命令！",
		"熬夜刷视频满 %d 分钟了！再不睡明天大脑会直接宕机的，笨蛋！",
		"都深夜连刷 %d 分钟了还不睡，我真的要生气了哦！快去休息！",
	},
}

type videoWatchLineChoice struct {
	Text    string
	Emotion string
	ClipID  string
	Tier    videoWatchTier
	Bucket  string
}

// pickVideoWatchLine selects a non-repeating Kurisu-voiced alert line, emotion,
// and optional clip ID based on app package, continuous minutes, and time of day.
func pickVideoWatchLine(
	pkg string,
	continuousMin int,
	now time.Time,
	lastByBucket map[string]string,
	intN func(int) int,
) videoWatchLineChoice {
	if continuousMin < 1 {
		continuousMin = 1
	}
	tier := classifyVideoWatchTier(continuousMin)
	late := isLateNightWatchHour(now)
	bucket := classifyVideoAppFamily(pkg) + ":" + string(tier)
	if late {
		bucket = "late:" + string(tier)
	}
	pool := videoWatchQuoteBank[bucket]
	if len(pool) == 0 {
		bucket = "generic:" + string(tier)
		pool = videoWatchQuoteBank[bucket]
	}

	lastTpl := ""
	if lastByBucket != nil {
		lastTpl = lastByBucket[bucket]
	}
	candidates := make([]string, 0, len(pool))
	for _, tpl := range pool {
		if tpl != lastTpl {
			candidates = append(candidates, tpl)
		}
	}
	if len(candidates) == 0 {
		candidates = pool
	}
	if intN == nil {
		intN = rand.IntN
	}
	idx := 0
	if len(candidates) > 1 {
		idx = intN(len(candidates))
		if idx < 0 || idx >= len(candidates) {
			idx = 0
		}
	}
	chosenTpl := candidates[idx]
	if lastByBucket != nil {
		lastByBucket[bucket] = chosenTpl
	}

	text := fmt.Sprintf(chosenTpl, continuousMin)
	emotion, clipID := videoWatchReactionFor(tier, late)
	return videoWatchLineChoice{
		Text:    text,
		Emotion: emotion,
		ClipID:  clipID,
		Tier:    tier,
		Bucket:  bucket,
	}
}

func videoWatchReactionFor(tier videoWatchTier, late bool) (emotion, clipID string) {
	if late {
		if tier == videoWatchTierHeavy {
			return "annoyed", "angry_react"
		}
		return "shy", "yawn_tired"
	}
	switch tier {
	case videoWatchTierHeavy:
		return "annoyed", "angry_react"
	case videoWatchTierMedium:
		return "sad", "idle_sigh"
	default:
		return "happy", "idle_glance"
	}
}

type mobileVideoWatchOptions struct {
	Ledger           *contactLedger
	Profiles         *profileRuntime
	Supported        bool
	SupportedFn      func() bool
	Config           func() config.VideoWatchConfig
	CallHost         androidHostCaller
	IsOverlayVisible func() bool
	IsOverlayMuted   func() bool
	IsBusy           func() bool
	ShowOverlayAlert func(text, emotion, clipID string, dur time.Duration)
	Notify           func(req host.NotifyRequest) (bool, error)
	EmitEvent        func(event string, data any)
	Now              func() time.Time
	IntN             func(int) int
	OnLog            func(reason string, _ ...any)
}

// mobileVideoWatchController coordinates Android L0 UsageStats short-video
// duration perception, threshold alerts (overlay bubble or notification + return
// summary), and live status/config sync.
type mobileVideoWatchController struct {
	ledger           *contactLedger
	profiles         *profileRuntime
	videoOwner       *profileSession
	videoElapsed     int64
	videoLease       string
	videoAllowed     bool
	videoQueue       sync.Mutex
	supported        bool
	supportedFn      func() bool
	configFn         func() config.VideoWatchConfig
	callHost         androidHostCaller
	isOverlayVisible func() bool
	isOverlayMuted   func() bool
	isBusy           func() bool
	showOverlayAlert func(text, emotion, clipID string, dur time.Duration)
	notifyFn         func(req host.NotifyRequest) (bool, error)
	emitEvent        func(event string, data any)
	nowFn            func() time.Time
	intN             func(int) int
	onLog            func(reason string, _ ...any)

	mu                sync.Mutex
	leaseUntil        time.Time
	leaseTimer        *time.Timer
	snap              platform.UsageStatsSnapshot
	lastQuoteByBucket map[string]string
	firedInStreak     map[int]bool
	lastContinuousSec int64
	lastStreakDay     string
	lastAlertText     string
	lastAlertApp      string
	lastAlertMin      int
	lastAlertAt       string
}

func newMobileVideoWatchController(opts mobileVideoWatchOptions) *mobileVideoWatchController {
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	intN := opts.IntN
	if intN == nil {
		intN = rand.IntN
	}
	c := &mobileVideoWatchController{
		ledger:            opts.Ledger,
		profiles:          opts.Profiles,
		supported:         opts.Supported,
		supportedFn:       opts.SupportedFn,
		configFn:          opts.Config,
		callHost:          opts.CallHost,
		isOverlayVisible:  opts.IsOverlayVisible,
		isOverlayMuted:    opts.IsOverlayMuted,
		isBusy:            opts.IsBusy,
		showOverlayAlert:  opts.ShowOverlayAlert,
		notifyFn:          opts.Notify,
		emitEvent:         opts.EmitEvent,
		nowFn:             nowFn,
		intN:              intN,
		onLog:             opts.OnLog,
		lastQuoteByBucket: make(map[string]string),
		firedInStreak:     make(map[int]bool),
	}
	if !c.isSupported() {
		c.snap.Permission = "unavailable"
	} else {
		c.snap.Permission = "denied"
	}
	return c
}

func (c *mobileVideoWatchController) isSupported() bool {
	if c == nil {
		return false
	}
	if c.supportedFn != nil {
		return c.supportedFn()
	}
	return c.supported
}

func (c *mobileVideoWatchController) LastAlertText() string {
	if c == nil {
		return ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lastAlertText
}

func (c *mobileVideoWatchController) currentConfig() config.VideoWatchConfig {
	def := config.DefaultSystemCapabilities().Fun.VideoWatch
	if c == nil || c.configFn == nil {
		return def
	}
	sc := config.DefaultSystemCapabilities()
	sc.Fun.VideoWatch = c.configFn()
	return sc.Normalized().Fun.VideoWatch
}

// A lease is process-local. Neither boot nor a config refresh can create one.
func (c *mobileVideoWatchController) setLease(d time.Duration) {
	c.mu.Lock()
	if c.leaseTimer != nil {
		c.leaseTimer.Stop()
	}
	c.leaseUntil = c.nowFn().Add(d)
	if c.profiles != nil && d > 0 {
		c.videoAllowed = false
		c.videoOwner = c.profiles.current.Load()
		c.videoLease = uuid.NewString() + "-"
		c.videoElapsed = 0
	}
	if d <= 0 {
		c.countVideoLocked(platform.UsageStatsSnapshot{})
	}
	if d > 0 {
		c.leaseTimer = time.AfterFunc(d, c.SyncConfig)
	}
	c.mu.Unlock()
	c.SyncConfig()
}
func (c *mobileVideoWatchController) leased() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.nowFn().Before(c.leaseUntil)
}

// SyncConfig pushes the active VideoWatchConfig down to Kotlin UsageStatsWatcher.
// Turning enabled=false immediately destroys the native polling thread.
func (c *mobileVideoWatchController) SyncConfig() {
	if c == nil || !c.isSupported() || c.callHost == nil {
		return
	}
	cfg := c.currentConfig()
	c.mu.Lock()
	if !cfg.Enabled {
		c.leaseUntil = time.Time{}
	}
	remaining := c.leaseUntil.Sub(c.nowFn()).Milliseconds()
	if remaining <= 0 {
		c.countVideoLocked(platform.UsageStatsSnapshot{})
	}
	c.mu.Unlock()
	payload := map[string]any{
		"leaseMs":    max(remaining, 0),
		"enabled":    cfg.Enabled && remaining > 0,
		"thresholds": cfg.Thresholds,
		"packages":   cfg.Packages,
	}
	c.callHost("usageStats.configure", payload, 5*time.Second, func(raw []byte, err error) {
		if err != nil || len(raw) == 0 {
			return
		}
		var snap platform.UsageStatsSnapshot
		if json.Unmarshal(raw, &snap) == nil {
			c.applySnapshotLocked(snap)
		}
	})
}

func (c *mobileVideoWatchController) applySnapshotLocked(snap platform.UsageStatsSnapshot) {
	supported := c.isSupported()
	c.mu.Lock()
	defer c.mu.Unlock()
	if snap.Permission == "" {
		if snap.PermissionGranted {
			snap.Permission = "granted"
		} else if supported {
			snap.Permission = "denied"
		} else {
			snap.Permission = "unavailable"
		}
	}
	if (snap.ContinuousSeconds == 0 || snap.ContinuousSeconds < c.lastContinuousSec) && len(c.firedInStreak) > 0 {
		clear(c.firedInStreak)
	}
	c.lastContinuousSec = snap.ContinuousSeconds
	if snap.DayKey != "" && snap.DayKey != c.lastStreakDay {
		c.lastStreakDay = snap.DayKey
		clear(c.firedInStreak)
	}
	c.snap = snap
	c.countVideoLocked(snap)
}

// HandleUsageUpdate processes a live snapshot pushed by Kotlin UsageStatsWatcher.
func (c *mobileVideoWatchController) HandleUsageUpdate(snap platform.UsageStatsSnapshot) {
	if c == nil {
		return
	}
	c.applySnapshotLocked(snap)
	if c.emitEvent != nil {
		c.emitEvent("videoWatch.update", c.buildStatusFromCache())
	}
}

// HandleUsageThreshold processes a continuous-watch threshold hit and delivers
// Kurisu's reaction either via the floating overlay bubble or via OS notification
// plus a queued return-to-app event so reminders are never silently dropped.
func (c *mobileVideoWatchController) HandleUsageThreshold(ev platform.UsageStatsThresholdEvent) (videoWatchLineChoice, bool) {
	if c == nil {
		return videoWatchLineChoice{}, false
	}
	cfg := c.currentConfig()
	if !cfg.Enabled || !c.leased() || ev.Permission != "" && ev.Permission != "granted" || c.ledger != nil && (!ev.PermissionGranted || !ev.Enabled || ev.Permission != "granted") {
		return videoWatchLineChoice{}, false
	}

	c.applySnapshotLocked(ev.UsageStatsSnapshot)

	if c.isBusy != nil && c.isBusy() {
		return videoWatchLineChoice{}, false
	}

	pkg := strings.TrimSpace(ev.PackageName)
	if pkg == "" {
		pkg = strings.TrimSpace(ev.CurrentPackage)
	}
	appName := strings.TrimSpace(ev.AppName)
	if appName == "" {
		appName = videoAppDisplayName(pkg)
	}
	contMin := ev.ContinuousMinutes
	if contMin <= 0 {
		contMin = int(ev.ContinuousSeconds / 60)
	}
	thMin := ev.ThresholdMinutes
	if thMin <= 0 {
		thMin = contMin
	}
	if contMin < thMin {
		contMin = thMin
	}

	now := c.nowFn()
	dayKey := now.Format("2006-01-02")

	c.mu.Lock()
	if c.lastStreakDay != dayKey {
		c.lastStreakDay = dayKey
		clear(c.firedInStreak)
	}
	if c.firedInStreak[thMin] {
		c.mu.Unlock()
		return videoWatchLineChoice{}, false
	}
	c.firedInStreak[thMin] = true
	choice := pickVideoWatchLine(pkg, contMin, now, c.lastQuoteByBucket, c.intN)
	lease := c.leaseUntil
	c.mu.Unlock()
	overlayVis := c.isOverlayVisible != nil && c.isOverlayVisible()
	surface := "notification"
	if overlayVis {
		surface = "overlay"
	}
	if c.ledger != nil {
		r, ok := c.ledger.reserve("bubble", fmt.Sprintf("watch/%d/%d", lease.UnixMilli(), thMin), surface)
		if !ok || !c.leased() || !c.ledger.mark(r.ContactIDs, "posted") {
			return videoWatchLineChoice{}, false
		}
	}
	c.mu.Lock()
	if !lease.Equal(c.leaseUntil) || !c.nowFn().Before(lease) {
		c.mu.Unlock()
		return videoWatchLineChoice{}, false
	}
	c.lastAlertText = choice.Text
	c.lastAlertApp = appName
	c.lastAlertMin = contMin
	c.lastAlertAt = now.Format(time.RFC3339)
	c.mu.Unlock()

	deliveredOverlay := false
	overlayMuted := c.isOverlayMuted != nil && c.isOverlayMuted()
	if overlayVis {
		// Unified mute semantics: mute silences voice/notification sound without
		// dropping L0 reminders. When the floating overlay is visible, show a silent
		// visual bubble (even if muted) and do not double-post an OS notification.
		if c.showOverlayAlert != nil {
			c.showOverlayAlert(choice.Text, choice.Emotion, choice.ClipID, videoWatchOverlayBubbleDur)
			deliveredOverlay = true
		}
	} else if c.notifyFn != nil {
		title := "牧濑红莉栖 · 刷视频提醒"
		if appName != "" {
			title = fmt.Sprintf("牧濑红莉栖 · %s %d分钟", appName, contMin)
		}
		_, err := c.notifyFn(host.NotifyRequest{
			ID:     fmt.Sprintf("amadeus:videowatch:%d", thMin),
			Title:  title,
			Body:   choice.Text,
			Silent: overlayMuted,
		})
		if err != nil && c.onLog != nil {
			c.onLog("notify_failed")
		}
	}

	if c.emitEvent != nil {
		c.emitEvent("videoWatch.threshold", map[string]any{
			"packageName":       pkg,
			"appName":           appName,
			"thresholdMinutes":  thMin,
			"continuousMinutes": contMin,
			"text":              choice.Text,
			"emotion":           choice.Emotion,
			"clipId":            choice.ClipID,
			"deliveredOverlay":  deliveredOverlay,
			"silent":            overlayMuted,
			"at":                now.Format(time.RFC3339),
		})
	}
	return choice, true
}

func (c *mobileVideoWatchController) buildStatusFromCache() host.VideoWatchStatusResult {
	supported := c.isSupported()
	cfg := c.currentConfig()
	c.mu.Lock()
	snap := c.snap
	lastText := c.lastAlertText
	lastApp := c.lastAlertApp
	lastMin := c.lastAlertMin
	lastAt := c.lastAlertAt
	c.mu.Unlock()

	perm := snap.Permission
	if perm == "" || (supported && perm == "unavailable") {
		if supported {
			perm = "denied"
		} else {
			perm = "unavailable"
		}
	}
	reason := ""
	if !supported {
		reason = "仅 Android 端支持屏幕使用时长感知（UsageStats）"
	} else if perm != "granted" {
		reason = "尚未授予「使用情况访问权限」，授权后仅识别前台短视频应用包名与时长"
	}

	var perApp map[string]int64
	if len(snap.TodayPerApp) > 0 {
		perApp = make(map[string]int64, len(snap.TodayPerApp))
		for k, v := range snap.TodayPerApp {
			perApp[k] = v
		}
	}

	appName := strings.TrimSpace(snap.CurrentAppName)
	if appName == "" && strings.TrimSpace(snap.CurrentPackage) != "" {
		appName = videoAppDisplayName(snap.CurrentPackage)
	}

	return host.VideoWatchStatusResult{
		Supported:         supported,
		Enabled:           cfg.Enabled,
		Permission:        perm,
		Running:           snap.Running && c.leased() && cfg.Enabled && perm == "granted",
		CurrentPackage:    snap.CurrentPackage,
		CurrentAppName:    appName,
		IsVideoApp:        snap.IsVideoApp,
		ContinuousSeconds: snap.ContinuousSeconds,
		TodayVideoSeconds: snap.TodayVideoSeconds,
		TodayPerApp:       perApp,
		Thresholds:        append([]int(nil), cfg.Thresholds...),
		TrackedApps:       trackedVideoAppsList(cfg.Packages),
		LastAlertText:     lastText,
		LastAlertApp:      lastApp,
		LastAlertMinutes:  lastMin,
		LastAlertAt:       lastAt,
		BlacklistCount:    len(sensitiveAppBlacklist),
		Reason:            reason,
	}
}

// Status queries Kotlin usageStats.status synchronously (bounded timeout) when
// available so UI always displays up-to-date permission & today stats.
func (c *mobileVideoWatchController) Status() host.VideoWatchStatusResult {
	if c == nil {
		return host.VideoWatchStatusResult{
			Supported:      false,
			Permission:     "unavailable",
			BlacklistCount: len(sensitiveAppBlacklist),
			Reason:         "仅 Android 端支持屏幕使用时长感知（UsageStats）",
		}
	}
	if c.isSupported() && c.callHost != nil {
		done := make(chan struct{}, 1)
		c.callHost("usageStats.status", nil, 3*time.Second, func(raw []byte, err error) {
			if err == nil && len(raw) > 0 {
				var snap platform.UsageStatsSnapshot
				if json.Unmarshal(raw, &snap) == nil {
					c.applySnapshotLocked(snap)
				}
			}
			done <- struct{}{}
		})
		select {
		case <-done:
		case <-time.After(3500 * time.Millisecond):
		}
	}
	return c.buildStatusFromCache()
}

func (c *mobileVideoWatchController) OpenUsageSettings() (bool, error) {
	if c == nil || !c.isSupported() || c.callHost == nil {
		return false, nil
	}
	type res struct {
		opened bool
		err    error
	}
	ch := make(chan res, 1)
	c.callHost("usageStats.openSettings", nil, 5*time.Second, func(raw []byte, err error) {
		if err != nil {
			ch <- res{err: err}
			return
		}
		var out struct {
			Opened bool `json:"opened"`
		}
		_ = json.Unmarshal(raw, &out)
		ch <- res{opened: out.Opened}
	})
	select {
	case r := <-ch:
		return r.opened, r.err
	case <-time.After(5 * time.Second):
		return false, fmt.Errorf("usageStats.openSettings timed out")
	}
}

func (c *mobileVideoWatchController) CapabilitySnapshot() *host.VideoWatchCap {
	st := c.buildStatusFromCache()
	cfg := c.currentConfig()
	return &host.VideoWatchCap{
		Enabled:           cfg.Enabled,
		Supported:         st.Supported,
		Permission:        st.Permission,
		Running:           st.Running,
		Thresholds:        st.Thresholds,
		Packages:          append([]string(nil), cfg.Packages...),
		CurrentPackage:    st.CurrentPackage,
		CurrentAppName:    st.CurrentAppName,
		IsVideoApp:        st.IsVideoApp,
		ContinuousSeconds: st.ContinuousSeconds,
		TodayVideoSeconds: st.TodayVideoSeconds,
		TodayPerApp:       st.TodayPerApp,
		LastAlertText:     st.LastAlertText,
		LastAlertAt:       st.LastAlertAt,
	}
}

// Called under c.mu. Never copy the package, app name, page or thresholds.
// Only count observed deltas within the current lease, never the pre-lease
// portion of the OS daily total. Revoke stale work before showing a card.
func (c *mobileVideoWatchController) countVideoLocked(snap platform.UsageStatsSnapshot) {
	if c.profiles == nil || c.videoOwner == nil {
		return
	}
	s := c.videoOwner
	lease := c.videoLease
	allowed := s == c.profiles.current.Load() && c.nowFn().Before(c.leaseUntil) && snap.Enabled && snap.Permission == "granted" && snap.PermissionGranted
	if !allowed {
		c.videoElapsed = 0
		c.videoAllowed = false
		c.videoOwner = nil
		go func() {
			c.videoQueue.Lock()
			defer c.videoQueue.Unlock()
			c.profiles.record(s, companion.Event{Kind: "revokeVideo", ActivityID: lease})
		}()
		return
	}
	seconds := snap.TodayVideoSeconds
	if !c.videoAllowed || seconds < c.videoElapsed {
		c.videoElapsed = seconds
		c.videoAllowed = true
		return
	}
	delta := seconds - c.videoElapsed
	if delta < 60 {
		return
	}
	c.videoElapsed = seconds
	at := c.nowFn().UnixMilli()
	go func() {
		c.videoQueue.Lock()
		defer c.videoQueue.Unlock()
		c.mu.Lock()
		valid := c.videoAllowed && c.videoLease == lease && c.videoOwner == s && c.nowFn().Before(c.leaseUntil)
		c.mu.Unlock()
		if valid {
			c.profiles.record(s, companion.Event{EventID: uuid.NewString(), ActivityID: lease + uuid.NewString(), Kind: "video", Source: "video", Zone: "Local", At: at, Result: int(delta)})
		}
	}()
}

func (c *mobileVideoWatchController) authorizedVideo(s *profileSession) string {
	if c == nil {
		return ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.videoOwner == s && c.videoAllowed && c.nowFn().Before(c.leaseUntil) {
		return c.videoLease
	}
	return ""
}
