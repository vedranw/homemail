package compose

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/vedranw/homemail/internal/mail"
)

// ErrNoReplyAddress is returned by Reply for a message that names nobody to
// answer to: no Reply-To, no From.
var ErrNoReplyAddress = errors.New("compose: the message has no sender to reply to")

// Reply builds a draft that answers orig. body is the text the user wrote; the
// original text is quoted below it. self is the user's own address: it is never
// added as a recipient, except when the user replies to their own message.
//
// Replies go to the Reply-To address if the message has one, otherwise to the
// sender. With replyAll, the other recipients of the original are put in Cc.
func Reply(orig *mail.Message, self mail.Address, body string, replyAll bool) (Draft, error) {
	to := orig.ReplyTo
	if len(to) == 0 {
		to = orig.From
	}
	// Replying to your own message (for example a note to yourself, or a
	// follow-up): the answer goes to whoever the original was sent to.
	if len(to) > 0 && all(to, func(a mail.Address) bool { return sameAddress(a, self) }) && len(orig.To) > 0 {
		to = orig.To
	}
	if len(to) == 0 {
		return Draft{}, ErrNoReplyAddress
	}

	d := Draft{
		From:       self,
		To:         to,
		Subject:    replySubject(orig.Subject),
		Body:       replyBody(orig, body),
		References: slices.Clone(orig.References),
	}
	if orig.MessageID != "" {
		d.InReplyTo = orig.MessageID
		if !slices.Contains(d.References, orig.MessageID) {
			d.References = append(d.References, orig.MessageID)
		}
	}

	if replyAll {
		for _, a := range append(slices.Clone(orig.To), orig.Cc...) {
			if sameAddress(a, self) || containsAddress(d.To, a) || containsAddress(d.Cc, a) {
				continue
			}
			d.Cc = append(d.Cc, a)
		}
	}
	return d, nil
}

// replySubject adds "Re: " unless the subject already has it.
func replySubject(subject string) string {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(subject)), "re:") {
		return subject
	}
	return "Re: " + subject
}

// replyBody puts the user's text first and the quoted original below it.
func replyBody(orig *mail.Message, body string) string {
	text := strings.ReplaceAll(mail.PlainText(orig), "\r\n", "\n")
	text = strings.TrimRight(text, "\n")
	body = strings.TrimRight(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
	if text == "" {
		return body + "\n"
	}

	var quoted strings.Builder
	for _, line := range strings.Split(text, "\n") {
		if line == "" {
			quoted.WriteString(">\n")
		} else {
			quoted.WriteString("> " + line + "\n")
		}
	}
	return fmt.Sprintf("%s\n\n%s\n%s", body, attribution(orig), quoted.String())
}

// attribution is the line above the quote: "On <date>, <who> wrote:".
func attribution(orig *mail.Message) string {
	who := "the sender"
	if len(orig.From) > 0 {
		who = orig.From[0].String()
	}
	if orig.Date.IsZero() {
		return who + " wrote:"
	}
	return fmt.Sprintf("On %s, %s wrote:", orig.Date.Local().Format("Mon, 2 Jan 2006 at 15:04"), who)
}

func sameAddress(a, b mail.Address) bool {
	return strings.EqualFold(a.Email, b.Email)
}

func containsAddress(list []mail.Address, a mail.Address) bool {
	return slices.ContainsFunc(list, func(x mail.Address) bool { return sameAddress(x, a) })
}

func all[T any](list []T, pred func(T) bool) bool {
	for _, v := range list {
		if !pred(v) {
			return false
		}
	}
	return true
}
