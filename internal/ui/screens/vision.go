package screens

import (
	"context"
	"os"
	"strings"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/internal/backend"
	"github.com/ai-poet/amadeus-system-new/internal/ui/components"
	"github.com/ai-poet/amadeus-system-new/internal/ui/theme"
)

// VisionScreen implements /vision (VisionView.vue): golden viewfinder card, question input,
// camera photo capture or gallery picker, cloud /xiaozhi/api/vision text/plain analysis
// (or local SendImage), and recognition result display.
func VisionScreen(cx *core.Scope, d *Deps) core.Node {
	question := core.NewSignal(cx, "帮我看看这是什么？")
	photoBytes := newAnySignal[[]byte](cx, nil)
	answer := core.NewSignal(cx, "")
	busy := core.NewSignal(cx, false)

	analyze := func(data []byte) {
		if len(data) == 0 {
			return
		}
		photoBytes.Set(data)
		busy.Set(true)
		answer.Set("正在识别画面…")
		q := strings.TrimSpace(question.GetUntracked())
		if q == "" {
			q = "请描述这张图片"
		}
		go func() {
			var res string
			var err error
			if d.Ctrl.Prefs.Get().BackendMode == backend.ModeLocal {
				err = d.Ctrl.SendImage(data, q, false)
				if err == nil {
					res = "已发送至本地会话处理，请在舞台或历史页查看回复。"
				}
			} else {
				vis := d.Ctrl.MCPEndpoint.VisionEndpoint()
				visURL, visTok := "", ""
				if vis != nil {
					visURL, visTok = vis.URL, vis.Token
				}
				res, err = d.Ctrl.API.VisionAnalyze(context.Background(), visURL, visTok, d.Ctrl.Device.VirtualMAC(), q, data)
			}
			cx.Post(func() {
				busy.Set(false)
				if err != nil {
					answer.Set("识别失败：" + err.Error())
					d.Ctrl.Toast(err.Error(), "error")
					return
				}
				answer.Set(res)
			})
		}()
	}

	takePhoto := func() {
		cx.TakePhoto(core.PhotoOptions{}, func(photo *core.PickedFile, err error) {
			if err != nil || photo == nil || len(photo.Data) == 0 {
				d.Ctrl.Toast("未拍摄照片，可尝试从相册选择", "info")
				return
			}
			analyze(photo.Data)
		})
	}

	pickPhoto := func() {
		cx.PickFiles(core.PickFilesOptions{Types: []string{"image/*"}}, func(files []core.File, err error) {
			if err != nil || len(files) == 0 {
				return
			}
			f := files[0]
			go func() {
				if f.Path != "" {
					if data, rErr := os.ReadFile(f.Path); rErr == nil {
						cx.Post(func() { analyze(data) })
					}
				}
			}()
		})
	}

	return components.PageShell("视觉识别", d.Pop, nil,
		components.AmEmphasisCard(
			core.View{
				Style: core.Style{
					Width:          core.Pct(100),
					Height:         core.Pt(240),
					Background:     theme.Bg,
					BorderWidth:    1,
					BorderColor:    theme.LineGold,
					CornerRadius:   theme.RadiusCard,
					JustifyContent: core.JustifyCenter,
					AlignItems:     core.AlignCenter,
					Overflow:       core.Hidden,
				},
				Children: []core.Node{
					core.Show{
						When: func() bool { return len(photoBytes.Get()) > 0 },
						Then: func(cx *core.Scope) core.Node {
							return core.Image{
								SourceFunc: func() core.ImageSource { return core.ImageSource{Data: photoBytes.Get()} },
								ResizeMode: core.Contain,
								Style:      core.Style{Width: core.Pct(100), Height: core.Pct(100)},
								OnPress: func(core.PressEvent) {
									d.Ctrl.OpenLightbox(photoBytes.GetUntracked(), "")
								},
							}
						},
						Else: func(cx *core.Scope) core.Node {
							return core.Text{
								Content: "[ 拍摄或选择一张图片让红莉栖识别 ]",
								Style:   core.Style{Color: theme.Text3, FontFamily: theme.FontMono, FontSize: 12},
							}
						},
					},
				},
			},
			core.Input{
				TestID:      "am-vision-question",
				Placeholder: "输入你想问她的问题…",
				Value:       func() string { return question.Get() },
				OnChange:    func(v string) { question.Set(v) },
				Style:       theme.InputStyle(),
			},
			core.View{
				Style: core.Style{Direction: core.Row, Gap: 10},
				Children: []core.Node{
					components.AmButton("📷 拍照识别", components.ButtonPrimary, takePhoto, "am-vision-camera"),
					components.AmButton("🖼 相册选图", components.ButtonOutline, pickPhoto, "am-vision-pick"),
				},
			},
		),
		core.Show{
			When: func() bool { return answer.Get() != "" },
			Then: func(cx *core.Scope) core.Node {
				return components.AmCard(
					components.AmSectionTitle("识别结果"),
					core.Text{
						TestID:      "am-vision-result",
						ContentFunc: func() string { return answer.Get() },
						Style:       core.Style{Color: theme.TextHi, FontFamily: theme.FontSans, FontSize: 14},
					},
					core.Show{
						When: func() bool { return !busy.Get() && len(photoBytes.Get()) > 0 },
						Then: func(cx *core.Scope) core.Node {
							return components.AmButtonSmall("重新识别", components.ButtonOutline, func() {
								analyze(photoBytes.GetUntracked())
							})
						},
					},
				)
			},
		},
	)
}
