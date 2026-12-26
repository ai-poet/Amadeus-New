package screens

import (
	"context"
	"strings"

	"github.com/google/uuid"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/internal/appstate"
	"github.com/ai-poet/amadeus-system-new/internal/cloudapi"
	"github.com/ai-poet/amadeus-system-new/internal/ui/components"
	"github.com/ai-poet/amadeus-system-new/internal/ui/theme"
)

// RetrievePasswordScreen implements /retrieve-password (RetrievePasswordView.vue).
func RetrievePasswordScreen(cx *core.Scope, d *Deps) core.Node {
	email := core.NewSignal(cx, "")
	captcha := core.NewSignal(cx, "")
	emailCode := core.NewSignal(cx, "")
	newPass := core.NewSignal(cx, "")
	captchaID := core.NewSignal(cx, "")
	captchaBytes := newAnySignal[[]byte](cx, nil)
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

	sendCode := func() {
		em := strings.TrimSpace(email.GetUntracked())
		capCode := strings.TrimSpace(captcha.GetUntracked())
		if em == "" || capCode == "" {
			errText.Set("请先填写邮箱与图形验证码")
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
				d.Ctrl.Toast("验证码已发送至邮箱", "success")
			})
		}()
	}

	submit := func() {
		em := strings.TrimSpace(email.GetUntracked())
		capCode := strings.TrimSpace(captcha.GetUntracked())
		code := strings.TrimSpace(emailCode.GetUntracked())
		pw := newPass.GetUntracked()
		if em == "" || capCode == "" || code == "" || pw == "" {
			errText.Set("请填写全部字段")
			return
		}
		errText.Set("")
		cid := captchaID.GetUntracked()
		go func() {
			err := d.Ctrl.API.RetrievePassword(context.Background(), cloudapi.RetrievePasswordRequest{
				Email:     em,
				Code:      code,
				Password:  pw,
				Captcha:   capCode,
				CaptchaID: cid,
			})
			cx.Post(func() {
				if err != nil {
					errText.Set(appstate.UserFacingError(err.Error(), ""))
					refreshCaptcha()
					return
				}
				d.Ctrl.Toast("密码重置成功，请重新登录", "success")
				d.Pop()
			})
		}()
	}

	return components.PageShell("找回密码", d.Pop, nil,
		components.AmEmphasisCard(
			core.Input{Placeholder: "注册邮箱", Value: func() string { return email.Get() }, OnChange: func(v string) { email.Set(v) }, Style: theme.InputStyle()},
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
					components.AmButtonSmall("发送验证码", components.ButtonOutline, sendCode),
				},
			},
			core.Input{Placeholder: "新密码", Masked: true, Value: func() string { return newPass.Get() }, OnChange: func(v string) { newPass.Set(v) }, Style: theme.InputStyle()},
			core.Show{
				When: func() bool { return errText.Get() != "" },
				Then: func(cx *core.Scope) core.Node {
					return core.Text{ContentFunc: func() string { return errText.Get() }, Style: core.Style{Color: theme.Crimson, FontSize: 12}}
				},
			},
			components.AmButton("重置密码", components.ButtonPrimary, submit, "am-retrieve-submit"),
		),
	)
}
