package web

import (
	"encoding/json"
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

func TestFilesAreEmbedded(t *testing.T) {
	for _, name := range []string{"index.html", "app.css", "app.js", "i18n.js", "i18n/en.json", "theme.js", "sw.js", "manifest.webmanifest",
		"icon.svg", "icon-192.png", "icon-512.png", "icon-maskable-512.png", "apple-touch-icon.png"} {
		data, err := fs.ReadFile(FS, name)
		if err != nil || len(data) == 0 {
			t.Errorf("%s: %v, %d bytes; want the file", name, err, len(data))
		}
	}
}

// The server's Content-Security-Policy forbids inline scripts and styles, so
// the page must not use any: the browser would silently refuse them.
func TestIndexHasNothingTheCSPWouldBlock(t *testing.T) {
	data, err := fs.ReadFile(FS, "index.html")
	if err != nil {
		t.Fatal(err)
	}
	page := string(data)

	for _, tag := range regexp.MustCompile(`(?i)<script[^>]*>`).FindAllString(page, -1) {
		if !strings.Contains(tag, "src=") {
			t.Errorf("inline script %s: move the code into app.js", tag)
		}
	}
	if regexp.MustCompile(`(?i)<style|\sstyle=|\son[a-z]+=`).MatchString(page) {
		t.Error("index.html has an inline style or event handler; use app.css and addEventListener")
	}
}

// app.js finds elements with $("some-id"). A typo, or an element removed from
// index.html, would only show as a broken button in the browser; this test
// catches it.
func TestEveryElementTheScriptUsesExists(t *testing.T) {
	js, err := fs.ReadFile(FS, "app.js")
	if err != nil {
		t.Fatal(err)
	}
	page, err := fs.ReadFile(FS, "index.html")
	if err != nil {
		t.Fatal(err)
	}

	used := regexp.MustCompile(`\$\("([A-Za-z0-9_-]+)"\)`).FindAllStringSubmatch(string(js), -1)
	if len(used) == 0 {
		t.Fatal("found no $(\"...\") in app.js; has the helper been renamed?")
	}
	for _, m := range used {
		if !strings.Contains(string(page), `id="`+m[1]+`"`) {
			t.Errorf("app.js uses $(%q), but index.html has no element with that id", m[1])
		}
	}
}

// The manifest names icons, and the service worker keeps a list of files;
// each must be in FS, or installing the app or opening it offline breaks
// without a word.
func TestManifestAndWorkerFilesExist(t *testing.T) {
	data, err := fs.ReadFile(FS, "manifest.webmanifest")
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Icons []struct {
			Src string `json:"src"`
		} `json:"icons"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatalf("manifest.webmanifest is not JSON: %v", err)
	}
	if len(manifest.Icons) == 0 {
		t.Fatal("the manifest names no icons")
	}
	for _, icon := range manifest.Icons {
		if _, err := fs.Stat(FS, strings.TrimPrefix(icon.Src, "/")); err != nil {
			t.Errorf("manifest icon %s: %v", icon.Src, err)
		}
	}

	sw, err := fs.ReadFile(FS, "sw.js")
	if err != nil {
		t.Fatal(err)
	}
	list := regexp.MustCompile(`const FILES = \[([^\]]*)\]`).FindSubmatch(sw)
	if list == nil {
		t.Fatal("found no FILES list in sw.js; has it been renamed?")
	}
	for _, m := range regexp.MustCompile(`"([^"]+)"`).FindAllSubmatch(list[1], -1) {
		name := strings.TrimPrefix(string(m[1]), "/")
		if name == "" {
			name = "index.html"
		}
		if _, err := fs.Stat(FS, name); err != nil {
			t.Errorf("sw.js keeps %s: %v", m[1], err)
		}
	}
}
