package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"time"
)

// SessionLifetime is how long a login lasts without being used. Each use
// extends it, so someone who uses the client stays logged in.
const SessionLifetime = 30 * 24 * time.Hour

// NewSessionToken returns a new random session token, for the browser's
// cookie. 32 random bytes cannot be guessed; there are more possibilities
// than atoms in a planet.
func NewSessionToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("auth: random session token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// HashToken is what the database keeps of a session token: its SHA-256. Who
// reads the database (a backup, say) cannot use the hashes to log in.
//
// A fast hash is right here, unlike for passwords: a token is 32 random
// bytes, not something a person chose, so there is nothing to guess.
func HashToken(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}
