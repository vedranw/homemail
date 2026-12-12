package mail

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/emersion/go-message"
	// Registers decoders for charsets such as ISO-8859-2 and Windows-1250.
	_ "github.com/emersion/go-message/charset"
	gomail "github.com/emersion/go-message/mail"
	"github.com/emersion/go-message/textproto"
)

// Parse reads one raw message from r.
//
// Real mail is often damaged, so parsing is best effort. The returned message
// is never nil unless even the header cannot be read. A non-nil error together
// with a non-nil message means "something was wrong, but this is what could be
// read"; the caller should show the message and may warn about the error.
func Parse(r io.Reader) (*Message, error) {
	return parse(r, nil)
}

// ErrNoAttachment is returned by AttachmentContent for an index the message
// does not have.
var ErrNoAttachment = errors.New("no such attachment")

// AttachmentContent reads one raw message from r and returns its attachment
// number index, counted as in Message.Attachments, together with the decoded
// content. It walks the message with the same code as Parse, so the numbers
// are the same as when the message was first parsed and stored.
//
// Only errors in this attachment are reported; a damaged text part elsewhere
// does not matter here.
func AttachmentContent(r io.Reader, index int) (Attachment, []byte, error) {
	want := &capture{index: index}
	msg, err := parse(r, want)
	if msg == nil {
		return Attachment{}, nil, err
	}
	if index < 0 || index >= len(msg.Attachments) {
		return Attachment{}, nil, fmt.Errorf("attachment %d of %d: %w", index, len(msg.Attachments), ErrNoAttachment)
	}
	return msg.Attachments[index], want.data.Bytes(), want.err
}

// capture keeps the content of one attachment while a message is parsed.
type capture struct {
	index int          // position in Message.Attachments
	data  bytes.Buffer // the decoded content
	err   error        // why reading it failed, if it did
}

// parse is Parse, and also keeps the content of the attachment want names;
// want may be nil.
func parse(r io.Reader, want *capture) (*Message, error) {
	// message.Read, unlike mail.CreateReader, also gives a usable entity for an
	// unknown transfer encoding (the body is then left undecoded).
	e, err := message.Read(r)
	if err != nil && !isRecoverable(err) {
		return nil, fmt.Errorf("read message header: %w", err)
	}
	mr := gomail.NewReader(e)
	defer mr.Close()

	var errs []error
	if err != nil {
		errs = append(errs, fmt.Errorf("message: %w", err))
	}

	msg := &Message{}
	parseHeader(&mr.Header, msg)

	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("read message part: %w", err))
			if message.IsUnknownEncoding(err) {
				continue // only this part is lost; the next one is fine
			}
			if !message.IsUnknownCharset(err) {
				break // the stream itself is broken, nothing more to read
			}
		}
		if err := msg.addPart(part, want); err != nil {
			errs = append(errs, err)
		}
	}
	return msg, errors.Join(errs...)
}

// isRecoverable reports whether err only means that a charset or transfer
// encoding is unknown, in which case the content can still be read.
func isRecoverable(err error) bool {
	return message.IsUnknownCharset(err) || message.IsUnknownEncoding(err)
}

// HeaderMessageID reads the Message-ID out of a header, or out of some of
// its lines, the same way Parse does: without < >. "" if there is none.
func HeaderMessageID(header []byte) string {
	header = append(bytes.TrimRight(header, "\r\n"), "\r\n\r\n"...)
	h, err := textproto.ReadHeader(bufio.NewReader(bytes.NewReader(header)))
	if err != nil {
		return ""
	}
	id, _ := (&gomail.Header{Header: message.Header{Header: h}}).MessageID()
	return id
}

