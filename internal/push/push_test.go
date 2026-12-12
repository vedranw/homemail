package push

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func decode(t *testing.T, s string) []byte {
	t.Helper()
	b, err := DecodeKey(s)
	if err != nil {
		t.Fatalf("decode %q: %v", s, err)
	}
	return b
}

// The example of RFC 8291, Appendix A: the same keys, salt and text must
// give the same bytes.
func TestEncryptMatchesRFC8291(t *testing.T) {
	ours, err := ecdh.P256().NewPrivateKey(decode(t, "yfWPiYE-n46HLnH0KqZOF1fJJU3MYrct3AELtAQ-oRw"))
	if err != nil {
		t.Fatal(err)
	}
	sub := Subscription{
		Endpoint: "https://push.example.net/push/JzLQ3raZJfFBR0aqvOMsLrt54w4rJUsV",
		P256dh:   decode(t, "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4"),
		Auth:     decode(t, "BTBZMqHH6r4Tts7J_aSIgg"),
	}
	salt := decode(t, "DGv6ra1nlYgDCS1FRnbzlw")
	plain := []byte("When I grow up, I want to be a watermelon")

	got, err := encrypt(plain, sub, ours, salt)
	if err != nil {
		t.Fatal(err)
	}

	header := decode(t, "DGv6ra1nlYgDCS1FRnbzlwAAEABBBP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A8")
	sealed := decode(t, "8pfeW0KbunFT06SuDKoJH9Ql87S1QUrdirN6GcG7sFz1y1sqLgVi1VhjVkHsUoEsbI_0LpXMuGvnzQ")
	want := append(header, sealed...)
	if !bytes.Equal(got, want) {
		t.Errorf("encrypt() =\n%s\nwant\n%s", b64.EncodeToString(got), b64.EncodeToString(want))
	}
}

// browser is the other side: a key pair and auth secret like a browser's,
// and decryption as the browser does it.
type browser struct {
	key  *ecdh.PrivateKey
	auth []byte
}

func newBrowser(t *testing.T, endpoint string) (*browser, Subscription) {
	t.Helper()
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	auth := make([]byte, 16)
	rand.Read(auth)
	return &browser{key: key, auth: auth}, Subscription{Endpoint: endpoint, P256dh: key.PublicKey().Bytes(), Auth: auth}
}

func (b *browser) decrypt(t *testing.T, body []byte) []byte {
	t.Helper()
	if len(body) < headerLen {
		t.Fatalf("body of %d bytes, shorter than a header", len(body))
	}
	salt, rs, keyLen := body[:16], binary.BigEndian.Uint32(body[16:20]), int(body[20])
	if rs != recordSize || keyLen != 65 {
		t.Fatalf("record size %d, key length %d; want %d, 65", rs, keyLen, recordSize)
	}
	theirPublic := body[21 : 21+keyLen]
	theirs, err := ecdh.P256().NewPublicKey(theirPublic)
	if err != nil {
		t.Fatal(err)
	}
	shared, err := b.key.ECDH(theirs)
	if err != nil {
		t.Fatal(err)
	}
	info := "WebPush: info\x00" + string(b.key.PublicKey().Bytes()) + string(theirPublic)
	ikm, _ := hkdf.Key(sha256.New, shared, b.auth, info, 32)
	cek, _ := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16)
	nonce, _ := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12)
	block, _ := aes.NewCipher(cek)
	gcm, _ := cipher.NewGCM(block)
	record, err := gcm.Open(nil, nonce, body[21+keyLen:], nil)
	if err != nil {
		t.Fatalf("decrypt: %v", err)
	}
	if len(record) == 0 || record[len(record)-1] != 2 {
		t.Fatalf("record does not end in the delimiter 2: %q", record)
	}
	return record[:len(record)-1]
}

func TestEncryptRoundTrip(t *testing.T) {
	b, sub := newBrowser(t, "https://push.example.net/x")
	plain := []byte(`{"title":"Jane Smith","body":"Lunch tomorrow?"}`)

	first, err := Encrypt(plain, sub)
	if err != nil {
		t.Fatal(err)
	}
	second, err := Encrypt(plain, sub)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(first, second) {
		t.Error("two encryptions of the same text are the same; the key and salt must be new each time")
	}
	if got := b.decrypt(t, first); !bytes.Equal(got, plain) {
		t.Errorf("decrypted %q, want %q", got, plain)
	}
}

