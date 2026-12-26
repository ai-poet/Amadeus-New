package screens

import (
	"context"
	"strings"

	"github.com/google/uuid"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/internal/appstate"
	"github.com/ai-poet/amadeus-system-new/internal/backend"
	"github.com/ai-poet/amadeus-system-new/internal/cloudapi"
	"github.com/ai-poet/amadeus-system-new/internal/ui/components"
	"github.com/ai-poet/amadeus-system-new/internal/ui/theme"
)

// LoginScreen implements /login (LoginView.vue): username/email, password, GIF captcha,
// cloud account login, links to register/retrieve-password, and desktop local-mode switch.
func LoginScreen(cx *core.Scope, d *Deps) core.Node {
	username := core.NewSignal(cx, "")
	password := core.NewSignal(cx, "")
	captcha := core.NewSignal(cx, "")
	captchaID := core.NewSignal(cx, "")
	captchaBytes := newAnySignal[[]byte](cx, nil)
	busy := core.NewSignal(cx, false)
	errText := core.NewSignal(cx, "")

	refreshCaptcha := func() {
		id := uuid.NewString()
		captchaID.Set(id)
		go func() {
			data, err := d.Ctrl.API.FetchCaptcha(context.Background(), id)
			if err == nil && len(data) > 0 {
				cx.Post(func() { captchaBytes.Set(data) })
			}
		}()
	}
	refreshCaptcha()

	// 记录离开登录页时取消未完成的兑换登录事务，防止用户放弃登录后被其他账号误兑换。
	cancelPendingRedeemOnAbort := func() {
		if d.Redeem == nil || d.Ctrl == nil {
			return
		}
		if f := d.Redeem.Pending(d.Ctrl); f != nil {
			if d.Ctrl.Auth == nil || !d.Ctrl.Auth.IsLoggedIn() || d.Ctrl.Auth.AuthGeneration() <= f.AuthGen {
				d.Redeem.Cancel(d.Ctrl, f.ID)
			}
		}
	}
	cx.Cleanup(func() {
		cancelPendingRedeemOnAbort()
	})

	onBack := func() {
		cancelPendingRedeemOnAbort()
		if d.Pop != nil {
			d.Pop()
		}
	}

	submit := func() {
		u := strings.TrimSpace(username.GetUntracked())
		p := password.GetUntracked()
		c := strings.TrimSpace(captcha.GetUntracked())
		if u == "" || p == "" || c == "" {
			errText.Set("请完整填写账号、密码与图形验证码")
			return
		}
		busy.Set(true)
		errText.Set("")
		cid := captchaID.GetUntracked()
		go func() {
			err := d.Ctrl.Auth.Login(context.Background(), cloudapi.LoginRequest{
				Username:  u,
				Password:  p,
				Captcha:   c,
				CaptchaID: cid,
			})
			cx.Post(func() {
				busy.Set(false)
				if err != nil {
					errText.Set(appstate.UserFacingError(err.Error(), ""))
					refreshCaptcha()
					return
				}
				d.Ctrl.Prefs.Update(func(pr *appstate.AppPrefs) { pr.BackendMode = backend.ModeCloud })
				d.Ctrl.Toast("登录成功", "success")
				go func() {
					d.Ctrl.Skin.Sync(context.Background())
					_ = d.Ctrl.EnsureSession(context.Background(), "")
					d.Ctrl.SyncNativeAlarms(context.Background())
				}()
				NavigatePostAuth(d)
			})
		}()
	}

	return core.View{
		TestID: "am-screen-login",
		Style:  core.Style{Width: core.Pct(100), Height: core.Pct(100)},
		Children: []core.Node{
			components.PageShell("登录 AMADEUS", onBack, nil,
				core.View{
					Style: core.Style{Direction: core.Column, AlignItems: core.AlignCenter, Padding: core.Symmetric(12, 0), Gap: 8},
					Children: []core.Node{
						core.Image{
							Source:     core.Src("asset:brand/wordmark.webp"),
							ResizeMode: core.Contain,
							Style:      core.Style{Width: core.Pt(160), Height: core.Pt(110)},
						},
						core.Text{
							Content: "CYBER SPIRIT · AMADEUS",
							Style:   core.Style{Color: theme.GoldDim, FontFamily: theme.FontMono, FontSize: 11, LetterSpacingEm: 0.2},
						},
					},
				},
				components.AmEmphasisCard(
					core.Input{
						TestID:      "am-login-username",
						Placeholder: "账号 / 邮箱",
						Value:       func() string { return username.Get() },
						OnChange:    func(v string) { username.Set(v) },
						Style:       theme.InputStyle(),
					},
					core.Input{
						TestID:      "am-login-password",
						Placeholder: "密码",
						Masked:      true,
						Value:       func() string { return password.Get() },
						OnChange:    func(v string) { password.Set(v) },
						Style:       theme.InputStyle(),
					},
					core.View{
						Style: core.Style{Direction: core.Row, Gap: 8, AlignItems: core.AlignCenter},
						Children: []core.Node{
							core.Input{
								TestID:      "am-login-captcha",
								Placeholder: "图形验证码",
								Value:       func() string { return captcha.Get() },
								OnChange:    func(v string) { captcha.Set(v) },
								OnSubmit:    func(string) { submit() },
								Style:       core.Style{FlexGrow: 1, Background: theme.Surface, BorderWidth: 1, BorderColor: theme.Line, CornerRadius: theme.RadiusCard, Color: theme.TextHi, PlaceholderColor: theme.Text3, FontSize: 14, Padding: core.Symmetric(10, 12), MinHeight: core.Pt(theme.HeightInput)},
							},
							core.View{
								TestID:  "am-login-captcha-img",
								Style:   core.Style{Width: core.Pt(116), Height: core.Pt(44), Background: theme.SurfaceCard, BorderWidth: 1, BorderColor: theme.LineGold, CornerRadius: 4, Overflow: core.Hidden, JustifyContent: core.JustifyCenter, AlignItems: core.AlignCenter},
								OnPress: func(core.PressEvent) { refreshCaptcha() },
								Children: []core.Node{
									core.Show{
										When: func() bool { return len(captchaBytes.Get()) > 0 },
										Then: func(cx *core.Scope) core.Node {
											return core.Image{
												SourceFunc: func() core.ImageSource { return core.ImageSource{Data: captchaBytes.Get()} },
												ResizeMode: core.Contain,
												Style:      core.Style{Width: core.Pct(100), Height: core.Pct(100)},
											}
										},
										Else: func(cx *core.Scope) core.Node {
											return core.Text{Content: "刷新验证码", Style: core.Style{Color: theme.GoldDim, FontSize: 11}}
										},
									},
								},
							},
						},
					},
					core.Show{
						When: func() bool { return errText.Get() != "" },
						Then: func(cx *core.Scope) core.Node {
							return core.Text{
								ContentFunc: func() string { return errText.Get() },
								Style:       core.Style{Color: theme.Crimson, FontSize: 12},
							}
						},
					},
					components.AmButton("登录", components.ButtonPrimary, func() {
						if !busy.GetUntracked() {
							submit()
						}
					}, "am-login-submit"),
					core.View{
						Style: core.Style{Direction: core.Row, JustifyContent: core.JustifySpaceBetween},
						Children: []core.Node{
							components.AmButtonSmall("注册新账号", components.ButtonGhost, func() { d.Push("register") }, "am-goto-register"),
							components.AmButtonSmall("忘记密码", components.ButtonGhost, func() { d.Push("retrieve-password") }, "am-goto-retrieve"),
						},
					},
				),
				components.AmCard(
					components.AmSectionTitle("或使用桌面本地直连模式"),
					core.Text{
						Content: "若已配置 ~/.amadeus/config.json，可直接进程内直连本地 core/session，无需登录云端账号。",
						Style:   core.Style{Color: theme.Text2, FontSize: 12},
					},
					components.AmButton("切换本地直连模式", components.ButtonOutline, func() {
						cancelPendingRedeemOnAbort()
						if d.SwitchBackendMode != nil {
							go func() {
								err := d.SwitchBackendMode(context.Background(), backend.ModeLocal)
								cx.Post(func() {
									if err != nil {
										msg := appstate.UserFacingError(err.Error(), "realtime")
										if msg == "" {
											msg = "切换本地直连失败，请检查本地配置文件"
										}
										d.Ctrl.Toast(msg, "error")
										return
									}
									d.Ctrl.Toast("已切换至本地直连模式", "success")
									d.PopToRoot()
								})
							}()
							return
						}
						d.Ctrl.Prefs.Update(func(pr *appstate.AppPrefs) { pr.BackendMode = backend.ModeLocal })
						d.Ctrl.Toast("已切换至本地直连模式", "info")
						go func() { _ = d.Ctrl.EnsureSession(context.Background(), "") }()
						d.PopToRoot()
					}, "am-switch-local-mode"),
				),
			),
		},
	}
}
