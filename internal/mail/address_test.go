package mail

import (
	"slices"
	"testing"
)

func TestParseAddressList(t *testing.T) {
	tests := []struct {
		in      string
		want    []Address
		wantErr bool
	}{
		{in: "", want: nil},
		{in: "   ", want: nil},
		{in: "a@example.com", want: []Address{{Email: "a@example.com"}}},
		{in: "a@example.com, Jane Smith <jane@example.org>",
			want: []Address{{Email: "a@example.com"}, {Name: "Jane Smith", Email: "jane@example.org"}}},
		{in: `"Doe, John" <john@example.com>`, want: []Address{{Name: "Doe, John", Email: "john@example.com"}}},
		{in: "not an address", wantErr: true},
		// A trailing comma, as people leave one, is allowed by RFC 5322.
		{in: "a@example.com,", want: []Address{{Email: "a@example.com"}}},
		{in: "a@example.com; b@example.com", wantErr: true}, // ; is not a separator
	}
	for _, tt := range tests {
		got, err := ParseAddressList(tt.in)
		if tt.wantErr {
			if err == nil {
				t.Errorf("ParseAddressList(%q) = %v, want an error", tt.in, got)
			}
			continue
		}
		if err != nil || !slices.Equal(got, tt.want) {
			t.Errorf("ParseAddressList(%q) = %v, %v, want %v", tt.in, got, err, tt.want)
		}
	}
}
