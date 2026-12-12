package search

import (
	"strings"
	"testing"
)

// show writes segments as text with the hits in [brackets].
func show(segs []Segment) string {
	var b strings.Builder
	for _, s := range segs {
		if s.Hit {
			b.WriteString("[" + s.Text + "]")
		} else {
			b.WriteString(s.Text)
		}
	}
	return b.String()
}

func TestMark(t *testing.T) {
	q := Parse("cafe subject:novemb from:shop")
	got := show(q.Mark("Your CAFÉ bill for November, from the Shop"))
	// from: is about the sender, not the subject: Shop stays unmarked.
	if want := "Your [CAFÉ] bill for [November], from the Shop"; got != want {
		t.Errorf("Mark = %q, want %q", got, want)
	}
	if got := show(Parse("is:unread").Mark("Plain subject")); got != "Plain subject" {
		t.Errorf("Mark without words = %q", got)
	}
}

func TestSnippet(t *testing.T) {
	text := "Dear customer,\n\n" + strings.Repeat("this is a long introduction to the message ", 20) +
		"and at the end we send your café bill for November as an attachment.\nKind regards, Shop"
	got := show(Parse("cafe").Snippet(text, 80))
	if !strings.HasPrefix(got, "…") || !strings.Contains(got, "[café]") {
		t.Errorf("Snippet = %q, want the part around the hit", got)
	}
	// The text ends soon after the hit, so the piece starts earlier and is
	// as long as asked.
	if n := len([]rune(got)); n < 75 {
		t.Errorf("Snippet is %d characters long, want about 80: %q", n, got)
	}
	// A hit in the middle: cut on both sides.
	middle := show(Parse("introduction").Snippet(text, 60))
	if !strings.HasPrefix(middle, "…") || !strings.HasSuffix(middle, "…") || !strings.Contains(middle, "[introduction]") {
		t.Errorf("Snippet = %q, want it cut on both sides", middle)
	}
	if strings.Contains(got, "\n") || strings.Contains(got, "  ") {
		t.Errorf("Snippet = %q, want line breaks and double spaces gone", got)
	}
	if len([]rune(got)) > 110 {
		t.Errorf("Snippet is %d characters long, want about 80", len([]rune(got)))
	}
	if i := strings.Index(got, "[café]"); i < 10 {
		t.Errorf("Snippet = %q, want some text before the hit", got)
	}

	// No hit in the text (it was in the subject): the start.
	got = show(Parse("subject:november").Snippet(text, 40))
	if !strings.HasPrefix(got, "Dear customer, this is") || !strings.HasSuffix(got, "…") {
		t.Errorf("Snippet without a hit = %q, want the start", got)
	}

	// A short text with the hit at the start: no dots.
	if got := show(Parse("regards").Snippet("Regards from Split", 80)); got != "[Regards] from Split" {
		t.Errorf("short snippet = %q", got)
	}
	if got := Parse("x").Snippet("", 80); len(got) != 0 {
		t.Errorf("empty text: %v", got)
	}
}
