package auth

import (
	"regexp"
	"testing"
)

func TestNewSetupCode(t *testing.T) {
	shape := regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{4}-[0-9A-HJKMNP-TV-Z]{4}-[0-9A-HJKMNP-TV-Z]{4}$`)
	seen := map[string]bool{}
	for range 100 {
		code, err := NewSetupCode()
		if err != nil {
			t.Fatal(err)
		}
		if !shape.MatchString(code) {
			t.Fatalf("code %q is not XXXX-XXXX-XXXX in Crockford's alphabet", code)
		}
		if seen[code] {
			t.Fatalf("code %q came twice", code)
		}
		seen[code] = true
	}
}

func TestCheckSetupCode(t *testing.T) {
	const want = "7KQ2-M9XA-4TRD"
	tests := []struct {
		typed, want string
		ok          bool
	}{
		{"7KQ2-M9XA-4TRD", want, true},
		{"7kq2-m9xa-4trd", want, true},   // case does not matter
		{" 7KQ2 M9XA 4TRD ", want, true}, // nor spaces instead of dashes
		{"7KQ2M9XA4TRD", want, true},     // nor none at all
		{"7KQ2-M9XA-4TRE", want, false},
		{"7KQ2-M9XA", want, false},
		{"", want, false},
		{"", "", false}, // without a code, nothing opens setup
		{"-", "", false},
	}
	for _, tt := range tests {
		if got := CheckSetupCode(tt.typed, tt.want); got != tt.ok {
			t.Errorf("CheckSetupCode(%q, %q) = %t, want %t", tt.typed, tt.want, got, tt.ok)
		}
	}
}

func TestCheckUsername(t *testing.T) {
	for _, name := range []string{"jane", "jane.ivic", "jane+mail@example.com", "a_1-2"} {
		if err := CheckUsername(name); err != nil {
			t.Errorf("CheckUsername(%q) = %v, want nil", name, err)
		}
	}
	long := make([]byte, 65)
	for i := range long {
		long[i] = 'a'
	}
	for _, name := range []string{"", "jane ivic", "Jane", "jane/..", "anä", string(long)} {
		if CheckUsername(name) == nil {
			t.Errorf("CheckUsername(%q) = nil, want an error", name)
		}
	}
}
