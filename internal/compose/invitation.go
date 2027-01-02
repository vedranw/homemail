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

// AnswerDraft is the answer to an invitation, by mail (iMIP, RFC 6047).
type AnswerDraft struct {
	From mail.Address // the guest
	To   mail.Address // who invited them

	// Answer is accepted, tentative or declined.
	Answer string
	Title  string // of the event
	// Calendar is the answer as calendars read it: METHOD:REPLY.
	Calendar []byte

	InReplyTo string // the Message-ID of the invitation, without < >
}

// answerSubjects are the subjects of answers, as Google and Outlook write
// them: in English, since who reads them may speak another language.
var answerSubjects = map[string]string{
	"accepted":  "Accepted",
	"tentative": "Tentatively accepted",
	"declined":  "Declined",
}

// BuildAnswer renders the answer to an invitation: a sentence for people,
// and the same for calendar programs, which put it into the organizer's
// calendar.
func BuildAnswer(d AnswerDraft, now time.Time) ([]byte, error) {
	verb, ok := answerSubjects[d.Answer]
	switch {
	case d.From.Email == "" || d.To.Email == "":
		return nil, errors.New("compose: an answer needs a sender and a recipient")
	case !ok:
		return nil, fmt.Errorf("compose: %q is no answer", d.Answer)
	case len(d.Calendar) == 0:
		return nil, errors.New("compose: an answer needs its calendar part")
	}
	domain := d.From.Email[strings.LastIndex(d.From.Email, "@")+1:]

	var h gomail.Header
	h.SetDate(now)
	subject := verb
	if title := oneLine(d.Title); title != "" {
		subject += ": " + title
	}
	h.SetSubject(subject)
	h.SetAddressList("From", toGoMail([]mail.Address{d.From}))
	h.SetAddressList("To", toGoMail([]mail.Address{d.To}))
	if err := h.GenerateMessageIDWithHostname(domain); err != nil {
		return nil, fmt.Errorf("compose: generate message id: %w", err)
	}
	if id := oneLine(strings.Trim(d.InReplyTo, "<> ")); id != "" {
		h.SetMsgIDList("In-Reply-To", []string{id})
		h.SetMsgIDList("References", []string{id})
	}
	h.Set("MIME-Version", "1.0")
	h.SetContentType("multipart/alternative", nil)

	var buf bytes.Buffer
	mw, err := message.CreateWriter(&buf, h.Header)
	if err != nil {
		return nil, fmt.Errorf("compose: write headers: %w", err)
	}
	who := d.From.Name
	if who == "" {
		who = d.From.Email
	}
	text := oneLine(who) + " has " + strings.ToLower(verb) + " this invitation"
	if title := oneLine(d.Title); title != "" {
		text += `: "` + title + `"`
	}
	parts := []struct {
		contentType string
		params      map[string]string
		data        []byte
	}{
		{"text/plain", map[string]string{"charset": "utf-8"}, []byte(text + ".\r\n")},
		{"text/calendar", map[string]string{"charset": "utf-8", "method": "REPLY"}, d.Calendar},
	}
	for _, p := range parts {
		var ph message.Header
		ph.SetContentType(p.contentType, p.params)
		ph.Set("Content-Transfer-Encoding", "quoted-printable")
		pw, err := mw.CreatePart(ph)
		if err != nil {
			return nil, fmt.Errorf("compose: write answer: %w", err)
		}
		if err := writeAndClose(pw, p.data); err != nil {
			return nil, fmt.Errorf("compose: write answer: %w", err)
		}
	}
	if err := mw.Close(); err != nil {
		return nil, fmt.Errorf("compose: finish answer: %w", err)
	}
	return buf.Bytes(), nil
}
