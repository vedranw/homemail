// Package caldav reads and writes calendars on a CalDAV server (RFC 4791),
// the protocol Google, iCloud, Fastmail, Nextcloud and others share.
//
// CalDAV is HTTP with a few methods more. PROPFIND asks for properties of
// what is at an address, or with "Depth: 1" of everything one level below;
// REPORT asks a calendar a question. Both take and answer XML. An event is
// a file at an address of its own (its href), in the iCalendar format, and
// its ETag changes with every version. PUT writes one and DELETE removes it.
package caldav

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	// requestTimeout bounds one request with its answer.
	requestTimeout = time.Minute
	// maxAnswer bounds an answer, so that a broken server cannot fill the
	// memory. A calendar of ten thousand events lists itself in about 3 MB.
	maxAnswer = 64 << 20
	// maxRedirects is how many times in a row a server may send us on.
	maxRedirects = 3
	// maxPages bounds the parts a server may give the list of changes in.
	maxPages = 1000
)

// ErrRefused means the server did not accept the login.
var ErrRefused = errors.New("the calendar server refused the login")

// Why an event could not be written.
var (
	// ErrChanged means the server has another version than the one to be
	// replaced: somebody changed the event in the meantime.
	ErrChanged = errors.New("the event was changed on the calendar server")
	// ErrGone means the event to be replaced is no longer there.
	ErrGone = errors.New("the event is no longer on the calendar server")
)

// StatusError is an answer other than the one hoped for.
type StatusError struct {
	Method string
	Code   int
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("calendar server: %s answered %d %s", e.Method, e.Code, http.StatusText(e.Code))
}

// Server is where an account's calendars are, and the login there.
type Server struct {
	// URL is where to begin: the user's principal (the address that stands
	// for the user), the folder with the calendars, or a single calendar.
	URL      string
	Username string
	Password string
}

// Client talks to one server as one user. It is safe for concurrent use.
type Client struct {
	server Server
	base   *url.URL
	http   *http.Client
}

