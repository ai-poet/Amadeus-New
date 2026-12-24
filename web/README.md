# Embedded Web Frontend (`web/dist`)

`web/dist` contains the production build of the Amadeus Vue frontend (`amadeus-system` `main`), embedded into the Go binary via `//go:embed all:dist` in `web/embed.go` and served by `core/appserver`.

## Rebuilding `web/dist`

From the `amadeus-system` checkout (with `node_modules` installed):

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

## Build notes

- `go.mod` contains `replace github.com/nsgo-dev/nsgo => /workspace/repos/nsgo`: the NSGo shell is a **local path dependency** (a checkout next to this repo on the dev machine), not a published module. CI or any other machine must adjust that `replace` directive (check out `nsgo` and point it at the local checkout, or switch to a published module version) before `go build ./...`.
- `web/dist` is committed/embedded and is not rebuilt by `go build`; rebuild it with the Vite command above when the frontend changes.
