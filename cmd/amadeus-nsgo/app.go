package main

import (
	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"

	_ "github.com/ai-poet/amadeus-system-new/cmd/amadeus-nsgo/locales"
	"github.com/ai-poet/amadeus-system-new/internal/appstate"
	"github.com/ai-poet/amadeus-system-new/internal/media"
	"github.com/ai-poet/amadeus-system-new/internal/platform"
	"github.com/ai-poet/amadeus-system-new/internal/ui"
)

type appOptions struct {
	NoTray          bool
	SkipBoot        bool
	SkipAutoConnect bool
	Desktop         *desktopRuntime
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
