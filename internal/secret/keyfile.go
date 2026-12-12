package secret

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// Most people who run the program should never have to make a key. When
// SECRET_KEY is not set, the key is kept in a file of its own instead: the
// server makes it the first time it needs one. The file is not in the
// database, so a copy of the database alone, a backup say, still does not
// give the passwords away. It has to be backed up with the database, though:
// without it, the accounts added in the web interface cannot log in.

// DefaultKeyFile is where the key is kept without SECRET_KEY_FILE: in the
// user's configuration folder, ~/.config/homemail/secret.key on Linux.
// "" if the system names no such folder.
func DefaultKeyFile() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "homemail", "secret.key")
}

// ReadKeyFile reads the key kept in path. An error wrapping fs.ErrNotExist
// means there is none yet.
func ReadKeyFile(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read the secret key: %w", err)
	}
	key, err := ParseKey(string(data))
	if err != nil {
		return nil, fmt.Errorf("the secret key in %s: %w", path, err)
	}
	return key, nil
}

// MakeKeyFile makes a new random key and keeps it in path, readable by this
// user only. If the file is there already, made meanwhile by another start
// of the program, it reads that one instead, so there is never more than
// one key.
func MakeKeyFile(path string) ([]byte, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("make the folder for the secret key: %w", err)
	}
	key := make([]byte, KeySize)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("random secret key: %w", err)
	}
	// O_EXCL: only if there is no such file. A key that exists must never be
	// replaced; the passwords encrypted with it would be lost.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return ReadKeyFile(path)
	}
	if err != nil {
		return nil, fmt.Errorf("keep the secret key: %w", err)
	}
	_, err = f.WriteString(base64.StdEncoding.EncodeToString(key) + "\n")
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(path) // half a key is worse than none
		return nil, fmt.Errorf("keep the secret key: %w", err)
	}
	return key, nil
}
