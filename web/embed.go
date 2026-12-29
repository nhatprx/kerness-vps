// Package web holds the built UI. Run "npm run build" before compiling.
package web

import "embed"

//go:embed all:dist
var Dist embed.FS
