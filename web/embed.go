package web

import "embed"

// DistFS holds the compiled Svelte 5 SPA assets under dist/.
//
//go:embed all:dist
var DistFS embed.FS
