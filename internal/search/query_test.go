package search

import (
	"slices"
	"testing"
	"time"
)

func TestFold(t *testing.T) {
	for in, want := range map[string]string{
		"Crème Brûlée": "creme brulee",
		"Đ Ł Æ Œ ı":    "d l ae oe i",
		"Straße Øre":   "strasse ore",
		"plain 123":    "plain 123",
	} {
		if got := Fold(in); got != want {
			t.Errorf("Fold(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestWords(t *testing.T) {
	got := Words("E-mail: jane@Work.example, Café!")
	want := []string{"e", "mail", "jane", "work", "example", "cafe"}
	if !slices.Equal(got, want) {
		t.Errorf("Words = %q, want %q", got, want)
	}
}

func TestParse(t *testing.T) {
	q := Parse(`Café from:shop "naïve approach" -spam subject:offer to:"Jane Smith" ` +
		`has:attachment is:unread is:starred in:Inbox after:2026-10-01 before:2026/11/01 http://example.com`)

	wantTerms := []Term{
		{Words: []string{"cafe"}},
		{Words: []string{"shop"}, In: From},
		{Words: []string{"naive", "approach"}, Phrase: true},
		{Words: []string{"offer"}, In: Subject},
		{Words: []string{"jane", "smith"}, Phrase: true, In: To},
		{Words: []string{"http", "example", "com"}},
	}
	if len(q.Terms) != len(wantTerms) {
		t.Fatalf("terms = %+v, want %+v", q.Terms, wantTerms)
	}
	for i, want := range wantTerms {
		got := q.Terms[i]
		if !slices.Equal(got.Words, want.Words) || got.Phrase != want.Phrase || got.In != want.In {
			t.Errorf("term %d = %+v, want %+v", i, got, want)
		}
	}
	if !slices.Equal(q.Exclude, []string{"spam"}) {
		t.Errorf("exclude = %q", q.Exclude)
	}
	if !q.HasAttachment || !q.Unread || !q.Starred || q.Read || q.In != "inbox" {
		t.Errorf("flags: %+v", q)
	}
	if !q.After.Equal(time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)) || !q.Before.Equal(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("dates: after %v, before %v", q.After, q.Before)
	}
}

func TestParseOddInput(t *testing.T) {
	for _, s := range []string{"", "   ", `"`, `""`, "from:", "-", "after:yesterday", `"unclosed phrase`, ":::"} {
		q := Parse(s) // must not panic
		_ = q.TSQuery()
	}
	if q := Parse("after:yesterday"); !q.After.IsZero() || len(q.Terms) != 1 {
		t.Errorf("after:yesterday = %+v, want the words searched", q)
	}
	if q := Parse("   "); !q.IsZero() {
		t.Errorf("blank search = %+v, want zero", q)
	}
	if q := Parse(`"unclosed phrase`); len(q.Terms) != 1 || !q.Terms[0].Phrase {
		t.Errorf("unclosed quote = %+v, want a phrase", q)
	}
}

func TestTSQuery(t *testing.T) {
	tests := map[string]string{
		"cafe":                    "cafe:*",
		"e-mail":                  "e:* & mail:*",
		`"naive approach"`:        "(naive <-> approach:*)",
		`from:"Jane Smith" -spam`: "(jane:B <-> smith:*B) & !spam",
		"subject:offer to:john":   "offer:*A & john:*C",
		"is:unread":               "",
		"x'); DROP TABLE x; --'":  "x:* & drop:* & table:* & x:*",
	}
	for in, want := range tests {
		if got := Parse(in).TSQuery(); got != want {
			t.Errorf("TSQuery(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestServer(t *testing.T) {
	c := Parse(`Café from:shop "naïve approach" -spam subject:offer to:jane is:unread after:2026-10-01 has:attachment`).Server()
	if !slices.Equal(c.Text, []string{"Café", "naïve approach"}) {
		t.Errorf("text = %q, want the words as typed, accents and all", c.Text)
	}
	if !slices.Equal(c.From, []string{"shop"}) || !slices.Equal(c.Subject, []string{"offer"}) || !slices.Equal(c.To, []string{"jane"}) {
		t.Errorf("from %q, subject %q, to %q", c.From, c.Subject, c.To)
	}
	if !slices.Equal(c.Not, []string{"spam"}) || !c.Unseen || c.SentSince.IsZero() {
		t.Errorf("criteria = %+v", c)
	}
}
