// Package unsubscribe unsubscribes from newsletters the two ways that need
// no web page: a one-click POST (RFC 8058) and a mail to the list's address.
//
// The links come from the newsletters themselves, so from strangers. The
// POST is made by the server, which may sit next to other machines that the
// internet cannot reach (a router, a NAS, the database); a link must never
// point it at one of them. The client only connects to public addresses,
// checked on every connection after the name is looked up, follows no
// redirects, sends no cookies and uses no proxy.
package unsubscribe

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/mail"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
)

// timeout bounds one POST. Senders answer in a second or two.
const timeout = 20 * time.Second

// ErrRefused says the sender answered the POST with an error.
var ErrRefused = errors.New("the sender refused the unsubscribe")

// ErrBadLink says the link cannot be used: not https, not a mail address,
// or pointing at a machine that is not on the public internet.
var ErrBadLink = errors.New("unusable unsubscribe link")

// notPublic are address ranges that IsGlobalUnicast and IsPrivate let
// through but that are not on the public internet either.
var notPublic = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),     // "this network"
	netip.MustParsePrefix("100.64.0.0/10"), // shared by carriers, and Tailscale
	netip.MustParsePrefix("192.0.0.0/24"),  // protocol assignments
	netip.MustParsePrefix("198.18.0.0/15"), // benchmarking
	netip.MustParsePrefix("240.0.0.0/4"),   // reserved
	netip.MustParsePrefix("64:ff9b::/96"),  // NAT64: an IPv4 address inside
	netip.MustParsePrefix("2001:db8::/32"), // documentation
}

// public reports whether ip is on the public internet.
func public(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return false
	}
	for _, p := range notPublic {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

// Client makes one-click unsubscribes. The zero value is not usable; use
// New.
type Client struct {
	http *http.Client
}

// New returns a client that only connects to public addresses.
func New() *Client {
	return newClient(public, nil)
}

// newClient returns a client that connects to the addresses allow accepts.
// Tests allow the loopback address of their server, and give its rt.
func newClient(allow func(netip.Addr) bool, rt *http.Transport) *Client {
	dialer := &net.Dialer{
		Timeout: 10 * time.Second,
		// Control runs after the name is looked up, for the very address
		// connected to: a name that resolves to 10.0.0.1, or that changes
		// its answer between a check and the connection, is caught here.
		Control: func(_, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return err
			}
			ip, err := netip.ParseAddr(host)
			if err != nil || !allow(ip) {
				return fmt.Errorf("%w: %s is not a public address", ErrBadLink, host)
			}
			return nil
		},
	}
	if rt == nil {
		rt = &http.Transport{}
	} else {
		rt = rt.Clone()
	}
	rt.Proxy = nil
	rt.DialContext = dialer.DialContext
	rt.ForceAttemptHTTP2 = true
	rt.TLSHandshakeTimeout = 10 * time.Second
	rt.ResponseHeaderTimeout = timeout
	return &Client{http: &http.Client{
		Transport: rt,
		Timeout:   timeout,
		// A redirect could point anywhere; the answer to the POST is what
		// counts, and a redirect is a sender's way of saying it is done.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// OneClick unsubscribes by POSTing to link, as RFC 8058 says: the body is
// "List-Unsubscribe=One-Click", and there are no cookies or other
// credentials. Any answer below 400 counts as done.
func (c *Client) OneClick(ctx context.Context, link string) error {
	u, err := url.Parse(link)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return fmt.Errorf("%w: not an https link", ErrBadLink)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(),
		strings.NewReader("List-Unsubscribe=One-Click"))
	if err != nil {
		return fmt.Errorf("%w: %v", ErrBadLink, err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", "HomeMail")

	resp, err := c.http.Do(req)
	if err != nil {
		if errors.Is(err, ErrBadLink) {
			return err
		}
		return fmt.Errorf("unsubscribe at %s: %w", u.Host, err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode >= 400 {
		return fmt.Errorf("%w: %s answered %s", ErrRefused, u.Host, resp.Status)
	}
	return nil
}

// Mail is the mail that unsubscribes, from a mailto link.
type Mail struct {
	To      string
	Subject string
	Body    string
}

// ParseMailto reads a mailto link such as
// "mailto:leave@list.example?subject=unsubscribe". The subject is
// "unsubscribe" when the link gives none: that is what list servers look
// for. Only the first address is taken.
func ParseMailto(link string) (Mail, error) {
	u, err := url.Parse(link)
	if err != nil || u.Scheme != "mailto" {
		return Mail{}, fmt.Errorf("%w: not a mailto link", ErrBadLink)
	}
	to := u.Opaque
	if to == "" {
		to = u.Path
	}
	to, err = url.PathUnescape(to)
	if err != nil {
		return Mail{}, fmt.Errorf("%w: %v", ErrBadLink, err)
	}
	q := u.Query()
	if to == "" {
		to = q.Get("to")
	}
	first, _, _ := strings.Cut(to, ",")
	addr, err := mail.ParseAddress(strings.TrimSpace(first))
	if err != nil {
		return Mail{}, fmt.Errorf("%w: %q is not a mail address", ErrBadLink, first)
	}
	m := Mail{
		To:      addr.Address,
		Subject: oneLine(q.Get("subject")),
		Body:    q.Get("body"),
	}
	if m.Subject == "" {
		m.Subject = "unsubscribe"
	}
	return m, nil
}

// oneLine keeps a header value on one line, so a link cannot add headers.
func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
