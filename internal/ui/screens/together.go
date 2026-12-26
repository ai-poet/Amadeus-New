package screens

import (
	"context"
	"image"
	"log"
	"math"
	"strings"

	"github.com/nsgo-dev/nsgo/audio"
	"github.com/nsgo-dev/nsgo/camera"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/internal/appstate"
	"github.com/ai-poet/amadeus-system-new/internal/stage"
	"github.com/ai-poet/amadeus-system-new/internal/ui/components"
	"github.com/ai-poet/amadeus-system-new/internal/ui/theme"
	"github.com/ai-poet/amadeus-system-new/internal/wsclient"
)

// TogetherScreen implements /voice (TogetherView.vue): full-duplex OS 3A voice call,
// draggable floating camera preview (3s 500x500 JPEG video frames), 15-bar waveform,
// speaker/earpiece route switching, mute/hangup controls, and live subtitles.
func TogetherScreen(cx *core.Scope, d *Deps) core.Node {
	camOn := core.NewSignal(cx, false)
	speakerOn := core.NewSignal(cx, true)
	previewImg := core.NewSignal[*image.RGBA](cx, nil)
	previewVer := core.NewSignal[uint64](cx, 0)
	pipX := core.NewSignal[float32](cx, 16)
	pipY := core.NewSignal[float32](cx, 88)
	pipStartX := float32(16)
	pipStartY := float32(88)

	// Configure StageEngine bottomInset=72 and enter realtime call mode.
	cx.Effect(func() {
		if eng := d.StageEngine.Get(); eng != nil {
			eng.SetBottomInset(72)
		}
	})

	go func() {
		if err := d.Ctrl.EnsureSession(context.Background(), ""); err != nil {
			log.Printf("amadeus: voice session connect failed: %v", err)
			return
		}
		_ = d.Ctrl.StartVoiceRecording(true)
	}()

	stopCamera := func() {
		wasOn := camOn.GetUntracked()
		camOn.Set(false)
		if d.Ctrl.Camera != nil {
			d.Ctrl.Camera.Stop()
		}
		if wasOn {
			go func() { _ = d.Ctrl.SendVideoControl("stop") }()
		}
	}

	cx.Cleanup(func() {
		stopCamera()
		d.Ctrl.StopVoiceRecording()
	})

	toggleCamera := func() {
		if camOn.GetUntracked() {
			stopCamera()
			return
		}
		if d.Ctrl.Camera == nil {
			d.Ctrl.Toast("当前平台不支持实时摄像头", "error")
			return
		}
		d.Ctrl.Camera.SetCallbacks(
			func(img *image.RGBA, ver uint64, _ bool) {
				if cx.Disposed() {
					return
				}
				cx.Post(func() {
					previewImg.Set(img)
					previewVer.Set(ver)
				})
			},
			func(idx int, tsMS int64, jpegData []byte) {
				// Forward video_frame on live connection (silently dropped when disconnected).
				_ = d.Ctrl.SendVideoFrame(idx, tsMS, jpegData)
			},
			func(err error) {
				if err != nil {
					log.Printf("amadeus: camera stream error: %v", err)
					d.Ctrl.Toast(appstate.UserFacingError(err.Error(), "camera"), "error")
				}
			},
		)
		if d.Ctrl.Camera.Start(camera.FacingFront) {
			camOn.Set(true)
			go func() { _ = d.Ctrl.SendVideoControl("start") }()
		} else {
			d.Ctrl.Toast("未获得摄像头权限或设备无摄像头", "error")
		}
	}

	bgFunc := func() string {
		eng := d.StageEngine.Get()
		sc := d.Snap.Get().Scene
		if eng == nil {
			return ""
		}
		p, _ := eng.BackgroundPath(sc.Place, sc.Time)
		return p
	}

	// 15-bar audio waveform canvas
	waveform := core.Canvas{
		Style: core.Style{Width: core.Pt(180), Height: core.Pt(30)},
		Draw: func(dr *core.Drawing, size core.Size) {
			lvl := d.Snap.Get().Level
			const bars = 15
			w := float32(size.Width)
			h := float32(size.Height)
			step := w / bars
			barW := step * 0.55
			dr.SetFillColor(theme.Gold)
			for i := range bars {
				dist := math.Abs(float64(i) - 7.0)
				weight := math.Max(0.2, 1.0-dist/8.0)
				bh := float32(math.Max(3, float64(h)*(0.15+lvl*0.85*weight)))
				x := float32(i)*step + (step-barW)/2
				y := (h - bh) / 2
				dr.FillRect(x, y, barW, bh)
			}
		},
	}

	// Draggable floating camera preview PIP
	camPIP := core.Show{
		When: func() bool { return camOn.Get() },
		Then: func(cx *core.Scope) core.Node {
			return core.View{
				TestID: "am-voice-pip",
				StyleFunc: func() core.Style {
					return core.Style{
						Position:     core.Absolute,
						Right:        core.Pt(core.Points(pipX.Get())),
						Top:          core.Pt(core.Points(pipY.Get())),
						Width:        core.Pt(118),
						Height:       core.Pt(156),
						Background:   theme.BgWarm,
						BorderWidth:  1,
						BorderColor:  theme.Gold,
						CornerRadius: 8,
						Overflow:     core.Hidden,
					}
				},
				OnPan: func(ev core.PanEvent) {
					if ev.Phase == core.GestureBegan {
						pipStartX = pipX.GetUntracked()
						pipStartY = pipY.GetUntracked()
						return
					}
					nx := pipStartX - float32(ev.Translation.X)
					ny := pipStartY + float32(ev.Translation.Y)
					if nx < 8 {
						nx = 8
					} else if nx > 260 {
						nx = 260
					}
					if ny < 68 {
						ny = 68
					} else if ny > 480 {
						ny = 480
					}
					pipX.Set(nx)
					pipY.Set(ny)
				},
				Children: []core.Node{
					core.Image{
						SourceFunc: func() core.ImageSource {
							return core.ImageSource{
								Pixels:  previewImg.Get(),
								Version: previewVer.Get(),
							}
						},
						ResizeMode: core.Cover,
						Style:      core.Style{Width: core.Pct(100), Height: core.Pct(100)},
					},
					core.View{
						Style: core.Style{
							Position:       core.Absolute,
							Bottom:         core.Pt(4),
							Left:           core.Pt(4),
							Right:          core.Pt(4),
							Direction:      core.Row,
							JustifyContent: core.JustifySpaceBetween,
						},
						Children: []core.Node{
							components.AmButtonSmall("切", components.ButtonGhost, func() {
								if d.Ctrl.Camera != nil {
									d.Ctrl.Camera.ToggleFacing()
								}
							}),
							components.AmButtonSmall("✕", components.ButtonDanger, stopCamera),
						},
					},
				},
			}
		},
	}

	topHUD := core.View{
		Style: core.Style{
			Position:       core.Absolute,
			Top:            core.Pt(0),
			Left:           core.Pt(0),
			Right:          core.Pt(0),
			PaddingEnv:     core.EnvEdges{Top: core.EnvSafeArea},
			Padding:        core.Symmetric(10, 14),
			Background:     theme.HUDGlass,
			Direction:      core.Row,
			AlignItems:     core.AlignCenter,
			JustifyContent: core.JustifySpaceBetween,
		},
		Children: []core.Node{
			core.View{
				Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8},
				Children: []core.Node{
					components.AmStatusDot(func() wsclient.ConnectionState { return d.Snap.Get().Connection }),
					core.Text{
						ContentFunc: func() string {
							s := d.Snap.Get()
							if s.Muted {
								return "实时通话 · 已静音"
							}
							if s.Speaking {
								return "实时通话 · 说话中"
							}
							return "实时通话 · 聆听中"
						},
						Style: core.Style{Color: theme.Gold, FontFamily: theme.FontMono, FontSize: 13},
					},
				},
			},
			components.AmButtonSmall("识图", components.ButtonOutline, func() { d.Push("vision") }),
		},
	}

	bottomControls := core.View{
		Style: core.Style{
			Position:   core.Absolute,
			Left:       core.Pt(0),
			Right:      core.Pt(0),
			Bottom:     core.Pt(0),
			Padding:    core.Symmetric(14, 16),
			PaddingEnv: core.EnvEdges{Bottom: core.EnvSafeArea},
			Background: theme.HUDGlass,
			Direction:  core.Column,
			AlignItems: core.AlignCenter,
			Gap:        12,
		},
		Children: []core.Node{
			core.Text{
				ContentFunc: func() string {
					s := d.Snap.Get()
					for i := len(s.Messages) - 1; i >= 0; i-- {
						if s.Messages[i].Role == "assistant" && strings.TrimSpace(s.Messages[i].Text) != "" {
							return s.Messages[i].Text
						}
					}
					return "已接通实时语音…"
				},
				Style: core.Style{
					Color:      theme.TextHi,
					FontFamily: theme.FontSans,
					FontSize:   14,
					TextAlign:  core.TextAlignCenter,
				},
			},
			waveform,
			core.View{
				Style: core.Style{Direction: core.Row, Gap: 10, JustifyContent: core.JustifyCenter},
				Children: []core.Node{
					components.AmButtonSmall("静音", components.ButtonOutline, func() {
						d.Ctrl.SetMuted(!d.Snap.Get().Muted)
					}, "am-voice-mute"),
					components.AmButtonSmall("扬声器", components.ButtonOutline, func() {
						next := !speakerOn.GetUntracked()
						speakerOn.Set(next)
						if d.Ctrl.Duplex != nil {
							route := audio.OutputRouteEarpiece
							if next {
								route = audio.OutputRouteSpeaker
							}
							_ = d.Ctrl.Duplex.SetOutputRoute(route)
						}
					}, "am-voice-route"),
					components.AmButtonSmall("摄像头", components.ButtonOutline, toggleCamera, "am-voice-camera"),
					components.AmButtonSmall("挂断", components.ButtonDanger, func() {
						stopCamera()
						d.Ctrl.StopVoiceRecording()
						d.Pop()
					}, "am-voice-hangup"),
				},
			},
		},
	}

	return core.View{
		TestID: "am-screen-voice",
		Style: core.Style{
			Position:   core.Relative,
			Width:      core.Pct(100),
			Height:     core.Pct(100),
			Background: theme.Bg,
			Overflow:   core.Hidden,
		},
		Children: []core.Node{
			stage.CanvasView(cx, stage.CanvasViewProps{
				Engine:       func() *stage.Engine { return d.StageEngine.Get() },
				Cache:        d.StageCache,
				Background:   bgFunc,
				SingingLevel: func() float64 { return d.Snap.Get().Level },
			}),
			topHUD,
			camPIP,
			bottomControls,
		},
	}
}
