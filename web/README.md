# Amadeus WebView Frontend (`web/`)

`web/` holds the complete, sanitized Vue 3 + TypeScript + PixiJS 8 WebView frontend maintained directly inside `amadeus-system-new`, alongside its production build output `web/dist/` embedded into the Go binary via `//go:embed all:dist` in [embed.go](file:///Users/huzhiwei/Desktop/Projects/amadeus-system-new/web/embed.go).

## Design & Sanitization

- **Self-contained source**: Built purely from `web/src/app/**` + `web/public/**` (no legacy V1 code, no NaiveUI/Tailwind/Live2D bloat, no `@capacitor/*` or `@capgo/*` plugins).
- **Desensitized**: Zero Sentry DSN, zero external Tencent COS / CDN URLs (brand assets live locally in `web/public/brand/`), zero personal emails, zero staging/internal domains (`http.ts` and `WebSocketManager.ts` default to same-origin `/xiaozhi` and `/xiaozhi/v1`), and zero internal product/backend references.
- **Native capabilities**: Talks to the five-platform NSGo host shell (`cmd/amadeus-nsgo`) via `window.__AMADEUS_NATIVE__` / `window.nsgo.postMessage` and same-origin `/api/system/*`, with graceful Web fallbacks when opened in a regular browser.
- **Tracked `web/dist`**: Kept committed so `go build ./...` and `go tool nsgo build` work out of the box without requiring Node.js.

## Developing, Testing & Building

```sh
cd web
pnpm install
pnpm test        # Vitest unit tests (src/app/**/*.spec.ts)
pnpm typecheck   # vue-tsc --noEmit -p tsconfig.json
pnpm build       # outputs web/dist directly
```

For hot-reload frontend development against a running local `amadeus-nsgo` instance on `http://127.0.0.1:39200`:

```sh
cd web
pnpm dev         # proxies /xiaozhi, /xiaozhi/v1, and /api/system to 127.0.0.1:39200
```

Override the dev proxy target with `VITE_DEV_PROXY_TARGET=http://127.0.0.1:39201`.

At runtime, `amadeus-nsgo -web /path/to/dist` overrides the embedded bundle with an external directory.

## Packaging Five Targets (`go tool nsgo`)

```sh
cd cmd/amadeus-nsgo
go tool nsgo check -target macos_arm64,windows_x64,linux_x64,ios,android_arm64
go tool nsgo build -target macos_arm64,windows_x64,linux_x64,ios,android_arm64
go tool nsgo build -embed -target android_arm64   # produces Amadeus.aar for android-host/
```
