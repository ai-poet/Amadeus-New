package main

import (
	"fmt"
	"io/fs"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/widget"

	"github.com/ai-poet/amadeus-system-new/core/diag"
	"github.com/ai-poet/amadeus-system-new/core/host"
)

const (
	amadeusWidgetKind     = "companion"
	amadeusWidgetDeepLink = "amadeus://chat"
	widgetDebounceWindow  = 1200 * time.Millisecond
)

type widgetSlotContent struct {
	Badge      string
	Quote      string
	Expression string
}

func widgetSlotDefaults(slot petBubbleSlot) widgetSlotContent {
	switch slot {
	case petSlotMorning:
		return widgetSlotContent{
			Badge:      "早安",
			Quote:      "早安。今天实验计划排好了吗？先喝杯水再开始吧。",
			Expression: "happy",
		}
	case petSlotNoon:
		return widgetSlotContent{
			Badge:      "午安",
			Quote:      "到午休时间了，别拿咖啡当午饭，去吃点正经东西。",
			Expression: "normal",
		}
	case petSlotLate:
		return widgetSlotContent{
			Badge:      "深夜",
			Quote:      "都这么晚了还不睡？熬夜会让海马体记忆巩固效率大跌的。",
			Expression: "shy",
		}
	default:
		return widgetSlotContent{
			Badge:      "在线",
			Quote:      "实验进展顺利吗？卡壳的话，直接点我聊聊也行。",
			Expression: "normal",
		}
	}
}

func widgetFocusTexts(snap StageSnapshot) (badgeOverride, compactMetric, footer string) {
	mins := snap.FocusMinutes
	sessions := snap.FocusSessions
	phase := strings.ToLower(strings.TrimSpace(snap.FocusPhase))
	if snap.Focus || phase == "focus" {
		if mins > 0 {
			if sessions > 0 {
				return "专注中", fmt.Sprintf("专注 %dm", mins), fmt.Sprintf("专注陪读中 · 今日 %d 分钟（%d 轮）", mins, sessions)
			}
			return "专注中", fmt.Sprintf("专注 %dm", mins), fmt.Sprintf("专注陪读中 · 今日 %d 分钟", mins)
		}
		return "专注中", "专注中", "专注陪读中 · 免打扰已开启"
	}
	if phase == "break" {
		if mins > 0 {
			return "休息中", fmt.Sprintf("已专注 %dm", mins), fmt.Sprintf("休息片刻 · 今日专注 %d 分钟", mins)
		}
		return "休息中", "休息中", "休息片刻 · 起来喝口水吧"
	}
	if mins > 0 {
		if sessions > 0 {
			return "", fmt.Sprintf("今日 %dm", mins), fmt.Sprintf("今日专注 %d 分钟 · 完成 %d 轮", mins, sessions)
		}
		return "", fmt.Sprintf("今日 %dm", mins), fmt.Sprintf("今日已专注 %d 分钟", mins)
	}
	return "", "待命中", "点击进入对话 · Amadeus"
}

func truncateRunes(s string, max int) string {
	s = strings.TrimSpace(s)
	if max <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max-1]) + "…"
}

func widgetEffectiveExpression(snap StageSnapshot, slot petBubbleSlot) string {
	if snap.Focus || strings.EqualFold(snap.FocusPhase, "focus") {
		return "normal"
	}
	expr := strings.TrimSpace(snap.Expression)
	if expr != "" && !strings.EqualFold(expr, "neutral") && !strings.EqualFold(expr, "normal") {
		return expr
	}
	return widgetSlotDefaults(slot).Expression
}

// 今日卡只接收固定本地模板。不依赖敏感词黑名单来判断任意文本是否安全。
var widgetFocusSummary = regexp.MustCompile(`^我今天陪你稳稳专注了 [1-9][0-9]{0,2} 分钟，真不错。$`)

func sanitizeWidgetDailySummary(raw string) string {
	switch raw {
	case "今天有一篇本机日记。", "我今天陪你听完了一段歌。":
		return raw
	}
	if widgetFocusSummary.MatchString(raw) {
		return raw
	}
	return ""
}

func (s StageSnapshot) validDailySummary(now time.Time) bool {
	return s.Subject != "" &&
		s.DailySummarySubject == s.Subject &&
		s.DailySummary != "" &&
		s.DailySummaryExpires > now.UnixMilli()
}

