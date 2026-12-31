// Package block says what a blocked sender may be: one address, or a domain
// with everything below it.
package block

import (
	"errors"
	"net/mail"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/net/publicsuffix"
)

var (
	// ErrInvalid means the text is neither an address nor a domain.
	ErrInvalid = errors.New("not an e-mail address or a domain")
	// ErrShared means the domain belongs to many people who have nothing to
	// do with each other, such as gmail.com or co.uk.
	ErrShared = errors.New("the domain is shared by many senders; block the address instead")
)

// maxLen is the longest address there is (RFC 5321).
const maxLen = 254

// domainName is a domain of at least two parts, in any script.
var domainName = regexp.MustCompile(`^[\p{L}\p{N}_-]+(\.[\p{L}\p{N}_-]+)+$`)

// mailProviders are domains anyone can get an address at, also below them.
// Those that exist under many endings (yahoo.fr, hotmail.it) are in
// providerNames.
var mailProviders = []string{
	"gmail.com", "googlemail.com", "live.com", "msn.com", "passport.com",
	"icloud.com", "me.com", "mac.com", "aol.com", "ymail.com", "rocketmail.com",
	"proton.me", "protonmail.com", "pm.me", "tutanota.com", "tuta.io", "tuta.com",
	"fastmail.com", "fastmail.fm", "zoho.com", "zohomail.com", "zohomail.eu",
	"mail.com", "email.com", "hey.com", "duck.com", "mail.ru", "bk.ru", "list.ru", "inbox.ru",
	"qq.com", "163.com", "126.com", "web.de", "t-online.de", "freenet.de", "posteo.de", "mailbox.org",
	"orange.fr", "wanadoo.fr", "free.fr", "laposte.net", "sfr.fr", "libero.it", "virgilio.it",
	"seznam.cz", "wp.pl", "o2.pl", "onet.pl", "interia.pl", "telefonica.net", "terra.es",
	"comcast.net", "verizon.net", "att.net", "btinternet.com", "bluewin.ch",
	"net.hr", "inet.hr", "t-com.hr", "vip.hr", "email.t-com.hr", "siol.net",

	// Relays that hide an address behind one of their own: the mail of every
	// shop and service someone gave it to comes from there. Sign in with
	// Apple (privaterelay.appleid.com; its newer private.icloud.com is under
	// icloud.com), Firefox Relay, addy.io, SimpleLogin, Proton Pass, 33mail.
	"appleid.com", "mozmail.com", "relay.firefox.com", "anonaddy.com", "anonaddy.me", "addy.io",
	"simplelogin.com", "simplelogin.co", "simplelogin.fr", "aleeas.com", "slmail.me", "8alias.com",
	"passmail.net", "33mail.com",
}

var providerNames = []string{"hotmail", "outlook", "yahoo", "gmx", "yandex"}

// Parse reads what to block: an address such as spam@example.com, or a
// domain such as example.com (@example.com is the same). It returns it as
// Matches and the database compare it, in lower case.
func Parse(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if len(s) > maxLen {
		return "", ErrInvalid
	}
	if i := strings.LastIndex(s, "@"); i > 0 {
		// ParseAddress also takes "John <john@example.com>"; only the bare
		// address comes back the same.
		a, err := mail.ParseAddress(s)
		if err != nil || a.Address != s {
			return "", ErrInvalid
		}
		return s, nil
	}
	s = strings.TrimPrefix(s, "@")
	if !domainName.MatchString(s) {
		return "", ErrInvalid
	}
	registered, err := publicsuffix.EffectiveTLDPlusOne(s)
	if err != nil { // the domain is itself an ending, such as co.uk
		return "", ErrShared
	}
	name, _, _ := strings.Cut(registered, ".")
	if shared(s) || slices.Contains(providerNames, name) {
		return "", ErrShared
	}
	return s, nil
}

// shared says whether domain is one of mailProviders or below one, such as
// x.relay.firefox.com.
func shared(domain string) bool {
	for {
		if slices.Contains(mailProviders, domain) {
			return true
		}
		_, parent, ok := strings.Cut(domain, ".")
		if !ok {
			return false
		}
		domain = parent
	}
}

// DomainOf returns the domain to offer for blocking everyone where addr is
// from: the registered one, so example.com for news@mail.example.com. It is
// "" if there is none, or if the domain is shared (see ErrShared).
func DomainOf(addr string) string {
	_, host, ok := strings.Cut(strings.ToLower(addr), "@")
	if !ok || shared(host) {
		return "" // not firefox.com for a mask at relay.firefox.com
	}
	registered, err := publicsuffix.EffectiveTLDPlusOne(host)
	if err != nil {
		return ""
	}
	domain, err := Parse(registered)
	if err != nil {
		return ""
	}
	return domain
}

// Matches says whether blocking sender, as Parse returns it, blocks mail
// from addr. store.BlockedInInbox compares the same way, in SQL.
func Matches(sender, addr string) bool {
	addr = strings.ToLower(addr)
	if strings.Contains(sender, "@") {
		return addr == sender
	}
	return strings.HasSuffix(addr, "@"+sender) || strings.HasSuffix(addr, "."+sender)
}
