package main

import (
	"time"

	"github.com/ai-poet/amadeus-system-new/core/host"
)

// A1「说还是不说」——主动陪伴前置判断（纯本地规则，零模型调用，零外发）。
//
// 时区约定：默认采用 UTC+8 本地时间（中国标准时间）判定 22:00–08:00 静默窗口与跨天日界；
// 若调用方显式提供 Location（如账本内按设备当前时区/多时区测试），则尊重该时区。
var attentionDefaultZone = time.FixedZone("UTC+8", 8*3600)

const (
	attentionQuietStartHour = 22
	attentionQuietEndHour   = 8
	attentionRecentChatGap  = 20 * time.Minute
	attentionProactiveGap   = 4 * time.Hour
	attentionMaxPerDay      = 2
	attentionDeepFocusMin   = 50
)

// attentionInput 描述评估“此刻合不合适开口”所需的全部本地上下文信号。
type attentionInput struct {
	Now                     time.Time
	Location                *time.Location // 可选：为空时默认使用 UTC+8 本地时间判断 22:00–08:00
	Mode                    string         // "quiet" | "normal" | "active"
	Meeting                 bool
	InCall                  bool
	Recording               bool
	Focus                   bool
	FocusMinutes            int
	LastChatAt              time.Time
	LastProactiveAt         time.Time
	LastProactiveUnanswered bool
	TodayProactive          int
	IdleMinutes             int
	UserBusyHint            bool
}

// attentionDecision 表示本次主动判断的结论。
// 任何情况下 Allow=false 时，Kind 必须为 "none" 且 Reason 必须为空，不产生任何文案。
type attentionDecision struct {
	Allow      bool
	Reason     string        // 由头（人类可读中文；不涉隐私推断）
	Kind       string        // "focus_care" | "return_greeting" | "evening_check" | "none"
	DeferUntil time.Duration // 建议下次重新评估的等待时长
}

// attentionContext 是宿主实时状态提供给账本的本地忙闲快照。
type attentionContext struct {
	InCall       bool
	Recording    bool
	Focus        bool
	FocusMinutes int
	LastChatAt   time.Time
	IdleMinutes  int
	UserBusyHint bool
}

func attentionLocation(in attentionInput) *time.Location {
	if in.Location != nil {
		return in.Location
	}
	return attentionDefaultZone
}

// durationUntilNextMorning 计算距离下一个 08:00（按 loc 本地时间）的时长。
func durationUntilNextMorning(localNow time.Time, nextCalendarDay bool) time.Duration {
	y, m, d := localNow.Date()
	loc := localNow.Location()
	target := time.Date(y, m, d, attentionQuietEndHour, 0, 0, 0, loc)
	if nextCalendarDay || !target.After(localNow) {
		target = time.Date(y, m, d+1, attentionQuietEndHour, 0, 0, 0, loc)
	}
	if d := target.Sub(localNow); d > 0 {
		return d
	}
	return time.Hour
}

