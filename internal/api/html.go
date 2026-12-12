package api

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/microcosm-cc/bluemonday"

	"github.com/vedranw/homemail/internal/mail"
	"github.com/vedranw/homemail/internal/quote"
)

// HTML from a mail is written by a stranger. Showing it safely takes three
// layers, each of which also covers for mistakes in the others:
//
//  1. sanitizeHTML (this file) keeps only an allowlist of harmless elements,
//     attributes and CSS properties: no scripts, forms, frames or event
//     handlers, and no external images unless the user asked for them.
//  2. htmlCSP tells the browser to run no scripts and load nothing from
//     elsewhere, even if something slipped through the sanitizer.
//  3. The web interface shows the document in a sandboxed iframe, so even a
//     working attack could not touch the rest of the page.

// htmlOptions says how one message's HTML is to be rewritten.
type htmlOptions struct {
	messageID   int64
	contentIDs  map[string]int // Content-ID of an inline part -> its attachment index
	allowImages bool           // load external images (they can track the reader)
	// sign, if set, returns the query that lets the sandboxed iframe load
	// inline part index without the session cookie (see signed.go).
	sign func(index int) string
}

// sanitizeHTML returns a safe version of a message's HTML body.
func sanitizeHTML(body string, opts htmlOptions) string {
	return newHTMLPolicy(opts).Sanitize(body)
}

var (
	colorValue  = regexp.MustCompile(`^#?[0-9a-zA-Z]{1,20}$`)
	fontSize    = regexp.MustCompile(`^[1-7]$`)
	fontFace    = regexp.MustCompile(`^[\p{L}\p{N} ,'"-]{1,100}$`)
	foldedClass = regexp.MustCompile(`^` + regexp.QuoteMeta(quote.FoldedClass) + `$`)
	cssProperty = []string{
		"color", "background-color",
		"font", "font-family", "font-size", "font-style", "font-weight",
		"text-align", "text-decoration", "text-transform", "text-indent",
		"line-height", "letter-spacing", "white-space", "vertical-align",
		"margin", "margin-top", "margin-right", "margin-bottom", "margin-left",
		"padding", "padding-top", "padding-right", "padding-bottom", "padding-left",
		"border", "border-top", "border-right", "border-bottom", "border-left",
		"border-color", "border-style", "border-width", "border-radius", "border-collapse",
		"width", "min-width", "max-width", "height", "min-height", "max-height",
		"display", "list-style-type",
	}
)

// newHTMLPolicy builds the sanitizer for one message. The policy depends on
// the message (its inline images), so it is built per request; that is cheap
// next to reading the message from the database.
func newHTMLPolicy(opts htmlOptions) *bluemonday.Policy {
	// The policy for user generated content: text formatting, lists, tables,
	// links and images, nothing that runs code or submits data.
	p := bluemonday.UGCPolicy()

	// Links: only absolute ones. A relative link would point into this API.
	p.AllowRelativeURLs(false)
	p.AllowURLSchemes("cid") // inline images; rewritten below
	p.AllowDataURIImages()   // images inside the message; they load nothing
	// Open links in a new tab, without telling the target where they came
	// from (noreferrer) and without giving it a handle on our page (noopener).
	p.AddTargetBlankToFullyQualifiedLinks(true)
	p.RequireNoReferrerOnLinks(true)

	// What older newsletters use for layout instead of CSS.
	p.AllowElements("center")
	p.AllowAttrs("color").Matching(colorValue).OnElements("font")
	p.AllowAttrs("size").Matching(fontSize).OnElements("font")
	p.AllowAttrs("face").Matching(fontFace).OnElements("font")
	p.AllowAttrs("bgcolor").Matching(colorValue).OnElements("table", "tr", "td", "th")
	p.AllowAttrs("border", "cellpadding", "cellspacing").Matching(bluemonday.Integer).OnElements("table")
	p.AllowAttrs("align").Matching(bluemonday.CellAlign).OnElements("table", "div", "p")

	// The fold quote.FoldHTML puts around the old message under a reply.
	// Only this one class: a mail cannot use it to restyle anything else.
	p.AllowAttrs("class").Matching(foldedClass).OnElements("details")

	// Inline styles, one property at a time; bluemonday checks each value.
	// Nothing that can load a URL (background, background-image, content)
	// and nothing that can lay a fake dialog over the page (position).
	p.AllowStyles(cssProperty...).Globally()

	p.RewriteSrc(func(u *url.URL) {
		switch {
		case u.Scheme == "cid":
			// cid:logo123 names an inline part of this very message.
			if i, ok := opts.contentIDs[contentID(u)]; ok {
				*u = url.URL{Path: "/api/messages/" + strconv.FormatInt(opts.messageID, 10) +
					"/attachments/" + strconv.Itoa(i)}
				if opts.sign != nil {
					u.RawQuery = opts.sign(i)
				}
				return
			}
			*u = url.URL{} // no such part
		case u.Scheme == "data":
			// Already inside the message; loading it reveals nothing.
		case !opts.allowImages:
			// An external image. Even a 1x1 pixel tells the sender that, when
			// and from where the mail was opened, so it waits for the user.
			*u = url.URL{}
		}
	})
	return p
}

// contentID returns the Content-ID a cid: URL refers to, in the form the
// parser stores it (without < >).
func contentID(u *url.URL) string {
	id, err := url.PathUnescape(u.Opaque)
	if err != nil {
		id = u.Opaque
	}
	return strings.Trim(id, "<>")
}

// inlineContentIDs maps the Content-ID of every attachment that has one to
// its index, the number the attachment route uses.
func inlineContentIDs(list []mail.Attachment) map[string]int {
	ids := make(map[string]int)
	for i, a := range list {
		if a.ContentID != "" {
			ids[a.ContentID] = i
		}
	}
	return ids
}

// htmlCSP is the Content-Security-Policy for a message's HTML: the browser
// may show it with its inline styles and images from where we allow, and
// nothing else. sandbox applies even when the page is opened directly,
// outside our iframe: no scripts, no forms, a separate origin.
func htmlCSP(allowImages bool) string {
	img := "'self' data:" // inline parts come through our own attachment route
	if allowImages {
		img += " https: http:"
	}
	return "default-src 'none'; img-src " + img + "; style-src 'unsafe-inline'; " +
		"base-uri 'none'; form-action 'none'; frame-ancestors 'self'; " +
		"sandbox allow-popups allow-popups-to-escape-sandbox"
}

// htmlDocument wraps a sanitized body into a whole page, with a few styles
// that keep wide newsletters readable on a phone, a line's height for empty
// paragraphs (many mails space their text with them and give them the
// height in a <style> element, which the sanitizer takes out; Outlook
// gives it itself), and the "•••" button of
// the folded old message (quote.FoldHTML), which opens it without a script.
func htmlDocument(body string) string {
	return `<!doctype html>
<html><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<style>body{margin:8px;font-family:sans-serif;overflow-wrap:anywhere}img{max-width:100%;height:auto}
p:empty{min-height:1.2em;min-height:1lh}
details.quoted{margin:1em 0}
details.quoted>summary{display:inline-block;list-style:none;cursor:pointer;padding:0 8px;border:1px solid #d0d0d0;border-radius:8px;background:#f1f1f1;color:#555;font:12px/16px sans-serif;letter-spacing:1px;user-select:none}
details.quoted>summary::-webkit-details-marker{display:none}
details.quoted>summary:hover{background:#e4e4e4}
details.quoted[open]>summary{margin-bottom:12px}
details.quoted[open]{color:#444}</style>
</head><body>
` + body + `
</body></html>
`
}
