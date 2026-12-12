package search

import (
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// special are letters that are not a plain letter with an accent mark, so
// taking marks away does not change them, but that Postgres's unaccent
// turns into plain letters all the same.
var special = map[rune]string{
	'đ': "d", 'ł': "l", 'ø': "o", 'ß': "ss", 'æ': "ae", 'œ': "oe", 'ħ': "h", 'ı': "i",
}

// Fold makes text comparable the way the search index (migration 0010)
// stores it: lower case and without accents, so "Café" and "cafe"
// are the same word. It does in Go what mail_fold does in the database, for
// the letters mail is written in.
func Fold(s string) string {
	var b strings.Builder
	// NFD splits a letter with an accent into the letter and the accent
	// mark ("é" becomes "e" and a combining acute accent); the marks (category Mn)
	// are dropped.
	for _, r := range norm.NFD.String(strings.ToLower(s)) {
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		if plain, ok := special[r]; ok {
			b.WriteString(plain)
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}
