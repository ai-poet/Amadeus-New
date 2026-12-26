package appstate

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode/utf8"
)

// MemoryTarget identifies one of the two hermes-style persistent memory documents.
type MemoryTarget string

const (
	MemoryTargetNotes MemoryTarget = "notes"
	MemoryTargetUser  MemoryTarget = "user"
)

// Exact character limits mirrored from amadeus-system/src/app/services/memory/localMemory.ts.
const (
	NotesCharLimit = 2000
	UserCharLimit  = 1200
)

func MemoryLimit(t MemoryTarget) int {
	if t == MemoryTargetUser {
		return UserCharLimit
	}
	return NotesCharLimit
}

func MemoryLabel(t MemoryTarget) string {
	if t == MemoryTargetUser {
		return "用户档案"
	}
	return "她的笔记"
}

// MemoryUsage summarizes current length against the target's hard cap.
type MemoryUsage struct {
	Used    int
	Limit   int
	Percent int
}

// LocalMemory is the 1:1 Go port of localMemory.ts (user.md + notes.md under dataDir/memories/,
// atomic temp-file writes, and a read-failure protection gate so failed reads never wipe disk data).
type LocalMemory struct {
	mu        sync.RWMutex
	dir       string
	cache     map[MemoryTarget]string
	ready     bool
	nextID    int
	listeners map[int]func()
	writeMu   sync.Mutex
}

func NewLocalMemory(dataDir string) *LocalMemory {
	dir := ""
	if strings.TrimSpace(dataDir) != "" {
		dir = filepath.Join(dataDir, "memories")
	}
	m := &LocalMemory{
		dir:       dir,
		cache:     map[MemoryTarget]string{MemoryTargetNotes: "", MemoryTargetUser: ""},
		listeners: map[int]func(){},
	}
	_ = m.Hydrate()
	return m
}

func (m *LocalMemory) filePath(t MemoryTarget) string {
	name := "notes.md"
	if t == MemoryTargetUser {
		name = "user.md"
	}
	return filepath.Join(m.dir, name)
}

// Hydrate reads both notes.md and user.md from disk. Missing files count as empty
// first-run memory; any non-ENOENT read error leaves ready=false so writes are refused.
func (m *LocalMemory) Hydrate() error {
	m.mu.Lock()
	if m.ready {
		m.mu.Unlock()
		return nil
	}
	dir := m.dir
	m.mu.Unlock()

	if dir == "" {
		m.mu.Lock()
		m.ready = true
		m.mu.Unlock()
		return nil
	}

	loaded := map[MemoryTarget]string{MemoryTargetNotes: "", MemoryTargetUser: ""}
	for _, target := range []MemoryTarget{MemoryTargetNotes, MemoryTargetUser} {
		data, err := os.ReadFile(m.filePath(target))
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			// Non-missing error: leave ready=false so we never overwrite real disk memory.
			return err
		}
		loaded[target] = string(data)
	}

	m.mu.Lock()
	m.cache[MemoryTargetNotes] = loaded[MemoryTargetNotes]
	m.cache[MemoryTargetUser] = loaded[MemoryTargetUser]
	m.ready = true
	m.mu.Unlock()
	m.emit()
	return nil
}

func (m *LocalMemory) Ready() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.ready
}

func (m *LocalMemory) OnChange(fn func()) func() {
	m.mu.Lock()
	m.nextID++
	id := m.nextID
	m.listeners[id] = fn
	m.mu.Unlock()
	return func() {
		m.mu.Lock()
		delete(m.listeners, id)
		m.mu.Unlock()
	}
}

func (m *LocalMemory) emit() {
	m.mu.RLock()
	subs := make([]func(), 0, len(m.listeners))
	for _, fn := range m.listeners {
		subs = append(subs, fn)
	}
	m.mu.RUnlock()
	for _, fn := range subs {
		fn()
	}
}

func (m *LocalMemory) assertReadyLocked() error {
	if m.ready {
		return nil
	}
	go func() { _ = m.Hydrate() }()
	return errors.New("记忆还没从磁盘恢复（上次读取失败），为避免覆盖已有记忆，本次修改已拒绝，请稍后再试")
}

func (m *LocalMemory) persistAsync(target MemoryTarget, content string) {
	if m.dir == "" {
		return
	}
	path := m.filePath(target)
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	if err := os.MkdirAll(m.dir, 0o755); err != nil {
		return
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(content), 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, path)
}

func (m *LocalMemory) Get(target MemoryTarget) string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.cache[target]
}

func (m *LocalMemory) Entries(target MemoryTarget) []string {
	raw := m.Get(target)
	return splitMemoryEntries(raw)
}

func splitMemoryEntries(raw string) []string {
	lines := strings.Split(raw, "\n")
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		if strings.TrimSpace(l) != "" {
			out = append(out, l)
		}
	}
	return out
}

func computeUsage(content string, target MemoryTarget) MemoryUsage {
	used := utf8.RuneCountInString(content)
	limit := MemoryLimit(target)
	pct := int(math.Round(float64(used) / float64(limit) * 100))
	if pct > 100 {
		pct = 100
	}
	return MemoryUsage{Used: used, Limit: limit, Percent: pct}
}

func (m *LocalMemory) Usage(target MemoryTarget) MemoryUsage {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return computeUsage(m.cache[target], target)
}

func (m *LocalMemory) Clear() error {
	m.mu.Lock()
	if err := m.assertReadyLocked(); err != nil {
		m.mu.Unlock()
		return err
	}
	m.cache[MemoryTargetUser] = ""
	m.cache[MemoryTargetNotes] = ""
	m.mu.Unlock()

	m.persistAsync(MemoryTargetUser, "")
	m.persistAsync(MemoryTargetNotes, "")
	m.emit()
	return nil
}

