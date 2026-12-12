package auth

import (
	"regexp"
	"testing"
)

func TestNewTemporaryPassword(t *testing.T) {
	shape := regexp.MustCompile(`^[a-km-np-z2-9]{4}(-[a-km-np-z2-9]{4}){3}$`)
	seen := map[string]bool{}
	for range 100 {
		p, err := NewTemporaryPassword()
		if err != nil {
			t.Fatal(err)
		}
		if !shape.MatchString(p) {
			t.Errorf("NewTemporaryPassword() = %q, want xxxx-xxxx-xxxx-xxxx without l, o, 0 or 1", p)
		}
		if err := CheckNewPassword(p); err != nil {
			t.Errorf("CheckNewPassword(%q) = %v", p, err)
		}
		if seen[p] {
			t.Errorf("%q came twice", p)
		}
		seen[p] = true
	}
}