func (s StageSnapshot) validTodoCount(now time.Time) bool {
	return s.Subject != "" &&
		s.DailySummarySubject == s.Subject &&
		s.TodoCount > 0 &&
		s.DailySummaryExpires > now.UnixMilli()
}

// widgetTodaySummary 生成 A8 手机今日状态卡的「今日一句」最小摘要（日记一句 / 当前状态 / 待办计数）。
func widgetTodaySummary(snap StageSnapshot, slot petBubbleSlot, now time.Time) string {
	if snap.Focus || strings.EqualFold(snap.FocusPhase, "focus") {
		return "我会安静在旁边陪你的，专心推进手头的实验吧。"
	}
	if snap.validDailySummary(now) {
		return sanitizeWidgetDailySummary(snap.DailySummary)
	}
	if snap.validTodoCount(now) {
		return fmt.Sprintf("今日小本本还有 %d 件待办。", snap.TodoCount)
	}
	return widgetSlotDefaults(slot).Quote
}

func widgetEffectiveQuote(snap StageSnapshot, slot petBubbleSlot, now time.Time) string {
	// 保留原有 D15 投影，今日状态卡有独立优先级，绝不把聊天文本当作摘要。
	if !snap.TodayCard && !snap.validDailySummary(now) && !snap.validTodoCount(now) && !snap.Focus &&
		!strings.EqualFold(snap.FocusPhase, "focus") && snap.validQuote(now) {
		return truncateRunes(snap.Quote.Text, 40)
	}
	return widgetTodaySummary(snap, slot, now)
}

func buildWidgetPhonePortrait(sprites *petSpriteLibrary, skin, expr, scenePlace, sceneTime string, frameW, frameH core.Points) widget.View {
	if skin != "christmas" {
		skin = "default"
	}
	if scenePlace == "" {
		scenePlace = "desk"
	}
	if sceneTime == "" {
		sceneTime = "noon"
	}

	// Screen cutout inside the 300x520 Steins;Gate red phone frame.
	scrW := frameW * petPhoneScreenW / petPhoneWidth
	scrH := frameH * petPhoneScreenH / petPhoneHeight
	scrR := frameW * petPhoneScreenRadius / petPhoneWidth

	screenLayers := []widget.View{
		widget.Rectangle{
			Fill:  widget.RGB(0x161221),
			Style: widget.Style{Width: scrW, Height: scrH, CornerRadius: scrR},
		},
	}

	if sprites != nil {
		if bg := sprites.SameSkinBackground(skin, scenePlace, sceneTime); len(bg.Data) > 0 {
			screenLayers = append(screenLayers, widget.Image{
				Data:  bg.Data,
				Cover: true,
				Style: widget.Style{Width: scrW, Height: scrH, CornerRadius: scrR},
			})
		}
		fr := sprites.ResolveFrame(skin, expr, false, 0)
		hasSprite := false
		for _, layer := range []core.ImageSource{fr.Underlay, fr.Body, fr.Head, fr.Mouth} {
			if len(layer.Data) > 0 {
				hasSprite = true
				screenLayers = append(screenLayers, widget.Image{
					Data:  layer.Data,
					Style: widget.Style{Width: scrW, Height: scrW},
				})
			}
		}
		if !hasSprite {
			screenLayers = append(screenLayers, widget.Text{
				Content: "A",
				Style: widget.Style{
					FontSize:   20,
					FontWeight: core.FontWeightBold,
					Color:      widget.RGB(0xFFD700),
				},
			})
		}
	} else {
		screenLayers = append(screenLayers, widget.Text{
			Content: "A",
			Style: widget.Style{
				FontSize:   20,
				FontWeight: core.FontWeightBold,
				Color:      widget.RGB(0xFFD700),
			},
		})
	}

	children := []widget.View{
		widget.Stack{
			Style: widget.Style{
				Width:        scrW,
				Height:       scrH,
				CornerRadius: scrR,
				AlignItems:   widget.AlignCenter,
				Justify:      widget.AlignEnd,
			},
			Children: screenLayers,
		},
	}

	if len(petPhoneFramePNG) > 0 {
		children = append(children, widget.Image{
			Data:  petPhoneFramePNG,
			Style: widget.Style{Width: frameW, Height: frameH},
		})
	}

	return widget.Stack{
		Style: widget.Style{
			Width:      frameW,
			Height:     frameH,
			AlignItems: widget.AlignCenter,
		},
		Children: children,
	}
}

