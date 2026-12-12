package api

import (
	"net/http"
	"strings"
	"testing"

	"github.com/vedranw/homemail/internal/mail"
)

var testHTMLOptions = htmlOptions{messageID: 5, contentIDs: map[string]int{"logo1": 1}}

// Each attack must come out harmless: none of the forbidden pieces may be
// left anywhere in the output.
func TestSanitizeHTMLRemovesAttacks(t *testing.T) {
	tests := []struct {
		name      string
		html      string
		forbidden []string
	}{
		{"script", `<p>hi</p><script>alert(1)</script>`, []string{"<script", "alert"}},
		{"event handler", `<img src="x" onerror="alert(1)">`, []string{"onerror", "alert"}},
		{"javascript link", `<a href="javascript:alert(1)">win</a>`, []string{"javascript:", "href"}},
		{"javascript link, mixed case and spaces", `<a href=" JaVaScRiPt:alert(1)">win</a>`, []string{"alert", "href"}},
		{"form", `<form action="https://evil.example/login"><input name="password"><button>Log in</button></form>`,
			[]string{"<form", "<input", "<button", "evil.example"}},
		{"iframe", `<iframe src="https://evil.example"></iframe>`, []string{"<iframe", "evil.example"}},
		{"svg with onload", `<svg onload="alert(1)"><circle r="5"/></svg>`, []string{"<svg", "onload", "alert"}},
		{"meta refresh", `<meta http-equiv="refresh" content="0;url=https://evil.example">`, []string{"<meta", "evil.example"}},
		{"base", `<base href="https://evil.example/">`, []string{"<base", "evil.example"}},
		{"style element", `<style>body{background:url(https://t.example/p.gif)}</style>`, []string{"<style", "t.example"}},
		{"css loading a url", `<p style="color:red;background-image:url(https://t.example/p.gif)">x</p>`, []string{"t.example", "background"}},
		{"css overlay", `<div style="position:fixed;top:0;left:0">fake login</div>`, []string{"position", "fixed"}},
		{"table background", `<table><tr><td background="https://t.example/bg.gif">x</td></tr></table>`, []string{"background", "t.example"}},
		{"srcset", `<img srcset="https://t.example/a.png 2x">`, []string{"srcset", "t.example"}},
		{"relative link into the api", `<a href="/api/messages/2/html">other mail</a>`, []string{"href", "/api/"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := sanitizeHTML(tt.html, testHTMLOptions)
			for _, bad := range tt.forbidden {
				if strings.Contains(strings.ToLower(got), strings.ToLower(bad)) {
					t.Errorf("output still contains %q:\n%s", bad, got)
				}
			}
		})
	}
}

// Ordinary newsletter markup must survive, or mail looks broken.
func TestSanitizeHTMLKeepsFormatting(t *testing.T) {
	tests := []struct {
		name string
		html string
		want string
	}{
		{"text formatting", `<p><b>Big</b> <i>news</i></p>`, `<p><b>Big</b> <i>news</i></p>`},
		{"safe inline styles", `<p style="color:red;font-size:14px">x</p>`, `<p style="color: red; font-size: 14px">x</p>`},
		{"layout tables", `<table bgcolor="#ffffff" cellpadding="0" width="100%"><tr><td align="center">x</td></tr></table>`,
			`<table bgcolor="#ffffff" cellpadding="0" width="100%"><tr><td align="center">x</td></tr></table>`},
		{"old font tags", `<font color="red" face="Arial">x</font>`, `<font color="red" face="Arial">x</font>`},
		{"mailto link", `<a href="mailto:jane@example.com">write</a>`, `<a href="mailto:jane@example.com" rel="nofollow noreferrer">write</a>`},
		{"external link opens in a new tab without a referrer",
			`<a href="https://example.com/news">read</a>`,
			`<a href="https://example.com/news" rel="nofollow noreferrer noopener" target="_blank">read</a>`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := sanitizeHTML(tt.html, testHTMLOptions); got != tt.want {
				t.Errorf("got\n%s\nwant\n%s", got, tt.want)
			}
		})
	}
}

func TestSanitizeHTMLImages(t *testing.T) {
	tests := []struct {
		name        string
		html        string
		allowImages bool
		want        string
	}{
		{"external image blocked", `<img src="https://t.example/p.gif" width="1" height="1">`, false,
			`<img src="" width="1" height="1">`},
		{"external image allowed", `<img src="https://t.example/p.gif">`, true,
			`<img src="https://t.example/p.gif">`},
		{"inline image", `<img src="cid:logo1">`, false, `<img src="/api/messages/5/attachments/1">`},
		{"inline image, escaped name", `<img src="cid:%3Clogo1%3E">`, false, `<img src="/api/messages/5/attachments/1">`},
		{"unknown inline image", `<img src="cid:missing">`, true, `<img src="">`},
		{"image inside the message", `<img src="data:image/png;base64,iVBORw0KGgo=">`, false,
			`<img src="data:image/png;base64,iVBORw0KGgo=">`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			opts := testHTMLOptions
			opts.allowImages = tt.allowImages
			if got := sanitizeHTML(tt.html, opts); got != tt.want {
				t.Errorf("got\n%s\nwant\n%s", got, tt.want)
			}
		})
	}
}

