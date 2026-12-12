// Package tracking finds the tracking pixels in a mail's HTML: images that
// are there only to tell the sender that the mail was opened, when, how
// often and from where (the address of whoever loads them).
//
// External images load only when the user asks, so until then no pixel
// reaches its server anyway. Strip makes "Show images" safe as well: the
// newsletter's pictures load, its pixels do not.
//
// What counts as a pixel is a set of rules, not a list of every tracker:
// a tiny or hidden image, or one from a known tracking address.
package tracking

import (
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// knownTrackers are addresses of tracking services, matched against the
// lower-case host and path of an image: they are pixels whatever their size.
var knownTrackers = []string{
	"mailtrack.io/", "mltrk.io/", // Mailtrack
	"mailstat.us/",                        // Streak, MixMax and others
	"mailfoogae.appspot.com/",             // Streak
	"t.yesware.com/", "app.yesware.com/t", // Yesware
	"track.mixmax.com/",                      // Mixmax
	"r.superhuman.com/",                      // Superhuman
	"getnotify.com/",                         // Notify
	"bl-1.com/",                              // Bananatag
	"emltrk.com/",                            // Litmus
	"mailbutler.io/tracking",                 // Mailbutler
	"t.sidekickopen", "t.signaux", "t.senal", // HubSpot Sidekick
	"/e2t/o/",                    // HubSpot
	"/wf/open",                   // SendGrid
	"list-manage.com/track/open", // Mailchimp
	"mandrillapp.com/track/open", // Mandrill
	"awstrack.me/i0/",            // Amazon SES
	"pstmrk.it/open",             // Postmark
	"/tr/op/",                    // Brevo
	"/track/open",                // many
	"/open.aspx",                 // Salesforce and others
}

// Inline styles that size or hide an image: a width or height in px (or
// without a unit), max- ones included, and the ways to make it invisible.
var (
	cssWidth  = regexp.MustCompile(`(?i)(?:^|;)\s*(?:max-)?width\s*:\s*(\d+(?:\.\d+)?)(?:px)?\s*(?:!important\s*)?(?:;|$)`)
	cssHeight = regexp.MustCompile(`(?i)(?:^|;)\s*(?:max-)?height\s*:\s*(\d+(?:\.\d+)?)(?:px)?\s*(?:!important\s*)?(?:;|$)`)
	cssHidden = regexp.MustCompile(`(?i)(?:^|;)\s*(?:display\s*:\s*none|visibility\s*:\s*hidden|opacity\s*:\s*0(?:\.0+)?)\s*(?:!important\s*)?(?:;|$)`)
)

// Strip removes the tracking pixels from a mail's HTML and says how many
// it found. With none, it returns body as it was.
func Strip(body string) (string, int) {
	// A quick look first: most mail has no image at all.
	if !strings.Contains(strings.ToLower(body), "<img") {
		return body, 0
	}
	doc, err := html.Parse(strings.NewReader(body))
	if err != nil {
		return body, 0
	}
	var pixels []*html.Node
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.DataAtom == atom.Img && isPixel(n) {
			pixels = append(pixels, n)
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	if len(pixels) == 0 {
		return body, 0
	}
	for _, n := range pixels {
		n.Parent.RemoveChild(n)
	}
	var b strings.Builder
	if err := html.Render(&b, doc); err != nil {
		return body, 0
	}
	return b.String(), len(pixels)
}

// isPixel reports whether the image is a tracking pixel.
func isPixel(n *html.Node) bool {
	src := strings.TrimSpace(attr(n, "src"))
	lower := strings.ToLower(src)
	if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") && !strings.HasPrefix(lower, "//") {
		return false // inside the message (cid:, data:): loading it tells nobody anything
	}
	for _, t := range knownTrackers {
		if strings.Contains(lower, t) {
			return true
		}
	}

	style := attr(n, "style")
	if cssHidden.MatchString(style) {
		return true // an image nobody is meant to see
	}
	w, h := size(attr(n, "width"), cssWidth, style), size(attr(n, "height"), cssHeight, style)
	switch {
	case w >= 0 && h >= 0:
		return w <= 2 && h <= 2
	case w >= 0:
		return w <= 1
	case h >= 0:
		return h <= 1
	}
	return false
}

// size returns an image's width or height in pixels, from its attribute or
// its style, the style winning as in a browser; -1 if neither says.
func size(attrValue string, prop *regexp.Regexp, style string) float64 {
	if m := prop.FindStringSubmatch(style); m != nil {
		if v, err := strconv.ParseFloat(m[1], 64); err == nil {
			return v
		}
	}
	v, err := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(attrValue), "px"), 64)
	if err != nil {
		return -1
	}
	return v
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}