// buildCompanionWidgetEntry constructs one timeline Entry covering both
// 2x2 (Small) and 4x2 (Medium) Home Screen widget families.
func buildCompanionWidgetEntry(sprites *petSpriteLibrary, snap StageSnapshot, at time.Time) widget.Entry {
	slot := petBubbleSlotAt(at)
	defaults := widgetSlotDefaults(slot)
	focusBadge, compactMetric, footer := widgetFocusTexts(snap)
	badge := defaults.Badge
	if snap.CompanionStep != "" {
		badge = snap.CompanionStep
	}
	badgeColor := widget.RGB(0xFFD700)
	if focusBadge != "" {
		badge = focusBadge
		if focusBadge == "专注中" {
			badgeColor = widget.RGB(0x03D5B7)
		}
	}

	expr := widgetEffectiveExpression(snap, slot)
	quote := widgetEffectiveQuote(snap, slot, at)
	if snap.validTodoCount(at) && !snap.Focus && !strings.EqualFold(snap.FocusPhase, "focus") {
		if footer == "点击进入对话 · Amadeus" {
			footer = fmt.Sprintf("今日待办 %d 项 · 点击进入对话", snap.TodoCount)
		} else {
			footer = fmt.Sprintf("%s · 待办 %d 项", footer, snap.TodoCount)
		}
	}

	skin := snap.Skin
	if skin != "christmas" {
		skin = "default"
	}
	place := snap.ScenePlace
	if place == "" {
		place = "desk"
	}
	sceneTime := snap.SceneTime
	if sceneTime == "" {
		if slot == petSlotLate || at.Hour() >= 19 || at.Hour() < 6 {
			sceneTime = "night"
		} else {
			sceneTime = "noon"
		}
	}

	smallPortrait := buildWidgetPhonePortrait(sprites, skin, expr, place, sceneTime, 48, 83)
	mediumPortrait := buildWidgetPhonePortrait(sprites, skin, expr, place, sceneTime, 66, 114)

	smallView := widget.Column{
		Style: widget.Style{
			FillWidth:  true,
			FillHeight: true,
			AlignItems: widget.AlignStart,
			Justify:    widget.AlignCenter,
			Gap:        5,
		},
		Children: []widget.View{
			widget.Row{
				Style: widget.Style{
					FillWidth:  true,
					AlignItems: widget.AlignCenter,
					Gap:        7,
				},
				Children: []widget.View{
					smallPortrait,
					widget.Column{
						Style: widget.Style{
							FillWidth:  true,
							AlignItems: widget.AlignStart,
							Gap:        3,
						},
						Children: []widget.View{
							widget.Text{
								Content: "AMADEUS",
								Style: widget.Style{
									FontSize:   9,
									FontWeight: core.FontWeightBold,
									FontDesign: widget.Monospaced,
									Color:      widget.RGB(0xFFD700),
									MaxLines:   1,
								},
							},
							widget.Text{
								Content: badge,
								Style: widget.Style{
									FontSize:     10,
									FontWeight:   core.FontWeightSemibold,
									Color:        badgeColor,
									Background:   widget.RGBA(0xFFD700, 0.14),
									CornerRadius: 5,
									Padding:      core.Symmetric(2, 5),
									MaxLines:     1,
								},
							},
							widget.Text{
								Content: compactMetric,
								Style: widget.Style{
									FontSize: 10,
									Color:    widget.RGB(0xC9C2D4),
									MaxLines: 1,
									MinScale: 0.85,
								},
							},
						},
					},
				},
			},
			widget.Text{
				Content: quote,
				Style: widget.Style{
					FillWidth: true,
					FontSize:  10,
					Color:     widget.RGB(0xF6F0E2),
					MaxLines:  2,
					MinScale:  0.85,
				},
			},
		},
	}

	mediumView := widget.Row{
		Style: widget.Style{
			FillWidth:  true,
			FillHeight: true,
			AlignItems: widget.AlignCenter,
			Gap:        10,
		},
		Children: []widget.View{
			mediumPortrait,
			widget.Column{
				Style: widget.Style{
					FillWidth:  true,
					FillHeight: true,
					AlignItems: widget.AlignStart,
					Justify:    widget.AlignCenter,
					Gap:        5,
				},
				Children: []widget.View{
					widget.Row{
						Style: widget.Style{
							FillWidth:  true,
							AlignItems: widget.AlignCenter,
							Gap:        6,
						},
						Children: []widget.View{
							widget.Text{
								Content: "AMADEUS · 红莉栖",
								Style: widget.Style{
									FontSize:   11,
									FontWeight: core.FontWeightBold,
									Color:      widget.RGB(0xFFD700),
									MaxLines:   1,
								},
							},
							widget.Spacer{},
							widget.Text{
								Content: badge,
								Style: widget.Style{
									FontSize:     10,
									FontWeight:   core.FontWeightSemibold,
									Color:        badgeColor,
									Background:   widget.RGBA(0xFFD700, 0.14),
									CornerRadius: 6,
									Padding:      core.Symmetric(2, 6),
									MaxLines:     1,
								},
							},
						},
					},
					widget.Text{
						Content: quote,
						Style: widget.Style{
							FillWidth: true,
							FontSize:  12,
							Color:     widget.RGB(0xF6F0E2),
							MaxLines:  3,
							MinScale:  0.85,
						},
					},
					widget.Divider{
						Style: widget.Style{
							Color: widget.RGBA(0xFFD700, 0.35),
						},
					},
					widget.Text{
						Content: footer,
						Style: widget.Style{
							FillWidth: true,
							FontSize:  10,
							Color:     widget.RGB(0xC9C2D4),
							MaxLines:  1,
							MinScale:  0.85,
						},
					},
				},
			},
		},
	}

	return widget.Entry{
		Date:       at,
		View:       smallView,
		Background: widget.Rectangle{Fill: widget.RGB(0x0E0B14)},
		Families: map[widget.Family]widget.View{
			widget.Small:  smallView,
			widget.Medium: mediumView,
		},
		URL: amadeusWidgetDeepLink,
	}
}

