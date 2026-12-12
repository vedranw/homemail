package mail

import (
	"encoding/base64"
	"io"
	"mime"
	"mime/quotedprintable"
	"regexp"
	"strconv"
	"strings"
)

// OmittedHeader is added to the header of a part whose content the sync left
// on the mail server, to save downloading a large attachment that may never
// be opened (see imap.Client.Fetch). The stored message then has an empty
// part there, and the header says where the content is:
//
//	X-Homemail-Omitted: omitted; part=2; encoding=base64; size=17301504
//
// size is the decoded size, estimated from the encoded one.
const OmittedHeader = "X-Homemail-Omitted"

// oldOmittedHeader is the name OmittedHeader had before the program was
// called HomeMail. Messages synced back then still carry it.
const oldOmittedHeader = "X-Mailclient-Omitted"

// ServerPart says where on the mail server the content of an attachment is
// that was not downloaded with the message.
type ServerPart struct {
	Part     string // the part's number as IMAP counts, such as "2" or "1.3"
	Encoding string // its Content-Transfer-Encoding, such as "base64"
	Fetched  bool   // downloaded since and stored apart; set by the store
}

// partNumber is an IMAP part number: numbers joined by dots.
var partNumber = regexp.MustCompile(`^[1-9][0-9]*(\.[1-9][0-9]*)*$`)

// FormatOmitted builds the value of OmittedHeader.
func FormatOmitted(part, encoding string, size int64) string {
	return mime.FormatMediaType("omitted", map[string]string{
		"part":     part,
		"encoding": strings.ToLower(encoding),
		"size":     strconv.FormatInt(size, 10),
	})
}

// parseOmitted reads a value of OmittedHeader; ok is false if it is not one
// FormatOmitted could have written.
//
// A sender could put this header into a mail himself. All it can do then is
// make one attachment of his own message be fetched from another part of
// that same message, so it is not checked any further.
func parseOmitted(v string) (sp *ServerPart, size int64, ok bool) {
	kind, params, err := mime.ParseMediaType(v)
	if err != nil || kind != "omitted" || !partNumber.MatchString(params["part"]) {
		return nil, 0, false
	}
	size, _ = strconv.ParseInt(params["size"], 10, 64)
	return &ServerPart{Part: params["part"], Encoding: params["encoding"]}, size, true
}

// DecodeContent undoes a Content-Transfer-Encoding: it returns a reader of
// the decoded bytes of r. An encoding it does not know is passed through.
func DecodeContent(encoding string, r io.Reader) io.Reader {
	switch strings.ToLower(strings.TrimSpace(encoding)) {
	case "base64":
		// The decoder skips the line breaks between the lines of base64.
		return base64.NewDecoder(base64.StdEncoding, r)
	case "quoted-printable":
		return quotedprintable.NewReader(r)
	default: // 7bit, 8bit, binary: the bytes as they are
		return r
	}
}
