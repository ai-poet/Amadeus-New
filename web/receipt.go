package web

import "embed"

// ReceiptIcons keeps the native badge available before the frontend is rebuilt.
//
//go:embed public/stickers/receipt/*.webp
var ReceiptIcons embed.FS