// buildCompanionWidgetTimeline produces the immediate live entry followed by
// upcoming time-of-day boundary entries so Android AppWidgets automatically
// advance morning/noon/day/late greetings even after the app process exits.
func buildCompanionWidgetTimeline(sprites *petSpriteLibrary, snap StageSnapshot, now time.Time) []widget.Entry {
	entries := []widget.Entry{
		buildCompanionWidgetEntry(sprites, snap, now),
	}

	// Future boundaries covering every slot transition & midnight focus reset within 24h:
	//   00:00 (midnight focus reset), 02:00 (late->day), 07:00 (day->morning),
	//   09:00 (morning->day), 12:00 (day->noon), 13:00 (noon->day), 23:00 (day->late).
	loc := now.Location()
	y, m, d := now.Date()
	boundaryHours := []int{0, 2, 7, 9, 12, 13, 23}
	var upcoming []time.Time
	if snap.validQuote(now) {
		upcoming = append(upcoming, time.UnixMilli(snap.Quote.ExpiresAt).In(loc))
	}
	if snap.validDailySummary(now) || snap.validTodoCount(now) {
		if exp := time.UnixMilli(snap.DailySummaryExpires).In(loc); exp.After(now) && exp.Sub(now) <= 24*time.Hour {
			upcoming = append(upcoming, exp)
		}
	}
	for dayOff := 0; dayOff <= 1; dayOff++ {
		for _, h := range boundaryHours {
			cand := time.Date(y, m, d+dayOff, h, 0, 0, 0, loc)
			if cand.After(now.Add(2*time.Minute)) && cand.Sub(now) <= 24*time.Hour {
				upcoming = append(upcoming, cand)
			}
		}
	}
	// Schedule explicit expiry entries for active transient reminder (30m) and subtitle (20m)
	// so stale lines revert cleanly to the ambient slot quote even while the app is closed.
	if strings.TrimSpace(snap.ReminderText) != "" && !snap.ReminderAt.IsZero() {
		if exp := snap.ReminderAt.Add(30 * time.Minute); exp.After(now.Add(time.Minute)) && exp.Sub(now) <= 24*time.Hour {
			upcoming = append(upcoming, exp)
		}
	}
	if strings.TrimSpace(snap.Subtitle) != "" && !snap.SubtitleAt.IsZero() {
		if exp := snap.SubtitleAt.Add(20 * time.Minute); exp.After(now.Add(time.Minute)) && exp.Sub(now) <= 24*time.Hour {
			upcoming = append(upcoming, exp)
		}
	}
	sort.Slice(upcoming, func(i, j int) bool { return upcoming[i].Before(upcoming[j]) })

	// Keep exact expiry boundaries, even within one minute of another entry.
	deduped := make([]time.Time, 0, len(upcoming))
	for _, ts := range upcoming {
		if len(deduped) > 0 && ts.Equal(deduped[len(deduped)-1]) {
			continue
		}
		deduped = append(deduped, ts)
	}

	// Future ambient entries keep skin & today's focus counts while clearing transient
	// subtitles/focus-active flags so stale dialogue doesn't stick for hours.
	ambient := StageSnapshot{
		Subject: snap.Subject, DailySummarySubject: snap.DailySummarySubject,
		DailySummary: snap.DailySummary, TodoCount: snap.TodoCount, DailySummaryExpires: snap.DailySummaryExpires,
		Skin:          snap.Skin,
		ScenePlace:    snap.ScenePlace,
		FocusMinutes:  snap.FocusMinutes,
		FocusSessions: snap.FocusSessions,
	}
	for _, ts := range deduped {
		if ts.Year() != now.Year() || ts.YearDay() != now.YearDay() {
			ambient.FocusMinutes = 0
			ambient.FocusSessions = 0
		}
		entries = append(entries, buildCompanionWidgetEntry(sprites, ambient, ts))
	}
	return entries
}

