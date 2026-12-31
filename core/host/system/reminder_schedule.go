package system

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

func withNextAt(r Reminder) Reminder {
	if r.Enabled {
		r.NextAt = r.At
	} else {
		r.NextAt = ""
	}
	return r
}

func sortReminders(list []Reminder) {
	sort.Slice(list, func(i, j int) bool {
		ti, ei := time.Parse(time.RFC3339, list[i].At)
		tj, ej := time.Parse(time.RFC3339, list[j].At)
		if ei == nil && ej == nil && !ti.Equal(tj) {
			return ti.Before(tj)
		}
		if list[i].At != list[j].At {
			return list[i].At < list[j].At
		}
		return list[i].ID < list[j].ID
	})
}

func resolveReminderTime(in CreateInput, repeat string, now time.Time) (time.Time, int, error) {
	atStr := strings.TrimSpace(in.At)
	timeStr := strings.TrimSpace(in.Time)
	hasInMin := in.InMinutes != nil

	if repeat == "weekly" && in.Weekday != 0 && (in.Weekday < 1 || in.Weekday > 7) {
		return time.Time{}, 0, ValidationError{Msg: "weekday must be between 1 and 7"}
	}

	var at time.Time
	switch {
	case atStr != "":
		parsed, err := time.Parse(time.RFC3339, atStr)
		if err != nil {
			return time.Time{}, 0, ValidationError{Msg: "invalid at: expected RFC3339 timestamp"}
		}
		if !parsed.After(now) {
			return time.Time{}, 0, ValidationError{Msg: "reminder time is in the past"}
		}
		at = parsed
	case timeStr != "":
		h, m, err := parseHHMM(timeStr)
		if err != nil {
			return time.Time{}, 0, ValidationError{Msg: err.Error()}
		}
		candidate := time.Date(now.Year(), now.Month(), now.Day(), h, m, 0, 0, now.Location())
		if !candidate.After(now) {
			candidate = candidate.AddDate(0, 0, 1)
		}
		at = candidate
	case hasInMin:
		mins := *in.InMinutes
		if mins < 1 || mins > maxInMinutes {
			return time.Time{}, 0, ValidationError{Msg: fmt.Sprintf("in_minutes must be between 1 and %d", maxInMinutes)}
		}
		at = now.Add(time.Duration(mins) * time.Minute)
	default:
		return time.Time{}, 0, ValidationError{Msg: "one of at, time, or in_minutes is required"}
	}

	weekday := 0
	if repeat == "weekly" {
		if in.Weekday == 0 {
			weekday = isoWeekday(at)
		} else {
			weekday = in.Weekday
			// Keep the first occurrence on the requested weekday: an explicit `at`
			// on another day is pushed to the next matching weekday (same clock
			// time), keeping one rule for first and subsequent occurrences.
			if isoWeekday(at) != weekday {
				at = nextWeekdayAt(at, weekday)
			}
		}
	}
	return at, weekday, nil
}

// nextWeekdayAt returns the first time strictly after t that falls on ISO
// weekday wd (1=Mon..7=Sun), at t's clock time and location.
func nextWeekdayAt(t time.Time, wd int) time.Time {
	for i := 0; i < 8 && isoWeekday(t) != wd; i++ {
		t = t.AddDate(0, 0, 1)
	}
	return t
}

func parseHHMM(s string) (int, int, error) {
	parts := strings.Split(s, ":")
	if len(parts) != 2 || len(parts[0]) != 2 || len(parts[1]) != 2 {
		return 0, 0, errors.New("invalid time: expected HH:MM")
	}
	h, err1 := strconv.Atoi(parts[0])
	m, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, 0, errors.New("invalid time: expected HH:MM")
	}
	return h, m, nil
}

func isoWeekday(t time.Time) int {
	wd := int(t.Weekday())
	if wd == 0 {
		return 7
	}
	return wd
}

func advanceRepeat(base time.Time, repeat string, weekday int, now time.Time) time.Time {
	next := base
	switch repeat {
	case "daily":
		for !next.After(now) {
			next = next.AddDate(0, 0, 1)
		}
	case "weekly":
		if weekday >= 1 && weekday <= 7 {
			for isoWeekday(next) != weekday {
				next = next.AddDate(0, 0, 1)
			}
		}
		for !next.After(now) {
			next = next.AddDate(0, 0, 7)
		}
	}
	return next
}
