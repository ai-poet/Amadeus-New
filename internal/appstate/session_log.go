package appstate

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	sessionKeepMonths = 6
	sessionMaxText    = 2000
)

var monthFilePattern = regexp.MustCompile(`^\d{4}-\d{2}\.jsonl$`)

// SessionLogEntry mirrors amadeus-system/src/app/services/memory/sessionLog.ts.
type SessionLogEntry struct {
	At           int64  `json:"at"`
	Role         string `json:"role"` // "user" | "assistant"
	Text         string `json:"text"`
	SessionID    string `json:"sessionId,omitempty"`
	SessionTitle string `json:"sessionTitle,omitempty"`
}

// LocalSessionSummary summarizes one grouped local conversation session.
type LocalSessionSummary struct {
	SessionID string
	Title     string
	Preview   string
	At        int64
	Count     int
}

type sessionTombstone struct {
	ReplacedAssistantAt int64 `json:"replacedAssistantAt,omitempty"`
	ReplacedUserAt      int64 `json:"replacedUserAt,omitempty"`
}

// SessionLog manages monthly JSONL conversation transcripts under dataDir/sessions/.
type SessionLog struct {
	mu  sync.Mutex
	dir string
}

func NewSessionLog(dataDir string) *SessionLog {
	dir := ""
	if strings.TrimSpace(dataDir) != "" {
		dir = filepath.Join(dataDir, "sessions")
	}
	return &SessionLog{dir: dir}
}

func (s *SessionLog) monthPath(atMS int64) string {
	t := time.UnixMilli(atMS)
	return filepath.Join(s.dir, fmt.Sprintf("%04d-%02d.jsonl", t.Year(), int(t.Month())))
}

func truncateRunes(str string, maxRunes int) string {
	str = strings.TrimSpace(str)
	if utf8.RuneCountInString(str) <= maxRunes {
		return str
	}
	runes := []rune(str)
	return string(runes[:maxRunes])
}

func (s *SessionLog) appendJSONLine(atMS int64, v any) {
	if s.dir == "" {
		return
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return
	}
	f, err := os.OpenFile(s.monthPath(atMS), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(raw, '\n'))
}

func (s *SessionLog) LogMessage(entry SessionLogEntry) {
	entry.Text = truncateRunes(entry.Text, sessionMaxText)
	if entry.Text == "" {
		return
	}
	if entry.At <= 0 {
		entry.At = time.Now().UnixMilli()
	}
	s.appendJSONLine(entry.At, entry)
}

func (s *SessionLog) MarkAssistantReplaced(atMS int64) {
	if atMS <= 0 {
		return
	}
	s.appendJSONLine(atMS, sessionTombstone{ReplacedAssistantAt: atMS})
}

func (s *SessionLog) MarkUserPlaceholderReplaced(atMS int64) {
	if atMS <= 0 {
		return
	}
	s.appendJSONLine(atMS, sessionTombstone{ReplacedUserAt: atMS})
}

func (s *SessionLog) recentMonthNames(count int) []string {
	now := time.Now()
	out := make([]string, 0, count)
	for i := range count {
		d := time.Date(now.Year(), now.Month()-time.Month(i), 1, 0, 0, 0, 0, now.Location())
		out = append(out, fmt.Sprintf("%04d-%02d.jsonl", d.Year(), int(d.Month())))
	}
	return out
}

func (s *SessionLog) readMonthFile(path string, timelineView bool) []SessionLogEntry {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	replacedAssist := map[int64]struct{}{}
	replacedUser := map[int64]struct{}{}
	var entries []SessionLogEntry

	for line := range strings.SplitSeq(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var tomb sessionTombstone
		if json.Unmarshal([]byte(line), &tomb) == nil {
			if tomb.ReplacedAssistantAt > 0 {
				replacedAssist[tomb.ReplacedAssistantAt] = struct{}{}
				continue
			}
			if tomb.ReplacedUserAt > 0 {
				replacedUser[tomb.ReplacedUserAt] = struct{}{}
				continue
			}
		}
		var e SessionLogEntry
		if json.Unmarshal([]byte(line), &e) == nil && e.Text != "" && e.At > 0 {
			entries = append(entries, e)
		}
	}

	sort.Slice(entries, func(i, j int) bool { return entries[i].At < entries[j].At })
	if !timelineView || (len(replacedAssist) == 0 && len(replacedUser) == 0) {
		return entries
	}
	filtered := make([]SessionLogEntry, 0, len(entries))
	for _, e := range entries {
		if e.Role == "assistant" {
			if _, dead := replacedAssist[e.At]; dead {
				continue
			}
		}
		if e.Role == "user" && e.Text == "[语音输入]" {
			if _, dead := replacedUser[e.At]; dead {
				continue
			}
		}
		filtered = append(filtered, e)
	}
	return filtered
}

