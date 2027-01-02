//go:build (darwin && !ios) || windows || (linux && !android)

package main

import (
	"encoding/json"
	"math"
	"math/rand/v2"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/ai-poet/amadeus-system-new/core/host"
)

var petIdleQuips = []string{
	"别光盯着桌面发呆啊，有什么事直接说。",
	"实验进度怎么样了？需要我提醒你什么吗？",
	"哼，叫我出来的话，至少说点有意思的话题吧。",
	"点我可以直接输入，右键可以给我换衣服哦。",
}

const (
	// 整窗尺寸 = 手机本体 + 右侧 34pt 切换列；pet-layer 内容层恰好是手机逻辑尺寸
	// 300×520 / 380×520（见 petScaledWindowSize 与 pet_phone.go 的几何常量）。
	petBaseWidth  = petPhoneWidth + petSwitchWidth
	petBaseHeight = petPhoneHeight
	// Sprite 渲染尺寸（逻辑 1x）：铺满手机屏幕内宽（268 减去左右各 4 内边距）。
	petSpriteWidth      = petPhoneScreenW - 8
	petBubbleDuration   = 6 * time.Second
	petAnimTickInterval = 42 * time.Millisecond

	// 对话态整窗尺寸：加宽手机 380 + 右侧 34pt 切换列。
	petChatWidth  = petChatPhoneWidth + petSwitchWidth
	petChatHeight = petChatPhoneHeight
)

// petSwitchWidth is the width of the right-hand 立绘态↔对话态 switch column.
const petSwitchWidth = core.Points(34)

type petBackgroundKey struct {
	skin  string
	place string
	time  string
}

