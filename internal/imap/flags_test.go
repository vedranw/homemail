package imap

import (
	"slices"
	"testing"
)

func TestNormalizeFlags(t *testing.T) {
	tests := []struct {
		name  string
		flags []string
		want  []string
	}{
		{name: "nil becomes empty", flags: nil, want: []string{}},
		{name: "sorted", flags: []string{`\Seen`, `\Flagged`}, want: []string{`\Flagged`, `\Seen`}},
		{name: "duplicates removed", flags: []string{`\Seen`, `\Seen`}, want: []string{`\Seen`}},
		{name: "recent dropped", flags: []string{`\Recent`, `\Seen`}, want: []string{`\Seen`}},
		{name: "custom keywords kept", flags: []string{`$Forwarded`, `\Seen`}, want: []string{`$Forwarded`, `\Seen`}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := NormalizeFlags(tt.flags)

			if got == nil || !slices.Equal(got, tt.want) {
				t.Errorf("NormalizeFlags(%q) = %#v, want %#v (non-nil)", tt.flags, got, tt.want)
			}
		})
	}
}

func TestNormalizeFlagsDoesNotChangeItsInput(t *testing.T) {
	in := []string{`\Seen`, `\Flagged`}

	NormalizeFlags(in)

	if in[0] != `\Seen` || in[1] != `\Flagged` {
		t.Errorf("input was reordered: %q", in)
	}
}
