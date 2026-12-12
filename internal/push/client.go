package push

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"syscall"
	"time"
)

// The endpoint comes from a browser, so in effect from whoever is logged
// in. Without care, "send a push" would be "make the server POST to any
// address you like": to the router, to Postgres, to a service on this
// machine that trusts local requests. This is known as server-side request
// forgery. The client below connects to public internet addresses only.
// The check runs on the address actually dialled, after the DNS lookup, so
// a name that points to 127.0.0.1 does not get through either.

const (
	sendTimeout = 15 * time.Second // the whole request, answer included
	dialTimeout = 10 * time.Second
)

// publicClient returns an HTTP client for push services: public addresses
// only, no proxy (whose address is not public and would hide where the
// request goes) and no redirects.
func publicClient() *http.Client {
	dialer := &net.Dialer{Timeout: dialTimeout, Control: publicOnly}
	return &http.Client{
		Timeout: sendTimeout,
		Transport: &http.Transport{
			Proxy:               nil,
			DialContext:         dialer.DialContext,
			TLSHandshakeTimeout: dialTimeout,
			ForceAttemptHTTP2:   true,
			MaxIdleConns:        10,
			IdleConnTimeout:     90 * time.Second,
		},
		// A push service answers, it does not send us on.
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// errNotPublic is why a connection to a private address is refused.
var errNotPublic = errors.New("not a public internet address")

// publicOnly is a net.Dialer's Control: it runs just before each
// connection, with the IP address it goes to, and refuses it by returning
// an error.
func publicOnly(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return err
	}
	if !public(ap.Addr()) {
		return fmt.Errorf("%s: %w", ap.Addr(), errNotPublic)
	}
	return nil
}

// sharedSpace is 100.64.0.0/10, the addresses carrier-grade NAT uses behind
// a provider, and Tailscale for the devices of a tailnet. Not on the
// internet, but not in netip's IsPrivate either.
var sharedSpace = netip.MustParsePrefix("100.64.0.0/10")

// public reports whether ip is on the public internet: not this machine
// (loopback), not a home or company network (private), not link-local, not
// multicast.
func public(ip netip.Addr) bool {
	ip = ip.Unmap() // ::ffff:127.0.0.1 is 127.0.0.1
	return ip.IsGlobalUnicast() && !ip.IsPrivate() && !sharedSpace.Contains(ip)
}