func (c *desktopPetController) renderPetContent(petScope *core.Scope) core.Node {
	// Persist dragged window position automatically whenever desktop.Frame changes.
	// 同步识别「拎起拖动」倾斜晃动与「贴边停靠探头」视觉态（各平台桌面 WM 的实际边缘
	// 吸附阻尼与多屏任务栏避让仍需真机核对）。
	var movingUntil time.Time
	var saveStop func() bool
	var hasPrevFrame, dragged bool
	var prevFrameX, prevFrameY, anchorX, anchorY core.Points
	var dragOrigin core.WindowFrame
	var dragReceipt dragReceiptTracker
	var pointer core.Point
	var held, wasDocked bool
	var finishMove func()
	cancelMove := func() {
		held = false
		if !dragReceipt.Active() {
			return
		}
		if saveStop != nil {
			saveStop()
			saveStop = nil
		}
		dragged = false
		finishMove = nil
		movingUntil = time.Now().Add(180 * time.Millisecond)
		c.liftedSig.Set(false)
		c.dragDeltaXSig.Set(0)
		c.dockPeekSig.Set(wasDocked)
		text, origin, ok := dragReceipt.Cancel()
		if ok && desktop.CanPlaceWindows(petScope) {
			prevFrameX, prevFrameY = origin.X, origin.Y
			desktop.SetWindowFrame(petScope, origin)
		} else {
			text = dragReceiptFixed
		}
		c.setDragReceiptOnEngine(petDragReceipt{Text: text, Corner: dragReceipt.Corner(), Active: true}, dragReceiptEndDuration)
	}

	petScope.Effect(func() {
		f := desktop.Frame(petScope)
		if f.Width < 120 || f.Height < 120 || !f.Move {
			return
		}
		// 小步慢拖按累计距离判定，窗口初始定位和尺寸变化不触发拎起。
		if !hasPrevFrame || saveStop == nil {
			anchorX, anchorY = prevFrameX, prevFrameY
			dragOrigin = f
			dragOrigin.X, dragOrigin.Y = anchorX, anchorY
		}
		if !hasPrevFrame {
			anchorX, anchorY = f.X, f.Y
			dragOrigin = f
		}
		moved := hasPrevFrame && math.Hypot(float64(f.X-anchorX), float64(f.Y-anchorY)) >= 4
		dx := f.X - prevFrameX
		dy := f.Y - prevFrameY
		prevFrameX, prevFrameY = f.X, f.Y
		hasPrevFrame = true
		if dragged || moved {
			movingUntil = time.Now().Add(180 * time.Millisecond)
			if !c.chatExpanded() {
				wasDragged := dragged
				dragged = true
				wasLifted := c.liftedSig != nil && c.liftedSig.GetUntracked()
				if !wasDragged {
					wasDocked = c.dockPeekSig.GetUntracked()
				}
				c.undockPeekOnEngine()
				if !wasDragged {
					// HANDOFF R05：越过拖动阈值即清空待结算摸/戳候选，且开始拖动只发一次「移动中」
					c.gestureAgg.Reset()
					if text, changed := dragReceipt.Begin(true, dragOrigin, pointer.X, pointer.Y, f.Width, f.Height, held, dx, dy); changed {
						c.setDragReceiptOnEngine(petDragReceipt{
							Text:     text,
							Corner:   dragReceipt.Corner(),
							ShowIcon: dragReceiptShowIconForWidth(petPhoneScreenW*c.petScreenScale(), !c.dragMoveIcon.Empty()),
							Active:   true,
						}, 0)
					}
				} else {
					dragReceipt.UpdateSample(dx, dy)
				}
				if c.liftedSig != nil {
					c.liftedSig.Set(true)
				}
				if c.dragDeltaXSig != nil {
					c.dragDeltaXSig.Set(dx)
				}
				if !wasLifted && (c.hub == nil || !c.hub.Snapshot().IsBusyForProactive()) {
					line := pickPetLiftQuote(c.lastLiftQuote, nil)
					c.lastLiftQuote = line
					if line != "" {
						c.showLocalBubbleWithEmotionOnEngine(line, "surprised", 2500*time.Millisecond)
					}
				}
			}
		}
		x, y, w := float32(f.X), float32(f.Y), f.Width
		if saveStop != nil {
			saveStop()
		}
		finishMove = func() {
			if held && dragged {
				return
			}
			finishMove = nil
			if c.liftedSig != nil {
				c.liftedSig.Set(false)
			}
			if c.dragDeltaXSig != nil {
				c.dragDeltaXSig.Set(0)
			}
			if dragged {
				if text, changed := dragReceipt.Commit(); changed {
					if f.X == dragOrigin.X && f.Y == dragOrigin.Y {
						text = dragReceiptFixed
					}
					c.setDragReceiptOnEngine(petDragReceipt{
						Text:     text,
						Corner:   dragReceipt.Corner(),
						ShowIcon: dragReceiptShowIconForWidth(petPhoneScreenW*c.petScreenScale(), !c.dragMoveIcon.Empty()),
						Active:   true,
					}, dragReceiptEndDuration)
				}
				d := petScope.Env().Display()
				scrLeft := d.VisibleFrame.Origin.X
				scrW := d.VisibleFrame.Size.Width
				if scrW <= 0 {
					scrLeft = d.Frame.Origin.X
					scrW = d.Frame.Size.Width
				}
				if scrW > 0 {
					dock := edgeDockState(core.Points(x), w, scrLeft, scrW, 8, true)
					if c.dockSideSig != nil {
						c.dockSideSig.Set(dock.Side)
					}
					if c.dockPeekSig != nil {
						c.dockPeekSig.Set(dock.Peeking)
					}
				}
			}
			dragged = false
			saveStop = nil
			c.recordFramePosition(x, y)
		}
		// Some system drag loops expose only Frame changes. Preserve the original
		// persistence debounce for those hosts, and wait for release when available.
		saveStop = petScope.AfterFunc(250*time.Millisecond, finishMove)
	})

	// Reactive animation signals (only active while petScope is alive).
	hovered := core.NewSignal(petScope, false)
	draft := core.NewSignal(petScope, "")
	composing := core.NewSignal(petScope, false)
	pendingSubmit := core.NewSignal(petScope, false)
	inputRef := &core.Ref{}

	anim := newPetAnimState(petScope, petAnimConfig{
		sprites:        c.sprites,
		hub:            c.hub,
		skinOverride:   c.skinOverrideSig,
		tickInterval:   petAnimTickInterval,
		phaseStep:      0.062,
		breathAmp:      1.6,
		focusBreathAmp: 0.8,
		blinkJitterMs:  3600,
		dragging:       func() bool { return dragged || time.Now().Before(movingUntil) },
		hoverLiftFn: func() core.Points {
			if hovered.GetUntracked() {
				return -2.0
			}
			return 0
		},
	})

	petScope.Effect(func() {
		minimized := desktop.Minimized(petScope)
		anim.setVisible(!minimized)
		anim.pixels = float64(petSpriteRenderSize(c.petScreenScale())) * float64(petScope.Env().PixelRatio())
		if minimized {
			cancelMove()
		}
	})
	core.Watch(petScope, petScope.Env().Lifecycle, func(state core.Lifecycle) {
		if state != core.LifecycleActive {
			cancelMove()
		}
	})

	// Lightweight ~24fps breathing loop + periodic natural blinking + clip frame advance + bubble expiry.
	var animStop func() bool
	var scheduleTick func()
	scheduleTick = func() {
		if petScope.Disposed() {
			return
		}
		petScope.Run(func() {
			animStop = petScope.AfterFunc(petAnimTickInterval, func() {
				if petScope.Disposed() {
					return
				}
				if !anim.hidden {
					now := anim.step()
					c.flushGestureAggregationOnEngine(c.gestureTimeNow())

					// Expire transient local bubble text and emotion after duration.
					if until := c.bubbleExpireSig.GetUntracked(); !until.IsZero() && now.After(until) {
						c.localBubbleSig.Set("")
						c.localEmotionSig.Set("")
						c.gesturePose.Set("")
						c.bubbleExpireSig.Set(time.Time{})
					}
					// Expire transient R05 drag receipt after commit/cancel.
					if c.dragReceiptExpireSig != nil {
						if until := c.dragReceiptExpireSig.GetUntracked(); !until.IsZero() && now.After(until) {
							c.setDragReceiptOnEngine(petDragReceipt{}, 0)
						}
					}
					// Expire transient camera fingertip glow on pet screen.
					if c.handDotExpireSig != nil {
						if until := c.handDotExpireSig.GetUntracked(); !until.IsZero() && now.After(until) {
							c.handDotSig.Set(petHandDot{})
							c.handDotExpireSig.Set(time.Time{})
						}
					}
					// 摄像头手部离开或久无更新时复位桌宠视线
					c.expireHandGazeOnEngine(c.handTimeNow())
				}
				scheduleTick()
			})
		})
	}
	scheduleTick()
	petScope.Cleanup(func() {
		if animStop != nil {
			animStop()
		}
		if saveStop != nil {
			saveStop()
		}
		c.gestureAgg.Reset()
		dragReceipt.Reset()
		c.setDragReceiptOnEngine(petDragReceipt{}, 0)
		c.undockPeekOnEngine()
		c.liftedSig.Set(false)
		c.dragDeltaXSig.Set(0)
		c.clearHandGazeOnEngine()
		c.sprites.ClearClipCache()
	})

	// Escape collapses the quick input capsule (对话态由右侧按钮或右键菜单收起).
	petScope.OnKey("Escape", func() {
		if c.quickInputSig.GetUntracked() {
			c.quickInputSig.Set(false)
		}
	})

	activeFrame := core.NewMemoFunc(petScope, func() petSpriteFrame {
		var snap StageSnapshot
		if c.hub != nil && c.hub.Signal() != nil {
			snap = c.hub.Signal().Get()
		}
		skin := c.skinOverrideSig.Get()
		if skin == "" {
			skin = snap.Skin
		}
		if skin == "" {
			skin = "default"
		}
		expr := snap.Expression
		hasLocalEmo := false
		if localEmo := strings.TrimSpace(c.localEmotionSig.Get()); localEmo != "" && !snap.Speaking && !snap.InCall && !snap.Recording {
			if until := c.bubbleExpireSig.Get(); until.IsZero() || !time.Now().After(until) {
				expr = localEmo
				if pose := c.gesturePose.Get(); pose != "" && ((localEmo == "happy" && pose == "happy/pose-wave") || (localEmo == "embarrassed" && pose == "blush/pose-shy-clasp")) {
					expr = pose
				}
				hasLocalEmo = true
			}
		}
		// 无 gaze 整图的皮肤（如圣诞皮肤）用现有侧视表情近似跟随手部视线，绝不跨皮回退。
		if !hasLocalEmo && !snap.Speaking && c.handGazeSig != nil && !c.sprites.HasGaze(skin) {
			if gazeDir := c.handGazeSig.Get(); gazeDir != "" {
				if approx := petGazeFallbackExpression(gazeDir); approx != "" {
					expr = approx
				}
			}
		}
		if hovered.Get() && !snap.Speaking && (expr == "" || expr == "neutral" || expr == "normal") {
			expr = "happy"
		}
		lvl := float32(0)
		if snap.Speaking {
			lvl = snap.MouthLevel
			if lvl < 0.16 {
				// Subtle lip motion fallback if speaking=true while level ticks between frames.
				lvl = float32(0.18 + 0.25*math.Abs(math.Sin(anim.phase*2.5)))
			}
		}
		return anim.staticFrame(skin, expr, lvl)
	}, nil)

	activeGazeImage := core.NewMemoFunc(petScope, func() core.ImageSource {
		anim.staticRev.Get()
		if c.handGazeSig == nil || anim.clipActiveSig.Get() {
			return core.ImageSource{}
		}
		gazeDir := strings.TrimSpace(c.handGazeSig.Get())
		if gazeDir == "" {
			return core.ImageSource{}
		}
		var snap StageSnapshot
		if c.hub != nil && c.hub.Signal() != nil {
			snap = c.hub.Signal().Get()
		}
		if snap.Speaking || snap.InCall || snap.LowPower || c.liftedSig.Get() {
			return core.ImageSource{}
		}
		if localEmo := strings.TrimSpace(c.localEmotionSig.Get()); localEmo != "" {
			if until := c.bubbleExpireSig.Get(); until.IsZero() || !time.Now().After(until) {
				return core.ImageSource{}
			}
		}
		skin := c.skinOverrideSig.Get()
		if skin == "" {
			skin = snap.Skin
		}
		if skin == "" {
			skin = "default"
		}
		return c.sprites.GazeFrame(skin, gazeDir)
	}, nil)

	bgKey := core.NewMemo(petScope, func() petBackgroundKey {
		var snap StageSnapshot
		if c.hub != nil && c.hub.Signal() != nil {
			snap = c.hub.Signal().Get()
		}
		skin := snap.Skin
		if skin == "" && c.skinOverrideSig != nil {
			skin = c.skinOverrideSig.Get()
		}
		if skin == "" {
			skin = "default"
		}
		return petBackgroundKey{
			skin:  skin,
			place: snap.ScenePlace,
			time:  snap.SceneTime,
		}
	})

	bubbleText := core.NewMemo(petScope, func() string {
		now := time.Now()
		var snap StageSnapshot
		if c.hub != nil && c.hub.Signal() != nil {
			snap = c.hub.Signal().Get()
		}
		// 1. Timed reminders always take top priority so they are never hidden by idle/sending tips.
		if strings.TrimSpace(snap.ReminderText) != "" && now.Sub(snap.ReminderAt) < 12*time.Second {
			return "⏰ " + strings.TrimSpace(snap.ReminderText)
		}
		local := strings.TrimSpace(c.localBubbleSig.Get())
		localAt := c.localBubbleAt.Get()
		if until := c.bubbleExpireSig.Get(); !until.IsZero() && now.After(until) {
			local = ""
		}
		sub := strings.TrimSpace(snap.Subtitle)
		subActive := sub != "" && (snap.Speaking || now.Sub(snap.SubtitleAt) < petBubbleDuration)

		// 2. If both a live subtitle and a local bubble exist, prefer whichever arrived more recently
		// (so the assistant's reply immediately replaces "正在回应…").
		if subActive && (local == "" || snap.SubtitleAt.After(localAt)) {
			return sub
		}
		if local != "" {
			return local
		}
		return ""
	})

	isRecording := func() bool {
		if c.hub != nil && c.hub.Signal() != nil {
			return c.hub.Signal().Get().Recording
		}
		return false
	}

	submitText := func(raw string) {
		text := strings.TrimSpace(raw)
		if text == "" {
			return
		}
		draft.Set("")
		c.quickInputSig.Set(false)
		c.showLocalBubble("正在回应…", 3*time.Second)
		if c.emitEvent != nil {
			c.emitEvent("pet.quickAction", map[string]any{
				"action": "sendText",
				"text":   text,
			})
		}
	}

	triggerSubmit := func() {
		if composing.GetUntracked() {
			pendingSubmit.Set(true)
			return
		}
		submitText(draft.GetUntracked())
	}

	openContextMenu := func(ev core.ContextMenuEvent) {
		st := c.Status()
		nextSkinLabel := "换装：圣诞服装"
		if st.Skin == "christmas" {
			nextSkinLabel = "换装：默认服装"
		}
		items := []desktop.MenuItem{
			{
				Label:    chatMenuLabel(st.ChatOpen),
				OnSelect: c.ToggleChat,
			},
		}
		// 2-3 桌宠互动手势：开关关闭时这些项不出现在右键菜单里（保持 摸摸她/戳一下 紧随 对话 之后）。
		if c.petGesturesEnabled() {
			items = append(items,
				desktop.MenuItem{
					Label:    petGestureMenuLabelPet,
					OnSelect: func() { c.triggerAggregatedGestureOnEngine(petGesturePet) },
				},
				desktop.MenuItem{
					Label:    petGestureMenuLabelPoke,
					OnSelect: func() { c.triggerAggregatedGestureOnEngine(petGesturePoke) },
				},
				desktop.MenuItem{
					Label:    petGestureMenuLabelWave,
					OnSelect: func() { c.triggerGestureOnEngine(petGestureWave) },
				},
				desktop.MenuItem{
					Label:    petGestureMenuLabelHeart,
					OnSelect: func() { c.triggerGestureOnEngine(petGestureHeart) },
				},
			)
		}
		items = append(items,
			desktop.MenuItem{
				Label: "打开主窗口",
				OnSelect: func() {
					if c.showMain != nil {
						c.showMain()
					}
				},
			},
			desktop.MenuItem{
				Label: "切换快捷输入栏",
				OnSelect: func() {
					c.quickInputSig.Set(!c.quickInputSig.GetUntracked())
				},
			},
			desktop.MenuItem{Separator: true},
			desktop.MenuItem{
				Label:    nextSkinLabel,
				OnSelect: c.ToggleSkin,
			},
			desktop.MenuItem{
				Label:     "始终置顶",
				Checkable: true,
				Checked:   st.AlwaysOnTop,
				OnSelect:  c.ToggleAlwaysOnTop,
			},
			desktop.MenuItem{
				Label:     "全桌面跟随",
				Checkable: true,
				Checked:   st.AllWorkspaces,
				OnSelect:  c.ToggleAllWorkspaces,
			},
			desktop.MenuItem{
				Label:     "锁定鼠标穿透（防误触）",
				Checkable: true,
				Checked:   st.ClickThroughLocked,
				OnSelect:  c.ToggleClickThroughLocked,
			},
			desktop.MenuItem{Separator: true},
			desktop.MenuItem{
				Label: "隐藏桌宠",
				OnSelect: func() {
					_ = c.Hide()
				},
			},
		)
		desktop.PopupMenu(petScope, items, ev.PagePosition, nil)
	}

	spriteLayer := func(getSrc func() core.ImageSource, offsetFn func() core.Transform) core.Node {
		return core.Image{
			SourceFunc:   getSrc,
			ResizeMode:   core.Contain,
			HitTestAlpha: 0.08,
			StyleFunc: func() core.Style {
				st := core.Style{
					Position: core.Absolute,
					Top:      core.Pt(0),
					Left:     core.Pt(0),
					Width:    core.Pct(100),
					Height:   core.Pct(100),
				}
				if offsetFn != nil {
					st.Transform = offsetFn()
				}
				return st
			},
		}
	}

	spriteState := core.Show{
		When: func() bool { return !c.chatOpenSig.Get() },
		Then: func(*core.Scope) core.Node {
			frameNodes := phoneFrameNodes(
				"pet-phone-frame",
				phoneFrameSource,
				petPhoneWidth, petPhoneHeight,
				petPhoneScreenX, petPhoneScreenY, petPhoneScreenW, petPhoneScreenH,
				c.petScreenScale,
				true,
				openContextMenu,
			)
			return core.View{
				TestID: "pet-sprite-state",
				Style: core.Style{
					Position: core.Relative,
					Width:    core.Pct(100),
					Height:   core.Pct(100),
				},
				Children: []core.Node{
					core.View{
						TestID: "pet-phone",
						Style: core.Style{
							Position: core.Relative,
							Width:    core.Pct(100),
							Height:   core.Pct(100),
						},
						Children: append([]core.Node{
							// 1) 屏幕内容层：按手机屏幕开窗裁剪；立绘、气泡、hover 提示、
							//    快捷输入胶囊都包在屏幕里，四角由外框遮住。
							core.View{
								TestID: "pet-phone-screen",
								StyleFunc: func() core.Style {
									s := c.petScreenScale()
									return core.Style{
										Position:       core.Absolute,
										Left:           core.Pt(petPhoneScreenX * s),
										Top:            core.Pt(petPhoneScreenY * s),
										Width:          core.Pt(petPhoneScreenW * s),
										Height:         core.Pt(petPhoneScreenH * s),
										CornerRadius:   petPhoneScreenRadius * s,
										Overflow:       core.Hidden,
										Direction:      core.Column,
										AlignItems:     core.AlignCenter,
										JustifyContent: core.JustifyEnd,
										Padding: core.Edges{
											Top:    6 * s,
											Right:  4 * s,
											Bottom: 8 * s,
											Left:   4 * s,
										},
										Gap: 4,
									}
								},
								Children: []core.Node{
									// 屏幕背景图：与主窗口舞台的 场景/昼夜/皮肤 同步，位于最底层且不拦截指针，
									// 由 pet-phone-screen 的 Overflow: Hidden + CornerRadius 裁切到屏幕内。
									core.Image{
										TestID: "pet-phone-bg",
										SourceFunc: func() core.ImageSource {
											anim.staticRev.Get()
											k := bgKey.Get()
											if c.backgroundFor != nil {
												return c.backgroundFor(k.skin, k.place, k.time)
											}
											return c.sprites.BackgroundFor(k.skin, k.place, k.time)
										},
										ResizeMode: core.Cover,
										Style: core.Style{
											Position:      core.Absolute,
											Left:          core.Pt(0),
											Top:           core.Pt(0),
											Width:         core.Pct(100),
											Height:        core.Pct(100),
											PointerEvents: core.PointerEventsNone,
										},
									},

									// Subtle fingertip glow dot for E2 camera hand-to-pet on the phone screen.
									core.Show{
										When: func() bool { return c.handDotSig != nil && c.handDotSig.Get().Visible },
										Then: func(*core.Scope) core.Node {
											return core.View{
												TestID: "pet-hand-dot",
												Desktop: core.DesktopViewProps{
													WindowDrag: core.WindowDragOff,
												},
												StyleFunc: func() core.Style {
													d := c.handDotSig.Get()
													s := c.petScreenScale()
													dotSize := core.Points(18) * s
													left := core.Points(d.X)*petPhoneScreenW*s - dotSize/2
													top := core.Points(d.Y)*petPhoneScreenH*s - dotSize/2
													bg := core.RGBA(0xFFD700, 0.55)
													border := core.RGBA(0xFFF4C2, 0.90)
													if d.Gesture == petGesturePoke {
														bg = core.RGBA(0xFF7A59, 0.62)
														border = core.RGBA(0xFFD2C4, 0.95)
													}
													return core.Style{
														Position:      core.Absolute,
														Left:          core.Pt(left),
														Top:           core.Pt(top),
														Width:         core.Pt(dotSize),
														Height:        core.Pt(dotSize),
														ZIndex:        5,
														CornerRadius:  dotSize / 2,
														Background:    bg,
														BorderWidth:   1.5,
														BorderColor:   border,
														ShadowColor:   core.RGBA(0xFFD700, 0.75),
														ShadowRadius:  12,
														PointerEvents: core.PointerEventsNone,
													}
												},
											}
										},
									},

									// Top dark-gold subtitle / reminder bubble pinned inside the top of the screen.
									core.Show{
										When: func() bool { return bubbleText.Get() != "" },
										Then: func(*core.Scope) core.Node {
											return core.View{
												TestID: "pet-bubble",
												Desktop: core.DesktopViewProps{
													WindowDrag: core.WindowDragOff,
												},
												OnPress: func(core.PressEvent) {
													if c.showMain != nil {
														c.showMain()
													}
												},
												StyleFunc: func() core.Style {
													s := c.petScreenScale()
													maxW := core.Points(math.Round(float64(petPhoneScreenW-12) * float64(s)))
													if maxW < 80 {
														maxW = 80
													}
													return core.Style{
														Position:     core.Absolute,
														Top:          core.Pt(6 * s),
														Left:         core.Pt(6 * s),
														Right:        core.Pt(6 * s),
														ZIndex:       2,
														MaxWidth:     core.Pt(maxW),
														Direction:    core.Row,
														AlignItems:   core.AlignStart,
														Gap:          7,
														Padding:      core.Symmetric(8, 12),
														Background:   core.RGBA(0x14111B, 0.94),
														BorderWidth:  1,
														BorderColor:  core.RGBA(0xFFD700, 0.50),
														CornerRadius: 12,
														ShadowColor:  core.RGBA(0x000000, 0.58),
														ShadowRadius: 12,
													}
												},
												Children: []core.Node{
													core.View{
														Style: core.Style{
															Width:        core.Pt(3),
															Height:       core.Pt(14),
															Margin:       core.Edges{Top: 2},
															CornerRadius: 2,
															Background:   core.RGB(0xFFD700),
														},
													},
													core.Text{
														TestID:      "pet-bubble-text",
														ContentFunc: bubbleText.Get,
														MaxLines:    3,
														Style: core.Style{
															FlexShrink:   core.Shrink(1),
															Color:        core.RGB(0xF6F0E2),
															FontSize:     12,
															LineHeight:   17,
															TextOverflow: core.EllipsizeTail,
														},
													},
												},
											}
										},
									},

									// Layered WebP character silhouette with pixel alpha hit-testing,
									// borderless WindowDrag, hover reaction, tap-to-toggle capsule, and native right-click menu.
									// It fills the phone screen width and sits at the bottom of the screen.
									core.View{
										TestID: "pet-sprite-stage",
										Desktop: core.DesktopViewProps{
											WindowDrag: core.WindowDragOn,
										},
										OnMouseDown: func(ev core.MouseButtonEvent) {
											if ev.Button == core.MouseButtonLeft {
												pointer, held = ev.PagePosition, true
											}
										},
										OnMouseMove: func(ev core.MouseEvent) {
											if held && !dragged && ev.PressedButton == core.MouseButtonLeft && !desktop.CanPlaceWindows(petScope) &&
												math.Hypot(float64(ev.PagePosition.X-pointer.X), float64(ev.PagePosition.Y-pointer.Y)) >= 4 {
												held = false
												movingUntil = time.Now().Add(250 * time.Millisecond)
												c.gestureAgg.Reset()
												box := petScope.Env().Window()
												c.setDragReceiptOnEngine(petDragReceipt{Active: true, Text: dragReceiptFixed, Corner: oppositeCornerForPointer(pointer.X, pointer.Y, box.Width, box.Height)}, dragReceiptEndDuration)
											}
										},
										OnMouseUp: func(ev core.MouseButtonEvent) {
											if ev.Button != core.MouseButtonLeft {
												return
											}
											if ev.Clicks == 0 {
												cancelMove()
												return
											}
											held = false
											if dragged && finishMove != nil {
												if saveStop != nil {
													saveStop()
												}
												finishMove()
											}
										},
										OnMouseEnter:  func(core.MouseEvent) { hovered.Set(true) },
										OnMouseLeave:  func(core.MouseEvent) { hovered.Set(false) },
										OnContextMenu: openContextMenu,
										OnPress: func(ev core.PressEvent) {
											if dragged || time.Now().Before(movingUntil) {
												return
											}
											if c.dockPeekSig.GetUntracked() {
												c.undockPeekOnEngine()
												return
											}
											if ev.Clicks >= 2 {
												if c.showMain != nil {
													c.showMain()
												}
												return
											}
											next := !c.quickInputSig.GetUntracked()
											c.quickInputSig.Set(next)
											focusing := c.hub != nil && c.hub.Snapshot().Focus
											if !next && !focusing && bubbleText.GetUntracked() == "" {
												c.showLocalBubble(petIdleQuips[rand.IntN(len(petIdleQuips))], 4*time.Second)
											}
										},
										StyleFunc: func() core.Style {
											side := petSpriteRenderSize(c.petScreenScale())
											tf := core.Transform{
												TranslateY: anim.breathY.Get(),
											}
											var opacity core.Opacity
											if c.liftedSig != nil && c.liftedSig.Get() && !petScope.Env().ReduceMotion() && !anim.reduced {
												dx := core.Points(0)
												if c.dragDeltaXSig != nil {
													dx = c.dragDeltaXSig.Get()
												}
												tilt := dragTilt(dragTiltState{
													Dragging: true,
													DeltaX:   dx,
													Phase:    anim.dragPhase.Get(),
												})
												tf.Rotate = tilt.RotateDeg
												tf.TranslateY += tilt.OffsetY
											} else if c.dockPeekSig != nil && c.dockPeekSig.Get() && !c.chatExpanded() {
												ds := edgeDockNone
												if c.dockSideSig != nil {
													ds = c.dockSideSig.Get()
												}
												if ds == edgeDockLeft {
													tf.TranslateX = -core.Points(float32(side) * edgeDockPeekRatio)
													opacity = core.Alpha(edgeDockPeekOpacity)
												} else if ds == edgeDockRight {
													tf.TranslateX = core.Points(float32(side) * edgeDockPeekRatio)
													opacity = core.Alpha(edgeDockPeekOpacity)
												}
											}
											return core.Style{
												Position:  core.Relative,
												Width:     core.Pt(side),
												Height:    core.Pt(side),
												Opacity:   opacity,
												Transform: tf,
											}
										},
										Children: []core.Node{
											core.Show{
												When: func() bool { return !anim.clipActiveSig.Get() && activeGazeImage.Get().Empty() },
												Then: func(*core.Scope) core.Node {
													return core.View{
														TestID: "pet-layered-sprite",
														Style: core.Style{
															Position: core.Absolute,
															Top:      core.Pt(0),
															Left:     core.Pt(0),
															Width:    core.Pct(100),
															Height:   core.Pct(100),
														},
														Children: []core.Node{
															spriteLayer(func() core.ImageSource { return activeFrame.Get().Underlay }, nil),
															spriteLayer(func() core.ImageSource { return activeFrame.Get().Body }, nil),
															spriteLayer(func() core.ImageSource { return activeFrame.Get().Head }, nil),
															spriteLayer(
																func() core.ImageSource { return activeFrame.Get().Mouth },
																func() core.Transform {
																	fr := activeFrame.Get()
																	if fr.MouthOffsetX == 0 && fr.MouthOffsetY == 0 {
																		return core.Transform{}
																	}
																	// Mouth offsets are normalized to the sprite box, so
																	// multiply by the actual rendered side (not the old 236pt).
																	side := float32(petSpriteRenderSize(c.petScreenScale()))
																	return core.Transform{
																		TranslateX: core.Points(fr.MouthOffsetX * side),
																		TranslateY: core.Points(fr.MouthOffsetY * side),
																	}
																},
															),
														},
													}
												},
											},
											core.Show{
												When: func() bool { return !anim.clipActiveSig.Get() && !activeGazeImage.Get().Empty() },
												Then: func(*core.Scope) core.Node {
													return core.Image{
														TestID:       "pet-gaze-layer",
														SourceFunc:   activeGazeImage.Get,
														ResizeMode:   core.Contain,
														HitTestAlpha: 0.08,
														Style: core.Style{
															Position: core.Absolute,
															Top:      core.Pt(0),
															Left:     core.Pt(0),
															Width:    core.Pct(100),
															Height:   core.Pct(100),
														},
													}
												},
											},
											core.Show{
												When: anim.clipActiveSig.Get,
												Then: func(*core.Scope) core.Node {
													return core.Image{
														TestID: "pet-clip-layer",
														SourceFunc: func() core.ImageSource {
															_ = anim.clipRevSig.Get()
															return anim.clipImage
														},
														ResizeMode:   core.Contain,
														HitTestAlpha: 0.08,
														Style: core.Style{
															Position: core.Absolute,
															Top:      core.Pt(0),
															Left:     core.Pt(0),
															Width:    core.Pct(100),
															Height:   core.Pct(100),
														},
													}
												},
											},
										},
									},

									// Alpha8 P0-A R05 拖动回执徽章（置于反侧窗角、不拦截指针、无图标时不占位）。
									core.Show{
										When: func() bool {
											if c.dragReceiptSig == nil {
												return false
											}
											r := c.dragReceiptSig.Get()
											return r.Active && r.Text != ""
										},
										Then: func(*core.Scope) core.Node {
											return core.View{
												TestID: "pet-drag-receipt",
												Desktop: core.DesktopViewProps{
													WindowDrag: core.WindowDragOff,
												},
												StyleFunc: func() core.Style {
													r := c.dragReceiptSig.Get()
													s := c.petScreenScale()
													return dragReceiptCornerStyle(r.Corner, 8*s, 6, false)
												},
												Children: []core.Node{
													core.Show{
														When: func() bool {
															r := c.dragReceiptSig.Get()
															return !r.icon(c.dragMoveIcon).Empty()
														},
														Then: func(*core.Scope) core.Node {
															return core.Image{
																TestID:     "pet-drag-receipt-icon",
																SourceFunc: func() core.ImageSource { return c.dragReceiptSig.Get().icon(c.dragMoveIcon) },
																Style: core.Style{
																	Width:         core.Pt(dragReceiptIconDisplayPoints),
																	Height:        core.Pt(dragReceiptIconDisplayPoints),
																	PointerEvents: core.PointerEventsNone,
																},
															}
														},
													},
													core.Text{
														TestID: "pet-drag-receipt-text",
														ContentFunc: func() string {
															return c.dragReceiptSig.Get().Text
														},
														MaxLines: 1,
														Style: core.Style{
															Color:    core.RGB(0xF6F0E2),
															FontSize: 11,
														},
													},
												},
											}
										},
									},

									// Subtle hover discovery hint pinned cleanly at the bottom of the screen when capsule is closed.
									core.Show{
										When: func() bool { return hovered.Get() && !c.quickInputSig.Get() },
										Then: func(*core.Scope) core.Node {
											return core.View{
												TestID: "pet-hover-hint",
												Desktop: core.DesktopViewProps{
													WindowDrag: core.WindowDragOff,
												},
												OnPress: func(core.PressEvent) {
													c.quickInputSig.Set(true)
												},
												StyleFunc: func() core.Style {
													s := c.petScreenScale()
													return core.Style{
														Position:     core.Absolute,
														Bottom:       core.Pt(8 * s),
														ZIndex:       3,
														Padding:      core.Symmetric(4, 11),
														Background:   core.RGBA(0x13101A, 0.88),
														BorderWidth:  1,
														BorderColor:  core.RGBA(0xFFD700, 0.38),
														CornerRadius: 11,
														ShadowColor:  core.RGBA(0x000000, 0.55),
														ShadowRadius: 8,
													}
												},
												Children: []core.Node{
													core.Text{
														Content: "点我快捷输入 · 右键更多",
														Style: core.Style{
															Color:    core.RGBA(0xEAE2CF, 0.92),
															FontSize: 10,
														},
													},
												},
											}
										},
									},

									// Bottom mini quick-voice / quick-text input capsule:
									// anchored inside the phone screen bottom edge so toggling never jumps Kurisu vertically.
									core.Show{
										When: c.quickInputSig.Get,
										Then: func(*core.Scope) core.Node {
											return core.View{
												TestID: "pet-quick-capsule",
												Desktop: core.DesktopViewProps{
													WindowDrag: core.WindowDragOff,
												},
												StyleFunc: func() core.Style {
													s := c.petScreenScale()
													return core.Style{
														Position:     core.Absolute,
														Left:         core.Pt(6 * s),
														Right:        core.Pt(6 * s),
														Bottom:       core.Pt(6 * s),
														ZIndex:       4,
														Height:       core.Pt(40),
														Direction:    core.Row,
														AlignItems:   core.AlignCenter,
														Gap:          5,
														Padding:      core.Symmetric(4, 6),
														Background:   core.RGBA(0x13101A, 0.96),
														BorderWidth:  1,
														BorderColor:  core.RGBA(0xFFD700, 0.62),
														CornerRadius: 20,
														ShadowColor:  core.RGBA(0x000000, 0.68),
														ShadowRadius: 14,
													}
												},
												Children: []core.Node{
													// Left: one-tap voice listen toggle
													core.View{
														TestID: "pet-voice-btn",
														Desktop: core.DesktopViewProps{
															WindowDrag: core.WindowDragOff,
														},
														OnPress: func(core.PressEvent) {
															if c.emitEvent != nil {
																c.emitEvent("pet.quickAction", map[string]any{"action": "toggleListen"})
															}
														},
														StyleFunc: func() core.Style {
															rec := isRecording()
															bg := core.RGBA(0xFFD700, 0.14)
															border := core.RGBA(0xFFD700, 0.50)
															if rec {
																bg = core.RGB(0xDC143C)
																border = core.RGB(0xFF6B81)
															}
															return core.Style{
																Width:          core.Pt(28),
																Height:         core.Pt(28),
																FlexShrink:     core.Shrink(0),
																CornerRadius:   14,
																Background:     bg,
																BorderWidth:    1,
																BorderColor:    border,
																AlignItems:     core.AlignCenter,
																JustifyContent: core.JustifyCenter,
															}
														},
														Children: []core.Node{
															core.Text{
																ContentFunc: func() string {
																	if isRecording() {
																		return "■"
																	}
																	return "麦"
																},
																StyleFunc: func() core.Style {
																	col := core.RGB(0xFFD700)
																	if isRecording() {
																		col = core.RGB(0xFFFFFF)
																	}
																	return core.Style{
																		Color:      col,
																		FontSize:   11,
																		FontWeight: core.FontWeightSemibold,
																	}
																},
															},
														},
													},
													// Middle: native quick-text core.Input with IME safety
													core.Input{
														TestID:         "pet-quick-input",
														Ref:            inputRef,
														Value:          draft.Get,
														Placeholder:    "跟红莉栖说一句…",
														AutoFocus:      true,
														SubmitBehavior: core.SubmitBehaviorSubmit,
														ReturnKeyType:  core.ReturnKeySend,
														OnChange: func(v string) {
															draft.Set(v)
														},
														OnCompositionChange: func(ev core.Composition) {
															composing.Set(ev.Composing)
															if !ev.Composing && pendingSubmit.GetUntracked() {
																pendingSubmit.Set(false)
																submitText(draft.GetUntracked())
															}
														},
														OnSubmit: func(string) {
															triggerSubmit()
														},
														Style: core.Style{
															FlexGrow:         1,
															FlexShrink:       core.Shrink(1),
															Height:           core.Pt(30),
															Color:            core.RGB(0xF6F0E2),
															PlaceholderColor: core.RGBA(0xB8AE9E, 0.72),
															FontSize:         12,
															Padding:          core.Symmetric(0, 4),
														},
													},
													// Send button: crisp solid-gold pill when text is present
													core.View{
														TestID: "pet-send-btn",
														Desktop: core.DesktopViewProps{
															WindowDrag: core.WindowDragOff,
														},
														OnPress: func(core.PressEvent) {
															triggerSubmit()
														},
														StyleFunc: func() core.Style {
															hasText := strings.TrimSpace(draft.Get()) != ""
															bg := core.RGBA(0xFFD700, 0.14)
															border := core.RGBA(0xFFD700, 0.36)
															if hasText {
																bg = core.RGB(0xFFD700)
																border = core.RGB(0xFFD700)
															}
															return core.Style{
																Width:          core.Pt(32),
																Height:         core.Pt(28),
																FlexShrink:     core.Shrink(0),
																CornerRadius:   14,
																Background:     bg,
																BorderWidth:    1,
																BorderColor:    border,
																AlignItems:     core.AlignCenter,
																JustifyContent: core.JustifyCenter,
															}
														},
														Children: []core.Node{
															core.Text{
																Content: "发",
																StyleFunc: func() core.Style {
																	col := core.RGBA(0xFFD700, 0.72)
																	if strings.TrimSpace(draft.Get()) != "" {
																		col = core.RGB(0x0B090E)
																	}
																	return core.Style{
																		Color:      col,
																		FontSize:   11,
																		FontWeight: core.FontWeightBold,
																	}
																},
															},
														},
													},
													// Right: expand main workbench window
													core.View{
														TestID: "pet-open-main-btn",
														Desktop: core.DesktopViewProps{
															WindowDrag: core.WindowDragOff,
														},
														OnPress: func(core.PressEvent) {
															c.quickInputSig.Set(false)
															if c.showMain != nil {
																c.showMain()
															}
														},
														Style: core.Style{
															Width:          core.Pt(26),
															Height:         core.Pt(26),
															FlexShrink:     core.Shrink(0),
															CornerRadius:   13,
															Background:     core.RGBA(0xFFFFFF, 0.06),
															BorderWidth:    1,
															BorderColor:    core.RGBA(0xFFD700, 0.32),
															AlignItems:     core.AlignCenter,
															JustifyContent: core.JustifyCenter,
														},
														Children: []core.Node{
															core.Text{
																Content: "↗",
																Style: core.Style{
																	Color:    core.RGB(0xFFD700),
																	FontSize: 12,
																},
															},
														},
													},
												},
											}
										},
									},
								},
							},
						}, frameNodes...),
					},
				},
			}
		},
	}

	chatState := core.Show{
		When: func() bool { return c.chatOpenSig.Get() },
		Then: func(chatScope *core.Scope) core.Node {
			url := c.chatPageURL()
			var screenChild core.Node
			if url == "" {
				screenChild = core.View{
					TestID: "pet-chat-unavailable",
					Style: core.Style{
						Width:          core.Pct(100),
						Height:         core.Pct(100),
						AlignItems:     core.AlignCenter,
						JustifyContent: core.JustifyCenter,
						Padding:        core.All(core.Points(16)),
						Background:     core.RGBA(0x0A0A0A, 0.94),
					},
					Children: []core.Node{
						core.Text{
							Content: "聊天页还没准备好，先打开主窗口吧。",
							Style:   core.Style{Color: core.RGB(0xF5EFE0), FontSize: 12},
						},
					},
				}
			} else {
				origin := strings.TrimSuffix(strings.TrimSuffix(url, "/#/pet-chat"), "/?pet=1")
				shim := ""
				if p := c.chatBridgeJS.Load(); p != nil {
					shim = *p
				}
				surface := &webSurface{pet: true, exit: func() { open := false; c.SetChatOpen(&open) }}
				surface.mount = func(a *webAttempt) core.Node {
					return core.WebView{
						TestID:                          "pet-chat-webview",
						Source:                          core.WebSrc(url),
						InjectedJavaScriptBeforeContent: shim,
						MessageOrigins:                  []string{origin},
						Ref:                             &a.ref,
						OnLoad: func(n core.WebNavigation) {
							if !n.Loading && n.URL != "about:blank" {
								a.loaded()
							}
						},
						OnError: func(err error) { reportWebError(err); a.loadError(err) },
						OnMessageFrom: func(msg core.WebMessage) {
							if a.live() {
								c.handleChatBridgeMessage(a, msg.Data)
							}
						},
						Style: core.Style{Width: core.Pct(100), Height: core.Pct(100)},
					}
				}
				screenChild = surface.render(chatScope)
			}
			frameNodes := phoneFrameNodes(
				"pet-chat-phone-frame",
				chatPhoneFrameSource,
				petChatPhoneWidth, petChatPhoneHeight,
				petPhoneScreenX, petPhoneScreenY, petChatPhoneScreenW, petPhoneScreenH,
				nil,
				false,
				nil,
			)
			return core.View{
				TestID: "pet-chat-phone",
				Style: core.Style{
					Position: core.Relative,
					Width:    core.Pct(100),
					Height:   core.Pct(100),
				},
				Children: append([]core.Node{
					// 对话态屏幕开窗：348×420 圆角 14，WebView 填满并裁剪在屏幕内，
					// 外层 chat 手机框遮住四角。
					core.View{
						TestID: "pet-chat-screen",
						Style: core.Style{
							Position:     core.Absolute,
							Left:         core.Pt(petPhoneScreenX),
							Top:          core.Pt(petPhoneScreenY),
							Width:        core.Pt(petChatPhoneScreenW),
							Height:       core.Pt(petPhoneScreenH),
							CornerRadius: petPhoneScreenRadius,
							Overflow:     core.Hidden,
						},
						Children: []core.Node{screenChild},
					},
				}, frameNodes...),
			}
		},
	}

	return core.View{
		TestID: "pet-root",
		Style: core.Style{
			Width:      core.Pct(100),
			Height:     core.Pct(100),
			Direction:  core.Row,
			AlignItems: core.AlignStretch,
		},
		Children: []core.Node{
			// 内容层：立绘态 / 对话态 二选一
			core.View{
				TestID: "pet-layer",
				Style: core.Style{
					// 显式宽高：父行里 flex-grow 子项在 headless/WebKitGTK 下不会 cross-axis
					// 拉伸（见 nsgo internal/layout/style.go alignItems），不写宽高会被压成
					// 0；立绘态与对话态的子层都铺满这一层。
					Width:      core.Pct(100),
					Height:     core.Pct(100),
					FlexGrow:   1,
					FlexShrink: core.Shrink(1),
				},
				Children: []core.Node{spriteState, chatState},
			},
			c.chatSwitchNode(func() bool { return c.chatVisibleSig.Get() }),
		},
	}
}

