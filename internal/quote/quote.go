// Package quote finds where a reply or a forward stops and the mail it
// answers begins: the "On Monday, Jane wrote:" with the old message under
// it, or Outlook's From/Sent/To/Subject block. The web interface folds
// that part away, as other mail programs do, so the new text stands out.
//
// Every mail program marks the old message differently, and many not at
// all, so this is a set of rules for the common ones. When none fits,
// nothing is folded: the message looks as it did before.
package quote

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The words mail programs put before the old message, in the languages of
// the interface and a few more. Matched without regard to case.
var (
	// A forward's subject starts with one of these (after any Re:). A reply
	// to a forward starts with Re: and is a reply.
	forwardSubject = regexp.MustCompile(`(?i)^\s*(fwd?|fw|wg|tr|rv|enc|doorst|proslijeđeno)\s*:`)

	// A line of its own above the old message:
	//   -----Original Message-----
	//   ---------- Forwarded message ---------
	//   Begin forwarded message:
	separator = regexp.MustCompile(`(?i)^\s*(-{2,}\s*(original message|forwarded message|original-nachricht|ursprüngliche nachricht|weitergeleitete nachricht|message d'origine|message transféré|mensaje original|mensaje reenviado|izvorna poruka|originalna poruka|proslijeđena poruka)|begin forwarded message:)`)

	// Outlook's header block: a From line, and soon after it a Sent or Date
	// line. A From line alone is too common in ordinary text to count.
	fromLine = regexp.MustCompile(`(?i)^\s*\*?(from|od|šalje|pošiljatelj|von|de|da|van)\s*:\*?\s*\S`)
	sentLine = regexp.MustCompile(`(?i)^\s*\*?(sent|date|poslano|datum|gesendet|envoyé|enviado|fecha|inviato|verzonden)\s*:`)

	// A line of only underscores or dashes, which Outlook puts above its
	// header block in plain text.
	ruleLine = regexp.MustCompile(`^\s*(_{8,}|-{8,})\s*$`)
)

// IsForward reports whether the subject is the one of a forwarded message.
// A forward is shown with the old message open: it is the point of it.
func IsForward(subject string) bool {
	return forwardSubject.MatchString(subject)
}

// TextStart returns the number of the line (counted from 0, lines split at
// "\n") on which the old message begins in a plain text body, or -1 if it
// has none.
//
// That is the first separator or Outlook header block, or else the quote
// at the end: the lines starting with ">" that nothing but quoted lines
// follow, with the "On ..., Jane wrote:" above them. Quotes followed by
// new text are answers written between the old lines, and stay as they
// are.
func TextStart(text string) int {
	lines := strings.Split(text, "\n")
	for i := range lines {
		lines[i] = strings.TrimSuffix(lines[i], "\r")
	}

	for i, line := range lines {
		if separator.MatchString(line) {
			return i
		}
		if fromLine.MatchString(line) && sentFollows(lines[i+1:]) {
			if p := previousText(lines, i); p >= 0 && ruleLine.MatchString(lines[p]) {
				return p
			}
			return i
		}
	}
	return trailingQuote(lines)
}

// sentFollows reports whether one of the next few lines is a Sent or Date
// line, as in Outlook's header block.
func sentFollows(lines []string) bool {
	for i, line := range lines {
		if i == 5 {
			break
		}
		if sentLine.MatchString(line) {
			return true
		}
	}
	return false
}

// trailingQuote finds the quote at the end of lines and returns where it
// begins, its attribution line included, or -1.
func trailingQuote(lines []string) int {
	start := -1
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		if !strings.HasPrefix(line, ">") {
			break
		}
		start = i
	}
	if start < 0 {
		return -1
	}

	// "On Thu, 5 Nov 2026 at 23:57, Jane Smith <jane@example.com> wrote:",
	// which Gmail breaks before "wrote:" when it is long.
	p := previousText(lines, start)
	if p < 0 || !strings.HasSuffix(strings.TrimSpace(lines[p]), ":") {
		return start
	}
	if utf8.RuneCountInString(strings.TrimSpace(lines[p])) <= 25 && p > 0 && strings.TrimSpace(lines[p-1]) != "" {
		return p - 1
	}
	return p
}

// previousText returns the last line before i that is not blank, or -1.
func previousText(lines []string, i int) int {
	for i--; i >= 0; i-- {
		if strings.TrimSpace(lines[i]) != "" {
			return i
		}
	}
	return -1
}

// hasText reports whether s has anything but white space, the no-break
// space and zero-width characters mail programs scatter around included.
func hasText(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool {
		return !unicode.IsSpace(r) && r != '\u200b' && r != '\u200c' && r != '\u200d' && r != '\ufeff'
	}) >= 0
}

// TextOpen reports whether the old message of a text body, starting on
// line start, is to be shown open: in a forward, and when there is no new
// text above it to show instead.
func TextOpen(text string, start int, forward bool) bool {
	if forward {
		return true
	}
	lines := strings.SplitN(text, "\n", start+1)
	return !hasText(strings.Join(lines[:min(start, len(lines))], "\n"))
}
