// Package contracts embeds the versioned data also imported by the WebView.
package contracts

import _ "embed"

//go:embed abilities.v1.json
var Abilities []byte

//go:embed bridge.ops.v2.json
var BridgeOps []byte

//go:embed bridge.envelope.v2.schema.json
var BridgeSchema []byte