type widgetDigest struct {
	companionRevision uint64
	projection        QuoteProjection
	summaryExpires    int64
	dailySummary      string
	todoCount         int
	skin              string
	expr              string
	scenePlace        string
	sceneTime         string
	focus             bool
	focusMinutes      int
	focusSessions     int
	focusPhase        string
	subtitle          string
	reminder          string
}

func digestForWidget(snap StageSnapshot) widgetDigest {
	return widgetDigest{
		companionRevision: snap.CompanionRevision,
		projection:        snap.Quote,
		summaryExpires:    snap.DailySummaryExpires,
		dailySummary:      snap.DailySummary,
		todoCount:         snap.TodoCount,
		skin:              snap.Skin,
		expr:              snap.Expression,
		scenePlace:        snap.ScenePlace,
		sceneTime:         snap.SceneTime,
		focus:             snap.Focus,
		focusMinutes:      snap.FocusMinutes,
		focusSessions:     snap.FocusSessions,
		focusPhase:        snap.FocusPhase,
		subtitle:          snap.Subtitle,
		reminder:          snap.ReminderText,
	}
}

type mobileWidgetControllerOptions struct {
	Scope               *core.Scope
	WebFS               fs.FS
	Sprites             *petSpriteLibrary
	Hub                 *StageStateHub
	CanPinFn            func(kind string) bool
	CachedCanPinFn      func(kind string) bool
	CachedCanPinStateFn func(kind string) (canPin bool, known bool)
	PinFn               func(kind string) (host.WidgetPinResult, error)
	Now                 func() time.Time
	AvailableFn         func() bool
	UpdateFn            func(kind string, entries ...widget.Entry) error
}

// mobileWidgetController publishes StageStateHub snapshots into NSGo's
// cross-platform App Widget timeline (widget.Update).
type mobileWidgetController struct {
	sprites             *petSpriteLibrary
	hub                 *StageStateHub
	canPinFn            func(kind string) bool
	cachedCanPinFn      func(kind string) bool
	cachedCanPinStateFn func(kind string) (canPin bool, known bool)
	pinFn               func(kind string) (host.WidgetPinResult, error)
	nowFn               func() time.Time
	availableFn         func() bool
	updateFn            func(kind string, entries ...widget.Entry) error

	publishMu     sync.Mutex
	mu            sync.Mutex
	closed        bool
	lastDigest    widgetDigest
	hasDigest     bool
	lastUpdatedAt time.Time
	lastError     string
	debounceTimer *time.Timer
	retryDelay    time.Duration
	unsubHub      func()
}

