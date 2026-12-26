package screens

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/internal/cloudapi"
	"github.com/ai-poet/amadeus-system-new/internal/ui/components"
	"github.com/ai-poet/amadeus-system-new/internal/ui/theme"
)

type archiveRow struct {
	SessionID string
	Title     string
	Subtitle  string
	CountText string
	Source    string // "local" | "cloud"
}

// SessionArchiveScreen implements /history/sessions (SessionArchiveView.vue):
// merges local JSONL sessions and cloud agent sessions with instant search filtering.
func SessionArchiveScreen(cx *core.Scope, d *Deps) core.Node {
	query := core.NewSignal(cx, "")
	rows := newAnySignal[[]archiveRow](cx, nil)
	loading := core.NewSignal(cx, true)

	load := func() {
		loading.Set(true)
		go func() {
			var out []archiveRow
			seen := map[string]struct{}{}
			for _, loc := range d.Ctrl.SessionLog.ListSessions(50) {
				title := loc.Title
				if title == "" {
					title = "未命名会话"
				}
				seen[loc.SessionID] = struct{}{}
				out = append(out, archiveRow{
					SessionID: loc.SessionID,
					Title:     title,
					Subtitle:  fmt.Sprintf("%s · %s", time.UnixMilli(loc.At).Format("01-02 15:04"), loc.Preview),
					CountText: fmt.Sprintf("%d条 · 本机", loc.Count),
					Source:    "local",
				})
			}
			if d.Ctrl.Auth.IsLoggedIn() {
				agentID := d.Ctrl.Device.ActiveAgentID()
				if agentID != "" {
					if page, err := d.Ctrl.API.AgentSessions(context.Background(), agentID, 1, 30); err == nil && page != nil {
						for _, cs := range page.List {
							if _, dup := seen[cs.SessionID]; dup {
								continue
							}
							out = append(out, archiveRow{
								SessionID: cs.SessionID,
								Title:     "云端会话 " + cs.SessionID,
								Subtitle:  cs.CreatedAt,
								CountText: fmt.Sprintf("%d条 · 云端", cs.ChatCount),
								Source:    "cloud",
							})
						}
					}
				}
			}
			cx.Post(func() {
				rows.Set(out)
				loading.Set(false)
			})
		}()
	}
	load()

	filtered := func() []archiveRow {
		q := strings.ToLower(strings.TrimSpace(query.Get()))
		all := rows.Get()
		if q == "" {
			return all
		}
		var out []archiveRow
		for _, r := range all {
			if strings.Contains(strings.ToLower(r.Title+r.Subtitle+r.SessionID), q) {
				out = append(out, r)
			}
		}
		return out
	}

	_ = cloudapi.ChatSession{}
	return components.PageShell("会话档案", d.Pop,
		components.AmButtonSmall("刷新", components.ButtonGhost, load),
		core.Input{
			TestID:      "am-archive-search",
			Placeholder: "搜索历史会话标题或内容…",
			Value:       func() string { return query.Get() },
			OnChange:    func(v string) { query.Set(v) },
			Style:       theme.InputStyle(),
		},
		core.Show{
			When: func() bool { return !loading.Get() && len(filtered()) == 0 },
			Then: func(cx *core.Scope) core.Node {
				return components.AmEmpty("没有匹配的会话档案", "和红莉栖对话后，历史会话会自动归档在这里。", "", nil)
			},
		},
		components.AmCardIf(
			func() bool { return len(filtered()) > 0 },
			"am-archive-list-card",
			core.Each(
				filtered,
				func(r archiveRow) string { return r.Source + ":" + r.SessionID + ":" + r.Title },
				func(cx *core.Scope, item func() archiveRow, _ func() int) core.Node {
					r := item()
					return components.AmListRow(r.Title, r.Subtitle, r.CountText, func() {
						d.Push("transcript", r.SessionID)
					})
				},
			),
		),
	)
}
