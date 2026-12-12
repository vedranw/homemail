// Package search reads what someone types into the search box, such as
//
//	invoice from:shop is:unread after:2026-10-01
//
// into a Query that the store turns into SQL. Words are found anywhere in a
// message, as words or the start of one, without regard to case or
// accents; operators narrow the search, much as in Gmail.
package search

import (
	"strings"
	"time"
	"unicode"

	"github.com/vedranw/homemail/internal/imap"
)

// Query is a parsed search. The zero Query matches every message.
type Query struct {
	// Terms must all be found. Each is a word, the start of a word, or a
	// phrase, in the whole message or in one part of it.
	Terms []Term
	// Exclude are words that must not be in the message, folded; ExcludeText
	// the same as typed.
	Exclude     []string
	ExcludeText []string

	HasAttachment bool
	Unread        bool // is:unread
	Read          bool // is:read
	Starred       bool // is:starred
	// In is a mailbox: a role such as "inbox" or "sent", or a name.
	In string
	// After and Before bound the date: on or after After, before Before.
	// Zero for no bound.
	After, Before time.Time
}

// Part says where in a message a term must be found.
type Part string

// The parts, as the weights of the search index (migration 0010) name them.
const (
	Anywhere Part = ""
	Subject  Part = "A"
	From     Part = "B"
	To       Part = "C" // the recipients, Cc included
)

// Term is one thing to find: some words, folded (see Fold), each found as a
// word or the start of one; or with Phrase, those words next to each other.
type Term struct {
	Words  []string
	Phrase bool
	In     Part
	Text   string // as typed, without quotes: what the mail server is asked for
}

// Parse reads a search as typed. It never fails: what is not an operator
// it knows, such as "http://example.com", is searched as words.
func Parse(s string) Query {
	var q Query
	for _, tok := range tokens(s) {
		key, value, isOp := strings.Cut(tok.text, ":")
		if tok.quoted || !isOp || value == "" && !tok.valueQuoted {
			q.addWords(tok, Anywhere)
			continue
		}
		key = strings.ToLower(key)
		lower := strings.ToLower(value)
		switch {
		case key == "from":
			q.addWords(token{text: value, quoted: tok.valueQuoted}, From)
		case key == "to":
			q.addWords(token{text: value, quoted: tok.valueQuoted}, To)
		case key == "subject":
			q.addWords(token{text: value, quoted: tok.valueQuoted}, Subject)
		case key == "has" && (lower == "attachment" || lower == "attachments"):
			q.HasAttachment = true
		case key == "is" && lower == "unread":
			q.Unread = true
		case key == "is" && lower == "read":
			q.Read = true
		case key == "is" && (lower == "starred" || lower == "flagged"):
			q.Starred = true
		case key == "in":
			q.In = lower
		case key == "after" && parseDate(value) != (time.Time{}):
			q.After = parseDate(value)
		case key == "before" && parseDate(value) != (time.Time{}):
			q.Before = parseDate(value)
		default:
			q.addWords(tok, Anywhere)
		}
	}
	return q
}

// addWords adds what a token says to find. A minus in front excludes the
// words instead.
func (q *Query) addWords(tok token, in Part) {
	text := tok.text
	if !tok.quoted && in == Anywhere && strings.HasPrefix(text, "-") && len(text) > 1 {
		if words := Words(text[1:]); len(words) > 0 {
			q.Exclude = append(q.Exclude, words...)
			q.ExcludeText = append(q.ExcludeText, text[1:])
		}
		return
	}
	words := Words(text)
	if len(words) == 0 {
		return
	}
	text = strings.TrimSpace(text)
	if tok.quoted && len(words) > 1 {
		q.Terms = append(q.Terms, Term{Words: words, Phrase: true, In: in, Text: text})
		return
	}
	// "e-mail" is the words e and mail, both to be found.
	q.Terms = append(q.Terms, Term{Words: words, In: in, Text: text})
}

// IsZero reports whether the query matches every message.
func (q Query) IsZero() bool {
	return len(q.Terms) == 0 && len(q.Exclude) == 0 && !q.HasAttachment && !q.Unread &&
		!q.Read && !q.Starred && q.In == "" && q.After.IsZero() && q.Before.IsZero()
}

