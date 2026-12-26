// Command amadeus-nsgo launches the pure-native NSGo Amadeus application across
// macOS, Windows, Linux, iOS, and Android.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/nsgo-dev/nsgo"
)

const appVersion = "1.0.0"

func main() {
	configPath := flag.String("config", "", "local JSON config (desktop default ~/.amadeus/config.json)")
	noTray := flag.Bool("no-tray", false, "disable desktop system tray hide-on-close")
	flag.Parse()

	if err := desktopLibsCheck(); err != nil {
		fmt.Fprintf(os.Stderr, "amadeus-nsgo: %v\n", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	rt := prepareDesktopRuntime(ctx, *configPath)
	defer rt.Close()

	nsgo.Run(makeApp(appOptions{
		ConfigPath: *configPath,
		NoTray:     *noTray,
		Desktop:    rt,
	}), nsgo.WindowSize(430, 900))
}
