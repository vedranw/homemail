package secret

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"testing"
)

func newBox(t *testing.T) *Box {
	t.Helper()
	b, err := New(bytes.Repeat([]byte{7}, KeySize))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestSealOpen(t *testing.T) {
	b := newBox(t)
	sealed := b.Seal([]byte("app password"), "jane@example.com")
	if bytes.Contains(sealed, []byte("app password")) {
		t.Fatal("sealed data contains the plaintext")
	}
	got, err := b.Open(sealed, "jane@example.com")
	if err != nil || string(got) != "app password" {
		t.Fatalf("Open = %q, %v", got, err)
	}

	// The same password twice gives different bytes: the nonce is random.
	if bytes.Equal(sealed, b.Seal([]byte("app password"), "jane@example.com")) {
		t.Error("two seals of the same password are equal")
	}
}

func TestOpenRefuses(t *testing.T) {
	b := newBox(t)
	sealed := b.Seal([]byte("app password"), "jane@example.com")

	other, err := New(bytes.Repeat([]byte{8}, KeySize))
	if err != nil {
		t.Fatal(err)
	}
	changed := bytes.Clone(sealed)
	changed[len(changed)-1] ^= 1

	tests := map[string]func() ([]byte, error){
		"another key":     func() ([]byte, error) { return other.Open(sealed, "jane@example.com") },
		"another account": func() ([]byte, error) { return b.Open(sealed, "john@example.com") },
		"changed data":    func() ([]byte, error) { return b.Open(changed, "jane@example.com") },
		"too short":       func() ([]byte, error) { return b.Open(sealed[:5], "jane@example.com") },
	}
	for name, open := range tests {
		if _, err := open(); !errors.Is(err, ErrWrongKey) {
			t.Errorf("%s: err = %v, want ErrWrongKey", name, err)
		}
	}
}

func TestParseKey(t *testing.T) {
	key := make([]byte, KeySize)
	rand.Read(key)
	got, err := ParseKey(" " + base64.StdEncoding.EncodeToString(key) + "\n")
	if err != nil || !bytes.Equal(got, key) {
		t.Errorf("ParseKey of a good key = %v, %v", got, err)
	}
	for _, bad := range []string{"", "not base64!", base64.StdEncoding.EncodeToString(key[:16])} {
		if _, err := ParseKey(bad); err == nil {
			t.Errorf("ParseKey(%q): no error", bad)
		}
	}
}
