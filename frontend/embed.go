// Package frontend contains the UI, shared by the app and ewake-server.
package frontend

import "embed"

//go:embed *.html *.js *.css *.svg
var Files embed.FS
