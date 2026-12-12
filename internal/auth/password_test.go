package auth

import (
	"bytes"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/argon2"
)

func TestHashAndCheck(t *testing.T) {
	hash, err := HashPassword("correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(hash, "$argon2id$v=19$m=65536,t=3,p=2$") {
		t.Errorf("hash = %q, want the argon2id text form", hash)
	}
	if strings.Contains(hash, "horse") {
		t.Error("the hash contains the password")
	}

	ok, err := CheckPassword("correct horse battery staple", hash)
	if err != nil || !ok {
		t.Errorf("right password: %t, %v", ok, err)
	}
	for _, wrong := range []string{"", "correct horse battery stapl", "Correct horse battery staple"} {
		if ok, err := CheckPassword(wrong, hash); err != nil || ok {
			t.Errorf("wrong password %q: %t, %v", wrong, ok, err)
		}
	}
}

func TestSamePasswordDifferentHashes(t *testing.T) {
	// A new random salt every time: two users with the same password cannot
	// be told apart by their hashes.
	a, _ := HashPassword("same password here")
	b, _ := HashPassword("same password here")
	if a == b {
		t.Error("two hashes of the same password are equal; the salt is not random")
	}
}

func TestOlderSettingsStillCheck(t *testing.T) {
	// The settings are read from the hash itself, so a stored hash keeps
	// working after the constants change. Make one as an older version with
	// lighter settings (t=1, 32 MiB, one thread) would have.
	salt := []byte("somesaltsomesalt")
	key := argon2.IDKey([]byte("password-from-2026"), salt, 1, 32*1024, 1, 32)
	b64 := base64.RawStdEncoding
	hash := "$argon2id$v=19$m=32768,t=1,p=1$" + b64.EncodeToString(salt) + "$" + b64.EncodeToString(key)

	if ok, err := CheckPassword("password-from-2026", hash); err != nil || !ok {
		t.Errorf("right password against an older hash: %t, %v", ok, err)
	}
	if ok, _ := CheckPassword("something else", hash); ok {
		t.Error("wrong password accepted against an older hash")
	}
}

func TestMalformedHashes(t *testing.T) {
	for _, bad := range []string{
		"",
		"plain text",
		"$2a$12$bcrypt-style-hash",
		"$argon2id$v=18$m=65536,t=3,p=2$c2FsdA$aGFzaA",
		"$argon2id$v=19$m=x,t=3,p=2$c2FsdA$aGFzaA",
		"$argon2id$v=19$m=65536,t=3,p=2$!!!$aGFzaA",
		"$argon2id$v=19$m=65536,t=3,p=2$c2FsdA$",
	} {
		if _, err := CheckPassword("x", bad); !errors.Is(err, ErrMalformedHash) {
			t.Errorf("CheckPassword(%q) error = %v, want ErrMalformedHash", bad, err)
		}
	}
}

func TestCheckNewPassword(t *testing.T) {
	tests := map[string]bool{
		"short":                   false,
		"123456789":               false, // 9
		"1234567890":              true,  // 10
		"čćžšđčćžšđ":              true,  // 10 letters, more bytes: counted as letters
		strings.Repeat("a", 2000): false,
	}
	for pw, want := range tests {
		if got := CheckNewPassword(pw) == nil; got != want {
			t.Errorf("CheckNewPassword(%d characters) ok = %t, want %t", len(pw), got, want)
		}
	}
}

func TestHashingIsSlowOnPurpose(t *testing.T) {
	if testing.Short() {
		t.Skip("timing")
	}
	start := time.Now()
	if _, err := HashPassword("timing the hash"); err != nil {
		t.Fatal(err)
	}
	// Not too fast to be worth attacking, not so slow that logging in drags.
	if d := time.Since(start); d < 10*time.Millisecond || d > 2*time.Second {
		t.Errorf("one hash took %v; check the argon2 settings", d)
	}
}

func TestSessionTokens(t *testing.T) {
	a, err := NewSessionToken()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := NewSessionToken()
	if a == b || len(a) != 43 { // 32 bytes in base64 without padding
		t.Errorf("tokens %q and %q: want two different 43-character tokens", a, b)
	}
	if string(HashToken(a)) == string(HashToken(b)) || len(HashToken(a)) != 32 {
		t.Error("token hashes are equal or not SHA-256 long")
	}
	if first, again := HashToken(a), HashToken(a); !bytes.Equal(first, again) {
		t.Error("HashToken is not deterministic")
	}
}
