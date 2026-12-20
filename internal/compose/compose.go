// Package compose builds outgoing messages.
package compose

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"mime"
	"strings"
	"time"

	gomail "github.com/emersion/go-message/mail"
	"github.com/emersion/go-message/textproto"

	"github.com/vedranw/homemail/internal/mail"
)

// Draft is a message about to be sent.
type Draft struct {
	From mail.Address
	To   []mail.Address
	Cc   []mail.Address
	// Bcc receive the message too, but no header names them: the others
	// do not see them, and they do not see each other.
	Bcc     []mail.Address
	Subject string
	Body    string // plain text

	Attachments []Attachment

	// InReplyTo and References make a message a reply, so mail clients show
	// it in the same thread. Message ids are given without angle brackets.
	InReplyTo  string
	References []string

	// ReadReceipt asks the recipients' mail programs to send a read
	// receipt back to From when the message is shown (RFC 8098). They
	// ask their user first, or do as set up, or ignore it.
	ReadReceipt bool
}

// MaxAttachments is how large the files of one message may be together:
// what Gmail takes; most providers take as much or less. In the message they
// are a third larger, in base64.
const MaxAttachments = 25 << 20 // 25 MiB

// Attachment is a file sent with a message.
type Attachment struct {
	Filename    string
	ContentType string // such as "application/pdf"; "" if not known
	Data        []byte
}

// Recipients returns every address the message must be delivered to: To,
// Cc and Bcc. The message itself names only the first two.
func (d Draft) Recipients() []string {
	var out []string
	for _, list := range [][]mail.Address{d.To, d.Cc, d.Bcc} {
		for _, a := range list {
			out = append(out, a.Email)
		}
	}
	return out
}

// Build renders the draft as a complete RFC 5322 message, ready to be sent.
// Non-ASCII text in the subject, names and body is encoded correctly, and the
// Date and Message-ID headers are added.
func Build(d Draft, now time.Time) ([]byte, error) {
	if d.From.Email == "" {
		return nil, errors.New("compose: the message has no sender")
	}
	if len(d.To) == 0 {
		return nil, errors.New("compose: the message has no recipient")
	}
	domain := d.From.Email[strings.LastIndex(d.From.Email, "@")+1:]
	if domain == "" || domain == d.From.Email {
		return nil, fmt.Errorf("compose: sender %q is not an e-mail address", d.From.Email)
	}

	var h gomail.Header
	h.SetDate(now)
	h.SetSubject(oneLine(d.Subject))
	h.SetAddressList("From", toGoMail([]mail.Address{d.From}))
	h.SetAddressList("To", toGoMail(d.To))
	if len(d.Cc) > 0 {
		h.SetAddressList("Cc", toGoMail(d.Cc))
	}
	if err := h.GenerateMessageIDWithHostname(domain); err != nil {
		return nil, fmt.Errorf("compose: generate message id: %w", err)
	}
	if d.InReplyTo != "" {
		h.SetMsgIDList("In-Reply-To", []string{oneLine(d.InReplyTo)})
	}
	if len(d.References) > 0 {
		refs := make([]string, len(d.References))
		for i, r := range d.References {
			refs[i] = oneLine(r)
		}
		h.SetMsgIDList("References", refs)
	}
	if d.ReadReceipt {
		h.SetAddressList("Disposition-Notification-To", toGoMail([]mail.Address{d.From}))
	}
	h.Set("MIME-Version", "1.0")

	var buf bytes.Buffer
	if len(d.Attachments) == 0 {
		// Just the text: a single part, quoted-printable, which keeps
		// it readable even in the raw message.
		h.Set("Content-Type", "text/plain; charset=utf-8")
		w, err := gomail.CreateSingleInlineWriter(&buf, h)
		if err != nil {
			return nil, fmt.Errorf("compose: write headers: %w", err)
		}
		if err := writeAndClose(w, []byte(d.Body)); err != nil {
			return nil, fmt.Errorf("compose: write body: %w", err)
		}
		return buf.Bytes(), nil
	}

	// With files: multipart/mixed, the text first, then each file in
	// base64, with its name.
	mw, err := gomail.CreateWriter(&buf, h)
	if err != nil {
		return nil, fmt.Errorf("compose: write headers: %w", err)
	}
	var th gomail.InlineHeader
	th.Set("Content-Type", "text/plain; charset=utf-8")
	tw, err := mw.CreateSingleInline(th)
	if err != nil {
		return nil, fmt.Errorf("compose: write body: %w", err)
	}
	if err := writeAndClose(tw, []byte(d.Body)); err != nil {
		return nil, fmt.Errorf("compose: write body: %w", err)
	}
	for _, a := range d.Attachments {
		name := fileName(a.Filename)
		var ah gomail.AttachmentHeader
		// name= in Content-Type too: older programs look only there.
		ah.SetContentType(mediaType(a.ContentType), map[string]string{"name": name})
		ah.SetFilename(name)
		aw, err := mw.CreateAttachment(ah)
		if err != nil {
			return nil, fmt.Errorf("compose: attach %s: %w", name, err)
		}
		if err := writeAndClose(aw, a.Data); err != nil {
			return nil, fmt.Errorf("compose: attach %s: %w", name, err)
		}
	}
	if err := mw.Close(); err != nil {
		return nil, fmt.Errorf("compose: finish message: %w", err)
	}
	return buf.Bytes(), nil
}

// WithBcc returns the message with a Bcc header naming bcc in front, for the
// copy kept in Sent: there the sender sees whom it also went to. Nobody
// else gets this copy.
func WithBcc(msg []byte, bcc []mail.Address) []byte {
	if len(bcc) == 0 {
		return msg
	}
	var h gomail.Header
	h.SetAddressList("Bcc", toGoMail(bcc))
	var b bytes.Buffer
	if err := textproto.WriteHeader(&b, h.Header.Header); err != nil {
		return msg // a bytes.Buffer does not fail
	}
	// WriteHeader ends the header with an empty line; the message's own
	// header follows instead.
	return append(bytes.TrimSuffix(b.Bytes(), []byte("\r\n")), msg...)
}

func writeAndClose(w io.WriteCloser, data []byte) error {
	if _, err := w.Write(data); err != nil {
		w.Close()
		return err
	}
	return w.Close()
}

// fileName is the name a file is sent with: without a folder (a browser or
// a path may give one) and on one line; "attachment" if nothing is left.
func fileName(name string) string {
	name = oneLine(name)
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	if name = strings.TrimSpace(name); name == "" {
		return "attachment"
	}
	return name
}

// mediaType is the type a file is sent as: the given one if it is a valid
// type, without parameters, else application/octet-stream ("some bytes").
func mediaType(ct string) string {
	if t, _, err := mime.ParseMediaType(ct); err == nil && strings.Contains(t, "/") {
		return t
	}
	return "application/octet-stream"
}

func toGoMail(list []mail.Address) []*gomail.Address {
	out := make([]*gomail.Address, len(list))
	for i, a := range list {
		out[i] = &gomail.Address{Name: oneLine(a.Name), Address: oneLine(a.Email)}
	}
	return out
}

// oneLine removes line breaks. A header value is a single line; a newline in
// it (for example in a subject copied from a received message) could otherwise
// be used to inject extra headers such as Bcc.
func oneLine(s string) string {
	return strings.NewReplacer("\r", " ", "\n", " ").Replace(s)
}
