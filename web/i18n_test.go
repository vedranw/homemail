package web

import (
	"encoding/json"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// texts reads i18n/<code>.json: each key with its text, or with its plural
// forms ({"one": ..., "other": ...}).
func texts(t *testing.T, code string) map[string]any {
	t.Helper()
	data, err := fs.ReadFile(FS, "i18n/"+code+".json")
	if err != nil {
		t.Fatal(err)
	}
	var words map[string]any
	if err := json.Unmarshal(data, &words); err != nil {
		t.Fatalf("i18n/%s.json is not JSON: %v", code, err)
	}
	return words
}

// placeholders returns the {names} of a text, or of all its plural forms.
func placeholders(value any) []string {
	var names []string
	add := func(s string) {
		for _, m := range regexp.MustCompile(`\{(\w+)\}`).FindAllStringSubmatch(s, -1) {
			if !slices.Contains(names, m[1]) {
				names = append(names, m[1])
			}
		}
	}
	switch v := value.(type) {
	case string:
		add(v)
	case map[string]any:
		for _, form := range v {
			if s, ok := form.(string); ok {
				add(s)
			}
		}
	}
	slices.Sort(names)
	return names
}

// Every key that index.html or app.js asks for has an English text. A typo
// in a key would otherwise only show as the key itself, in the browser.
func TestEveryTextHasEnglish(t *testing.T) {
	en := texts(t, "en")
	page, _ := fs.ReadFile(FS, "index.html")
	app, _ := fs.ReadFile(FS, "app.js")
	sw, _ := fs.ReadFile(FS, "sw.js")
	js := append(app, sw...)

	var keys []string
	for _, m := range regexp.MustCompile(`data-i18n(?:-[a-z]+)?="([^"]+)"`).FindAllStringSubmatch(string(page), -1) {
		keys = append(keys, m[1])
	}
	// In app.js a key is a string such as "msg.reply": a word, a dot, a word.
	for _, m := range regexp.MustCompile(`"([a-z]+\.[a-zA-Z]+)"`).FindAllStringSubmatch(string(js), -1) {
		keys = append(keys, m[1])
	}
	// Keys app.js puts together: mailbox.<role>, kind.<kind>, provider.<id>
	// for the providers whose steps the wizard shows, and the answers.
	for _, role := range []string{"inbox", "flagged", "important", "sent", "drafts", "all", "archive", "junk", "trash"} {
		keys = append(keys, "mailbox."+role)
	}
	for _, kind := range []string{"person", "newsletter", "automated", "spam"} {
		keys = append(keys, "kind."+kind)
	}
	for _, id := range []string{"gmail", "google-workspace", "microsoft", "yahoo", "aol", "icloud", "gmx", "fastmail"} {
		keys = append(keys, "provider."+id)
	}
	// What a guest answered, in the calendar and on an invitation.
	for _, answer := range []string{"accepted", "tentative", "declined", "delegated", "needs-action"} {
		keys = append(keys, "answer."+answer, "invite.replied."+answer)
		if answer != "delegated" {
			keys = append(keys, "invite.count."+answer)
		}
	}
	if len(keys) < 100 {
		t.Fatalf("found only %d keys; has the way of finding them broken?", len(keys))
	}
	for _, key := range keys {
		if _, ok := en[key]; !ok {
			t.Errorf("%q has no text in i18n/en.json", key)
		}
	}
}

// Every other language has only keys English has, with the same
// placeholders, and plural forms where English has them. A missing key is
// fine: it shows in English.
func TestTranslationsMatchEnglish(t *testing.T) {
	en := texts(t, "en")
	files, err := fs.Glob(FS, "i18n/*.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		code := strings.TrimSuffix(path.Base(file), ".json")
		if code == "en" {
			continue
		}
		for key, value := range texts(t, code) {
			want, ok := en[key]
			if !ok {
				t.Errorf("%s: %q is not a key of English", file, key)
				continue
			}
			if got, wantNames := placeholders(value), placeholders(want); !slices.Equal(got, wantNames) {
				t.Errorf("%s: %q has placeholders %v, English has %v", file, key, got, wantNames)
			}
			if forms, plural := value.(map[string]any); plural {
				if _, ok := forms["other"]; !ok {
					t.Errorf("%s: %q has no \"other\" form", file, key)
				}
			}
		}
	}
}

// i18n.js offers exactly the languages there is a file for.
func TestLanguagesHaveFiles(t *testing.T) {
	js, err := fs.ReadFile(FS, "i18n.js")
	if err != nil {
		t.Fatal(err)
	}
	list := regexp.MustCompile(`export const languages = \[([^\]]*)\]`).FindSubmatch(js)
	if list == nil {
		t.Fatal("found no languages list in i18n.js")
	}
	var offered []string
	for _, m := range regexp.MustCompile(`"([a-z]+)"`).FindAllSubmatch(list[1], -1) {
		offered = append(offered, string(m[1]))
	}
	files, _ := fs.Glob(FS, "i18n/*.json")
	var have []string
	for _, f := range files {
		have = append(have, strings.TrimSuffix(path.Base(f), ".json"))
	}
	slices.Sort(offered)
	slices.Sort(have)
	if !slices.Equal(offered, have) {
		t.Errorf("i18n.js offers %v, i18n/ has files for %v", offered, have)
	}
}

// Every error code the API sends (abortWithCode in internal/api) has an
// English text, error.<code>: otherwise the interface shows the API's
// English message, which works, but is not translated.
func TestEveryErrorCodeHasEnglish(t *testing.T) {
	en := texts(t, "en")
	files, err := filepath.Glob("../internal/api/*.go")
	if err != nil {
		t.Fatal(err)
	}
	codes := map[string]bool{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		// abortWithCode(c, status, "code", ...), code, msg := "code" where
		// the code is picked first, and return http.StatusX, "code", ...
		// where a function picks it (actionFailure).
		for _, re := range []string{`abortWithCode\(c, [^,]+, "([a-z_]+)"`, `code, (?:msg|params) :?= "([a-z_]+)"`, `return http\.Status\w+, "([a-z_]+)"`} {
			for _, m := range regexp.MustCompile(re).FindAllStringSubmatch(string(src), -1) {
				codes[m[1]] = true
			}
		}
	}
	if len(codes) < 30 {
		t.Fatalf("found only %d error codes; has the way of finding them broken?", len(codes))
	}
	for code := range codes {
		if _, ok := en["error."+code]; !ok {
			t.Errorf("the API sends code %q, but i18n/en.json has no error.%s", code, code)
		}
	}
}
