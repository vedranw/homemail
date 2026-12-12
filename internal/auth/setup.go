package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"fmt"
	"regexp"
	"strings"
)

// A fresh install has no user, so nobody could log in. Instead of asking for
// a command in a terminal first, the server makes a setup code when it
// starts without a user and writes it to its log. Whoever can read the log
// runs the server, so may create the first user: the web interface asks for
// the code with the new username and password. The code lives only in the
// server's memory and works once.

// setupAlphabet is Crockford's base32 without the letters that look like
// digits (I, L, O) or make words (U): easy to read off a log and type.
const setupAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// setupGroups and setupGroupLen give the code's shape, XXXX-XXXX-XXXX:
// 12 characters of 5 bits each, 60 bits. With the limit on failed tries in
// the API (20 per 15 minutes from all addresses together) guessing it would
// take longer than the universe has existed.
const (
	setupGroups   = 3
	setupGroupLen = 4
)

// NewSetupCode returns a new random setup code, like "7KQ2-M9XA-4TRD".
func NewSetupCode() (string, error) {
	b := make([]byte, setupGroups*setupGroupLen)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("auth: random setup code: %w", err)
	}
	var sb strings.Builder
	for i, v := range b {
		if i > 0 && i%setupGroupLen == 0 {
			sb.WriteByte('-')
		}
		// 256 is a multiple of 32, so every character is equally likely.
		sb.WriteByte(setupAlphabet[int(v)%len(setupAlphabet)])
	}
	return sb.String(), nil
}

// CheckSetupCode reports whether typed is the code want. Case, spaces and
// dashes do not matter, so "7kq2 m9xa 4trd" is fine too.
func CheckSetupCode(typed, want string) bool {
	t, w := normalizeSetupCode(typed), normalizeSetupCode(want)
	if w == "" {
		return false // no code, no setup
	}
	// Constant time, so how long the answer takes does not tell how many
	// characters were right.
	return subtle.ConstantTimeCompare([]byte(t), []byte(w)) == 1
}

func normalizeSetupCode(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '-' || r == ' ' {
			return -1 // strings.Map drops the character
		}
		return r
	}, strings.ToUpper(strings.TrimSpace(s)))
}

// usernamePattern allows plain names and e-mail addresses, in lower case.
var usernamePattern = regexp.MustCompile(`^[a-z0-9._@+-]{1,64}$`)

// CheckUsername says what is wrong with a new username, or returns nil. It
// expects the name as store.NormalizeUsername leaves it: trimmed, lower case.
func CheckUsername(name string) error {
	if !usernamePattern.MatchString(name) {
		return fmt.Errorf("%q is %w: use letters, digits and . _ @ + -", name, ErrBadUsername)
	}
	return nil
}
