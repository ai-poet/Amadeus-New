package screens

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/internal/cloudapi"
	"github.com/ai-poet/amadeus-system-new/internal/ui/components"
	"github.com/ai-poet/amadeus-system-new/internal/ui/theme"
)

func formatMusicTotalSize(raw string) string {
	if s := cloudapi.FormatFileSize(raw); s != "" {
		return s
	}
	return "0 B"
}

// MusicScreen implements /music (MusicView.vue): paginated agent music library,
// authenticated streaming playback (audio/stream.Open + audio.NewPlayer),
// multipart audio upload with real-time progress %, and delete confirmation.
func MusicScreen(cx *core.Scope, d *Deps) core.Node {
	tracks := newAnySignal[[]cloudapi.AgentMusic](cx, nil)
	stats := core.NewSignal(cx, cloudapi.MusicStats{})
	uploading := core.NewSignal(cx, false)
	uploadPct := core.NewSignal(cx, 0)
	loading := core.NewSignal(cx, true)

	load := func() {
		loading.Set(true)
		go func() {
			agentID := d.Ctrl.Device.ActiveAgentID()
			if d.Ctrl.Auth.IsLoggedIn() && agentID != "" {
				if page, err := d.Ctrl.API.MusicList(context.Background(), agentID, 1, 50); err == nil && page != nil {
					cx.Post(func() { tracks.Set(page.List) })
				}
				if st, err := d.Ctrl.API.MusicStats(context.Background(), agentID); err == nil && st != nil {
					cx.Post(func() { stats.Set(*st) })
				}
			}
			cx.Post(func() { loading.Set(false) })
		}()
	}
	load()

	uploadTrack := func() {
		agentID := d.Ctrl.Device.ActiveAgentID()
		if !d.Ctrl.Auth.IsLoggedIn() || agentID == "" {
			d.Ctrl.Toast("请先登录并选择角色后再上传", "error")
			return
		}
		cx.PickFiles(core.PickFilesOptions{Types: []string{"audio/*"}}, func(files []core.File, err error) {
			if err != nil || len(files) == 0 {
				return
			}
			f := files[0]
			if f.Path == "" {
				return
			}
			uploading.Set(true)
			uploadPct.Set(0)
			go func() {
				data, rErr := os.ReadFile(f.Path)
				if rErr != nil {
					cx.Post(func() {
						uploading.Set(false)
						d.Ctrl.Toast("读取音频文件失败", "error")
					})
					return
				}
				songName := strings.TrimSuffix(f.Name, filepath.Ext(f.Name))
				uErr := d.Ctrl.API.UploadMusic(context.Background(), agentID, songName, f.Name, data, func(ratio float64) {
					cx.Post(func() { uploadPct.Set(int(ratio * 100)) })
				})
				cx.Post(func() {
					uploading.Set(false)
					if uErr != nil {
						d.Ctrl.Toast("上传失败: "+uErr.Error(), "error")
						return
					}
					d.Ctrl.Toast("已上传歌曲："+songName, "success")
					load()
				})
			}()
		})
	}

	playTrack := func(tr cloudapi.AgentMusic) {
		if d.Ctrl.Music == nil {
			d.Ctrl.Toast("当前环境不支持流式音频播放", "error")
			return
		}
		cur := d.Snap.Get().MusicState
		if cur.TrackID == tr.ID.String() && cur.Playing {
			d.Ctrl.Music.TogglePause()
			return
		}
		agentID := d.Ctrl.Device.ActiveAgentID()
		streamURL := d.Ctrl.API.MusicStreamURL(agentID, tr.ID.String())
		extName := tr.FileName
		if extName == "" {
			extName = tr.SongName + ".mp3"
		}
		d.Ctrl.Music.PlayStream(tr.ID.String(), streamURL, d.Ctrl.Auth.Token(), extName)
	}

	deleteTrack := func(tr cloudapi.AgentMusic) {
		agentID := d.Ctrl.Device.ActiveAgentID()
		go func() {
			err := d.Ctrl.API.DeleteMusic(context.Background(), agentID, tr.ID.String())
			cx.Post(func() {
				if err != nil {
					d.Ctrl.Toast("删除失败: "+err.Error(), "error")
					return
				}
				if d.Snap.Get().MusicState.TrackID == tr.ID.String() && d.Ctrl.Music != nil {
					d.Ctrl.Music.Stop()
				}
				d.Ctrl.Toast("已删除 "+tr.SongName, "info")
				load()
			})
		}()
	}

	return components.PageShell("她的歌单", d.Pop,
		components.AmButtonSmall("上传歌曲", components.ButtonPrimary, uploadTrack, "am-music-upload"),
		components.AmEmphasisCard(
			core.Text{
				TestID: "am-music-summary",
				ContentFunc: func() string {
					st := stats.Get()
					return fmt.Sprintf("共 %d 首 · 占用 %s", st.TotalCount, formatMusicTotalSize(st.TotalSize.String()))
				},
				Style: core.Style{Color: theme.Gold, FontFamily: theme.FontMono, FontSize: 12},
			},
			core.Show{
				When: func() bool { return uploading.Get() },
				Then: func(cx *core.Scope) core.Node {
					return core.Text{
						ContentFunc: func() string { return fmt.Sprintf("正在上传音频… %d%%", uploadPct.Get()) },
						Style:       core.Style{Color: theme.Amber, FontFamily: theme.FontMono, FontSize: 12},
					}
				},
			},
			core.Show{
				When: func() bool { return d.Snap.Get().MusicState.TrackID != "" },
				Then: func(cx *core.Scope) core.Node {
					return core.View{
						Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifySpaceBetween},
						Children: []core.Node{
							core.Text{
								ContentFunc: func() string {
									ms := d.Snap.Get().MusicState
									if ms.Buffering {
										return "正在缓冲…"
									}
									if ms.Error != "" {
										return "播放失败: " + ms.Error
									}
									if ms.Playing {
										return fmt.Sprintf("▶ 播放中 %s / %s", ms.Position.Truncate(1e9), ms.Duration.Truncate(1e9))
									}
									return "⏸ 已暂停"
								},
								Style: core.Style{Color: theme.Teal, FontFamily: theme.FontMono, FontSize: 12},
							},
							components.AmButtonSmall("停止", components.ButtonDanger, func() {
								if d.Ctrl.Music != nil {
									d.Ctrl.Music.Stop()
								}
							}),
						},
					}
				},
			},
		),
		core.Show{
			When: func() bool { return !loading.Get() && len(tracks.Get()) == 0 },
			Then: func(cx *core.Scope) core.Node {
				return components.AmEmpty("歌单还是空的", "上传你喜欢的歌曲，聊天时可以直接让红莉栖放给你听。", "上传第一首", uploadTrack)
			},
		},
		components.AmCardIf(
			func() bool { return len(tracks.Get()) > 0 },
			"am-music-list-card",
			core.Each(
				func() []cloudapi.AgentMusic { return tracks.Get() },
				func(tr cloudapi.AgentMusic) string { return tr.ID.String() },
				func(cx *core.Scope, item func() cloudapi.AgentMusic, _ func() int) core.Node {
					tr := item()
					meta := fmt.Sprintf("%s · %s", cloudapi.FormatDuration(tr.Duration), cloudapi.FormatFileSize(tr.FileSize.String()))
					return core.View{
						Style: core.Style{
							Direction:      core.Row,
							AlignItems:     core.AlignCenter,
							JustifyContent: core.JustifySpaceBetween,
							Padding:        core.Symmetric(8, 2),
							BorderColor:    theme.Line,
							Borders:        core.Edges{Bottom: 1},
							Gap:            8,
						},
						Children: []core.Node{
							core.View{
								Style: core.Style{Direction: core.Column, Gap: 2, FlexGrow: 1},
								Children: []core.Node{
									core.Text{Content: tr.SongName, Style: core.Style{Color: theme.TextHi, FontSize: 14}},
									core.Text{Content: meta, Style: core.Style{Color: theme.Text2, FontFamily: theme.FontMono, FontSize: 11}},
								},
							},
							components.AmButtonSmall("播/停", components.ButtonOutline, func() { playTrack(tr) }),
							components.AmButtonSmall("删", components.ButtonDanger, func() { deleteTrack(tr) }),
						},
					}
				},
			),
		),
	)
}
