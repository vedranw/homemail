package stats

import (
	"bufio"
	"bytes"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/emersion/go-message"
	// Registers decoders for charsets such as ISO-8859-2, for sender names.
	_ "github.com/emersion/go-message/charset"
	gomail "github.com/emersion/go-message/mail"
	"github.com/emersion/go-message/textproto"
	"golang.org/x/net/publicsuffix"

	"github.com/vedranw/homemail/internal/imap"
	"github.com/vedranw/homemail/internal/store"
)

// The kinds of mail the start page tells apart.
const (
	Person     = "person"     // written by someone
	Newsletter = "newsletter" // sent to a list: has List-Id or List-Unsubscribe
	Automated  = "automated"  // sent by a machine: no-reply addresses, alerts, receipts
	Spam       = "spam"       // in the junk mailbox
	Sent       = "sent"       // sent by the user
	Draft      = "draft"      // not sent yet; counted nowhere
)

// headerFields are the header fields a count reads. Only these cross the
// network.
var headerFields = []string{
	"From", "Message-ID", "List-Id", "List-Unsubscribe", "List-Unsubscribe-Post",
	"Auto-Submitted", "Precedence",
}

// maxLink is the longest unsubscribe link kept. Real ones are a few hundred
// characters; anything much longer is not worth storing.
const maxLink = 2048

// noReply matches the local part (before the @) of addresses that machines
// send from: no-reply, noreply, do-not-reply, notifications, alerts, ...
var noReply = regexp.MustCompile(`^(no-?reply|do-?not-?reply|notifications?|notify|alerts?|mailer-daemon|postmaster|bounces?)([+._-]|$)`)

// read turns the header of one message into what is counted of it. role is
// what the mailbox it is in is for, self the user's own address in lower
// case. Every field is best effort: a broken header gives empty values, not
// an error.
func read(h imap.MessageHeader, role, self string) store.StatsMessage {
	m := store.StatsMessage{
		UID:        h.UID,
		ReceivedAt: h.InternalDate,
		Seen:       slices.Contains(h.Flags, `\Seen`),
	}
	if m.ReceivedAt.IsZero() {
		m.ReceivedAt = time.Now() // the server did not say; it is new, then
	}

	th, _ := textproto.ReadHeader(bufio.NewReader(bytes.NewReader(h.Header)))
	hdr := gomail.Header{Header: message.Header{Header: th}}
	if from, _ := hdr.AddressList("From"); len(from) > 0 {
		m.FromName = from[0].Name
		m.FromAddr = strings.ToLower(from[0].Address)
		m.FromDomain = domain(m.FromAddr)
	}
	m.MessageID, _ = hdr.MessageID()
	m.ListID = listID(hdr.Get("List-Id"))
	m.Unsubscribe = unsubscribeLink(hdr.Get("List-Unsubscribe"))
	m.UnsubscribePost = oneClick(hdr.Get("List-Unsubscribe-Post"), m.Unsubscribe)

	switch {
	case slices.Contains(h.Flags, `\Draft`):
		m.Kind = Draft
	case role == "junk":
		m.Kind = Spam
	case role == "sent" || (self != "" && m.FromAddr == self):
		m.Kind = Sent
	case m.ListID != "" || hdr.Has("List-Unsubscribe"):
		m.Kind = Newsletter
	case automated(hdr, m.FromAddr):
		m.Kind = Automated
	default:
		m.Kind = Person
	}
	return m
}

// automated reports whether a message was sent by a machine rather than a
// person: it says so itself (Auto-Submitted, Precedence), or it comes from
// an address like no-reply@.
func automated(hdr gomail.Header, addr string) bool {
	if v := strings.ToLower(strings.TrimSpace(hdr.Get("Auto-Submitted"))); v != "" && v != "no" {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(hdr.Get("Precedence"))) {
	case "bulk", "junk", "list", "auto_reply":
		return true
	}
	local, _, _ := strings.Cut(addr, "@")
	return noReply.MatchString(local)
}

// domain returns the part of an address's domain that its owner registered:
// news.shop.com and mail.shop.com both give shop.com, but shop.co.uk stays
// shop.co.uk. That is what a person means by "who sent it". The list of
// public suffixes (com, co.uk, ...) comes with golang.org/x/net.
func domain(addr string) string {
	_, host, ok := strings.Cut(addr, "@")
	if !ok || host == "" {
		return ""
	}
	if d, err := publicsuffix.EffectiveTLDPlusOne(host); err == nil {
		return d
	}
	return host // an address at an IP, or at a public suffix itself
}

// listID returns the identifier of List-Id ("Deals <deals.shop.com>" gives
// "deals.shop.com"), in lower case.
func listID(v string) string {
	if i, j := strings.LastIndex(v, "<"), strings.LastIndex(v, ">"); i >= 0 && j > i {
		v = v[i+1 : j]
	}
	return strings.ToLower(strings.TrimSpace(v))
}

// oneClick reports whether the sender takes a one-click unsubscribe
// (RFC 8058): a POST to the https link, with no page to fill in. The header
// says so with "List-Unsubscribe-Post: List-Unsubscribe=One-Click".
func oneClick(post, link string) bool {
	return strings.EqualFold(strings.TrimSpace(post), "List-Unsubscribe=One-Click") &&
		strings.HasPrefix(link, "https://")
}

// unsubscribeLink picks the link to show from List-Unsubscribe, which lists
// them in angle brackets: "<https://shop.com/u/1>, <mailto:u@shop.com>".
// A web page is preferred to a mail. Only https, http and mailto links are
// taken: the value comes from the sender, and a "javascript:" link must
// never reach the page.
func unsubscribeLink(v string) string {
	var web, mailto string
	for _, part := range strings.Split(v, ",") {
		part = strings.TrimSpace(part)
		if len(part) < 2 || part[0] != '<' || part[len(part)-1] != '>' || len(part) > maxLink {
			continue
		}
		u, err := url.Parse(part[1 : len(part)-1])
		if err != nil {
			continue
		}
		switch u.Scheme {
		case "https":
			if web == "" || !strings.HasPrefix(web, "https:") {
				web = u.String()
			}
		case "http":
			if web == "" {
				web = u.String()
			}
		case "mailto":
			if mailto == "" {
				mailto = u.String()
			}
		}
	}
	if web != "" {
		return web
	}
	return mailto
}
