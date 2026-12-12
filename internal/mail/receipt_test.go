package mail

import (
	"strings"
	"testing"
)

func TestParseReceipt(t *testing.T) {
	tests := []struct {
		name string
		body string
		want *Receipt
	}{
		{"displayed",
			"Final-Recipient: rfc822; john@example.org\r\nOriginal-Message-ID: <a@example.com>\r\nDisposition: manual-action/MDN-sent-manually; displayed\r\n",
			&Receipt{OriginalMessageID: "a@example.com", Disposition: "displayed", Recipient: "john@example.org"}},
		{"automatic, with a modifier, upper case, no final empty line",
			"Original-Message-ID: <b@example.com>\nDisposition: automatic-action/MDN-sent-automatically; Displayed/error",
			&Receipt{OriginalMessageID: "b@example.com", Disposition: "displayed"}},
		{"deleted unread",
			"Original-Message-ID: <c@example.com>\r\nDisposition: manual-action/MDN-sent-manually; deleted\r\n",
			&Receipt{OriginalMessageID: "c@example.com", Disposition: "deleted"}},
		{"no original message", "Disposition: manual-action/MDN-sent-manually; displayed\r\n", nil},
		{"not a header at all", "hello", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := parseReceipt(strings.NewReader(tt.body))
			if (got == nil) != (tt.want == nil) || (got != nil && *got != *tt.want) {
				t.Errorf("parseReceipt() = %+v, want %+v", got, tt.want)
			}
		})
	}
}