// parseHeader fills the header fields. Each one is best effort: a malformed
// value leaves the field empty instead of failing.
func parseHeader(h *gomail.Header, m *Message) {
	m.Date, _ = h.Date()
	m.Subject, _ = h.Subject()
	m.MessageID, _ = h.MessageID()
	m.From = addresses(h, "From")
	m.ReplyTo = addresses(h, "Reply-To")
	m.To = addresses(h, "To")
	m.Cc = addresses(h, "Cc")

	if list := addresses(h, "Disposition-Notification-To"); len(list) > 0 {
		m.ReceiptTo = list[0].Email
	}

	m.References, _ = h.MsgIDList("References")
	if ids, _ := h.MsgIDList("In-Reply-To"); len(ids) > 0 {
		m.InReplyTo = ids[0]
	}
}

func addresses(h *gomail.Header, key string) []Address {
	list, _ := h.AddressList(key)
	out := make([]Address, 0, len(list))
	for _, a := range list {
		out = append(out, Address{Name: a.Name, Email: a.Address})
	}
	return out
}

// addPart sorts one MIME part into a body or the attachment list. If the part
// is the attachment want asks for, its content is kept there.
func (m *Message) addPart(p *gomail.Part, want *capture) error {
	// The library says what kind of part this is by the concrete type of Header.
	var (
		hdr    message.Header
		inline bool
	)
	switch h := p.Header.(type) {
	case *gomail.InlineHeader:
		hdr, inline = h.Header, true
	case *gomail.AttachmentHeader:
		hdr = h.Header
	default:
		return fmt.Errorf("unexpected part header type %T", h)
	}

	ctype, _, _ := hdr.ContentType()

	switch {
	case inline && ctype == "text/plain":
		return readFirst(&m.TextBody, p.Body)
	case inline && ctype == "text/html":
		return readFirst(&m.HTMLBody, p.Body)
	case ctype == "message/disposition-notification" || ctype == "message/global-disposition-notification":
		// The machine-readable half of a read receipt; the text part
		// beside it says the same for people. Not an attachment.
		if m.Receipt == nil {
			m.Receipt = parseReceipt(p.Body)
		}
		return nil
	}

	// Everything else is an attachment, kept as metadata. Copying to
	// io.Discard counts the decoded bytes without keeping them in memory;
	// only the one attachment being captured is kept.
	var dst io.Writer = io.Discard
	captured := want != nil && want.index == len(m.Attachments)
	if captured {
		dst = &want.data
	}
	size, err := io.Copy(dst, p.Body)
	// The attachment is listed even if its data is damaged; Size is then
	// what could be read.
	att := Attachment{
		Filename:    filename(hdr),
		ContentType: ctype,
		Size:        size,
		Inline:      inline,
		ContentID:   strings.Trim(hdr.Get("Content-Id"), "<> "),
	}
	// Left on the server by the sync: the part here is empty, the header
	// says where the content is. Only an empty part counts, so a sender's
	// own header of that name cannot hide content that is there.
	omitted := hdr.Get(OmittedHeader)
	if omitted == "" {
		omitted = hdr.Get(oldOmittedHeader)
	}
	if sp, omittedSize, ok := parseOmitted(omitted); ok && size == 0 {
		att.OnServer, att.Size = sp, omittedSize
	}
	m.Attachments = append(m.Attachments, att)
	if err != nil {
		err = fmt.Errorf("read attachment %q: %w", filename(hdr), err)
		if captured {
			want.err = err
		}
		return err
	}
	return nil
}

// readFirst stores the body in dst unless an earlier part already filled it.
// A skipped body is simply not read; the library discards it. If reading fails
// halfway (e.g. a truncated message), the text read so far is kept.
func readFirst(dst *string, body io.Reader) error {
	if *dst != "" {
		return nil
	}
	b, err := io.ReadAll(body)
	*dst = string(b)
	if err != nil {
		return fmt.Errorf("read text part: %w", err)
	}
	return nil
}

// filename returns the part's file name from Content-Disposition, falling back
// to the older "name" parameter of Content-Type.
func filename(h message.Header) string {
	_, params, _ := h.ContentDisposition()
	if name := params["filename"]; name != "" {
		return name
	}
	_, params, _ = h.ContentType()
	return params["name"]
}
