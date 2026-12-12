// Package web holds the browser interface: plain HTML, CSS and JavaScript,
// embedded into the binary, so the server needs no files next to it.
package web

import "embed"

// FS holds the interface's files, at the top level: the page, its style and
// scripts, its texts in every language (i18n/), and what installing it as
// an app takes (the manifest, the service worker and the icons, which
// tools/icons draws).
//
//go:embed index.html app.css app.js i18n.js i18n/*.json theme.js sw.js manifest.webmanifest
//go:embed icon.svg icon-192.png icon-512.png icon-maskable-512.png apple-touch-icon.png
var FS embed.FS
