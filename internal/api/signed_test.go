package api

import (
	"html"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestAttachmentSignature(t *testing.T) {
	key := []byte("test key, 32 bytes long ........")
	now := time.Date(2026, 11, 18, 10, 0, 0, 0, time.UTC)
	query := signAttachment(key, 5, 1, now.Add(time.Hour))
	exp, sig := queryValue(t, query, "exp"), queryValue(t, query, "sig")

	tests := []struct {
		name      string
		key       []byte
		messageID int64
		index     int
		exp, sig  string
		at        time.Time
		want      bool
	}{
		{"as signed", key, 5, 1, exp, sig, now, true},
		{"another attachment", key, 5, 2, exp, sig, now, false},
		{"another message", key, 6, 1, exp, sig, now, false},
		{"later expiry written in", key, 5, 1, "9999999999", sig, now, false},
		{"after it expired", key, 5, 1, exp, sig, now.Add(2 * time.Hour), false},
		{"another server's key", []byte("some other key ................."), 5, 1, exp, sig, now, false},
		{"garbage", key, 5, 1, exp, "not-base64!", now, false},
	}
	for _, tt := range tests {
		if got := validAttachmentSignature(tt.key, tt.messageID, tt.index, tt.exp, tt.sig, tt.at); got != tt.want {
			t.Errorf("%s: valid = %t, want %t", tt.name, got, tt.want)
		}
	}
}

func queryValue(t *testing.T, query, name string) string {
	t.Helper()
	for _, part := range strings.Split(query, "&") {
		if k, v, ok := strings.Cut(part, "="); ok && k == name {
			return v
		}
	}
	t.Fatalf("no %s in %q", name, query)
	return ""
}

func TestInlineImageLoadsWithoutCookie(t *testing.T) {
	// The whole way: the HTML route signs the image's address, and the
	// sandboxed iframe, which sends no cookie, can load it.
	db := attachmentStore(t) // message 5; attachment 1 is the inline logo1 PNG
	db.message.HTMLBody = `<p>Logo: <img src="cid:logo1"></p>`
	router := testEnv{db: db}.router()

	rec := serveWith(router, newRequest(http.MethodGet, "/api/messages/5/html", ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("html: status = %d", rec.Code)
	}
	m := regexp.MustCompile(`src="([^"]+)"`).FindStringSubmatch(rec.Body.String())
	if m == nil || !strings.Contains(m[1], "sig=") {
		t.Fatalf("no signed image address in %s", rec.Body)
	}
	address := html.UnescapeString(m[1]) // &amp; in HTML is & in the address

	rec = serveWith(router, newAnonymousRequest(http.MethodGet, address, ""))
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" {
		t.Errorf("signed image without a cookie: %d %s; want the PNG", rec.Code, rec.Header().Get("Content-Type"))
	}

	// The same address for the next attachment is refused.
	other := strings.Replace(address, "/attachments/1?", "/attachments/0?", 1)
	if rec := serveWith(router, newAnonymousRequest(http.MethodGet, other, "")); rec.Code != http.StatusUnauthorized {
		t.Errorf("signature reused for another attachment: status = %d, want 401", rec.Code)
	}
}

func TestAttachmentWithoutSignatureNeedsLogin(t *testing.T) {
	rec := testEnv{db: attachmentStore(t)}.do(t, newAnonymousRequest(http.MethodGet, "/api/messages/5/attachments/0", ""))
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", rec.Code)
	}
}

// serveWith sends req to router, which keeps its signing key between calls.
func serveWith(router http.Handler, req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}
