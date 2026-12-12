package secret

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestKeyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a", "b", "secret.key")

	if _, err := ReadKeyFile(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("ReadKeyFile before there is one: %v, want fs.ErrNotExist", err)
	}

	key, err := MakeKeyFile(path)
	if err != nil || len(key) != KeySize {
		t.Fatalf("MakeKeyFile = %d bytes, %v", len(key), err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("the file: %v, %v; want mode 0600", info, err)
	}
	if dir, err := os.Stat(filepath.Dir(path)); err != nil || dir.Mode().Perm() != 0o700 {
		t.Errorf("its folder: %v, %v; want mode 0700", dir, err)
	}

	read, err := ReadKeyFile(path)
	if err != nil || string(read) != string(key) {
		t.Errorf("ReadKeyFile = %v, %v; want the key made", read, err)
	}
	// A key that is there is never replaced: the passwords need it.
	again, err := MakeKeyFile(path)
	if err != nil || string(again) != string(key) {
		t.Errorf("MakeKeyFile with a key there = %v, %v; want the same key", again, err)
	}
	// It works with Box: what one encrypts, the read key decrypts.
	box, _ := New(key)
	sealed := box.Seal([]byte("app password"), "john.doe@example.com")
	box2, _ := New(read)
	if got, err := box2.Open(sealed, "john.doe@example.com"); err != nil || string(got) != "app password" {
		t.Errorf("Open with the read key = %q, %v", got, err)
	}
}