func (s *SessionLog) readRetained(timelineView bool) []SessionLogEntry {
	if s.dir == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var all []SessionLogEntry
	for _, name := range s.recentMonthNames(sessionKeepMonths) {
		all = append(all, s.readMonthFile(filepath.Join(s.dir, name), timelineView)...)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].At < all[j].At })
	return all
}

// Search performs case-insensitive substring search over recent months, newest first.
func (s *SessionLog) Search(query string, limit int) []SessionLogEntry {
	needle := strings.ToLower(strings.TrimSpace(query))
	if needle == "" {
		return nil
	}
	if limit <= 0 {
		limit = 8
	}
	all := s.readRetained(false)
	var hits []SessionLogEntry
	for i := len(all) - 1; i >= 0 && len(hits) < limit; i-- {
		if strings.Contains(strings.ToLower(all[i].Text), needle) {
			hits = append(hits, all[i])
		}
	}
	return hits
}

// ReadRecent returns up to limit entries in chronological order, optionally filtered by beforeAt and sessionID.
func (s *SessionLog) ReadRecent(limit int, beforeAt int64, sessionID string) []SessionLogEntry {
	if limit <= 0 {
		limit = 120
	}
	all := s.readRetained(true)
	var matched []SessionLogEntry
	for _, e := range all {
		if sessionID != "" && e.SessionID != sessionID {
			continue
		}
		if beforeAt > 0 && e.At >= beforeAt {
			continue
		}
		matched = append(matched, e)
	}
	if len(matched) > limit {
		matched = matched[len(matched)-limit:]
	}
	return matched
}

// ListSessions groups retained archive entries by sessionId, newest first.
func (s *SessionLog) ListSessions(limit int) []LocalSessionSummary {
	if limit <= 0 {
		limit = 40
	}
	all := s.readRetained(false)
	buckets := map[string][]SessionLogEntry{}
	for _, e := range all {
		if e.Text == "" || e.At <= 0 {
			continue
		}
		buckets[e.SessionID] = append(buckets[e.SessionID], e)
	}
	out := make([]LocalSessionSummary, 0, len(buckets))
	for id, list := range buckets {
		sort.Slice(list, func(i, j int) bool { return list[i].At < list[j].At })
		title := ""
		for _, e := range list {
			if strings.TrimSpace(e.SessionTitle) != "" {
				title = strings.TrimSpace(e.SessionTitle)
				break
			}
		}
		if title == "" {
			for _, e := range list {
				if e.Role == "user" {
					title = truncateRunes(e.Text, 30)
					break
				}
			}
		}
		if title == "" {
			title = truncateRunes(list[0].Text, 30)
		}
		last := list[len(list)-1]
		out = append(out, LocalSessionSummary{
			SessionID: id,
			Title:     title,
			Preview:   truncateRunes(last.Text, 40),
			At:        last.At,
			Count:     len(list),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].At > out[j].At })
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// Clear removes all monthly JSONL files under sessions/.
func (s *SessionLog) Clear() {
	if s.dir == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.IsDir() && monthFilePattern.MatchString(e.Name()) {
			_ = os.Remove(filepath.Join(s.dir, e.Name()))
		}
	}
}

// Prune removes monthly JSONL files older than 6 months.
func (s *SessionLog) Prune() {
	if s.dir == "" {
		return
	}
	keep := map[string]struct{}{}
	for _, name := range s.recentMonthNames(sessionKeepMonths) {
		keep[name] = struct{}{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.IsDir() && monthFilePattern.MatchString(e.Name()) {
			if _, ok := keep[e.Name()]; !ok {
				_ = os.Remove(filepath.Join(s.dir, e.Name()))
			}
		}
	}
}
