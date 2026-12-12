// Package auth handles logging in to the web interface: passwords are kept
// only as argon2id hashes.
package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

// A password is stored as a hash: a fingerprint from which the password
// cannot be computed back. argon2id is made to be slow and to need a lot of
// memory, so that someone who steals the hashes cannot try billions of
// passwords per second on graphics cards. These settings follow RFC 9106 and
// make one check take about a tenth of a second.
const (
	argonTime    = 3         // passes over the memory
	argonMemory  = 64 * 1024 // KiB, so 64 MiB
	argonThreads = 2
	saltLen      = 16 // random bytes per password, so equal passwords get different hashes
	keyLen       = 32
)

// Limits for a new password. A long password is the best protection; the
// upper limit only keeps a request from making the server hash megabytes.
const (
	MinPasswordLen = 10
	MaxPasswordLen = 1024
)

// ErrMalformedHash is returned by CheckPassword for a stored value that is not
// a hash HashPassword made.
var ErrMalformedHash = errors.New("auth: malformed password hash")

// What CheckNewPassword and CheckUsername find wrong; their errors wrap
// these, so the API can tell the interface which one it was.
var (
	ErrPasswordTooShort = errors.New("the password is too short")
	ErrPasswordTooLong  = errors.New("the password is too long")
	ErrBadUsername      = errors.New("not a valid username")
)

// CheckNewPassword says what is wrong with a password someone wants to set, or
// returns nil.
func CheckNewPassword(password string) error {
	switch n := utf8.RuneCountInString(password); {
	case n < MinPasswordLen:
		return fmt.Errorf("%w: use at least %d characters", ErrPasswordTooShort, MinPasswordLen)
	case len(password) > MaxPasswordLen:
		return fmt.Errorf("%w: at most %d bytes", ErrPasswordTooLong, MaxPasswordLen)
	}
	return nil
}

// HashPassword returns the hash of password in the common text form
//
//	$argon2id$v=19$m=65536,t=3,p=2$<salt>$<hash>
//
// which carries its own settings and salt, so CheckPassword needs nothing
// else, and hashes made with older settings still check after they change.
func HashPassword(password string) (string, error) {
	salt := make([]byte, saltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("auth: random salt: %w", err)
	}
	key := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, keyLen)
	b64 := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, argonMemory, argonTime, argonThreads, b64.EncodeToString(salt), b64.EncodeToString(key)), nil
}

// CheckPassword reports whether password is the one encoded was made from.
func CheckPassword(password, encoded string) (bool, error) {
	parts := strings.Split(encoded, "$")
	// "", "argon2id", "v=19", "m=...,t=...,p=...", salt, hash
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" {
		return false, ErrMalformedHash
	}
	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return false, ErrMalformedHash
	}
	var memory, time uint32
	var threads uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &memory, &time, &threads); err != nil {
		return false, ErrMalformedHash
	}
	b64 := base64.RawStdEncoding
	salt, err := b64.DecodeString(parts[4])
	if err != nil {
		return false, ErrMalformedHash
	}
	want, err := b64.DecodeString(parts[5])
	if err != nil || len(want) == 0 {
		return false, ErrMalformedHash
	}

	got := argon2.IDKey([]byte(password), salt, time, memory, threads, uint32(len(want)))
	// Compare in constant time: how long the comparison takes must not tell
	// how many bytes matched.
	return subtle.ConstantTimeCompare(got, want) == 1, nil
}
