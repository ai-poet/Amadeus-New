# Amadeus System New

> Cloud service & updates: [https://cyberspirit.io](https://cyberspirit.io)

English | [中文](README.md)

A cross-platform AI companion app inspired by *Steins;Gate 0*, built from a single codebase for **macOS, Windows, Linux, iOS, and Android**. EL PSY CONGROO~

## What It Does

- **Animated Character & Chat**: Renders Makise Kurisu with live blinking, lip-sync, expressions, room backgrounds, and outfits. Chat directly on the stage screen or switch to the RINE-style message view with image support.
- **Realtime Voice & Vision**: Low-latency voice conversations and camera photo understanding, with lock-screen background audio capture on Android.
- **Reminders, Alarms & On-Device Memory**: Schedule local reminders and system notifications naturally through conversation, while keeping long-term memory and chat logs stored locally on your device.
- **Ready Out of the Box (Cloud or BYOK)**:
  - **Cloud mode (default)**: Launch and sign in right away with zero local setup.
  - **Local BYOK mode**: Add your own Qwen API key in `config.json` to connect directly to the model and run built-in local tools.

## How It's Built

The app combines a **Go native shell** with an **embedded Vue UI** so every platform shares the exact same interface while keeping real native OS capabilities:

- **UI & Sprite Stage (`web/` — Vue 3, TypeScript, PixiJS 8)**  
  All screens, controls, and layered character animations live in one Vue frontend. Its production bundle (`web/dist`) is embedded directly inside the Go executable.
- **Cross-Platform Shell & Native Capabilities (`cmd/amadeus-nsgo/` — Go, NSGo)**  
  Uses NSGo to host each platform's native window and system WebView, bridging notifications, permissions, photo/file pickers, camera capture, location, clipboard, haptics, keep-awake, and desktop system tray support without needing C/C++ toolchains.
- **In-Process Server & Audio Core (`core/` — Go)**  
  Runs a lightweight loopback HTTP/WebSocket server inside the app. In cloud mode it transparently proxies API and WebSocket traffic; in local BYOK mode it talks directly to realtime AI providers, handles pure-Go Opus audio coding, and schedules local reminders via built-in MCP tools.
- **Android Background Host (`android-host/` — Kotlin)**  
  Adds Android-specific capabilities including full-screen incoming calls over the lock screen, exact alarms, foreground audio capture, and OEM battery-setting shortcuts.

## Project Layout

```text
.
├── web/                 # Vue frontend source and embedded production bundle (web/dist)
├── cmd/amadeus-nsgo/    # Five-platform app entry point, window/tray setup, and native bridge
├── cmd/amadeus-cli/     # Terminal voice/text client
├── core/                # Local server, cloud proxy, realtime session, Opus audio, MCP & reminders
├── internal/platform/   # Bridge between Go core and the Android Kotlin host
├── android-host/        # Android Kotlin host project (background capture, alarms, incoming calls)
└── config.example.json  # Example configuration for local BYOK mode
```

## Quick Start

### 1. Run the App

Install Go 1.27.5+ (no Node.js or C compiler needed to run or build Go binaries):

```bash
cd cmd/amadeus-nsgo
go tool nsgo dev
```

### 2. Edit the UI (Optional)

If you change files in `web/src/`, rebuild `web/dist` before packaging:

```bash
cd web
pnpm install
pnpm test        # Run frontend unit tests
pnpm build       # Output directly to web/dist
```

For live-reloading UI work against a running `amadeus-nsgo` instance (`http://127.0.0.1:39200`):

```bash
cd web
pnpm dev
```

### 3. Build for All Five Platforms

```bash
cd cmd/amadeus-nsgo

go tool nsgo check -target macos_arm64,windows_x64,linux_x64,ios,android_arm64
go tool nsgo build -target macos_arm64,windows_x64,linux_x64,ios,android_arm64

# Build embedded Android AAR for android-host/
go tool nsgo build -embed -target android_arm64
```

### 4. Local BYOK Mode & Flags

Copy `config.example.json` to `~/.amadeus/config.json` (or the app data directory on mobile) and fill in your Qwen API key. On launch, `-mode auto` detects it automatically.

Common flags:
- `-mode auto|cloud|local` — choose backend mode (default `auto`)
- `-config <path>` — path to local config JSON
- `-listen <addr>` — local loopback address (default `127.0.0.1:39200`, falls back to a random port if busy)
- `-web <dir>` — serve an external frontend directory instead of the embedded `web/dist`
- `-no-tray` — disable the desktop system tray

> **Linux runtime note**: Requires GTK 4 and WebKitGTK 6.0 (on Debian/Ubuntu: `sudo apt install libgtk-4-1 libwebkitgtk-6.0-4`).

### 5. Run Go Tests

```bash
go test -count=1 ./core/... ./internal/... ./cmd/...
go vet ./...
```

## Assets & Quality Tradeoffs (2.0.0-alpha-6)

Clarity takes priority over frame rate. In alpha6 the artist's static restored delivery is embedded in the release:

- **960 restored base packs**: `web/public/sprites` uses 960px restored static layers for both default and christmas skins (`packWidth: 960`, `source: restored`, `assetRevision` `a6-default-restored-01` / `a6-christmas-restored-01`). Default has 17 expressions, 49 poses, 302 rig WebPs + 5 gaze WebPs (~11.47 MiB); christmas has 17 expressions and 301 rig WebPs (~11.01 MiB). These are restored from 768, not native 2K or redrawn.
- **Built-in desktop 512/2048 HD pack**: `web/public/sprites-hd/variants.v1.json` exposes 6 restored tiers (default rig/gaze and christmas rig at 512 and 2048; 70.25 MiB net). Desktop builds embed this folder (`web/dist` grows from ~80.9 MiB to ~160.3 MiB, about +79.5 MiB per desktop binary); mobile builds exclude `dist/sprites-hd` in `web/embed_mobile.go` and stay on the 960 base (~+8.9 MiB static only) to keep packages lean.
- **Selection & fallback**: Web (`web/src/app/stage/releasePack.ts`, `useStageEngine`) and Go (`pet_variants.go`) load the pack on demand, verify manifest SHA-256, logical canvas, packWidth, file metadata and references, and fall back to the 960 base on missing/corrupt data. `TierSelector` picks by CSS width × effective DPR and texture budget (mobile 64 MiB → 960 base / 512 when available; desktop 192 MiB → 2048 only when pixel demand >1280 and budget allows), with 20% hysteresis, a 2s steady-state delay and immediate low-power downgrade. Clips remain 23 × 960px at 8fps; backgrounds and transitions are unchanged.
- **Isolation & validation**: christmas has no clips/gaze and never borrows default-skin outfit/clips; `test-only/original_test` and the four unverified `static/` samples stay offline-only. `build-sprites --check` validates static dimensions; `check-variants --check` validates the built-in index and the external dual-entry `release/variants.v1.json` (default paths relative to tier manifests, christmas paths relative to the christmas sub-index root); `verify-delivery.py` verifies all 9 release groups and 1,824 WebPs. `web/scripts/import-release-art.mjs` reproduces the import.
- **Pending**: restored static assets are not native 2K and artist QA is `humanApproved: false`; real-device checks for fingers/side closed mouth, christmas hat top 1px alpha margin, scarf seams, memory, thermal and package size are still required. Version stays 2.0.0-alpha-6 / build 205.

## Credits

Inspired by *Steins;Gate 0*. Thanks to all open-source libraries and contributors.
