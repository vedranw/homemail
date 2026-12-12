package compose

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/emersion/go-message"
	gomail "github.com/emersion/go-message/mail"

	"github.com/vedranw/homemail/internal/mail"
)

// ReceiptDraft is a read receipt about to be sent: the answer to a
// message whose sender asked to be told when it is read (RFC 8098).
type ReceiptDraft struct {
	From mail.Address // the account the message came to
	To   string       // where the sender asked the receipt to go

	OriginalMessageID string // without < >
	OriginalSubject   string
	OriginalDate      time.Time // zero if the message had none

	Program string // the program sending it, for Reporting-UA, e.g. "HomeMail 0.3.0"
}

// BuildReceipt renders a read receipt: a multipart/report with a sentence
// for people and a message/disposition-notification part that mail
// programs read to mark the original as read.
func BuildReceipt(r ReceiptDraft, now time.Time) ([]byte, error) {
	if r.From.Email == "" || r.To == "" {
		return nil, errors.New("compose: a receipt needs a sender and a recipient")
	}
	if r.OriginalMessageID == "" {
		return nil, errors.New("compose: a receipt must name the message it is for")
	}
	domain := r.From.Email[strings.LastIndex(r.From.Email, "@")+1:]
	id := oneLine(strings.Trim(r.OriginalMessageID, "<> "))

	var h gomail.Header
	h.SetDate(now)
	h.SetSubject("Read: " + oneLine(r.OriginalSubject))
	h.SetAddressList("From", toGoMail([]mail.Address{r.From}))
	h.SetAddressList("To", toGoMail([]mail.Address{{Email: r.To}}))
	if err := h.GenerateMessageIDWithHostname(domain); err != nil {
		return nil, fmt.Errorf("compose: generate message id: %w", err)
	}
	h.SetMsgIDList("In-Reply-To", []string{id})
	h.SetMsgIDList("References", []string{id})
	h.Set("MIME-Version", "1.0")
	h.SetContentType("multipart/report", map[string]string{"report-type": "disposition-notification"})

	var buf bytes.Buffer
	mw, err := message.CreateWriter(&buf, h.Header)
	if err != nil {
		return nil, fmt.Errorf("compose: write headers: %w", err)
	}

	var th message.Header
	th.SetContentType("text/plain", map[string]string{"charset": "utf-8"})
	th.Set("Content-Transfer-Encoding", "quoted-printable")
	tw, err := mw.CreatePart(th)
	if err != nil {
		return nil, fmt.Errorf("compose: write receipt text: %w", err)
	}
	if err := writeAndClose(tw, []byte(receiptText(r, now))); err != nil {
		return nil, fmt.Errorf("compose: write receipt text: %w", err)
	}

	var nh message.Header
	nh.SetContentType("message/disposition-notification", nil)
	nw, err := mw.CreatePart(nh)
	if err != nil {
		return nil, fmt.Errorf("compose: write receipt: %w", err)
	}
	fields := "Reporting-UA: " + oneLine(r.Program) + "\r\n" +
		"Final-Recipient: rfc822; " + oneLine(r.From.Email) + "\r\n" +
		"Original-Message-ID: <" + id + ">\r\n" +
		// The user chose to send it (manual-action), for this one message
		// (MDN-sent-manually), and it was shown (displayed).
		"Disposition: manual-action/MDN-sent-manually; displayed\r\n"
	if err := writeAndClose(nw, []byte(fields)); err != nil {
		return nil, fmt.Errorf("compose: write receipt: %w", err)
	}
	if err := mw.Close(); err != nil {
		return nil, fmt.Errorf("compose: finish receipt: %w", err)
	}
	return buf.Bytes(), nil
}

// receiptText is the part of a receipt for people, in English: the
// program does not know the language of whoever reads it.
func receiptText(r ReceiptDraft, now time.Time) string {
	var b strings.Builder
	b.WriteString("This is a read receipt for the message")
	if r.OriginalSubject != "" {
		b.WriteString(` "` + oneLine(r.OriginalSubject) + `"`)
	}
	if !r.OriginalDate.IsZero() {
		b.WriteString(" of " + r.OriginalDate.Format("Mon, 2 Jan 2006 15:04 -0700"))
	}
	b.WriteString(".\r\n\r\nIt was shown to " + oneLine(r.From.Email) + " on " +
		now.Format("Mon, 2 Jan 2006 15:04 -0700") +
		". That says only that it was opened, not that it was read or understood.\r\n")
	return b.String()
}