// evaluateAttention 根据本地规则决定此刻是否适合主动陪伴开口。
// 绝不外发、不调用模型、不做隐私情绪推断；不合适时安静结束（Allow=false, Kind="none", Reason=""）。
func evaluateAttention(in attentionInput) attentionDecision {
	// 1. 安静档或未知档位一律不开腔。
	if in.Mode != "normal" && in.Mode != "active" {
		return attentionDecision{Allow: false, Kind: "none"}
	}

	// 2. 按 UTC+8（或指定时区）本地时间判断 22:00–08:00 静默窗口与跨天边界。
	loc := attentionLocation(in)
	localNow := in.Now.In(loc)
	hour := localNow.Hour()
	if hour >= attentionQuietStartHour || hour < attentionQuietEndHour {
		return attentionDecision{
			Allow:      false,
			Kind:       "none",
			DeferUntil: durationUntilNextMorning(localNow, hour >= attentionQuietStartHour),
		}
	}

	// 3. 通话、会议、录音中绝对不打断。
	if in.InCall || in.Meeting || in.Recording {
		return attentionDecision{Allow: false, Kind: "none", DeferUntil: 30 * time.Minute}
	}

	// 4. 上一次主动未被回应时暂停，不再追问。
	if in.LastProactiveUnanswered {
		return attentionDecision{Allow: false, Kind: "none", DeferUntil: 24 * time.Hour}
	}

	// 5. 当天主动次数已达上限（≥2 次）则延后到次日早晨。
	if in.TodayProactive >= attentionMaxPerDay {
		return attentionDecision{
			Allow:      false,
			Kind:       "none",
			DeferUntil: durationUntilNextMorning(localNow, true),
		}
	}

	// 6. 距离上次主动不足 4 小时（含时钟回拨）则延后至满 4 小时。
	if !in.LastProactiveAt.IsZero() {
		gap := in.Now.Sub(in.LastProactiveAt)
		if gap < attentionProactiveGap {
			deferDur := attentionProactiveGap - gap
			if gap < 0 || deferDur > attentionProactiveGap {
				deferDur = attentionProactiveGap
			}
			return attentionDecision{Allow: false, Kind: "none", DeferUntil: deferDur}
		}
	}

	// 7. 刚聊完不足 20 分钟（含时钟回拨）则不紧接着再主动打扰。
	if !in.LastChatAt.IsZero() {
		gap := in.Now.Sub(in.LastChatAt)
		if gap < attentionRecentChatGap {
			deferDur := attentionRecentChatGap - gap
			if gap < 0 || deferDur > attentionRecentChatGap {
				deferDur = attentionRecentChatGap
			}
			return attentionDecision{Allow: false, Kind: "none", DeferUntil: deferDur}
		}
	}

	// 8. 深度专注 ≥50 分钟且当前空闲（不处于忙碌操作中）时，允许一次护眼/喝水轻关心；
	// 其余专注时段一律保持安静。
	if in.Focus {
		if in.FocusMinutes >= attentionDeepFocusMin && in.IdleMinutes >= 1 && !in.UserBusyHint {
			return attentionDecision{
				Allow:  true,
				Kind:   "focus_care",
				Reason: "你已经盯了很久了，喝口水？",
			}
		}
		return attentionDecision{Allow: false, Kind: "none", DeferUntil: 15 * time.Minute}
	}

	// 9. 非专注状态下若外部忙闲提示显示正忙（如全屏活跃或刚操作键鼠），延后不打扰。
	if in.UserBusyHint {
		return attentionDecision{Allow: false, Kind: "none", DeferUntil: 20 * time.Minute}
	}

	// 10. 满足全部时机与额度条件：生成具体、可解释、不涉隐私推断的由头。
	if in.FocusMinutes >= attentionDeepFocusMin {
		return attentionDecision{
			Allow:  true,
			Kind:   "focus_care",
			Reason: "你已经盯了很久了，喝口水？",
		}
	}
	if in.FocusMinutes >= 20 {
		return attentionDecision{
			Allow:  true,
			Kind:   "return_greeting",
			Reason: "刚结束一段专注，正好可以歇口气聊两句。",
		}
	}
	if hour >= 18 && hour < attentionQuietStartHour {
		return attentionDecision{
			Allow:  true,
			Kind:   "evening_check",
			Reason: "到傍晚了，今天过得怎么样？",
		}
	}
	if in.IdleMinutes >= 10 {
		return attentionDecision{
			Allow:  true,
			Kind:   "return_greeting",
			Reason: "来打个招呼，现在方便吗？",
		}
	}
	if hour >= attentionQuietEndHour && hour < 12 {
		return attentionDecision{
			Allow:  true,
			Kind:   "return_greeting",
			Reason: "早上好，新的一天开始，想问问今天的安排。",
		}
	}
	if hour >= 12 && hour < 14 {
		return attentionDecision{
			Allow:  true,
			Kind:   "return_greeting",
			Reason: "到午休时段了，记得好好吃顿饭再继续。",
		}
	}
	return attentionDecision{
		Allow:  true,
		Kind:   "return_greeting",
		Reason: "下午好，现在方便聊两句吗？",
	}
}

// mapForegroundToAttentionHint 将 2-2 看屏轻量版单次读数映射为 A1 的忙闲提示与空闲分钟数。
// 仅用于单次调用，不常驻、不持久化、不做任何应用内容猜测。
func mapForegroundToAttentionHint(fs *host.ForegroundStatus) (userBusyHint bool, idleMinutes int) {
	if fs == nil || !fs.Available {
		return false, 0
	}
	if fs.IdleSeconds != nil && *fs.IdleSeconds >= 0 {
		idleMinutes = int(*fs.IdleSeconds / 60)
	}
	// 全屏且近期活跃（空闲不足 3 分钟），或 30 秒内有操作视为正忙。
	if fs.FullScreen && idleMinutes < 3 {
		return true, idleMinutes
	}
	if fs.IdleSeconds != nil && *fs.IdleSeconds >= 0 && *fs.IdleSeconds < 30 {
		return true, idleMinutes
	}
	return false, idleMinutes
}

// applyForegroundHint 在单次评估时将 2-2 轻量看屏读数并入 attentionInput（不改变原结构，不常驻）。
func applyForegroundHint(base attentionInput, fs *host.ForegroundStatus) attentionInput {
	busy, idleMin := mapForegroundToAttentionHint(fs)
	if busy {
		base.UserBusyHint = true
	}
	if idleMin > base.IdleMinutes {
		base.IdleMinutes = idleMin
	}
	return base
}