const (
	petGestureMenuLabelPet   = "摸摸她"
	petGestureMenuLabelPoke  = "戳一下"
	petGestureMenuLabelWave  = "招招手"
	petGestureMenuLabelHeart = "比个心"
)

// chatMenuLabel is the context-menu wording for toggling the chat state.
func chatMenuLabel(open bool) string {
	if open {
		return "收起对话"
	}
	return "打开对话"
}

// chatSwitchNode is the right-hand switch drawn by native NSGo views on top of
// the widget's window: 立绘态 ↔ 对话态. It sits beside the content layer
// (not inside the sprite's WindowDrag stage), and carries WindowDragOff, so a
// mouse click always reaches it — the B-1 drag-region pitfall is avoided by
// construction. The transparent gap around it paints nothing: on Linux/X11 the
// window is only clickable where views draw (WindowPointerPainted) unless the
// switch is drawn, so the whole 44pt column is painted with a subtle track.
func (c *desktopPetController) chatSwitchNode(isChatVisible func() bool) core.Node {
	return core.View{
		TestID: "pet-chat-toggle",
		Role:   core.RoleButton,
		LabelFunc: func() string {
			if isChatVisible() {
				return "收起对话，回到立绘"
			}
			return "展开 RINE 聊天"
		},
		Desktop: core.DesktopViewProps{
			WindowDrag: core.WindowDragOff,
		},
		OnPress: func(core.PressEvent) {
			if c.chatPageURL() == "" {
				// No /pet-chat page known (runtime not booted or standalone
				// render): open the main window's RINE page instead of an
				// empty state.
				if c.showMain != nil {
					c.showMain()
				}
				return
			}
			c.ToggleChat()
		},
		StyleFunc: func() core.Style {
			return core.Style{
				Width:          core.Pt(petSwitchWidth),
				Height:         core.Pct(100),
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifyCenter,
				Background:     core.RGBA(0x000000, 0.001),
			}
		},
		Children: []core.Node{
			core.View{
				TestID: "pet-chat-toggle-pill",
				Role:   core.RoleButton,
				StyleFunc: func() core.Style {
					bg := core.RGBA(0x14111B, 0.94)
					border := core.RGBA(0xFFD700, 0.50)
					if isChatVisible() {
						bg = core.RGBA(0xFFD700, 0.95)
						border = core.RGB(0xFFD700)
					}
					return core.Style{
						Width:          core.Pt(26),
						Height:         core.Pt(56),
						Margin:         core.Edges{Left: 4},
						AlignItems:     core.AlignCenter,
						JustifyContent: core.JustifyCenter,
						Background:     bg,
						BorderWidth:    1,
						BorderColor:    border,
						CornerRadius:   13,
						ShadowColor:    core.RGBA(0x000000, 0.55),
						ShadowRadius:   8,
					}
				},
				Children: []core.Node{
					core.Text{
						TestID: "pet-chat-toggle-icon",
						ContentFunc: func() string {
							if isChatVisible() {
								return "‹"
							}
							return "对\n话"
						},
						StyleFunc: func() core.Style {
							if isChatVisible() {
								return core.Style{
									Color:      core.RGB(0x0B090E),
									FontSize:   17,
									FontWeight: core.FontWeightBold,
								}
							}
							return core.Style{
								Color:      core.RGB(0xFFD700),
								FontSize:   10,
								LineHeight: 13,
								FontWeight: core.FontWeightSemibold,
							}
						},
					},
				},
			},
		},
	}
}

