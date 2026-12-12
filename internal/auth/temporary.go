package auth

import (
	"crypto/rand"
	"fmt"
	"strings"
)

// An admin who adds a user, or whose user forgot their password, does not
// make one up: the server makes a temporary one, which the admin passes on.
// The user must choose their own at the first login with it, so the admin
// does not know it for longer than that.

// temporaryAlphabet is lower case letters and digits without the ones that
// look alike (l, 1, o, 0): easy to read out and type on a phone. It has 32
// characters, 5 bits each.
const temporaryAlphabet = "abcdefghijkmnpqrstuvwxyz23456789"

// temporaryGroups and temporaryGroupLen give the password's shape,
// xxxx-xxxx-xxxx-xxxx: 16 characters, 80 bits, more than enough against
// guessing for the short time it is in use.
const (
	temporaryGroups   = 4
	temporaryGroupLen = 4
)

// NewTemporaryPassword returns a new random password, like
// "k7qm-x2rf-9tpw-h4nd". It is long enough for CheckNewPassword.
func NewTemporaryPassword() (string, error) {
	b := make([]byte, temporaryGroups*temporaryGroupLen)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("auth: random password: %w", err)
	}
	var sb strings.Builder
	for i, v := range b {
		if i > 0 && i%temporaryGroupLen == 0 {
			sb.WriteByte('-')
		}
		// 256 is a multiple of 32, so every character is equally likely.
		sb.WriteByte(temporaryAlphabet[int(v)%len(temporaryAlphabet)])
	}
	return sb.String(), nil
}