func TestInlineContentIDs(t *testing.T) {
	got := inlineContentIDs([]mail.Attachment{
		{Filename: "plan.pdf"},
		{Filename: "logo.png", ContentID: "logo1", Inline: true},
	})
	if len(got) != 1 || got["logo1"] != 1 {
		t.Errorf("inlineContentIDs = %v, want map[logo1:1]", got)
	}
}

func TestMessageHTMLRoute(t *testing.T) {
	msg := testMessage()
	msg.HTMLBody = `<p>Hi</p><script>alert(1)</script><img src="https://t.example/p.gif">`
	db := &fakeStore{message: msg}

	rec := serve(t, db, http.MethodGet, "/api/messages/5/html")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; body %s", rec.Code, rec.Body)
	}
	body := rec.Body.String()
	if !strings.HasPrefix(body, "<!doctype html>") || !strings.Contains(body, "<p>Hi</p>") {
		t.Errorf("body is not the wrapped message:\n%s", body)
	}
	if strings.Contains(body, "alert") || strings.Contains(body, "t.example") {
		t.Errorf("body is not sanitized:\n%s", body)
	}

	headers := map[string]string{
		"Content-Type":           "text/html; charset=utf-8",
		"X-Content-Type-Options": "nosniff",
		"Referrer-Policy":        "no-referrer",
	}
	for k, want := range headers {
		if got := rec.Header().Get(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
	csp := rec.Header().Get("Content-Security-Policy")
	for _, want := range []string{"default-src 'none'", "img-src 'self' data:;", "form-action 'none'", "sandbox"} {
		if !strings.Contains(csp, want) {
			t.Errorf("Content-Security-Policy = %q, want it to contain %q", csp, want)
		}
	}
	if strings.Contains(csp, "script-src") || strings.Contains(csp, "https:") {
		t.Errorf("Content-Security-Policy = %q allows scripts or external images", csp)
	}
}

func TestMessageHTMLRouteFoldsQuote(t *testing.T) {
	msg := testMessage()
	msg.Subject = "Re: Plan"
	msg.HTMLBody = `<div>Sounds good.</div><div class="gmail_quote">On Monday Jane wrote:<blockquote>Lunch?</blockquote></div>`

	body := serve(t, &fakeStore{message: msg}, http.MethodGet, "/api/messages/5/html").Body.String()

	if !strings.Contains(body, `<details class="quoted"><summary>•••</summary>`) {
		t.Errorf("the old message is not folded:\n%s", body)
	}
	if strings.Contains(body, "gmail_quote") {
		t.Errorf("the mail's own classes got through the sanitizer:\n%s", body)
	}
}

// Only the class of the fold passes, and only on details.
func TestSanitizeHTMLFoldClass(t *testing.T) {
	got := sanitizeHTML(`<details class="quoted x"><summary>a</summary></details><div class="quoted">b</div><details class="quoted" open><summary>c</summary></details>`, testHTMLOptions)
	want := `<details><summary>a</summary></details><div>b</div><details class="quoted" open=""><summary>c</summary></details>`
	if got != want {
		t.Errorf("sanitizeHTML() =\n%s\nwant\n%s", got, want)
	}
}

func TestMessageHTMLRouteStripsPixels(t *testing.T) {
	msg := testMessage()
	msg.HTMLBody = `<p>Sale</p><img src="https://shop.example/sale.jpg" width="600"><img src="https://t.example/o.gif" width="1" height="1">`
	db := &fakeStore{message: msg}

	body := serve(t, db, http.MethodGet, "/api/messages/5/html?images=1").Body.String()
	if strings.Contains(body, "t.example") || !strings.Contains(body, "shop.example/sale.jpg") {
		t.Errorf("want the picture and not the pixel, even with images shown:\n%s", body)
	}

	rec := serve(t, db, http.MethodGet, "/api/messages/5")
	if got := decodeJSON[messageDTO](t, rec.Body.String()).Trackers; got != 1 {
		t.Errorf("trackers = %d, want 1", got)
	}
}

func TestMessageHTMLRouteWithImages(t *testing.T) {
	msg := testMessage()
	msg.HTMLBody = `<img src="https://t.example/p.gif">`

	rec := serve(t, &fakeStore{message: msg}, http.MethodGet, "/api/messages/5/html?images=1")

	if !strings.Contains(rec.Body.String(), `src="https://t.example/p.gif"`) {
		t.Errorf("image was not kept:\n%s", rec.Body)
	}
	if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "img-src 'self' data: https: http:") {
		t.Errorf("Content-Security-Policy = %q, want external images allowed", csp)
	}
}

func TestMessageHTMLRouteErrors(t *testing.T) {
	textOnly := testMessage()
	textOnly.HTMLBody = ""

	tests := []struct {
		name       string
		path       string
		db         *fakeStore
		wantStatus int
		wantError  string
	}{
		{name: "bad images value", path: "/api/messages/5/html?images=maybe", db: &fakeStore{message: testMessage()},
			wantStatus: 400, wantError: "images must be 0 or 1"},
		{name: "no html version", path: "/api/messages/5/html", db: &fakeStore{message: textOnly},
			wantStatus: 404, wantError: "message has no HTML version"},
		{name: "unknown message", path: "/api/messages/6/html", db: &fakeStore{message: testMessage()},
			wantStatus: 404, wantError: "message not found"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := serve(t, tt.db, http.MethodGet, tt.path)

			if rec.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			if got := decodeJSON[errorResponse](t, rec.Body.String()).Error; got != tt.wantError {
				t.Errorf("error = %q, want %q", got, tt.wantError)
			}
		})
	}
}
