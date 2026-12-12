package version

import (
	"errors"
	"testing"
)

func TestString(t *testing.T) {
	if got := String(); got == "" {
		t.Error("String() is empty; want a version or dev")
	}
	old := Version
	t.Cleanup(func() { Version = old })
	Version = "v0.2.0"
	if got := String(); got != "v0.2.0" {
		t.Errorf("String() = %q, want the version set at build time", got)
	}
}

func TestFormat(t *testing.T) {
	tests := []struct {
		out      string
		modified bool
		want     string
	}{
		{"v0.2.1-0-g9ab14ae", false, "v0.2.1"},
		{"v0.2.1-0-g9ab14ae", true, "v0.2.1 (modified)"},
		{"v0.2.1-5-g9ab14ae", false, "v0.2.1+5 (9ab14ae)"},
		{"v0.2.1-5-g9ab14ae91f7e", false, "v0.2.1+5 (9ab14ae)"},
		{"v0.2.1-5-g9ab14ae-dirty", true, "v0.2.1+5 (9ab14ae, modified)"},
		{"v1.0.0-rc.1-2-gabcdef0", false, "v1.0.0-rc.1+2 (abcdef0)"},
		{"9ab14ae", false, ""},
		{"", false, ""},
	}
	for _, tt := range tests {
		if got := format(tt.out, tt.modified); got != tt.want {
			t.Errorf("format(%q, %t) = %q, want %q", tt.out, tt.modified, got, tt.want)
		}
	}
}

func TestDescribe(t *testing.T) {
	old := gitDescribe
	t.Cleanup(func() { gitDescribe = old })

	var gotArgs []string
	gitDescribe = func(args ...string) (string, error) {
		gotArgs = args
		return "v0.2.1-5-g9ab14ae", nil
	}
	// go build recorded the commit and changes: git is asked about that
	// commit, not about what is checked out now.
	if got := describe("9ab14ae91f7e", true); got != "v0.2.1+5 (9ab14ae, modified)" || len(gotArgs) != 1 || gotArgs[0] != "9ab14ae91f7e" {
		t.Errorf("describe() = %q, asked git %v", got, gotArgs)
	}

	// go run: what is checked out, and git says whether it has changes.
	gitDescribe = func(args ...string) (string, error) {
		gotArgs = args
		return "v0.2.1-0-g9ab14ae-dirty", nil
	}
	if got := describe("", false); got != "v0.2.1 (modified)" || gotArgs[0] != "--dirty" {
		t.Errorf("describe() = %q, asked git %v", got, gotArgs)
	}

	gitDescribe = func(...string) (string, error) { return "", errors.New("not a git repository") }
	if got := describe("", false); got != "" {
		t.Errorf("describe() without git = %q, want \"\"", got)
	}
}
