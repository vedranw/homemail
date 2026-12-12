package compose

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vedranw/homemail/internal/mail"
)

var (
	self = mail.Address{Name: "Me", Email: "me@example.com"}
	jane = mail.Address{Name: "Jane Smith", Email: "jane@example.org"}
	bob  = mail.Address{Email: "bob@example.org"}
	cy   = mail.Address{Name: "Cy", Email: "cy@example.org"}
)

func original() *mail.Message {
	return &mail.Message{
		MessageID: "third@example.org",
		Date:      time.Date(2026, 10, 20, 14, 3, 0, 0, time.UTC),
		From:      []mail.Address{jane},
		To:        []mail.Address{self, bob},
		Cc:        []mail.Address{cy},
		Subject:   "Planning",
		TextBody:  "First line.\r\n\r\nSecond line.\r\n",
	}
}

func addrs(list []mail.Address) []string {
	var out []string
	for _, a := range list {
		out = append(out, a.Email)
	}
	return out
}

func TestReplyGoesToTheSender(t *testing.T) {
	d, err := Reply(original(), self, "Thanks!", false)
	if err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(addrs(d.To), []string{"jane@example.org"}) || len(d.Cc) != 0 {
		t.Errorf("To = %v, Cc = %v, want only the sender", addrs(d.To), addrs(d.Cc))
	}
	if d.From != self {
		t.Errorf("From = %v, want %v", d.From, self)
	}
}

func TestReplyPrefersReplyTo(t *testing.T) {
	o := original()
	o.From = []mail.Address{{Name: "Mailing List", Email: "list@example.org"}}
	o.ReplyTo = []mail.Address{jane}

	d, err := Reply(o, self, "x", false)
	if err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(addrs(d.To), []string{"jane@example.org"}) {
		t.Errorf("To = %v, want the Reply-To address", addrs(d.To))
	}
}

func TestReplyAllKeepsOthersButNotMe(t *testing.T) {
	o := original()
	o.To = []mail.Address{{Name: "ME", Email: "ME@example.com"}, bob, jane} // own address in other case, sender repeated

	d, err := Reply(o, self, "x", true)
	if err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(addrs(d.To), []string{"jane@example.org"}) {
		t.Errorf("To = %v", addrs(d.To))
	}
	if want := []string{"bob@example.org", "cy@example.org"}; !slices.Equal(addrs(d.Cc), want) {
		t.Errorf("Cc = %v, want %v (not me, not the sender again)", addrs(d.Cc), want)
	}
}

func TestReplyToMyOwnMessageGoesToItsRecipients(t *testing.T) {
	o := original()
	o.From = []mail.Address{self}
	o.To = []mail.Address{jane, bob}

	d, err := Reply(o, self, "x", false)
	if err != nil {
		t.Fatal(err)
	}

	if want := []string{"jane@example.org", "bob@example.org"}; !slices.Equal(addrs(d.To), want) {
		t.Errorf("To = %v, want %v", addrs(d.To), want)
	}
}

func TestReplyToANoteToMyself(t *testing.T) {
	o := original()
	o.From = []mail.Address{self}
	o.To = []mail.Address{self}

	d, err := Reply(o, self, "x", false)
	if err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(addrs(d.To), []string{"me@example.com"}) {
		t.Errorf("To = %v, want myself", addrs(d.To))
	}
}

func TestReplyWithoutAnySender(t *testing.T) {
	o := original()
	o.From, o.ReplyTo = nil, nil

	if _, err := Reply(o, self, "x", false); err == nil {
		t.Error("error = nil, want one")
	}
}

func TestReplySubject(t *testing.T) {
	tests := []struct{ in, want string }{
		{"Planning", "Re: Planning"},
		{"Re: Planning", "Re: Planning"},
		{"RE: Planning", "RE: Planning"},
		{"  re: Planning", "  re: Planning"},
		{"", "Re: "},
	}
	for _, tt := range tests {
		if got := replySubject(tt.in); got != tt.want {
			t.Errorf("replySubject(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestReplyThreadHeaders(t *testing.T) {
	o := original()
	o.References = []string{"first@example.org", "second@example.org"}

	d, err := Reply(o, self, "x", false)
	if err != nil {
		t.Fatal(err)
	}

	if d.InReplyTo != "third@example.org" {
		t.Errorf("InReplyTo = %q", d.InReplyTo)
	}
	want := []string{"first@example.org", "second@example.org", "third@example.org"}
	if !slices.Equal(d.References, want) {
		t.Errorf("References = %v, want %v", d.References, want)
	}
	if !slices.Equal(o.References, []string{"first@example.org", "second@example.org"}) {
		t.Errorf("the original message was modified: %v", o.References)
	}
}

func TestReplyThreadHeadersWithoutMessageID(t *testing.T) {
	o := original()
	o.MessageID = ""

	d, err := Reply(o, self, "x", false)
	if err != nil {
		t.Fatal(err)
	}

	if d.InReplyTo != "" || len(d.References) != 0 {
		t.Errorf("InReplyTo = %q, References = %v, want none", d.InReplyTo, d.References)
	}
}

func TestReplyQuotesTheOriginal(t *testing.T) {
	d, err := Reply(original(), self, "Thanks!\n", false)
	if err != nil {
		t.Fatal(err)
	}

	want := "Thanks!\n\n" +
		"On Tue, 20 Oct 2026 at " + time.Date(2026, 10, 20, 14, 3, 0, 0, time.UTC).Local().Format("15:04") +
		", Jane Smith <jane@example.org> wrote:\n" +
		"> First line.\n" +
		">\n" +
		"> Second line.\n"
	if d.Body != want {
		t.Errorf("Body =\n%q\nwant\n%q", d.Body, want)
	}
}

func TestReplyQuotesHTMLOnlyMessagesAsText(t *testing.T) {
	o := original()
	o.TextBody = ""
	o.HTMLBody = "<p>Hello <b>there</b></p>"

	d, err := Reply(o, self, "x", false)
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(d.Body, "> Hello there\n") {
		t.Errorf("Body = %q, want the HTML converted to quoted text", d.Body)
	}
}

func TestReplyWithoutOriginalTextHasNoQuote(t *testing.T) {
	o := original()
	o.TextBody = ""

	d, err := Reply(o, self, "Just this", false)
	if err != nil {
		t.Fatal(err)
	}

	if d.Body != "Just this\n" {
		t.Errorf("Body = %q, want only the user's text", d.Body)
	}
}

func TestReplyAttributionWithoutDate(t *testing.T) {
	o := original()
	o.Date = time.Time{}

	d, err := Reply(o, self, "x", false)
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(d.Body, "\nJane Smith <jane@example.org> wrote:\n") {
		t.Errorf("Body = %q, want an attribution without a date", d.Body)
	}
}