// New returns a client for the server. It does not connect yet.
func New(s Server) (*Client, error) {
	base, err := url.Parse(s.URL)
	if err != nil || base.Host == "" || (base.Scheme != "https" && base.Scheme != "http") {
		return nil, errors.New("calendar server: not a web address")
	}
	return &Client{
		server: s,
		base:   base,
		http: &http.Client{
			Timeout: requestTimeout,
			// Redirects are followed in do: net/http would turn a
			// redirected PROPFIND into a GET.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

// Calendar is a calendar on the server.
type Calendar struct {
	URL      string
	Name     string
	Color    string // #rrggbb, or ""
	ReadOnly bool
	CTag     string // changes with every change in the calendar; "" if the server has none
}

// Calendars lists the user's calendars that hold events.
func (c *Client) Calendars(ctx context.Context) ([]Calendar, error) {
	homes, err := c.homes(ctx)
	if err != nil {
		return nil, err
	}
	var list []Calendar
	for _, home := range homes {
		ms, err := c.propfind(ctx, home, 1, calendarProps)
		if err != nil {
			return nil, err
		}
		for _, r := range ms.Responses {
			p := r.prop()
			if p.ResourceType.Calendar == nil || !p.holdsEvents() {
				continue
			}
			u, err := c.resolve(home, r.Href)
			if err != nil {
				return nil, err
			}
			list = append(list, Calendar{
				URL:      u.String(),
				Name:     strings.TrimSpace(p.DisplayName),
				Color:    parseColor(p.Color),
				ReadOnly: p.readOnly(),
				CTag:     p.version(),
			})
		}
	}
	return list, nil
}

// homes finds the folders with the user's calendars. The server's address
// may be one already, or a calendar, or it names the user's principal,
// which names them.
func (c *Client) homes(ctx context.Context) ([]*url.URL, error) {
	at := c.base
	for range 3 {
		ms, err := c.propfind(ctx, at, 0, homeProps)
		if err != nil {
			return nil, err
		}
		if len(ms.Responses) == 0 {
			break
		}
		p := ms.Responses[0].prop()
		var homes []*url.URL
		for _, href := range p.HomeSet.Hrefs {
			u, err := c.resolve(at, href)
			if err != nil {
				return nil, err
			}
			homes = append(homes, u)
		}
		if len(homes) > 0 {
			return homes, nil
		}
		if p.Principal.Href == "" {
			break // neither: the calendars are right here
		}
		next, err := c.resolve(at, p.Principal.Href)
		if err != nil {
			return nil, err
		}
		if samePath(next.Path, at.Path) {
			break
		}
		at = next
	}
	return []*url.URL{at}, nil
}

// Ref names a version of an object on the server.
type Ref struct {
	Href string
	ETag string // "" if the server did not say
}

// Changes is what happened in a calendar.
type Changes struct {
	// Full means Changed lists every object there is; what is not in it is
	// gone. Otherwise Changed and Gone are the differences since the token.
	Full    bool
	Changed []Ref
	Gone    []string // hrefs
	// Token is where this list ends, for the next call; "" if the server
	// cannot tell changes, so that the next one is full too.
	Token string
}

// Changes lists what changed in the calendar since token, or everything
// with "" (RFC 6578, sync-collection). When the server no longer knows the
// token, or has no such thing, the list is full.
func (c *Client) Changes(ctx context.Context, calendarURL, token string) (Changes, error) {
	at, err := c.calendar(calendarURL)
	if err != nil {
		return Changes{}, err
	}
	if token != "" {
		ch, err := c.syncCollection(ctx, at, token)
		if !rejected(err) {
			return ch, err
		}
	}
	ch, err := c.syncCollection(ctx, at, "")
	if !rejected(err) {
		return ch, err
	}
	return c.list(ctx, at)
}

// errNoToken is an answer to sync-collection without the token that makes it
// one: the server does not really know the question.
var errNoToken = errors.New("calendar server: a list of changes without a token")

// rejected says whether the server turned down the question itself, and not
// the login or the moment: asking another way may work.
func rejected(err error) bool {
	if errors.Is(err, errNoToken) {
		return true
	}
	var se *StatusError
	if !errors.As(err, &se) {
		return false
	}
	return se.Code == http.StatusNotImplemented || se.Code == http.StatusInsufficientStorage ||
		se.Code/100 == 4 && se.Code != http.StatusRequestTimeout && se.Code != http.StatusTooManyRequests
}

// syncCollection asks for the changes since token, page by page if the
// server gives them so.
func (c *Client) syncCollection(ctx context.Context, at *url.URL, token string) (Changes, error) {
	ch := Changes{Full: token == "", Token: token}
	// An object may change again between two pages: the last word counts.
	changed, gone := map[string]string{}, map[string]bool{}
	for range maxPages {
		ms, err := c.report(ctx, at, syncQuery{Token: ch.Token, Level: "1"}, "")
		if err != nil {
			return Changes{}, err
		}
		more := false
		for _, r := range ms.Responses {
			status := r.status()
			if c.isSelf(at, r.Href) {
				// About the calendar itself: "there is more".
				more = more || status == http.StatusInsufficientStorage
				continue
			}
			if status == http.StatusNotFound || status == http.StatusGone {
				gone[r.Href] = true
				delete(changed, r.Href)
				continue
			}
			p := r.prop()
			if p.ResourceType.Collection != nil {
				continue
			}
			changed[r.Href] = p.ETag
			delete(gone, r.Href)
		}
		if ms.SyncToken == "" {
			return Changes{}, errNoToken
		}
		stuck := ms.SyncToken == ch.Token
		ch.Token = ms.SyncToken
		if !more {
			for href, etag := range changed {
				ch.Changed = append(ch.Changed, Ref{Href: href, ETag: etag})
			}
			for href := range gone {
				ch.Gone = append(ch.Gone, href)
			}
			return ch, nil
		}
		if stuck {
			break
		}
	}
	return Changes{}, errors.New("calendar server: the list of changes does not end")
}

// list lists every object of the calendar with its version, for servers
// without sync-collection.
func (c *Client) list(ctx context.Context, at *url.URL) (Changes, error) {
	ms, err := c.propfind(ctx, at, 1, listProps)
	if err != nil {
		return Changes{}, err
	}
	ch := Changes{Full: true}
	for _, r := range ms.Responses {
		p := r.prop()
		if c.isSelf(at, r.Href) || p.ResourceType.Collection != nil {
			continue
		}
		ch.Changed = append(ch.Changed, Ref{Href: r.Href, ETag: p.ETag})
	}
	return ch, nil
}

// Object is an object of a calendar, in the iCalendar format.
type Object struct {
	Href string
	ETag string
	Data []byte
}

// Get downloads the objects with these hrefs, as Changes gave them, in one
// request. gone are those the server no longer has. One it cannot give for
// another reason is in neither; err then says why, and the rest is still
// returned.
func (c *Client) Get(ctx context.Context, calendarURL string, hrefs []string) (found []Object, gone []string, err error) {
	if len(hrefs) == 0 {
		return nil, nil, nil
	}
	at, err := c.calendar(calendarURL)
	if err != nil {
		return nil, nil, err
	}
	// The server may write an address another way than it did before (@ or
	// %40). What we return are the hrefs we were given.
	asked := make(map[string]string, len(hrefs))
	for _, h := range hrefs {
		asked[c.pathOf(at, h)] = h
	}
	ms, err := c.report(ctx, at, multiget{Hrefs: hrefs}, "1")
	if err != nil {
		return nil, nil, err
	}
	for _, r := range ms.Responses {
		path := c.pathOf(at, r.Href)
		href, ok := asked[path]
		if !ok {
			continue
		}
		delete(asked, path)
		p := r.prop()
		switch status := r.status(); {
		case status == http.StatusNotFound || status == http.StatusGone:
			gone = append(gone, href)
		case p.Data != "":
			found = append(found, Object{Href: href, ETag: p.ETag, Data: []byte(p.Data)})
		default:
			err = &StatusError{Method: "REPORT (an event)", Code: status}
		}
	}
	if len(asked) > 0 && err == nil {
		err = fmt.Errorf("calendar server: %d of %d events missing in the answer", len(asked), len(hrefs))
	}
	return found, gone, err
}

// Create writes a new object into the calendar. name is what it is called
// there, without a slash; Google wants the event's UID and ".ics". It
// returns the object's href, which the server may have chosen itself.
func (c *Client) Create(ctx context.Context, calendarURL, name string, data []byte) (href string, err error) {
	at, err := c.calendar(calendarURL)
	if err != nil {
		return "", err
	}
	at = at.JoinPath(name)
	// Only if there is nothing at that address yet.
	resp, err := c.write(ctx, http.MethodPut, at, http.Header{"If-None-Match": {"*"}}, data)
	if err != nil {
		return "", err
	}
	if to := resp.Get("Location"); to != "" {
		if u, err := c.resolve(at, to); err == nil {
			at = u
		}
	}
	return at.EscapedPath(), nil
}

// Update writes a new version of an object in the place of the one with
// this etag. Its error is ErrChanged if the server has another by now, and
// ErrGone if it has none.
func (c *Client) Update(ctx context.Context, calendarURL string, old Ref, data []byte) error {
	_, err := c.replace(ctx, http.MethodPut, calendarURL, old, data)
	return err
}

// Delete deletes the object, if it is still the version with this etag;
// else the error is ErrChanged. One that is gone already is no error.
func (c *Client) Delete(ctx context.Context, calendarURL string, old Ref) error {
	_, err := c.replace(ctx, http.MethodDelete, calendarURL, old, nil)
	if errors.Is(err, ErrGone) {
		return nil
	}
	return err
}

func (c *Client) replace(ctx context.Context, method, calendarURL string, old Ref, data []byte) (http.Header, error) {
	at, err := c.calendar(calendarURL)
	if err != nil {
		return nil, err
	}
	if at, err = c.resolve(at, old.Href); err != nil {
		return nil, err
	}
	// A weak ETag (W/"...") never matches in If-Match. Proxies that compress
	// the answers make them out of strong ones.
	match := strings.TrimPrefix(old.ETag, "W/")
	if match == "" {
		match = "*" // whichever version is there
	}
	return c.write(ctx, method, at, http.Header{"If-Match": {match}}, data)
}

// write sends a request that changes one object, and returns the header of
// the answer.
func (c *Client) write(ctx context.Context, method string, at *url.URL, header http.Header, data []byte) (http.Header, error) {
	if data != nil {
		header.Set("Content-Type", "text/calendar; charset=utf-8")
	}
	resp, err := c.do(ctx, method, at, header, data)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10)) // so that the connection can be used again
	switch resp.StatusCode {
	case http.StatusOK, http.StatusCreated, http.StatusNoContent:
		return resp.Header, nil
	case http.StatusUnauthorized:
		return nil, ErrRefused
	case http.StatusPreconditionFailed:
		return nil, ErrChanged
	case http.StatusNotFound, http.StatusGone:
		return nil, ErrGone
	}
	return nil, &StatusError{Method: method, Code: resp.StatusCode}
}

// calendar parses the address of a calendar, as Calendars gave it.
func (c *Client) calendar(s string) (*url.URL, error) {
	return c.resolve(c.base, s)
}

// resolve turns an href from the server's answer to at into an address. It
// must be on the same server: the login goes nowhere else.
func (c *Client) resolve(at *url.URL, href string) (*url.URL, error) {
	u, err := at.Parse(strings.TrimSpace(href))
	if err != nil {
		return nil, errors.New("calendar server: an address that cannot be read")
	}
	if u.Scheme != c.base.Scheme || !strings.EqualFold(u.Host, c.base.Host) {
		return nil, fmt.Errorf("calendar server: it names another server, %s", u.Host)
	}
	return u, nil
}

// pathOf is the path of an href, however it is escaped; "" if unusable.
func (c *Client) pathOf(at *url.URL, href string) string {
	u, err := c.resolve(at, href)
	if err != nil {
		return ""
	}
	return u.Path
}

func (c *Client) isSelf(at *url.URL, href string) bool {
	return samePath(c.pathOf(at, href), at.Path)
}

func samePath(a, b string) bool {
	return strings.TrimSuffix(a, "/") == strings.TrimSuffix(b, "/")
}

func (c *Client) propfind(ctx context.Context, at *url.URL, depth int, props []xml.Name) (*multistatus, error) {
	return c.multistatus(ctx, "PROPFIND", at, fmt.Sprint(depth), propfind{Prop: names(props)})
}

func (c *Client) report(ctx context.Context, at *url.URL, query any, depth string) (*multistatus, error) {
	return c.multistatus(ctx, "REPORT", at, depth, query)
}

// multistatus sends a request with an XML body and reads the answer, which
// is 207 Multi-Status: one status for each thing it is about.
func (c *Client) multistatus(ctx context.Context, method string, at *url.URL, depth string, body any) (*multistatus, error) {
	var buf bytes.Buffer
	buf.WriteString(xml.Header)
	if err := xml.NewEncoder(&buf).Encode(body); err != nil {
		return nil, fmt.Errorf("calendar request: %w", err)
	}
	header := http.Header{"Content-Type": {"application/xml; charset=utf-8"}}
	if depth != "" {
		header.Set("Depth", depth)
	}
	resp, err := c.do(ctx, method, at, header, buf.Bytes())
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusMultiStatus:
	case http.StatusUnauthorized:
		return nil, ErrRefused
	default:
		return nil, &StatusError{Method: method, Code: resp.StatusCode}
	}
	var ms multistatus
	if err := xml.NewDecoder(io.LimitReader(resp.Body, maxAnswer)).Decode(&ms); err != nil {
		return nil, fmt.Errorf("calendar server: read the answer to %s: %w", method, withoutURL(err))
	}
	for i := range ms.Responses {
		ms.Responses[i].Href = strings.TrimSpace(ms.Responses[i].Href)
	}
	ms.SyncToken = strings.TrimSpace(ms.SyncToken)
	return &ms, nil
}

// do sends the request, and again to where the server redirects it, if that
// is on the same server.
func (c *Client) do(ctx context.Context, method string, at *url.URL, header http.Header, body []byte) (*http.Response, error) {
	for range maxRedirects + 1 {
		req, err := http.NewRequestWithContext(ctx, method, at.String(), bytes.NewReader(body))
		if err != nil {
			return nil, errors.New("calendar request: unusable address")
		}
		req.Header = header.Clone()
		req.Header.Set("User-Agent", "HomeMail")
		req.SetBasicAuth(c.server.Username, c.server.Password)
		resp, err := c.http.Do(req)
		if err != nil {
			return nil, fmt.Errorf("calendar server: %s: %w", method, withoutURL(err))
		}
		switch resp.StatusCode {
		case http.StatusMovedPermanently, http.StatusFound, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		default:
			return resp, nil
		}
		resp.Body.Close()
		next, err := c.resolve(at, resp.Header.Get("Location"))
		if err != nil {
			return nil, err
		}
		at = next
	}
	return nil, errors.New("calendar server: too many redirects")
}

// withoutURL takes the address out of an error of net/http: it holds the
// user's e-mail address, which has no place in a log.
func withoutURL(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}
