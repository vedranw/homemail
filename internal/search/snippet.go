package search

import (
	"strings"
	"unicode"
)

// Segment is a piece of text that is shown, a hit of the search or not.
// The page writes each as text and wraps the hits in <mark>.
type Segment struct {
	Text string
	Hit  bool
}

// markWords are the folded words the query looks for in the given parts,
// the ones to mark there.
func (q Query) markWords(parts ...Part) []string {
	var words []string
	for _, t := range q.Terms {
		for _, p := range parts {
			if t.In == p {
				words = append(words, t.Words...)
				break
			}
		}
	}
	return words
}

// Mark splits a subject into segments, with the words the query looks for
// in subjects marked.
func (q Query) Mark(subject string) []Segment {
	return mark([]rune(subject), q.markWords(Anywhere, Subject))
}

// Snippet returns a piece of the text, about width characters long, around
// the first word the query looks for, with the words marked and "…" where
// it was cut. If no word is found there (the hit was in the subject or the
// sender), it is the start of the text. Line breaks and runs of spaces
// become single spaces.
func (q Query) Snippet(text string, width int) []Segment {
	runes := []rune(strings.Join(strings.Fields(text), " "))
	words := q.markWords(Anywhere)

	start := 0
	if first := firstHit(runes, words); first > 0 {
		// Some text before the hit, so it is read in context, starting at a
		// word; more of it when the text ends soon after the hit.
		start = max(0, min(first-width/4, len(runes)-width))
		for start > 0 && isWordRune(runes[start-1]) {
			start++
		}
	}
	end := min(len(runes), start+width)
	for end < len(runes) && isWordRune(runes[end]) && end-start < width+20 {
		end++ // finish the word
	}

	segs := mark(runes[start:end], words)
	if start > 0 {
		segs = append([]Segment{{Text: "…"}}, segs...)
	}
	if end < len(runes) {
		segs = append(segs, Segment{Text: "…"})
	}
	return segs
}

// firstHit returns where the first word that one of words starts is, or -1.
func firstHit(runes []rune, words []string) int {
	for _, w := range wordSpans(runes) {
		if hits(string(runes[w[0]:w[1]]), words) {
			return w[0]
		}
	}
	return -1
}

// mark splits runes into segments: the words that start with one of words
// are hits, everything else is not.
func mark(runes []rune, words []string) []Segment {
	var (
		segs []Segment
		from int // start of the text not yet in a segment
	)
	for _, w := range wordSpans(runes) {
		if !hits(string(runes[w[0]:w[1]]), words) {
			continue
		}
		if w[0] > from {
			segs = append(segs, Segment{Text: string(runes[from:w[0]])})
		}
		segs = append(segs, Segment{Text: string(runes[w[0]:w[1]]), Hit: true})
		from = w[1]
	}
	if from < len(runes) {
		segs = append(segs, Segment{Text: string(runes[from:])})
	}
	return segs
}

// hits reports whether a word of the text starts with one of words, as the
// search index matches them: folded.
func hits(word string, words []string) bool {
	folded := Fold(word)
	for _, w := range words {
		if strings.HasPrefix(folded, w) {
			return true
		}
	}
	return false
}

// wordSpans returns where the words of runes are, as [start, end) pairs:
// runs of letters and digits, the way Words splits a search.
func wordSpans(runes []rune) [][2]int {
	var (
		spans [][2]int
		start = -1
	)
	for i, r := range runes {
		switch {
		case isWordRune(r) && start < 0:
			start = i
		case !isWordRune(r) && start >= 0:
			spans = append(spans, [2]int{start, i})
			start = -1
		}
	}
	if start >= 0 {
		spans = append(spans, [2]int{start, len(runes)})
	}
	return spans
}

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.Is(unicode.Mn, r)
}
