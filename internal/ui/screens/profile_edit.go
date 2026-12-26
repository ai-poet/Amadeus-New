package screens

import (
	"context"
	"os"
	"strings"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/internal/ui/components"
	"github.com/ai-poet/amadeus-system-new/internal/ui/theme"
)

// ProfileEditScreen implements /profile/edit (ProfileEditView.vue):
// avatar multipart upload + nickname/birthday/bio editing + PUT /user/info.
func ProfileEditScreen(cx *core.Scope, d *Deps) core.Node {
	u := d.Ctrl.Auth.User()
	initNick, initAvatar, initBirth, initBio := "", "", "", ""
	if u != nil {
		initNick = u.Nickname
		initAvatar = u.Avatar
		initBirth = u.Birthday
		initBio = u.Bio
	}

	nickname := core.NewSignal(cx, initNick)
	avatarURL := core.NewSignal(cx, initAvatar)
	birthday := core.NewSignal(cx, initBirth)
	bio := core.NewSignal(cx, initBio)
	saving := core.NewSignal(cx, false)

	uploadAvatar := func() {
		cx.PickFiles(core.PickFilesOptions{Types: []string{"image/*"}}, func(files []core.File, err error) {
			if err != nil || len(files) == 0 {
				return
			}
			f := files[0]
			go func() {
				if f.Path == "" {
					return
				}
				data, rErr := os.ReadFile(f.Path)
				if rErr != nil || len(data) == 0 {
					return
				}
				url, uErr := d.Ctrl.API.UploadAvatar(context.Background(), data, f.Name)
				cx.Post(func() {
					if uErr != nil {
						d.Ctrl.Toast("上传头像失败: "+uErr.Error(), "error")
						return
					}
					avatarURL.Set(url)
					d.Ctrl.Toast("头像上传成功，请点击保存资料", "success")
				})
			}()
		})
	}

	save := func() {
		if saving.GetUntracked() {
			return
		}
		saving.Set(true)
		patch := map[string]any{
			"nickname": strings.TrimSpace(nickname.GetUntracked()),
			"avatar":   strings.TrimSpace(avatarURL.GetUntracked()),
			"birthday": strings.TrimSpace(birthday.GetUntracked()),
			"bio":      strings.TrimSpace(bio.GetUntracked()),
		}
		go func() {
			err := d.Ctrl.API.UpdateUserInfo(context.Background(), patch)
			if err == nil {
				_, _ = d.Ctrl.Auth.FetchUserInfo(context.Background())
			}
			cx.Post(func() {
				saving.Set(false)
				if err != nil {
					d.Ctrl.Toast("保存失败: "+err.Error(), "error")
					return
				}
				d.Ctrl.Toast("个人资料已更新", "success")
				d.Pop()
			})
		}()
	}

	return components.PageShell("编辑个人资料", d.Pop, nil,
		components.AmEmphasisCard(
			core.View{
				Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifySpaceBetween},
				Children: []core.Node{
					core.Text{
						ContentFunc: func() string {
							if avatarURL.Get() != "" {
								return "已设置头像"
							}
							return "未设置自定义头像"
						},
						Style: core.Style{Color: theme.Text2, FontSize: 13},
					},
					components.AmButtonSmall("上传新头像", components.ButtonOutline, uploadAvatar),
				},
			},
			components.AmSectionTitle("昵称"),
			core.Input{Placeholder: "怎么称呼你", Value: func() string { return nickname.Get() }, OnChange: func(v string) { nickname.Set(v) }, Style: theme.InputStyle()},
			components.AmSectionTitle("生日 (YYYY-MM-DD)"),
			core.Input{Placeholder: "例如 1992-07-25", Value: func() string { return birthday.Get() }, OnChange: func(v string) { birthday.Set(v) }, Style: theme.InputStyle()},
			components.AmSectionTitle("个人简介"),
			core.Input{Placeholder: "写点关于自己的介绍…", Multiline: true, Value: func() string { return bio.Get() }, OnChange: func(v string) { bio.Set(v) }, Style: theme.InputStyle()},
			components.AmButton("保存资料", components.ButtonPrimary, save, "am-profile-save"),
		),
	)
}