func (m *LocalMemory) Search(query string) []string {
	needle := strings.ToLower(strings.TrimSpace(query))
	if needle == "" {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	var hits []string
	for _, target := range []MemoryTarget{MemoryTargetUser, MemoryTargetNotes} {
		for _, line := range splitMemoryEntries(m.cache[target]) {
			if strings.Contains(strings.ToLower(line), needle) {
				hits = append(hits, fmt.Sprintf("[%s] %s", MemoryLabel(target), line))
			}
		}
	}
	return hits
}

func (m *LocalMemory) Set(target MemoryTarget, content string) error {
	m.mu.Lock()
	if err := m.assertReadyLocked(); err != nil {
		m.mu.Unlock()
		return err
	}
	next := strings.TrimSpace(content)
	limit := MemoryLimit(target)
	if n := utf8.RuneCountInString(next); n > limit {
		m.mu.Unlock()
		return fmt.Errorf("%s超出上限（%d/%d 字）", MemoryLabel(target), n, limit)
	}
	m.cache[target] = next
	m.mu.Unlock()

	m.persistAsync(target, next)
	m.emit()
	return nil
}

func (m *LocalMemory) AddEntry(target MemoryTarget, content string) error {
	line := normalizeMemoryEntry(content)
	if line == "" {
		return errors.New("记忆内容不能为空")
	}

	m.mu.Lock()
	if err := m.assertReadyLocked(); err != nil {
		m.mu.Unlock()
		return err
	}
	for _, existing := range splitMemoryEntries(m.cache[target]) {
		if existing == line {
			m.mu.Unlock()
			return errors.New("这条已经记过了，一字不差")
		}
	}
	cur := m.cache[target]
	next := line
	if cur != "" {
		next = cur + "\n" + line
	}
	usage := computeUsage(cur, target)
	if utf8.RuneCountInString(next) > usage.Limit {
		m.mu.Unlock()
		return fmt.Errorf("%s已满（%d/%d 字，本条需 %d 字）。请先用 replace 合并重叠条目、或用 remove 删除过时条目，再重新记录",
			MemoryLabel(target), usage.Used, usage.Limit, utf8.RuneCountInString(line))
	}
	m.cache[target] = next
	m.mu.Unlock()

	m.persistAsync(target, next)
	m.emit()
	return nil
}

func (m *LocalMemory) ReplaceEntry(target MemoryTarget, oldText, content string) error {
	needle := strings.TrimSpace(oldText)
	if needle == "" {
		return errors.New("old_text 不能为空")
	}
	line := normalizeMemoryEntry(content)
	if line == "" {
		return errors.New("新内容不能为空")
	}

	m.mu.Lock()
	if err := m.assertReadyLocked(); err != nil {
		m.mu.Unlock()
		return err
	}
	list := splitMemoryEntries(m.cache[target])
	matchIdx := -1
	hits := 0
	for i, l := range list {
		if strings.Contains(l, needle) {
			matchIdx = i
			hits++
		}
	}
	if hits == 0 {
		m.mu.Unlock()
		return fmt.Errorf("没有包含「%s」的记忆条目", needle)
	}
	if hits > 1 {
		m.mu.Unlock()
		return fmt.Errorf("「%s」命中了 %d 条，请用更长的原文片段定位", needle, hits)
	}
	list[matchIdx] = line
	next := strings.Join(list, "\n")
	limit := MemoryLimit(target)
	if n := utf8.RuneCountInString(next); n > limit {
		m.mu.Unlock()
		return fmt.Errorf("替换后将超出上限（%d/%d 字），请精简新内容", n, limit)
	}
	m.cache[target] = next
	m.mu.Unlock()

	m.persistAsync(target, next)
	m.emit()
	return nil
}

func (m *LocalMemory) RemoveEntry(target MemoryTarget, oldText string) error {
	needle := strings.TrimSpace(oldText)
	if needle == "" {
		return errors.New("old_text 不能为空")
	}

	m.mu.Lock()
	if err := m.assertReadyLocked(); err != nil {
		m.mu.Unlock()
		return err
	}
	list := splitMemoryEntries(m.cache[target])
	matchIdx := -1
	hits := 0
	for i, l := range list {
		if strings.Contains(l, needle) {
			matchIdx = i
			hits++
		}
	}
	if hits == 0 {
		m.mu.Unlock()
		return fmt.Errorf("没有包含「%s」的记忆条目，请核对原文后重试", needle)
	}
	if hits > 1 {
		m.mu.Unlock()
		return fmt.Errorf("「%s」命中了 %d 条，请用更长的原文片段定位", needle, hits)
	}
	nextList := append(list[:matchIdx], list[matchIdx+1:]...)
	next := strings.Join(nextList, "\n")
	m.cache[target] = next
	m.mu.Unlock()

	m.persistAsync(target, next)
	m.emit()
	return nil
}

// Render builds the system-prompt injection text with capacity headers (hermes format).
func (m *LocalMemory) Render() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var parts []string
	for _, target := range []MemoryTarget{MemoryTargetUser, MemoryTargetNotes} {
		body := strings.TrimSpace(m.cache[target])
		if body == "" {
			continue
		}
		u := computeUsage(m.cache[target], target)
		parts = append(parts, fmt.Sprintf("[%s %d%% %d/%d字]\n%s", MemoryLabel(target), u.Percent, u.Used, u.Limit, body))
	}
	return strings.Join(parts, "\n\n")
}

func normalizeMemoryEntry(content string) string {
	lines := strings.Fields(content)
	t := strings.TrimSpace(strings.Join(lines, " "))
	if t == "" {
		return ""
	}
	if strings.HasPrefix(t, "- ") {
		return t
	}
	return "- " + t
}
