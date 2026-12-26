package screens

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/internal/appstate"
	"github.com/ai-poet/amadeus-system-new/internal/backend"
	"github.com/ai-poet/amadeus-system-new/internal/cloudapi"
	"github.com/ai-poet/amadeus-system-new/internal/ui/components"
	"github.com/ai-poet/amadeus-system-new/internal/ui/theme"
)

// RegisterScreen implements /register (RegisterView.vue): pub-config check,
// GIF captcha + email verification code countdown + register & auto-login.
func RegisterScreen(cx *core.Scope, d *Deps) core.Node {
	username := core.NewSignal(cx, "")
	email := core.NewSignal(cx, "")
	password := core.NewSignal(cx, "")
	captcha := core.NewSignal(cx, "")
	emailCode := core.NewSignal(cx, "")
	captchaID := core.NewSignal(cx, "")
	captchaBytes := newAnySignal[[]byte](cx, nil)
	countdown := core.NewSignal(cx, 0)
	allowReg := core.NewSignal(cx, true)
	errText := core.NewSignal(cx, "")

	refreshCaptcha := func() {
		id := uuid.NewString()
		captchaID.Set(id)
		go func() {
			if data, err := d.Ctrl.API.FetchCaptcha(context.Background(), id); err == nil && len(data) > 0 {
				cx.Post(func() { captchaBytes.Set(data) })
			}
		}()
	}
	refreshCaptcha()

	go func() {
		if cfg, err := d.Ctrl.API.PublicConfig(context.Background()); err == nil && cfg != nil {
			cx.Post(func() { allowReg.Set(cfg.AllowUserRegister) })
		}
	}()

	var tickCountdown func()
	tickCountdown = func() {
		if cx.Disposed() || countdown.GetUntracked() <= 0 {
			return
		}
		cx.AfterFunc(time.Second, func() {
			cur := countdown.GetUntracked()
			if cur > 0 {
				countdown.Set(cur - 1)
				tickCountdown()
			}
		})
	}

	sendCode := func() {
		if countdown.GetUntracked() > 0 {
			return
		}
		em := strings.TrimSpace(email.GetUntracked())
		capCode := strings.TrimSpace(captcha.GetUntracked())
		if em == "" || capCode == "" {
			errText.Set("发送邮箱验证码前请填写邮箱与图形验证码")
			return
		}
		errText.Set("")
		cid := captchaID.GetUntracked()
		go func() {
			err := d.Ctrl.API.SendEmailCode(context.Background(), em, capCode, cid)
			cx.Post(func() {
				if err != nil {
					errText.Set(appstate.UserFacingError(err.Error(), ""))
					refreshCaptcha()
					return
				}
				d.Ctrl.Toast("邮箱验证码已发送", "success")
				countdown.Set(60)
				tickCountdown()
			})
		}()
	}

	submit := func() {
		if !allowReg.GetUntracked() {
			errText.Set("当前服务端暂未开放注册")
			return
		}
		u := strings.TrimSpace(username.GetUntracked())
		em := strings.TrimSpace(email.GetUntracked())
		pw := password.GetUntracked()
		capCode := strings.TrimSpace(captcha.GetUntracked())
		ec := strings.TrimSpace(emailCode.GetUntracked())
		if u == "" || em == "" || pw == "" || capCode == "" || ec == "" {
			errText.Set("请完整填写所有注册字段")
			return
		}
		errText.Set("")
		cid := captchaID.GetUntracked()
		go func() {
			err := d.Ctrl.Auth.Register(context.Background(), cloudapi.RegisterRequest{
				Username:     u,
				Email:        em,
				Password:     pw,
				Captcha:      capCode,
				CaptchaID:    cid,
				EmailCaptcha: ec,
			})
			cx.Post(func() {
				if err != nil {
					errText.Set(appstate.UserFacingError(err.Error(), ""))
					refreshCaptcha()
					return
				}
				d.Ctrl.Prefs.Update(func(pr *appstate.AppPrefs) { pr.BackendMode = backend.ModeCloud })
				d.Ctrl.Toast("注册成功，已自动登录", "success")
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
		TestID: "am-screen-register",
		Style:  core.Style{Width: core.Pct(100), Height: core.Pct(100)},
		Children: []core.Node{
			components.PageShell("注册账号", d.Pop, nil,
				components.AmEmphasisCard(
					core.Input{TestID: "am-reg-username", Placeholder: "用户名", Value: func() string { return username.Get() }, OnChange: func(v string) { username.Set(v) }, Style: theme.InputStyle()},
					core.Input{TestID: "am-reg-email", Placeholder: "邮箱地址", Value: func() string { return email.Get() }, OnChange: func(v string) { email.Set(v) }, Style: theme.InputStyle()},
					core.Input{TestID: "am-reg-password", Placeholder: "设置密码", Masked: true, Value: func() string { return password.Get() }, OnChange: func(v string) { password.Set(v) }, Style: theme.InputStyle()},
					core.View{
						Style: core.Style{Direction: core.Row, Gap: 8, AlignItems: core.AlignCenter},
						Children: []core.Node{
							core.Input{Placeholder: "图形验证码", Value: func() string { return captcha.Get() }, OnChange: func(v string) { captcha.Set(v) }, Style: core.Style{FlexGrow: 1, Background: theme.Surface, BorderWidth: 1, BorderColor: theme.Line, CornerRadius: theme.RadiusCard, Color: theme.TextHi, PlaceholderColor: theme.Text3, FontSize: 14, Padding: core.Symmetric(10, 12), MinHeight: core.Pt(theme.HeightInput)}},
							core.View{
								Style:   core.Style{Width: core.Pt(110), Height: core.Pt(44), Background: theme.SurfaceCard, BorderWidth: 1, BorderColor: theme.LineGold, CornerRadius: 4, Overflow: core.Hidden, JustifyContent: core.JustifyCenter, AlignItems: core.AlignCenter},
								OnPress: func(core.PressEvent) { refreshCaptcha() },
								Children: []core.Node{
									core.Show{
										When: func() bool { return len(captchaBytes.Get()) > 0 },
										Then: func(cx *core.Scope) core.Node {
											return core.Image{SourceFunc: func() core.ImageSource { return core.ImageSource{Data: captchaBytes.Get()} }, ResizeMode: core.Contain, Style: core.Style{Width: core.Pct(100), Height: core.Pct(100)}}
										},
										Else: func(cx *core.Scope) core.Node {
											return core.Text{Content: "刷新", Style: core.Style{Color: theme.GoldDim, FontSize: 11}}
										},
									},
								},
							},
						},
					},
					core.View{
						Style: core.Style{Direction: core.Row, Gap: 8, AlignItems: core.AlignCenter},
						Children: []core.Node{
							core.Input{Placeholder: "邮箱验证码", Value: func() string { return emailCode.Get() }, OnChange: func(v string) { emailCode.Set(v) }, Style: core.Style{FlexGrow: 1, Background: theme.Surface, BorderWidth: 1, BorderColor: theme.Line, CornerRadius: theme.RadiusCard, Color: theme.TextHi, PlaceholderColor: theme.Text3, FontSize: 14, Padding: core.Symmetric(10, 12), MinHeight: core.Pt(theme.HeightInput)}},
							core.View{
								Role:    core.RoleButton,
								Style:   core.Style{Background: theme.GoldSoft, BorderWidth: 1, BorderColor: theme.LineGold, CornerRadius: 4, Padding: core.Symmetric(12, 12)},
								OnPress: func(core.PressEvent) { sendCode() },
								Children: []core.Node{
									core.Text{
										ContentFunc: func() string {
											if c := countdown.Get(); c > 0 {
												return fmt.Sprintf("%ds", c)
											}
											return "发送验证码"
										},
										Style: core.Style{Color: theme.Gold, FontFamily: theme.FontMono, FontSize: 12},
									},
								},
							},
						},
					},
					core.Show{
						When: func() bool { return errText.Get() != "" },
						Then: func(cx *core.Scope) core.Node {
							return core.Text{ContentFunc: func() string { return errText.Get() }, Style: core.Style{Color: theme.Crimson, FontSize: 12}}
						},
					},
					components.AmButton("完成注册", components.ButtonPrimary, submit, "am-reg-submit"),
				),
			),
		},
	}
}