func TestKeyRoundTrip(t *testing.T) {
	k, err := NewKey()
	if err != nil {
		t.Fatal(err)
	}
	again, err := ParseKey(k.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if again.Public() != k.Public() {
		t.Errorf("public key after ParseKey = %s, want %s", again.Public(), k.Public())
	}
	if len(decode(t, k.Public())) != 65 {
		t.Errorf("public key is not 65 bytes")
	}
	if _, err := ParseKey([]byte("short")); err == nil {
		t.Error("ParseKey of 5 bytes: no error")
	}
}

// pushService is a fake push service. It checks the request the way a real
// one does and keeps what it got.
type pushService struct {
	t      *testing.T
	status int

	got     []byte
	headers http.Header
}

func (p *pushService) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.headers = r.Header.Clone()
	p.got, _ = io.ReadAll(r.Body)
	w.WriteHeader(p.status)
}

// checkVAPID verifies the Authorization header: the token must be signed by
// key, for aud, and not expire later than a day.
func checkVAPID(t *testing.T, header string, key *Key, aud, sub string) {
	t.Helper()
	rest, ok := strings.CutPrefix(header, "vapid t=")
	token, k, ok2 := strings.Cut(rest, ", k=")
	if !ok || !ok2 {
		t.Fatalf("Authorization = %q, want vapid t=..., k=...", header)
	}
	if k != key.Public() {
		t.Errorf("k = %s, want the server's public key %s", k, key.Public())
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("token has %d parts, want 3", len(parts))
	}
	var head struct{ Typ, Alg string }
	if err := json.Unmarshal(decode(t, parts[0]), &head); err != nil || head.Alg != "ES256" {
		t.Errorf("token header = %s, want alg ES256", decode(t, parts[0]))
	}
	var claims struct {
		Aud string `json:"aud"`
		Exp int64  `json:"exp"`
		Sub string `json:"sub"`
	}
	if err := json.Unmarshal(decode(t, parts[1]), &claims); err != nil {
		t.Fatal(err)
	}
	if claims.Aud != aud || claims.Sub != sub {
		t.Errorf("claims aud %q sub %q, want %q and %q", claims.Aud, claims.Sub, aud, sub)
	}
	if exp := time.Unix(claims.Exp, 0); time.Until(exp) <= 0 || time.Until(exp) > 24*time.Hour {
		t.Errorf("token expires at %v, want within a day from now", exp)
	}

	pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), decode(t, k))
	if err != nil {
		t.Fatal(err)
	}
	sig := decode(t, parts[2])
	if len(sig) != 64 {
		t.Fatalf("signature of %d bytes, want 64", len(sig))
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	r, s := new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])
	if !ecdsa.Verify(pub, digest[:], r, s) {
		t.Error("the token's signature does not verify")
	}
}

// newTestSender returns a Sender whose client trusts the test server's
// certificate and, unlike the real one, reaches 127.0.0.1.
func newTestSender(t *testing.T, srv *httptest.Server, contact string) *Sender {
	t.Helper()
	key, err := NewKey()
	if err != nil {
		t.Fatal(err)
	}
	s := New(key, contact)
	s.client = srv.Client()
	return s
}

