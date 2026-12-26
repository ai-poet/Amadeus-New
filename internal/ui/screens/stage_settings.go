package screens

import (
	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/internal/stage"
	"github.com/ai-poet/amadeus-system-new/internal/ui/components"
	"github.com/ai-poet/amadeus-system-new/internal/ui/theme"
)

// StageSettingsScreen implements /stage-settings (StageSettingsView.vue):
// mini live stage preview, desk/lounge place toggle, auto/manual noon/night switch,
// clickable expression preview chips, and autoBlink/breathing/lipSync switches.
func StageSettingsScreen(cx *core.Scope, d *Deps) core.Node {
	bgFunc := func() string {
		eng := d.StageEngine.Get()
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
		exprButtons = append(exprButtons, components.AmButtonSmall(stage.EmotionLabel(string(e)), components.ButtonOutline, func() {
			if eng := d.StageEngine.Get(); eng != nil {
				go func() { _ = eng.ApplyEmotion(e) }()
			}
		}))
	}

	return components.PageShell("舞台设置", d.Pop, nil,
		core.View{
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
					Engine:       func() *stage.Engine { return d.StageEngine.Get() },
					Cache:        d.StageCache,
					Background:   bgFunc,
					SingingLevel: func() float64 { return d.Snap.Get().Level },
				}),
			},
		},
		components.AmSectionTitle("皮肤与场景"),
		components.AmCard(
			core.View{
				Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 8},
				Children: []core.Node{
					components.AmButtonSmall("默认皮肤", components.ButtonOutline, func() {
						if d.SwitchSkin != nil {
							d.SwitchSkin(stage.SkinDefault)
						}
					}),
					components.AmButtonSmall("圣诞皮肤", components.ButtonOutline, func() {
						if d.SwitchSkin != nil {
							d.SwitchSkin(stage.SkinChristmas)
						}
					}),
					components.AmButtonSmall("休息室", components.ButtonGhost, func() { d.Ctrl.StageBus.SetPlace(stage.SceneLounge) }),
					components.AmButtonSmall("书桌", components.ButtonGhost, func() { d.Ctrl.StageBus.SetPlace(stage.SceneDesk) }),
					components.AmButtonSmall("白天", components.ButtonGhost, func() {
						sc := d.Ctrl.StageBus.Scene()
						d.Ctrl.StageBus.SetScene(sc.Place, stage.SceneNoon, stage.SceneModeManual)
					}),
					components.AmButtonSmall("夜晚", components.ButtonGhost, func() {
						sc := d.Ctrl.StageBus.Scene()
						d.Ctrl.StageBus.SetScene(sc.Place, stage.SceneNight, stage.SceneModeManual)
					}),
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
