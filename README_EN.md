# Amadeus System New

> Cloud service & updates: [https://cyberspirit.io](https://cyberspirit.io)

English | [中文](README.md)

Cross-platform Amadeus client rebuilt with **Go + NSGo Hybrid Mode (WebView embedding sanitized Vue 3 frontend + NSGo five-platform native capabilities)** targeting **macOS, Windows, Linux, iOS, and Android**.

EL PSY CONGROO~

## Repository Layout

```text
.
├── cmd/
│   ├── amadeus-nsgo/    # Five-platform NSGo hybrid client (core.WebView + native bridge + tray/mobile host)
│   └── amadeus-cli/     # Local voice/text CLI client
├── core/                # In-process appserver (dual-mode Cloud Proxy / Local BYOK), MCP, reminders, Omni/Opus core
├── internal/platform/   # Native bridge between Go shell and android-host
├── android-host/        # Android Kotlin host (full-screen incoming calls, exact alarms, 16kHz PCM background capture, OEM guides)
├── web/                 # Self-contained, sanitized Vue 3 + TypeScript + PixiJS 8 WebView source (+ tracked web/dist & embed.go)
└── config.example.json  # Example Local BYOK configuration
```

## Quick Start

### 1. WebView Frontend (`web/`)

`web/` maintains the complete, sanitized Vue 3 WebView source (no `@capacitor/*`, `@capgo/*`, Sentry, or external CDN dependencies). `web/dist` is tracked so Go builds work without Node.js.

```bash
cd web
pnpm install
pnpm test        # Vitest unit tests
pnpm typecheck   # vue-tsc type check
pnpm build       # outputs web/dist (embedded via web/embed.go)
```

For hot-reload frontend development against a running `amadeus-nsgo` on `http://127.0.0.1:39200`:

```bash
cd web
pnpm dev
```

### 2. Five-Platform NSGo Builds (`cmd/amadeus-nsgo`)

Pure Go (`CGO_ENABLED=0`, no C/libopus toolchain required):

```bash
cd cmd/amadeus-nsgo
go tool nsgo dev
go tool nsgo check -target macos_arm64,windows_x64,linux_x64,ios,android_arm64
go tool nsgo build -target macos_arm64,windows_x64,linux_x64,ios,android_arm64
go tool nsgo build -embed -target android_arm64   # produces Amadeus.aar for android-host/
```

### 3. Dual-Mode Backend (Cloud Proxy ↔ Local BYOK)

- Default `-mode auto`:
  - Uses **Local BYOK** when a valid local `config.json` with a Qwen `apiKey` exists (see `config.example.json`).
  - Otherwise uses **Cloud Proxy**, reverse-proxying same-origin `/xiaozhi/*` and `/xiaozhi/v1` to `DefaultCloudManagerURL` / `DefaultCloudWSURL` (overridable via `-ldflags`).

### 4. Tests

```bash
go test -count=1 ./core/... ./internal/... ./cmd/...
go vet ./...
```
