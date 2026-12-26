package screens

import (
	"sync"
	"sync/atomic"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/internal/stage"
	"github.com/ai-poet/amadeus-system-new/internal/ui/components"
	"github.com/ai-poet/amadeus-system-new/internal/ui/theme"
)

// StageSettingsScreen implements /stage-settings (StageSettingsView.vue):
// dedicated mini live stage preview, exclusive skin/place/time chips,
// clickable 21-emotion preview chips, and autoBlink/breathing/lipSync switches.
func StageSettingsScreen(cx *core.Scope, d *Deps) core.Node {
	previewEngSig := core.NewSignal[*stage.Engine](cx, nil)
	selectedEmotion := core.NewSignal(cx, d.Snap.Get().Emotion)
	skinSaving := core.NewSignal(cx, stage.SkinID(""))

	var defaultManifest *stage.SpriteManifest
	var mountSeq uint64
	var mountedSkin stage.SkinID
	var previewSeq atomic.Uint64
	var previewRunMu sync.Mutex

	mountPreview := func(skin stage.SkinID) {
		if skin != stage.SkinChristmas {
			skin = stage.SkinDefault
		}
		mountSeq++
		seq := mountSeq
		mountedSkin = skin
		previewSeq.Add(1)

		loadEngine := func(skinManifest, defManifest *stage.SpriteManifest) {
			if seq != mountSeq || cx.Disposed() {
				return
			}
			oldEng := previewEngSig.GetUntracked()
			eng := stage.NewEngine(stage.EngineOptions{
				BaseURL:         skinManifest.BaseURL,
				Manifest:        skinManifest,
				DefaultManifest: defManifest,
				DefaultBaseURL:  defManifest.BaseURL,
				BottomInset:     0,
				Loader:          d.StageCache,
			})
			_ = eng.Mount(398, 260)
			dp := d.Ctrl.StageBus.Display()
			eng.SetAutoBlink(dp.AutoBlink)
			eng.SetBreathing(dp.Breathing)
			// 重挂预览引擎时无条件重放当前选中的情绪（包括 neutral），确保立绘与高亮 chip 一致。
			if sel := selectedEmotion.GetUntracked(); sel != "" {
				_ = eng.PreviewEmotion(sel)
			}
			previewEngSig.Set(eng)
			if d.OnPreviewEngine != nil {
				d.OnPreviewEngine(eng)
			}
			if oldEng != nil {
				oldEng.Destroy()
			}
		}

		readManifest := func(assetURI, baseAsset string, done func(*stage.SpriteManifest)) {
			cx.Run(func() {
				cx.ReadAsset(assetURI, func(data []byte, err error) {
					if seq != mountSeq || cx.Disposed() {
						return
					}
					if err != nil || len(data) == 0 {
						done(nil)
						return
					}
					m, pErr := stage.ParseSpriteManifest(data, baseAsset)
					if pErr != nil {
						done(nil)
						return
					}
					done(m)
				})
			})
		}

		ensureDefault := func(next func(*stage.SpriteManifest)) {
			if defaultManifest != nil {
				next(defaultManifest)
				return
			}
			readManifest("asset:sprites/manifest.json", stage.SpritesBaseAsset, func(m *stage.SpriteManifest) {
				if m == nil {
					m, _ = stage.ParseSpriteManifest([]byte(`{}`), stage.SpritesBaseAsset)
				}
				defaultManifest = m
				next(m)
			})
		}

		ensureDefault(func(defM *stage.SpriteManifest) {
			if seq != mountSeq || cx.Disposed() {
				return
			}
			if skin == stage.SkinChristmas {
				readManifest("asset:sprites/christmas/manifest.json", stage.ChristmasSpritesBaseAsset, func(xM *stage.SpriteManifest) {
					if xM == nil {
						loadEngine(defM, defM)
						return
					}
					loadEngine(xM, defM)
				})
				return
			}
			loadEngine(defM, defM)
		})
	}

	skinMemo := core.NewMemo(cx, func() stage.SkinID {
		sk := d.Snap.Get().Skin
		if sk != stage.SkinChristmas {
			return stage.SkinDefault
		}
		return stage.SkinChristmas
	})

	cx.Effect(func() {
		skin := skinMemo.Get()
		if mountedSkin != skin || previewEngSig.GetUntracked() == nil {
			mountPreview(skin)
		}
	})

	cx.Effect(func() {
		dp := d.Snap.Get().Display
		if eng := previewEngSig.Get(); eng != nil {
			eng.SetAutoBlink(dp.AutoBlink)
			eng.SetBreathing(dp.Breathing)
			if !dp.LipSync {
				eng.CloseMouth()
			}
		}
	})

	cx.Cleanup(func() {
		mountSeq++
		previewSeq.Add(1)
		if d.OnPreviewEngine != nil {
			d.OnPreviewEngine(nil)
		}
		if eng := previewEngSig.GetUntracked(); eng != nil {
			eng.Destroy()
		}
	})

	selectSkin := func(target stage.SkinID) {
		if skinSaving.GetUntracked() != "" || d.Snap.Get().Skin == target || d.SwitchSkin == nil {
			return
		}
		skinSaving.Set(target)
		go func() {
			_ = d.SwitchSkin(target)
			if cx.Disposed() {
				return
			}
			cx.Post(func() {
				if !cx.Disposed() {
					skinSaving.Set("")
				}
			})
		}()
	}

	bgFunc := func() string {
		eng := previewEngSig.Get()
		sc := d.Snap.Get().Scene
		if eng == nil {
			return ""
		}
		p, _ := eng.BackgroundPath(sc.Place, sc.Time)
		return p
	}

	exprButtons := make([]core.Node, 0, len(stage.AllEmotions))
	for _, emo := range stage.AllEmotions {
		e := emo
		exprButtons = append(exprButtons, components.AmToggleChip(
			stage.EmotionLabel(string(e)),
			func() bool { return selectedEmotion.Get() == e },
			func() {
				selectedEmotion.Set(e)
				eng := previewEngSig.GetUntracked()
				if eng == nil {
					d.Ctrl.Toast("预览立绘尚未就绪，请稍候", "error")
					return
				}
				// 仅驱动独立预览引擎，不触碰主舞台引擎；通过序号+互斥锁串行化快速连点，保证最终状态与最后一次点击一致。
				seq := previewSeq.Add(1)
				go func() {
					previewRunMu.Lock()
					defer previewRunMu.Unlock()
					if seq != previewSeq.Load() {
						return
					}
					if err := eng.PreviewEmotion(e); err != nil {
						d.Ctrl.Toast("切换表情失败："+err.Error(), "error")
					}
				}()
			},
			"am-stage-emo-"+string(e),
		))
	}

	return components.PageShell("舞台设置", d.Pop, nil,
		core.View{
			TestID: "am-stage-settings-preview",
			Style: core.Style{
				Width:        core.Pct(100),
				Height:       core.Pt(260),
				BorderWidth:  1,
				BorderColor:  theme.LineGold,
				CornerRadius: 6,
				Overflow:     core.Hidden,
			},
			Children: []core.Node{
				stage.CanvasView(cx, stage.CanvasViewProps{
					TestID:       "am-stage-settings-canvas",
					Engine:       func() *stage.Engine { return previewEngSig.Get() },
					Cache:        d.StageCache,
					Background:   bgFunc,
					SingingLevel: func() float64 { return d.Snap.Get().Level },
					Active: func() bool {
						return d.TopRoute == nil || d.TopRoute() == "stage-settings"
					},
				}),
			},
		},
		components.AmSectionTitle("皮肤与场景"),
		components.AmCard(
			core.View{
				Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 8},
				Children: []core.Node{
					components.AmToggleChip("默认皮肤", func() bool {
						return d.Snap.Get().Skin != stage.SkinChristmas
					}, func() { selectSkin(stage.SkinDefault) }, "am-stage-skin-default"),
					components.AmToggleChip("圣诞皮肤", func() bool {
						return d.Snap.Get().Skin == stage.SkinChristmas
					}, func() { selectSkin(stage.SkinChristmas) }, "am-stage-skin-christmas"),
					components.AmToggleChip("休息室", func() bool {
						return d.Snap.Get().Scene.Place == stage.SceneLounge
					}, func() { d.Ctrl.StageBus.SetPlace(stage.SceneLounge) }, "am-stage-place-lounge"),
					components.AmToggleChip("书桌", func() bool {
						return d.Snap.Get().Scene.Place == stage.SceneDesk
					}, func() { d.Ctrl.StageBus.SetPlace(stage.SceneDesk) }, "am-stage-place-desk"),
					components.AmToggleChip("白天", func() bool {
						return d.Snap.Get().Scene.Time == stage.SceneNoon
					}, func() {
						sc := d.Ctrl.StageBus.Scene()
						d.Ctrl.StageBus.SetScene(sc.Place, stage.SceneNoon, stage.SceneModeManual)
					}, "am-stage-time-noon"),
					components.AmToggleChip("夜晚", func() bool {
						return d.Snap.Get().Scene.Time == stage.SceneNight
					}, func() {
						sc := d.Ctrl.StageBus.Scene()
						d.Ctrl.StageBus.SetScene(sc.Place, stage.SceneNight, stage.SceneModeManual)
					}, "am-stage-time-night"),
				},
			},
			components.AmSwitchRow("时段自动跟随系统时间", "06:00–18:00 白天，其余时间自动切换夜晚", func() bool {
				return d.Snap.Get().Scene.Mode == stage.SceneModeAuto
			}, func(on bool) {
				if on {
					d.Ctrl.StageBus.UseAutoTime()
				} else {
					sc := d.Ctrl.StageBus.Scene()
					d.Ctrl.StageBus.SetScene(sc.Place, sc.Time, stage.SceneModeManual)
				}
			}),
		),
		components.AmSectionTitle("动态表现"),
		components.AmCard(
			components.AmSwitchRow("自动眨眼", "按自然随机间隔眨眼（110ms 闭眼）", func() bool { return d.Snap.Get().Display.AutoBlink }, func(on bool) {
				d.Ctrl.StageBus.SetDisplay(func(p *stage.DisplayPrefs) { p.AutoBlink = on })
			}),
			components.AmSwitchRow("呼吸与微摆", "三通道呼吸、头部微点动与说话摇摆", func() bool { return d.Snap.Get().Display.Breathing }, func(on bool) {
				d.Ctrl.StageBus.SetDisplay(func(p *stage.DisplayPrefs) { p.Breathing = on })
			}),
			components.AmSwitchRow("口型同步", "根据语音音量包络实时驱动张嘴三态", func() bool { return d.Snap.Get().Display.LipSync }, func(on bool) {
				d.Ctrl.StageBus.SetDisplay(func(p *stage.DisplayPrefs) { p.LipSync = on })
			}),
		),
		components.AmSectionTitle("点击预览全部 21 种情绪立绘"),
		components.AmCard(
			core.View{
				Style:    core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 6},
				Children: exprButtons,
			},
		),
	)
}
