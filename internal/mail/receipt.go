package mail

import (
	"bufio"
	"io"
	"net/textproto"
	"strings"
)

// maxReceipt is how much of a disposition notification is read: a few
// header-like fields, well under a kilobyte in practice.
const maxReceipt = 16 << 10

// parseReceipt reads the fields of a message/disposition-notification part
// (RFC 8098, section 3.2):
//
//	Final-Recipient: rfc822; jane@example.com
//	Original-Message-ID: <1234@example.com>
//	Disposition: manual-action/MDN-sent-manually; displayed
//
// It returns nil if the part does not name the original message.
func parseReceipt(body io.Reader) *Receipt {
	// The fields are a header block; an empty line may or may not end it.
	h, err := textproto.NewReader(bufio.NewReader(io.LimitReader(body, maxReceipt))).ReadMIMEHeader()
	if err != nil && len(h) == 0 {
		return nil
	}
	r := &Receipt{
		OriginalMessageID: strings.Trim(strings.TrimSpace(h.Get("Original-Message-Id")), "<>"),
		Disposition:       disposition(h.Get("Disposition")),
		Recipient:         afterType(h.Get("Final-Recipient")),
	}
	if r.OriginalMessageID == "" {
		return nil
	}
	return r
}

// disposition returns the disposition type of a Disposition field:
// "displayed" from "manual-action/MDN-sent-manually; displayed/error".
func disposition(field string) string {
	_, kind, _ := strings.Cut(field, ";")
	kind, _, _ = strings.Cut(kind, "/") // modifiers after a slash
	return strings.ToLower(strings.TrimSpace(kind))
}

// afterType returns the address of a field such as "rfc822; jane@example.com".
func afterType(field string) string {
	if _, addr, ok := strings.Cut(field, ";"); ok {
		return strings.TrimSpace(addr)
	}
	return strings.TrimSpace(field)
}
