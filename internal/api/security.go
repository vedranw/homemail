package api

import (
	"encoding/json"
	"errors"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"
)

// Two browser tricks let a foreign web page reach a server that only this
// machine or the home network can reach, and the two middlewares here stop
// them. They come before the login: a page the user has open could use the
// user's own logged-in browser.

// hosts are the names the server answers to: any IP address, localhost, and
// the host names of PUBLIC_URL, the addresses it is reached at through a
// reverse proxy or Tailscale.
type hosts struct {
	names map[string]bool // lower case, without the port
	https map[string]bool // those reached over https
}

func newHosts(public []*url.URL) hosts {
	hs := hosts{names: map[string]bool{}, https: map[string]bool{}}
	for _, u := range public {
		name := strings.ToLower(u.Hostname())
		hs.names[name] = true
		if u.Scheme == "https" {
			hs.https[name] = true
		}
	}
	return hs
}

// hostName returns the name of a Host header value, lower case, without the
// port, the brackets of an IPv6 address and a final dot.
func hostName(hostport string) string {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	return strings.Trim(strings.TrimSuffix(strings.ToLower(host), "."), "[]")
}

// allowed reports whether a Host header value ("localhost:8081",
// "192.168.1.5:8081", "[::1]:8081", "mail.example.com") names this server:
// by IP, as localhost, or by a name of PUBLIC_URL.
func (hs hosts) allowed(hostport string) bool {
	host := hostName(hostport)
	if host == "" {
		return false
	}
	return host == "localhost" || net.ParseIP(host) != nil || hs.names[host]
}

// secure reports whether a request to this Host came over https: to a name
// of an https PUBLIC_URL, where a reverse proxy took the TLS off.
func (hs hosts) secure(hostport string) bool {
	return hs.https[hostName(hostport)]
}

// checkHost refuses requests whose Host header is a domain name other than
// localhost and the names of PUBLIC_URL. It protects every route, reading
// ones included.
//
// The attack it stops is DNS rebinding: a page on evil.example makes the
// browser load it, then the attacker switches the name evil.example to
// 127.0.0.1. The page's scripts now reach this server, and to the browser
// that is the page's own origin, so it lets them read the answers: our mail.
// Those requests say "Host: evil.example:8081". A real visitor names this
// server by IP address, as localhost or by the name in PUBLIC_URL, and no
// attacker can make a page whose origin is an address they do not own.
func checkHost(hs hosts) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !hs.allowed(c.Request.Host) {
			abortWithError(c, http.StatusForbidden, "unknown host name; use an IP address or localhost, or set PUBLIC_URL")
			return
		}
		c.Next()
	}
}

// blockCrossOrigin refuses changing requests (POST, PATCH, DELETE) that a
// browser sends on behalf of another site.
//
// The attack it stops is CSRF (cross-site request forgery): any page open in
// the browser can send a form or a fetch to http://localhost:8081, even
// though it cannot read the answer, so it could star, move or send mail.
// Browsers say where a request comes from (Sec-Fetch-Site, Origin);
// net/http's CrossOriginProtection checks that and refuses other sites.
// Tools such as curl send neither header and are let through: CSRF is a
// browser problem.
func blockCrossOrigin() gin.HandlerFunc {
	protection := http.NewCrossOriginProtection()
	return func(c *gin.Context) {
		if err := protection.Check(c.Request); err != nil {
			abortWithError(c, http.StatusForbidden, "cross-origin request refused")
			return
		}
		c.Next()
	}
}

// maxJSONBody bounds request bodies, so a client cannot make the server read
// gigabytes into memory.
const maxJSONBody = 1 << 20 // 1 MiB

// bindJSON reads the request body as one JSON object into v. On failure it
// answers (400, 413 or 415) and returns false; the caller just returns.
//
// Content-Type must be application/json. A form or plain text, what a
// foreign page can send without asking, is refused: a second line of
// defence behind blockCrossOrigin. Unknown fields are refused too, so a
// typo such as {"sen": true} is an error instead of doing nothing.
func bindJSON(c *gin.Context, v any) bool {
	return bindJSONUpTo(c, v, maxJSONBody)
}

// bindJSONUpTo is bindJSON for a body of up to limit bytes, for the few
// requests that carry files.
func bindJSONUpTo(c *gin.Context, v any, limit int64) bool {
	if mt, _, _ := mime.ParseMediaType(c.GetHeader("Content-Type")); mt != "application/json" {
		abortWithError(c, http.StatusUnsupportedMediaType, "the body must be JSON, with Content-Type: application/json")
		return false
	}

	dec := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, limit))
	dec.DisallowUnknownFields()
	err := dec.Decode(v)
	if err == nil && dec.More() {
		err = errors.New("unexpected data after the JSON object")
	}
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			abortWithError(c, http.StatusRequestEntityTooLarge, "the body is too large")
			return false
		}
		// The decoder's message names the problem (a field, a type) and
		// contains nothing secret.
		abortWithError(c, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return false
	}
	return true
}