func TestSend(t *testing.T) {
	svc := &pushService{t: t, status: http.StatusCreated}
	srv := httptest.NewTLSServer(svc)
	defer srv.Close()
	s := newTestSender(t, srv, "https://mail.example.com")
	b, sub := newBrowser(t, srv.URL+"/push/abc")

	payload := []byte(`{"count":1}`)
	err := s.Send(context.Background(), sub, Message{Payload: payload, Topic: "mail-1", TTL: time.Hour, Urgency: "high"})
	if err != nil {
		t.Fatal(err)
	}

	for name, want := range map[string]string{
		"Content-Encoding": "aes128gcm",
		"Content-Type":     "application/octet-stream",
		"TTL":              "3600",
		"Topic":            "mail-1",
		"Urgency":          "high",
	} {
		if got := svc.headers.Get(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	checkVAPID(t, svc.headers.Get("Authorization"), s.Key(), srv.URL, "https://mail.example.com")
	if got := b.decrypt(t, svc.got); !bytes.Equal(got, payload) {
		t.Errorf("the browser decrypted %q, want %q", got, payload)
	}
}

func TestSendAnswers(t *testing.T) {
	tests := []struct {
		status   int
		wantGone bool
		wantErr  bool
	}{
		{http.StatusCreated, false, false},
		{http.StatusOK, false, false},
		{http.StatusNotFound, true, true},
		{http.StatusGone, true, true},
		{http.StatusForbidden, false, true},
		{http.StatusTooManyRequests, false, true},
	}
	for _, tt := range tests {
		t.Run(http.StatusText(tt.status), func(t *testing.T) {
			srv := httptest.NewTLSServer(&pushService{t: t, status: tt.status})
			defer srv.Close()
			s := newTestSender(t, srv, "")
			_, sub := newBrowser(t, srv.URL+"/push/abc")

			err := s.Send(context.Background(), sub, Message{Payload: []byte("{}")})
			if (err != nil) != tt.wantErr || errors.Is(err, ErrGone) != tt.wantGone {
				t.Errorf("Send() error = %v, want error %v, gone %v", err, tt.wantErr, tt.wantGone)
			}
			if err != nil && !tt.wantGone && strings.Contains(err.Error(), "/push/abc") {
				t.Errorf("error %q has the endpoint's path, which identifies the browser", err)
			}
		})
	}
}

func TestSendTooLarge(t *testing.T) {
	srv := httptest.NewTLSServer(&pushService{t: t, status: http.StatusCreated})
	defer srv.Close()
	s := newTestSender(t, srv, "")
	_, sub := newBrowser(t, srv.URL+"/push/abc")

	if err := s.Send(context.Background(), sub, Message{Payload: make([]byte, MaxPayload)}); err != nil {
		t.Errorf("Send() of MaxPayload bytes: %v", err)
	}
	if err := s.Send(context.Background(), sub, Message{Payload: make([]byte, MaxPayload+1)}); !errors.Is(err, ErrTooLarge) {
		t.Errorf("Send() of MaxPayload+1 bytes: error = %v, want ErrTooLarge", err)
	}
}

// The real client refuses to connect to this machine, even to a push
// service that would answer.
func TestSendRefusesLocalAddresses(t *testing.T) {
	svc := &pushService{t: t, status: http.StatusCreated}
	srv := httptest.NewTLSServer(svc)
	defer srv.Close()
	key, _ := NewKey()
	s := New(key, "")
	_, sub := newBrowser(t, srv.URL+"/push/abc")

	err := s.Send(context.Background(), sub, Message{Payload: []byte("{}")})
	if !errors.Is(err, errNotPublic) {
		t.Errorf("Send() to %s: error = %v, want errNotPublic", srv.URL, err)
	}
	if err != nil && strings.Contains(err.Error(), "/push/abc") {
		t.Errorf("error %q has the endpoint's path, which identifies the browser", err)
	}
	if svc.got != nil {
		t.Error("the request reached the server")
	}
}

func TestPublic(t *testing.T) {
	tests := map[string]bool{
		"142.250.180.10":       true, // a Google address
		"2a00:1450:4001::200e": true,
		"127.0.0.1":            false,
		"::1":                  false,
		"10.1.2.3":             false,
		"172.17.0.1":           false, // Docker's network
		"192.168.1.1":          false,
		"100.101.102.103":      false, // Tailscale
		"169.254.169.254":      false, // where clouds keep a machine's secrets
		"fe80::1":              false,
		"fd12:3456::1":         false,
		"0.0.0.0":              false,
		"224.0.0.1":            false,
		"::ffff:127.0.0.1":     false,
		"::ffff:192.168.1.1":   false,
	}
	for ip, want := range tests {
		if got := public(netip.MustParseAddr(ip)); got != want {
			t.Errorf("public(%s) = %v, want %v", ip, got, want)
		}
	}
}

func TestCheck(t *testing.T) {
	_, good := newBrowser(t, "https://fcm.googleapis.com/fcm/send/abc")
	if err := good.Check(); err != nil {
		t.Fatalf("Check() of a good subscription: %v", err)
	}
	tests := map[string]func(s *Subscription){
		"http":           func(s *Subscription) { s.Endpoint = "http://fcm.googleapis.com/fcm/send/abc" },
		"no host":        func(s *Subscription) { s.Endpoint = "https:///abc" },
		"user in it":     func(s *Subscription) { s.Endpoint = "https://me:pw@fcm.googleapis.com/abc" },
		"not a URL":      func(s *Subscription) { s.Endpoint = "fcm.googleapis.com" },
		"too long":       func(s *Subscription) { s.Endpoint = "https://fcm.googleapis.com/" + strings.Repeat("a", maxEndpoint) },
		"short key":      func(s *Subscription) { s.P256dh = s.P256dh[:33] },
		"key off curve":  func(s *Subscription) { s.P256dh = append([]byte{4}, make([]byte, 64)...) },
		"short auth":     func(s *Subscription) { s.Auth = s.Auth[:8] },
		"no auth at all": func(s *Subscription) { s.Auth = nil },
	}
	for name, change := range tests {
		t.Run(name, func(t *testing.T) {
			s := good
			change(&s)
			if err := s.Check(); err == nil {
				t.Error("Check() = nil, want an error")
			}
		})
	}
}

func TestDecodeKeyTakesPadding(t *testing.T) {
	for _, s := range []string{"BTBZMqHH6r4Tts7J_aSIgg", "BTBZMqHH6r4Tts7J_aSIgg=="} {
		if b, err := DecodeKey(s); err != nil || len(b) != 16 {
			t.Errorf("DecodeKey(%q) = %d bytes, %v; want 16 bytes", s, len(b), err)
		}
	}
}
