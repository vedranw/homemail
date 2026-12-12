package web

import (
	"io/fs"
	"regexp"
	"testing"
)

// testIDName is how the test ids are written: lowercase words joined by
// dashes, such as message-row or login-submit.
var testIDName = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)

// The data-testid attributes are what the UI tests find elements by
// (Playwright's getByTestId). One in index.html names one element, so it is
// there once; one given in app.js may name many, such as every message-row,
// but not an element of index.html too.
func TestTestIDs(t *testing.T) {
	page, err := fs.ReadFile(FS, "index.html")
	if err != nil {
		t.Fatal(err)
	}
	app, err := fs.ReadFile(FS, "app.js")
	if err != nil {
		t.Fatal(err)
	}

	static := map[string]bool{}
	for _, m := range regexp.MustCompile(`data-testid="([^"]*)"`).FindAllStringSubmatch(string(page), -1) {
		id := m[1]
		if !testIDName.MatchString(id) {
			t.Errorf("index.html: test id %q is not lowercase words joined by dashes", id)
		}
		if static[id] {
			t.Errorf("index.html: test id %q is on more than one element", id)
		}
		static[id] = true
	}
	if len(static) == 0 {
		t.Fatal("index.html has no test ids")
	}

	// "data-testid": "name", or `toast-${kind}`: the fixed part is checked.
	found := 0
	for _, m := range regexp.MustCompile("\"data-testid\": (?:\"([^\"]*)\"|`([^`]*)`)").FindAllStringSubmatch(string(app), -1) {
		found++
		id := m[1]
		if id == "" {
			id = regexp.MustCompile(`\$\{[^}]*\}`).ReplaceAllString(m[2], "x")
		}
		if !testIDName.MatchString(id) {
			t.Errorf("app.js: test id %q is not lowercase words joined by dashes", id)
		}
		if static[id] {
			t.Errorf("app.js: test id %q is also on an element of index.html", id)
		}
	}
	if found == 0 {
		t.Fatal("app.js has no test ids")
	}
}