// handleChatBridgeMessage answers the chat page's window.nsgo calls
// (bridge.ready, pet.control) by evaluating deliverPetChatBridgeReply in the
// page. Runs on the engine goroutine (WebView OnMessage).
func (c *desktopPetController) handleChatBridgeMessage(a *webAttempt, data string) {
	chatScope, ref := a.scope, &a.ref
	var req struct {
		ID   string          `json:"id"`
		Op   string          `json:"op"`
		Args json.RawMessage `json:"args"`
	}
	if json.Unmarshal([]byte(data), &req) != nil || req.ID == "" {
		return
	}
	reply := map[string]any{"id": req.ID}
	switch req.Op {
	case "bridge.ready":
		reply["ok"] = true
		reply["result"] = map[string]any{"ok": true, "replayed": 0}
	case "pet.control":
		var r host.PetControlRequest
		_ = json.Unmarshal(req.Args, &r)
		go a.writer(func() {
			st, err := c.Control(r)
			if err != nil {
				reply["ok"] = false
				reply["error"] = map[string]any{"message": err.Error()}
			} else {
				reply["ok"] = true
				reply["result"] = st
			}
			if chatScope == nil || chatScope.Disposed() {
				return
			}
			chatScope.Post(func() {
				ref.Evaluate(deliverPetChatBridgeReply(reply), func(string, error) {})
			})
		})()
	default:
		reply["ok"] = false
		reply["error"] = map[string]any{"message": "bridge op not available in pet window: " + req.Op}
		if chatScope != nil && !chatScope.Disposed() {
			ref.Evaluate(deliverPetChatBridgeReply(reply), func(string, error) {})
		}
		return
	}
	if req.Op == "bridge.ready" {
		ref.Evaluate(deliverPetChatBridgeReply(reply), func(string, error) {})
	}
}
