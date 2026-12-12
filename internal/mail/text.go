package mail

import (
	"html"
	"regexp"
	"strings"
)

// Compiled once at startup; a Regexp is safe for concurrent use and never changes.
var (
	reComment    = regexp.MustCompile(`(?s)<!--.*?-->`)
	reScriptlike = regexp.MustCompile(`(?is)<script\b.*?</script>|<style\b.*?</style>|<head\b.*?</head>`)
	reSpaces     = regexp.MustCompile(`\s+`)
	reLineBreak  = regexp.MustCompile(`(?i)<br\s*/?>|</(?:div|tr|li)\s*>`)
	reParaBreak  = regexp.MustCompile(`(?i)</(?:p|h[1-6]|table|ul|ol|blockquote)\s*>`)
	reTag        = regexp.MustCompile(`<[^>]*>`)
	reInlineWS   = regexp.MustCompile(`[ \t]+`)
	reBlankLines = regexp.MustCompile(`\n{3,}`)
)

// PlainText returns the message text for showing in a terminal. It prefers the
// text/plain body; if there is none, it makes a rough conversion of the HTML
// body. The conversion is deliberately simple, not a real HTML renderer.
func PlainText(m *Message) string {
	if strings.TrimSpace(m.TextBody) != "" {
		return m.TextBody
	}
	return htmlToText(m.HTMLBody)
}

func htmlToText(s string) string {
	s = reComment.ReplaceAllString(s, "")
	s = reScriptlike.ReplaceAllString(s, "")
	// Whitespace in HTML source (including newlines) is not significant;
	// only tags like <br> (new line) and </p> (blank line) break lines.
	s = reSpaces.ReplaceAllString(s, " ")
	s = reLineBreak.ReplaceAllString(s, "\n")
	s = reParaBreak.ReplaceAllString(s, "\n\n")
	s = reTag.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	s = strings.ReplaceAll(s, " ", " ") // &nbsp;

	lines := strings.Split(s, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimSpace(reInlineWS.ReplaceAllString(line, " "))
	}
	s = strings.Join(lines, "\n")
	s = reBlankLines.ReplaceAllString(s, "\n\n")
	return strings.TrimSpace(s)
}
