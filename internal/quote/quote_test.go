package quote

import (
	"strings"
	"testing"
)

func TestIsForward(t *testing.T) {
	tests := []struct {
		subject string
		want    bool
	}{
		{"Fwd: Travel plans", true},
		{"FW: Invoice", true},
		{"WG: Rechnung", true},
		{"TR: Facture", true},
		{"Re: Fwd: Travel plans", false}, // an answer to a forward
		{"RE: FW: Invoice", false},
		{"Re: Lunch", false},
		{"Forward planning", false},
		{"", false},
	}
	for _, tt := range tests {
		if got := IsForward(tt.subject); got != tt.want {
			t.Errorf("IsForward(%q) = %v, want %v", tt.subject, got, tt.want)
		}
	}
}

func TestTextStart(t *testing.T) {
	tests := []struct {
		name string
		text string
		want int
	}{
		{"no quote", "Hi Jane,\n\nsee you tomorrow.\n\nJohn", -1},
		{"gmail, attribution on one line",
			"Sounds good.\n\nOn Thu, 5 Nov 2026 at 23:57, Jane <jane@example.com> wrote:\n> Lunch?\n> J.", 2},
		{"gmail, attribution broken before wrote:",
			"test 2\n\nOn Thu, 5 Nov 2026 at 23:57, Jane Smith <jane@example.com>\nwrote:\n> att\n", 2},
		{"quote without attribution", "Yes.\n\n> Are you coming?\n>\n> Jane", 2},
		{"answers between the quoted lines stay", "> Coffee?\nYes.\n> Tea?\nNo.", -1},
		{"only the quote at the end folds", "> Coffee?\nYes.\n\nOn Monday Jane wrote:\n> Tea?\n> Cake?", 3},
		{"outlook separator", "Thanks.\n\n-----Original Message-----\nFrom: Jane\nSent: Monday", 2},
		{"outlook separator with spaces", "Thanks.\n\n----- Original Message -----\nFrom: Jane", 2},
		{"gmail forward", "FYI\n\n---------- Forwarded message ---------\nFrom: Jane", 2},
		{"apple forward", "Begin forwarded message:\n\nFrom: Jane", 0},
		{"croatian outlook", "Hvala.\r\n\r\nŠalje: Jane Smith\r\nPoslano: 4. srpnja 2024.\r\nPrima: John", 2},
		{"header block under a rule", "Thanks.\n\n________________________________\nFrom: Jane Smith\nSent: Monday\nTo: John", 2},
		{"a From line alone is ordinary text", "From: the team\nWe are moving.", -1},
		{"german", "Danke.\n\nVon: Renée Müller\nGesendet: Montag", 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := TextStart(tt.text); got != tt.want {
				t.Errorf("TextStart() = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestTextOpen(t *testing.T) {
	reply := "Sounds good.\n\nOn Monday Jane wrote:\n> Lunch?"
	if TextOpen(reply, 2, false) {
		t.Error("a reply with new text above the quote starts open")
	}
	if !TextOpen(reply, 2, true) {
		t.Error("a forward starts closed")
	}
	if !TextOpen("\n\u00a0\n-----Original Message-----\nFrom: Jane", 2, false) {
		t.Error("with nothing above the old message, it starts closed")
	}
}

// folded returns what FoldHTML put inside the fold, and the rest. ok is
// false if there is no fold.
func folded(t *testing.T, out string) (inside, before string, open, ok bool) {
	t.Helper()
	i := strings.Index(out, `<details class="quoted"`)
	if i < 0 {
		return "", "", false, false
	}
	end := strings.LastIndex(out, "</details>")
	tag := out[i : strings.Index(out[i:], ">")+i+1]
	return out[i:end], out[:i], strings.Contains(tag, "open"), true
}

func TestFoldHTML(t *testing.T) {
	tests := []struct {
		name       string
		html       string
		foldStarts string // the text the fold must start with, after the button
		notFolded  string // text that must stay outside
	}{
		{"gmail",
			`<div dir="ltr">Sounds good.</div><br><div class="gmail_quote gmail_quote_container"><div dir="ltr" class="gmail_attr">On Monday Jane wrote:<br></div><blockquote class="gmail_quote">Lunch?</blockquote></div>`,
			`<div class="gmail_quote gmail_quote_container">`, "Sounds good."},
		{"outlook on the web",
			`<div>Thanks.</div><div id="appendonsend"></div><hr style="display:inline-block;width:98%"><div id="divRplyFwdMsg"><b>From:</b> Jane<br><b>Sent:</b> Monday</div><div>Old text</div>`,
			`<div id="appendonsend">`, "Thanks."},
		{"outlook on the desktop",
			`<div class="WordSection1"><p class="MsoNormal">Thanks.</p><div style="border:none;border-top:solid #E1E1E1 1.0pt"><p class="MsoNormal"><b>From:</b> Jane Smith &lt;jane@example.com&gt;<br><b>Sent:</b> Monday<br><b>To:</b> John</p></div><p class="MsoNormal">Old text</p></div>`,
			`<div style="border:none`, "Thanks."},
		{"outlook header under an hr",
			`<p>Thanks.</p><hr><div><b>Šalje:</b> Jane<br><b>Poslano:</b> 4. srpnja 2024.</div><p>Old text</p>`,
			`<hr/>`, "Thanks."},
		{"apple mail",
			`<div>Yes.</div><div><br><blockquote type="cite"><div>On Monday, Jane wrote:</div><div>Coming?</div></blockquote></div>`,
			`<blockquote type="cite">`, "Yes."},
		{"thunderbird",
			`<p>Yes.</p><div class="moz-cite-prefix">On 05/07/2026 Jane wrote:<br></div><blockquote type="cite">Coming?</blockquote>`,
			`<div class="moz-cite-prefix">`, "Yes."},
		{"separator in text",
			`<div>Thanks.<br><br>-----Original Message-----<br>From: Jane<br>Sent: Monday</div>`,
			`-----Original Message-----`, "Thanks."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out := FoldHTML(tt.html, false)
			inside, before, open, ok := folded(t, out)
			if !ok {
				t.Fatalf("nothing folded:\n%s", out)
			}
			if open {
				t.Errorf("a reply starts open:\n%s", out)
			}
			if want := "<summary>•••</summary>" + tt.foldStarts; !strings.Contains(inside, want) {
				t.Errorf("the fold does not start with %q:\n%s", tt.foldStarts, out)
			}
			if !strings.Contains(before, tt.notFolded) || strings.Contains(inside, tt.notFolded) {
				t.Errorf("%q is not above the fold:\n%s", tt.notFolded, out)
			}
			if !strings.Contains(inside, "Old text") && !strings.Contains(inside, "Lunch?") && !strings.Contains(inside, "Coming?") && !strings.Contains(inside, "From: Jane") {
				t.Errorf("the old message is not in the fold:\n%s", out)
			}
		})
	}
}

func TestFoldHTMLOpen(t *testing.T) {
	reply := `<div>See below.</div><div class="gmail_quote">---------- Forwarded message ---------<br>From: Jane</div>`
	if _, _, open, _ := folded(t, FoldHTML(reply, true)); !open {
		t.Error("a forward starts closed")
	}
	bare := `<div>&nbsp;<br></div><div class="gmail_quote">On Monday Jane wrote:<blockquote>Hi</blockquote></div>`
	if _, _, open, _ := folded(t, FoldHTML(bare, false)); !open {
		t.Error("with nothing above the old message, it starts closed")
	}
	withImage := `<div><img src="cid:sig"></div><div class="gmail_quote">On Monday Jane wrote:</div>`
	if _, _, open, _ := folded(t, FoldHTML(withImage, false)); open {
		t.Error("an image above the old message is something to show; it starts open")
	}
}

func TestFoldHTMLLeavesOtherMailAlone(t *testing.T) {
	for _, body := range []string{
		`<p>Our newsletter</p><blockquote>A quote we like</blockquote>`,
		`<p>From: the team</p><p>We are moving.</p>`,
		`<table><tr><td>Sale</td></tr></table>`,
		``,
	} {
		if got := FoldHTML(body, false); got != body {
			t.Errorf("FoldHTML(%q) changed it:\n%s", body, got)
		}
	}
}