func newMobileWidgetController(opts mobileWidgetControllerOptions) *mobileWidgetController {
	sprites := opts.Sprites
	if sprites == nil && opts.WebFS != nil {
		sprites = newPetSpriteLibrary(opts.WebFS)
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	availFn := opts.AvailableFn
	if availFn == nil {
		availFn = widget.Available
	}
	updateFn := opts.UpdateFn
	if updateFn == nil {
		updateFn = widget.Update
	}

	c := &mobileWidgetController{
		sprites:             sprites,
		hub:                 opts.Hub,
		canPinFn:            opts.CanPinFn,
		cachedCanPinFn:      opts.CachedCanPinFn,
		cachedCanPinStateFn: opts.CachedCanPinStateFn,
		pinFn:               opts.PinFn,
		nowFn:               nowFn,
		availableFn:         availFn,
		updateFn:            updateFn,
	}

	if opts.Hub != nil {
		c.unsubHub = opts.Hub.AddListener(func(snap StageSnapshot) {
			c.onStageChanged(snap)
		})
	}
	if opts.Scope != nil {
		opts.Scope.Cleanup(c.Close)
	}

	// Publish initial timeline asynchronously when widgets are available.
	if availFn() {
		go func() {
			_ = c.RefreshNow()
		}()
	}

	return c
}

func (c *mobileWidgetController) Close() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.closed = true
	if c.debounceTimer != nil {
		c.debounceTimer.Stop()
		c.debounceTimer = nil
	}
	unsub := c.unsubHub
	c.unsubHub = nil
	c.mu.Unlock()
	if unsub != nil {
		unsub()
	}
}

func (c *mobileWidgetController) onStageChanged(snap StageSnapshot) {
	if c == nil || !c.availableFn() {
		return
	}
	snap = widgetSnapshot(snap, c.nowFn())
	d := digestForWidget(snap)
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	if c.hasDigest && c.lastDigest == d {
		c.mu.Unlock()
		return
	}
	delay := widgetDebounceWindow
	if (snap.Quote.Kind == "clear" && c.lastDigest.projection.Text != "") ||
		(c.lastDigest.dailySummary != "" && snap.DailySummary == "") ||
		(c.lastDigest.todoCount > 0 && snap.TodoCount == 0) ||
		c.lastDigest.projection.Subject != snap.Subject {
		delay = 0
	}
	if c.debounceTimer != nil {
		c.debounceTimer.Reset(delay)
	} else {
		c.debounceTimer = time.AfterFunc(delay, func() {
			_ = c.RefreshNow()
		})
	}
	c.mu.Unlock()
}

// Raw stage fields are for the in-app pet only. Never pass them to
// a persistent OS timeline, even if an old page syncs after a switch.
func widgetSnapshot(s StageSnapshot, now time.Time) StageSnapshot {
	s.Subtitle, s.ReminderText = "", ""
	s.SubtitleAt, s.ReminderAt = time.Time{}, time.Time{}
	if !s.validQuote(now) {
		s.Quote.Text = ""
	}
	if s.TodayCard || s.validDailySummary(now) || s.validTodoCount(now) {
		s.Quote.Text = ""
	}
	if !s.validDailySummary(now) {
		s.DailySummary = ""
	}
	if !s.validTodoCount(now) {
		s.TodoCount = 0
	}
	return s
}

