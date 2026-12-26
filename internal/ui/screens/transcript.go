package screens

import (
	"context"
	"fmt"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/internal/appstate"
	"github.com/ai-poet/amadeus-system-new/internal/ui/components"
	"github.com/ai-poet/amadeus-system-new/internal/ui/theme"
)

// TranscriptScreen implements /history/:sessionId (TranscriptView.vue):
// read-only full transcript replay from local JSONL or cloud chat history.
func TranscriptScreen(cx *core.Scope, d *Deps, sessionID string) core.Node {
	entries := newAnySignal[[]appstate.SessionLogEntry](cx, nil)
	loading := core.NewSignal(cx, true)

	go func() {
		list := d.Ctrl.SessionLog.ReadRecent(500, 0, sessionID)
		if len(list) == 0 && d.Ctrl.Auth.IsLoggedIn() && sessionID != "" {
			agentID := d.Ctrl.Device.ActiveAgentID()
			if agentID != "" {
				if cloudItems, err := d.Ctrl.API.AgentHistory(context.Background(), agentID, sessionID); err == nil {
					for i, ci := range cloudItems {
						role := "assistant"
						if ci.ChatType == 1 {
							role = "user"
						}
						list = append(list, appstate.SessionLogEntry{
							At:        int64(i + 1),
							Role:      role,
							Text:      ci.Content,
							SessionID: sessionID,
						})
					}
				}
			}
		}
		cx.Post(func() {
			entries.Set(list)
			loading.Set(false)
		})
	}()

	title := "会话记录"
	if sessionID != "" {
		short := sessionID
		if len(short) > 12 {
			short = short[:12] + "…"
		}
		title = "记录 · " + short
	}

	return components.PageShell(title, d.Pop, nil,
		core.Show{
			When: func() bool { return !loading.Get() && len(entries.Get()) == 0 },
			Then: func(cx *core.Scope) core.Node {
				return components.AmEmpty("暂无可回放记录", "该会话没有本地或云端文本记录。", "", nil)
			},
		},
		core.Each(
			func() []appstate.SessionLogEntry { return entries.Get() },
			func(e appstate.SessionLogEntry) string { return fmt.Sprintf("%d-%s-%s", e.At, e.Role, e.Text) },
			func(cx *core.Scope, item func() appstate.SessionLogEntry, _ func() int) core.Node {
				e := item()
				speaker := "牧瀬红莉栖"
				color := theme.Gold
				if e.Role == "user" {
					speaker = "我"
					color = theme.Text2
				}
				ts := ""
				if e.At > 1_000_000_000_000 {
					ts = time.UnixMilli(e.At).Format("2006-01-02 15:04:05")
				}
				return components.AmCard(
					core.View{
						Style: core.Style{Direction: core.Row, JustifyContent: core.JustifySpaceBetween},
						Children: []core.Node{
							core.Text{Content: speaker, Style: core.Style{Color: color, FontFamily: theme.FontMono, FontSize: 12}},
							core.Text{Content: ts, Style: core.Style{Color: theme.Text3, FontFamily: theme.FontMono, FontSize: 11}},
						},
					},
					core.Text{Content: e.Text, Style: core.Style{Color: theme.TextHi, FontFamily: theme.FontSans, FontSize: 14}},
				)
			},
		),
	)
}
