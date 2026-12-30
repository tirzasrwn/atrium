// Package simpleweb embeds the dependency-free chat UI for the Atrium
// simple room. The HTTP layer serves these assets at /chat and /app.js,
// /app.css, /app-font.woff2; all client logic is in the vanilla JS app.js.
package simpleweb

import _ "embed"

//go:embed index.html
var index []byte

//go:embed app.js
var appJS []byte

//go:embed app.css
var appCSS []byte

//go:embed app-font.woff2
var appFont []byte

//go:embed app-mermaid.js
var appMermaid []byte

// Index returns the chat page shell HTML.
func Index() []byte { return index }

// AppJS returns the chat client JavaScript.
func AppJS() []byte { return appJS }

// AppCSS returns the chat stylesheet.
func AppCSS() []byte { return appCSS }

// AppFont returns the embedded FiraCode Nerd Font subset (WOFF2) for the UI.
func AppFont() []byte { return appFont }

// AppMermaid returns the embedded Mermaid IIFE bundle for diagram rendering.
func AppMermaid() []byte { return appMermaid }