// TSQuery returns the words of the query in the syntax of Postgres's
// to_tsquery, or "" if it has none: "invoice:* & shop:*B & !spam". The words
// are folded and made of letters and digits only, so they cannot break the
// syntax.
func (q Query) TSQuery() string {
	var parts []string
	for _, t := range q.Terms {
		if t.Phrase {
			// Next to each other, in this order; the last may be the start
			// of a word, like the words typed so far.
			ws := make([]string, len(t.Words))
			for i, w := range t.Words {
				switch {
				case i == len(t.Words)-1:
					ws[i] = w + ":*" + string(t.In)
				case t.In != "":
					ws[i] = w + ":" + string(t.In)
				default:
					ws[i] = w
				}
			}
			parts = append(parts, "("+strings.Join(ws, " <-> ")+")")
			continue
		}
		for _, w := range t.Words {
			parts = append(parts, w+":*"+string(t.In))
		}
	}
	for _, w := range q.Exclude {
		parts = append(parts, "!"+w)
	}
	return strings.Join(parts, " & ")
}

// Words splits text into the words a search looks for: folded, and broken
// at everything that is not a letter or a digit, as the search index breaks
// them.
func Words(text string) []string {
	return strings.FieldsFunc(Fold(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
}

// token is one piece of a typed search: a word, an operator such as
// from:john, or a quoted phrase.
type token struct {
	text        string
	quoted      bool // the whole token was in quotes
	valueQuoted bool // an operator's value was in quotes: from:"John Doe"
}

// tokens splits a search at spaces, keeping quoted parts together.
func tokens(s string) []token {
	var (
		out []token
		cur strings.Builder
		in  bool // inside quotes
		tok token
	)
	flush := func() {
		if cur.Len() > 0 || tok.valueQuoted {
			tok.text = cur.String()
			out = append(out, tok)
		}
		cur.Reset()
		tok = token{}
	}
	for _, r := range s {
		switch {
		case r == '"':
			if !in && cur.Len() == 0 {
				tok.quoted = true
			} else if !in && strings.HasSuffix(cur.String(), ":") {
				tok.valueQuoted = true
			}
			in = !in
			if !in && (tok.quoted || tok.valueQuoted) {
				flush()
			}
		case unicode.IsSpace(r) && !in:
			flush()
		default:
			cur.WriteRune(r)
		}
	}
	flush()
	return out
}

// parseDate reads 2026-10-01 or 2026/10/01, at midnight UTC; zero if it is
// neither.
func parseDate(s string) time.Time {
	for _, layout := range []string{"2006-01-02", "2006/01/02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}
	return time.Time{}
}

// Server returns the search as the mail server can do it, for the mail that
// is only there (see imap.Client.Search). It finds at least what the search
// finds here, and usually somewhat more: IMAP matches parts of words. What
// it brings is searched again here, which sorts that out. has:attachment
// and in: are not for the server: the first IMAP cannot ask, the second is
// which mailbox is searched.
func (q Query) Server() imap.Criteria {
	c := imap.Criteria{
		Not:        q.ExcludeText,
		Unseen:     q.Unread,
		Seen:       q.Read,
		Flagged:    q.Starred,
		SentSince:  q.After,
		SentBefore: q.Before,
	}
	for _, t := range q.Terms {
		switch t.In {
		case From:
			c.From = append(c.From, t.Text)
		case To:
			c.To = append(c.To, t.Text)
		case Subject:
			c.Subject = append(c.Subject, t.Text)
		default:
			c.Text = append(c.Text, t.Text)
		}
	}
	return c
}

// roles are the words in: understands for mailboxes by what they are for,
// whatever the server calls them.
var roles = map[string]string{
	"inbox": "inbox", "sent": "sent", "drafts": "drafts", "draft": "drafts",
	"trash": "trash", "bin": "trash", "spam": "junk", "junk": "junk",
	"all": "all", "archive": "archive", "starred": "flagged", "important": "important",
}

// Role returns the role a word after in: means, such as "junk" for spam;
// "" if it names no role but perhaps a mailbox.
func Role(in string) string {
	return roles[in]
}

// MailboxMatches reports whether in: means the mailbox with this name and
// role: by role, or by name with or without Gmail's "[Gmail]/".
func MailboxMatches(in, name, role string) bool {
	name = strings.ToLower(name)
	return (Role(in) != "" && Role(in) == role) || name == in || name == "[gmail]/"+in
}
