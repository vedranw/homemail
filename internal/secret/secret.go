// Package secret encrypts the passwords of mail accounts before they go into
// the database, with a key that is kept outside it (SECRET_KEY).
//
// A password the program logs in with must be read back, so it cannot be
// hashed like the login passwords of the web interface. It is encrypted
// instead: whoever gets a copy of the database, from a backup for example,
// learns nothing without the key.
package secret

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
)

// KeySize is the length of a key: 32 bytes, for AES-256.
const KeySize = 32

// ErrWrongKey is returned by Open when the data cannot be decrypted: it was
// encrypted with another key, or changed since.
var ErrWrongKey = errors.New("cannot decrypt: SECRET_KEY is not the one it was encrypted with")

// Box encrypts and decrypts with one key.
type Box struct {
	aead cipher.AEAD
}

// ParseKey reads a key the way SECRET_KEY holds it: 32 random bytes in
// base64, as "openssl rand -base64 32" prints them.
func ParseKey(s string) ([]byte, error) {
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil {
		return nil, errors.New("not base64; make one with: openssl rand -base64 32")
	}
	if len(key) != KeySize {
		return nil, fmt.Errorf("%d bytes instead of %d; make one with: openssl rand -base64 32", len(key), KeySize)
	}
	return key, nil
}

// New returns a Box for the key, which must be KeySize bytes.
func New(key []byte) (*Box, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("secret key: %w", err)
	}
	// AES-GCM both hides the data and detects any change to it. This
	// variant picks a random nonce for every Seal and puts it in front of
	// the result, so encrypting the same password twice gives different
	// bytes, and nothing has to be remembered between calls.
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, fmt.Errorf("secret key: %w", err)
	}
	return &Box{aead: aead}, nil
}

// Seal encrypts plaintext. The result decrypts only with the same context,
// such as the address of the account the password belongs to: an encrypted
// password copied into another account's row does not decrypt there.
func (b *Box) Seal(plaintext []byte, context string) []byte {
	return b.aead.Seal(nil, nil, plaintext, []byte(context))
}

// Open decrypts what Seal returned for the same context.
func (b *Box) Open(sealed []byte, context string) ([]byte, error) {
	plaintext, err := b.aead.Open(nil, nil, sealed, []byte(context))
	if err != nil {
		return nil, ErrWrongKey
	}
	return plaintext, nil
}
