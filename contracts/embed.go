// Package contracts embeds the versioned data also imported by the WebView.
package contracts

import _ "embed"

//go:embed abilities.v1.json
var Abilities []byte