// RefreshNow immediately builds and publishes the widget timeline.
func (c *mobileWidgetController) RefreshNow() host.WidgetRefreshResult {
	if c == nil {
		return host.WidgetRefreshResult{OK: true, Updated: false, Kind: amadeusWidgetKind, Reason: "桌面小组件未初始化"}
	}
	if !c.availableFn() {
		return host.WidgetRefreshResult{
			OK:      true,
			Updated: false,
			Kind:    amadeusWidgetKind,
			Reason:  "当前安装包未启用桌面小组件（需使用含 widgets 声明的移动端包）",
		}
	}

	c.publishMu.Lock()
	defer c.publishMu.Unlock()
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	if closed {
		return host.WidgetRefreshResult{Kind: amadeusWidgetKind}
	}
	var snap StageSnapshot
	if c.hub != nil {
		snap = c.hub.Snapshot()
	}
	now := c.nowFn()
	snap = widgetSnapshot(snap, now)
	entries := buildCompanionWidgetTimeline(c.sprites, snap, now)
	err := c.updateFn(amadeusWidgetKind, entries...)

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return host.WidgetRefreshResult{Kind: amadeusWidgetKind}
	}
	if err != nil {
		if snap.Quote.Kind == "clear" || c.lastDigest.summaryExpires != 0 || snap.DailySummaryExpires != 0 {
			if c.debounceTimer != nil {
				c.debounceTimer.Stop()
			}
			c.retryDelay = min(time.Minute, max(widgetDebounceWindow, c.retryDelay*2))
			c.debounceTimer = time.AfterFunc(c.retryDelay, func() { _ = c.RefreshNow() })
		}
		c.lastError = err.Error()
		c.mu.Unlock()
		diag.Warn("widget", "update_failed")
		return host.WidgetRefreshResult{
			OK:      false,
			Updated: false,
			Kind:    amadeusWidgetKind,
			Reason:  err.Error(),
		}
	}
	if c.hub == nil || digestForWidget(widgetSnapshot(c.hub.Snapshot(), c.nowFn())) == digestForWidget(snap) {
		if c.debounceTimer != nil {
			c.debounceTimer.Stop()
			c.debounceTimer = nil
		}
		c.retryDelay = 0
		c.lastDigest = digestForWidget(snap)
		c.hasDigest = true
		c.lastUpdatedAt = now
		c.lastError = ""
	} else {
		c.hasDigest = false
		if !c.closed {
			go c.RefreshNow()
		}
		c.mu.Unlock()
		return host.WidgetRefreshResult{OK: true, Updated: false, Kind: amadeusWidgetKind}
	}
	c.mu.Unlock()
	return host.WidgetRefreshResult{
		OK:      true,
		Updated: true,
		Kind:    amadeusWidgetKind,
	}
}

func (c *mobileWidgetController) Status() host.WidgetStatusResult {
	if c == nil {
		return host.WidgetStatusResult{Available: false, CanPin: false, Kind: amadeusWidgetKind}
	}
	avail := c.availableFn()
	canPin := false
	if c.canPinFn != nil {
		canPin = c.canPinFn(amadeusWidgetKind)
	}
	c.mu.Lock()
	updated := c.lastUpdatedAt
	lastErr := c.lastError
	c.mu.Unlock()

	res := host.WidgetStatusResult{
		Available: avail,
		CanPin:    canPin,
		Kind:      amadeusWidgetKind,
		Reason:    lastErr,
	}
	if !updated.IsZero() {
		res.LastUpdatedAt = updated.Format(time.RFC3339)
	}
	return res
}

func (c *mobileWidgetController) CapabilitySnapshot() *host.WidgetCap {
	if c == nil {
		return &host.WidgetCap{Available: false, CanPin: false, CanPinStatus: "unsupported", Kind: amadeusWidgetKind}
	}
	avail := c.availableFn()
	canPin := false
	canPinStatus := "unsupported"
	if c.cachedCanPinStateFn != nil {
		val, known := c.cachedCanPinStateFn(amadeusWidgetKind)
		canPin = val
		switch {
		case !known:
			canPinStatus = "unknown"
		case val:
			canPinStatus = "supported"
		default:
			canPinStatus = "unsupported"
		}
	} else if c.cachedCanPinFn != nil {
		canPin = c.cachedCanPinFn(amadeusWidgetKind)
		if canPin {
			canPinStatus = "supported"
		}
	} else if c.canPinFn != nil {
		canPin = c.canPinFn(amadeusWidgetKind)
		if canPin {
			canPinStatus = "supported"
		}
	}
	c.mu.Lock()
	updated := c.lastUpdatedAt
	lastErr := c.lastError
	c.mu.Unlock()
	capSnap := &host.WidgetCap{
		Available:    avail,
		CanPin:       canPin,
		CanPinStatus: canPinStatus,
		Kind:         amadeusWidgetKind,
		Reason:       lastErr,
	}
	if !updated.IsZero() {
		capSnap.LastUpdatedAt = updated.Format(time.RFC3339)
	}
	return capSnap
}

func (c *mobileWidgetController) Pin(kind string) (host.WidgetPinResult, error) {
	if strings.TrimSpace(kind) == "" {
		kind = amadeusWidgetKind
	}
	if c == nil || c.pinFn == nil {
		return host.WidgetPinResult{
			Supported: false,
			Requested: false,
			Kind:      kind,
			Reason:    "当前平台不支持一键添加桌面小组件，请在手机桌面长按空白处手动添加 Amadeus 小组件",
		}, nil
	}
	return c.pinFn(kind)
}
