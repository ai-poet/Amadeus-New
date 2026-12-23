package session

import (
	"container/list"
	"fmt"
	"strings"
	"time"

	"github.com/6tail/lunar-go/calendar"
)

const (
	timeContextHeader = "以下是当前的时间与环境信息（system 级，并非用户发言）："

	nextFestivalLookaheadDays = 60
)

var beijingLocation = time.FixedZone("CST", 8*3600)

func chineseWeekday(day time.Weekday) string {
	switch day {
	case time.Monday:
		return "星期一"
	case time.Tuesday:
		return "星期二"
	case time.Wednesday:
		return "星期三"
	case time.Thursday:
		return "星期四"
	case time.Friday:
		return "星期五"
	case time.Saturday:
		return "星期六"
	default:
		return "星期日"
	}
}

func appendUniqueListValues(dst []string, seen map[string]struct{}, values *list.List) []string {
	if values == nil {
		return dst
	}
	for item := values.Front(); item != nil; item = item.Next() {
		v := strings.TrimSpace(fmt.Sprint(item.Value))
		if v == "" {
			continue
		}
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		dst = append(dst, v)
	}
	return dst
}

func collectDayFestivals(solar *calendar.Solar, lunar *calendar.Lunar) []string {
	seen := make(map[string]struct{}, 4)
	var out []string
	if solar != nil {
		out = appendUniqueListValues(out, seen, solar.GetFestivals())
	}
	if lunar != nil {
		out = appendUniqueListValues(out, seen, lunar.GetFestivals())
	}
	return out
}

func formatTodayFestivalLine(festivals []string, jieQi string) string {
	jieQi = strings.TrimSpace(jieQi)
	switch {
	case len(festivals) > 0 && jieQi != "":
		return fmt.Sprintf("今天是节日：%s；节气：%s。", strings.Join(festivals, "、"), jieQi)
	case len(festivals) > 0:
		return fmt.Sprintf("今天是节日：%s。", strings.Join(festivals, "、"))
	case jieQi != "":
		return fmt.Sprintf("今天是节气：%s。", jieQi)
	default:
		return "今天没有节日或节气。"
	}
}

func findNextFestivalLine(todayMidnight time.Time) string {
	for offset := 1; offset <= nextFestivalLookaheadDays; offset++ {
		day := todayMidnight.AddDate(0, 0, offset)
		solar := calendar.NewSolarFromDate(day)
		lunar := solar.GetLunar()
		hits := collectDayFestivals(solar, lunar)
		if jq := strings.TrimSpace(lunar.GetJieQi()); jq != "" {
			duplicate := false
			for _, existing := range hits {
				if existing == jq {
					duplicate = true
					break
				}
			}
			if !duplicate {
				hits = append(hits, jq)
			}
		}
		if len(hits) > 0 {
			return fmt.Sprintf("下一个节日：%s（%s，还有 %d 天）。", strings.Join(hits, "、"), day.Format("2006-01-02"), offset)
		}
	}
	return ""
}

// CurrentTimePrompt 生成注入系统提示词的当前北京时间、农历、节日与节气段。
func CurrentTimePrompt(now time.Time) string {
	now = now.In(beijingLocation)
	todayMidnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, beijingLocation)

	solar := calendar.NewSolarFromDate(now)
	lunar := solar.GetLunar()

	festivals := collectDayFestivals(solar, lunar)
	todayJieQi := strings.TrimSpace(lunar.GetJieQi())

	lines := make([]string, 0, 6)
	lines = append(lines,
		timeContextHeader,
		fmt.Sprintf("当前时间：%s %s %s（北京时间 UTC+8）。", now.Format("2006-01-02"), now.Format("15:04"), chineseWeekday(now.Weekday())),
		formatTodayFestivalLine(festivals, todayJieQi),
		fmt.Sprintf("农历：%s年%s月%s。", lunar.GetYearInChinese(), lunar.GetMonthInChinese(), lunar.GetDayInChinese()),
	)

	if next := lunar.GetNextJieQi(); next != nil && next.GetSolar() != nil {
		nextName := strings.TrimSpace(next.GetName())
		nextSolar := next.GetSolar()
		nextYmd := nextSolar.ToYmd()
		if nextName != "" && nextYmd != "" {
			nextDate := time.Date(nextSolar.GetYear(), time.Month(nextSolar.GetMonth()), nextSolar.GetDay(), 0, 0, 0, 0, beijingLocation)
			days := int(nextDate.Sub(todayMidnight) / (24 * time.Hour))
			if days == 0 {
				lines = append(lines, fmt.Sprintf("下一个节气：%s（%s，就是今天）。", nextName, nextYmd))
			} else if days > 0 {
				lines = append(lines, fmt.Sprintf("下一个节气：%s（%s，还有 %d 天）。", nextName, nextYmd, days))
			}
		}
	}

	if nextFestival := findNextFestivalLine(todayMidnight); nextFestival != "" {
		lines = append(lines, nextFestival)
	}

	return strings.Join(lines, "\n")
}

// CurrentContextPrompt 将当前时间段与可选天气行组装为同一段系统上下文提示词。
func CurrentContextPrompt(now time.Time, weatherLine string) string {
	timePrompt := CurrentTimePrompt(now)
	weather := strings.TrimSpace(weatherLine)
	if weather == "" {
		return timePrompt
	}
	if timePrompt == "" {
		return timeContextHeader + "\n" + weather
	}
	return timePrompt + "\n" + weather
}

// parseWeatherToolResult 解析 utility-tools get_weather 工具返回的 JSON，提取城市与当日天气。
