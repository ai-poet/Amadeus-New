# Embedded Web Frontend (`web/dist`)

`web/dist` contains the production build of the Amadeus Vue frontend (`Amadeus-Webview` `main`), embedded into the Go binary via `//go:embed all:dist` in `web/embed.go` and served by `core/appserver`.

## Rebuilding `web/dist`

From the `Amadeus-Webview` checkout (with `node_modules` installed):

```sh
NODE_OPTIONS=--max-old-space-size=2048 \
VITE_MANAGER_API_BASE=/xiaozhi \
VITE_REALTIME_WS_URL=/xiaozhi/v1 \
VITE_AMADEUS_AGENT_ID=local \
./node_modules/.bin/vite build --outDir /path/to/amadeus-system-new/web/dist --emptyOutDir
```

Notes:
- Same-origin relative URLs (`/xiaozhi` and `/xiaozhi/v1`) let the embedded page talk directly to the local `core/appserver` bound on `127.0.0.1:<port>`.
- `public/sprites` (including default and Christmas skins), `public/static/vendor/libopus.js`, and `public/worklets/pcm-capture.js` are copied into `web/dist` automatically by Vite.
- Remove optional `.gz` sidecars (`find web/dist -name '*.gz' -delete`) to keep the embedded binary smaller.
- At runtime, `cmd/amadeus-nsgo -web /path/to/dist` can override the embedded bundle with an external directory.
- Brand assets (favicon and splash loading image) are localized in `web/dist/brand/` (`Amadeus.png` and `2.gif`) and referenced via relative paths in `web/dist/index.html`, removing external CDN dependencies. Upstream `index.html` still points at the CDN, so keep `web/dist/brand/` and re-apply those path replacements after rebuilding `web/dist`.

## Build notes

- `go.mod` contains `replace github.com/nsgo-dev/nsgo => /workspace/repos/nsgo`: the NSGo shell is a **local path dependency** (a checkout next to this repo on the dev machine), not a published module. CI or any other machine must adjust that `replace` directive (check out `nsgo` and point it at the local checkout, or switch to a published module version) before `go build ./...`.
- `web/dist` is committed/embedded and is not rebuilt by `go build`; rebuild it with the Vite command above when the frontend changes.

## Packaging (`go tool nsgo build`)

- `go.mod` declares `tool github.com/nsgo-dev/nsgo/cmd/nsgo` (the CLI's extra modules are listed as `// indirect` in go.mod and in go.sum), so `go tool nsgo ...` runs the local `nsgo` checkout (the `replace` above pins it to `/workspace/repos/nsgo`). The app's own build (`go build ./...`) does not link any of those CLI-only modules.
- `nsgo.yaml` at the repository root is configured for Linux (`build.output: dist`, `targets: [linux]`, and `build.cgo: [linux_x64, linux_arm64]` because `core/opus` links the system `libopus` through cgo; nsgo defaults native targets to `CGO_ENABLED=0`).
- The `nsgo` tool builds the Go package in the directory that holds `nsgo.yaml` (`go build .` there), but this repository's desktop app lives in `cmd/amadeus-nsgo` and the module root is not a package. `go tool nsgo build` therefore currently stops with `no Go files in /workspace/repos/amadeus-system-new`; until the nsgo tool supports another main package location, build the desktop binary with `go build -o amadeus-nsgo ./cmd/amadeus-nsgo` (cgo/libopus on the host) or move `nsgo.yaml` next to the app's `main` package.
