package quote

import (
	"regexp"
	"slices"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// FoldedClass is the class of the <details> element FoldHTML wraps the old
// message in. The sanitizer must let it through, and the page that shows
// the mail styles it.
const FoldedClass = "quoted"

// spaces is a run of white space in HTML source, the no-break space included.
var spaces = regexp.MustCompile(`[\s\x{00a0}]+`)

// The classes and ids with which mail programs mark the old message.
var (
	quoteClasses = []string{
		"gmail_quote",           // Gmail: the "On ..., wrote:" and the quote under it
		"gmail_quote_container", // Gmail, newer
		"yahoo_quoted",          // Yahoo
		"moz-cite-prefix",       // Thunderbird: the "On ..., wrote:" above the quote
		"protonmail_quote",      // Proton Mail
		"zmail_extra",           // Zoho
	}
	quoteIDs = []string{
		"appendonsend",  // Outlook on the web: an empty div right above
		"divRplyFwdMsg", // Outlook: the From/Sent/To/Subject block
		"x_appendonsend",
		"x_divRplyFwdMsg", // the same, from a mail that went through Outlook once more
	}
)

// FoldHTML returns body with the old message, if it finds one, wrapped in
// <details class="quoted">, so that it shows folded behind a "•••" button
// that needs no script. In a forward, or when nothing comes before the old
// message, it starts open.
//
// body is the HTML as the message has it. FoldHTML runs before the
// sanitizer, which decides what of it is shown; it only moves elements.
func FoldHTML(body string, forward bool) string {
	doc, err := html.Parse(strings.NewReader(body))
	if err != nil {
		return body // html.Parse fails only when reading fails
	}
	root := findBody(doc)
	if root == nil {
		return body
	}
	start := findStart(root)
	if start == nil {
		return body
	}

	details := wrapFrom(start)
	if forward || !contentBefore(root, details) {
		details.Attr = append(details.Attr, html.Attribute{Key: "open"})
	}

	var b strings.Builder
	if err := html.Render(&b, doc); err != nil {
		return body
	}
	return b.String()
}

// findBody returns the <body> element; html.Parse always makes one.
func findBody(n *html.Node) *html.Node {
	if n.Type == html.ElementNode && n.DataAtom == atom.Body {
		return n
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if b := findBody(c); b != nil {
			return b
		}
	}
	return nil
}

// findStart returns the first node, in reading order, at which the old
// message begins, or nil.
func findStart(n *html.Node) *html.Node {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if startsQuote(c) {
			if c.Type == html.ElementNode && fromLine.MatchString(text(c)) {
				// Outlook draws a line above its header block, sometimes
				// as an <hr> of its own.
				if p := previousElement(c); p != nil && p.DataAtom == atom.Hr {
					return p
				}
			}
			return c
		}
		if s := findStart(c); s != nil {
			return s
		}
	}
	return nil
}

// startsQuote reports whether the old message begins at n.
func startsQuote(n *html.Node) bool {
	switch n.Type {
	case html.TextNode:
		// "-----Original Message-----" within the text, as plain text
		// turned into HTML has it.
		return separator.MatchString(n.Data)
	case html.ElementNode:
	default:
		return false
	}

	for _, a := range n.Attr {
		switch a.Key {
		case "class":
			if slices.ContainsFunc(strings.Fields(a.Val), func(c string) bool { return slices.Contains(quoteClasses, c) }) {
				return true
			}
		case "id":
			if slices.Contains(quoteIDs, a.Val) {
				return true
			}
		case "type":
			// Apple Mail and others: <blockquote type="cite">.
			if n.DataAtom == atom.Blockquote && strings.EqualFold(a.Val, "cite") {
				return true
			}
		}
	}

	// Outlook on the desktop marks nothing: an element whose text begins
	// with "From: ..." and soon has "Sent: ...", one line under the other.
	if n.DataAtom != atom.Div && n.DataAtom != atom.P {
		return false
	}
	lines := strings.Split(text(n), "\n")
	return len(lines) > 1 && fromLine.MatchString(lines[0]) && sentFollows(lines[1:])
}

// text returns the text of n up to a few hundred bytes, with <br> and the
// ends of paragraphs as new lines: enough to recognise a header block.
func text(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if b.Len() > 500 {
			return
		}
		switch {
		case n.Type == html.TextNode:
			// Spaces in HTML source are not where lines break.
			b.WriteString(spaces.ReplaceAllString(n.Data, " "))
		case n.Type == html.ElementNode && n.DataAtom == atom.Br:
			b.WriteByte('\n')
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
		if n.Type == html.ElementNode && (n.DataAtom == atom.P || n.DataAtom == atom.Div) {
			b.WriteByte('\n')
		}
	}
	walk(n)
	return strings.TrimLeft(b.String(), " \n")
}

// previousElement returns the element before n among its siblings,
// skipping white space and comments, or nil.
func previousElement(n *html.Node) *html.Node {
	for p := n.PrevSibling; p != nil; p = p.PrevSibling {
		switch {
		case p.Type == html.ElementNode:
			return p
		case p.Type == html.TextNode && hasText(p.Data):
			return nil
		}
	}
	return nil
}

// wrapFrom moves start and everything after it within its parent into a
// new <details class="quoted">, put where start was, and returns it.
func wrapFrom(start *html.Node) *html.Node {
	details := &html.Node{Type: html.ElementNode, Data: "details", DataAtom: atom.Details,
		Attr: []html.Attribute{{Key: "class", Val: FoldedClass}}}
	summary := &html.Node{Type: html.ElementNode, Data: "summary", DataAtom: atom.Summary}
	summary.AppendChild(&html.Node{Type: html.TextNode, Data: "•••"})
	details.AppendChild(summary)

	parent := start.Parent
	parent.InsertBefore(details, start)
	for n := start; n != nil; {
		next := n.NextSibling
		parent.RemoveChild(n)
		details.AppendChild(n)
		n = next
	}
	return details
}

// contentBefore reports whether anything is shown before stop: text, or
// an image.
func contentBefore(n, stop *html.Node) bool {
	found := false
	var walk func(*html.Node) bool // false: stop walking
	walk = func(n *html.Node) bool {
		if n == stop {
			return false
		}
		switch {
		case n.Type == html.TextNode && hasText(n.Data):
			found = true
			return false
		case n.Type == html.ElementNode && n.DataAtom == atom.Img:
			found = true
			return false
		case n.Type == html.ElementNode && (n.DataAtom == atom.Style || n.DataAtom == atom.Script || n.DataAtom == atom.Title):
			return true // not shown
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if !walk(c) {
				return false
			}
		}
		return true
	}
	walk(n)
	return found
}
