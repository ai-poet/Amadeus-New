package main

import (
	"strings"

	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"

	_ "github.com/ai-poet/amadeus-system-new/cmd/amadeus-nsgo/locales"
	"github.com/ai-poet/amadeus-system-new/internal/appstate"
	"github.com/ai-poet/amadeus-system-new/internal/media"
	"github.com/ai-poet/amadeus-system-new/internal/platform"
	"github.com/ai-poet/amadeus-system-new/internal/ui"
)

type appOptions struct {
	ConfigPath      string
	NoTray          bool
	SkipBoot        bool
	SkipAutoConnect bool
	Desktop         *desktopRuntime
}

// applyConfigPathPrefs applies the CLI -config flag to AppPrefs.LocalConfigPath.
// Precedence: explicit CLI flag (this run) > saved preference > default path.
// 显式 -config 总是覆盖已保存的本地配置路径（返回是否发生变化）；空参数保留已保存偏好。
func applyConfigPathPrefs(prefs *appstate.PrefsStore, configPath string) bool {
	path := strings.TrimSpace(configPath)
	if prefs == nil || path == "" {
		return false
	}
	if strings.TrimSpace(prefs.Get().LocalConfigPath) == path {
		return false
	}
	prefs.Update(func(p *appstate.AppPrefs) {
		p.LocalConfigPath = path
	})
	return true
}

// reminderStarter is the subset of the reminder service the desktop lifecycle drives.
type reminderStarter interface {
	Start()
}

// makeApp builds the cross-platform NSGo App callback mounting the pure native
// Amadeus UI shell across macOS, Windows, Linux, iOS, and Android.
func makeApp(opts appOptions) func(cx *core.Scope) {
	return func(cx *core.Scope) {
		kv := newNSGoKVAdapter(cx)
		secrets := newNSGoSecretAdapter(cx)
		bridge := platform.NewNativeBridge(cx)

		var ctrl *appstate.AppController
		duplex := media.NewDuplexAudio(cx, media.DuplexCallbacks{
			OnCapturePCM16: func(samples []int16) {
				if ctrl != nil {
					ctrl.SendCapturedPCM16(samples)
				}
			},
			OnLevel: func(level float64) {
				if ctrl != nil {
					ctrl.SetLevel(level)
				}
			},
			OnPlaybackEnd: func() {
				if ctrl != nil {
					ctrl.OnPlaybackEnd()
				}
			},
		})
		sfx := media.NewSfxPlayer(cx)
		music := media.NewMusicPlayer(cx, func(st media.MusicState) {
			if ctrl != nil {
				ctrl.UpdateMusicState(st)
			}
		})
		cam := media.NewCameraPipeline(cx)

		ctrl = appstate.NewAppController(appstate.ControllerOptions{
			KV:      kv,
			Secrets: secrets,
			DataDir: cx.DataDir(),
			Bridge:  bridge,
			Duplex:  duplex,
			Sfx:     sfx,
			Music:   music,
			Camera:  cam,
			Desktop: opts.Desktop.Hooks(),
		})
		applyConfigPathPrefs(ctrl.Prefs, opts.ConfigPath)

		cx.Cleanup(func() {
			cam.Stop()
			music.Stop()
			sfx.Stop()
			duplex.Close()
			ctrl.Close()
		})

		var handle *ui.ShellHandle
		root := func(scope *core.Scope) core.Node {
			return ui.AppShell(scope, ui.ShellOptions{
				Ctrl:            ctrl,
				SkipBoot:        opts.SkipBoot,
				SkipAutoConnect: opts.SkipAutoConnect,
				OnReady: func(h *ui.ShellHandle) {
					handle = h
				},
			})
		}

		nsgo.SetMainView(cx, root)

		opts.Desktop.AttachToScope(cx, kv, opts.NoTray, func(path string) {
			if handle != nil {
				handle.NavigateTo(path)
			}
		})
	}
}
