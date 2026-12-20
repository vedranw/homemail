package caldav

import (
	"encoding/xml"
	"net/http"
	"regexp"
	"strconv"
	"strings"
)

// The namespaces of the XML names. Servers pick their own prefixes for
// them (D:href, d:href, href), so names are compared by namespace.
const (
	nsDAV    = "DAV:"
	nsCalDAV = "urn:ietf:params:xml:ns:caldav"
	nsCS     = "http://calendarserver.org/ns/"
	nsApple  = "http://apple.com/ns/ical/"
)

// What is asked for.
var (
	homeProps = []xml.Name{
		{Space: nsCalDAV, Local: "calendar-home-set"},
		{Space: nsDAV, Local: "current-user-principal"},
	}
	calendarProps = []xml.Name{
		{Space: nsDAV, Local: "resourcetype"},
		{Space: nsDAV, Local: "displayname"},
		{Space: nsDAV, Local: "current-user-privilege-set"},
		{Space: nsDAV, Local: "sync-token"},
		{Space: nsCalDAV, Local: "supported-calendar-component-set"},
		{Space: nsCS, Local: "getctag"},
		{Space: nsApple, Local: "calendar-color"},
	}
	listProps = []xml.Name{
		{Space: nsDAV, Local: "resourcetype"},
		{Space: nsDAV, Local: "getetag"},
	}
)

// emptyElement is an element with a name and nothing in it: <getetag/>.
type emptyElement struct{ XMLName xml.Name }

// propNames is a <prop> that lists names.
type propNames struct{ Names []emptyElement }

func names(list []xml.Name) propNames {
	var p propNames
	for _, n := range list {
		p.Names = append(p.Names, emptyElement{XMLName: n})
	}
	return p
}

type propfind struct {
	XMLName xml.Name  `xml:"DAV: propfind"`
	Prop    propNames `xml:"DAV: prop"`
}

// syncQuery asks what changed in a calendar since a token (RFC 6578).
type syncQuery struct {
	XMLName xml.Name `xml:"DAV: sync-collection"`
	Token   string   `xml:"DAV: sync-token"`
	Level   string   `xml:"DAV: sync-level"`
	Prop    etagOnly `xml:"DAV: prop"`
}

type etagOnly struct {
	ETag struct{} `xml:"DAV: getetag"`
}

// multiget asks for the objects with these hrefs (RFC 4791, 7.9).
type multiget struct {
	XMLName xml.Name `xml:"urn:ietf:params:xml:ns:caldav calendar-multiget"`
	Prop    struct {
		ETag struct{} `xml:"DAV: getetag"`
		Data struct{} `xml:"urn:ietf:params:xml:ns:caldav calendar-data"`
	} `xml:"DAV: prop"`
	Hrefs []string `xml:"DAV: href"`
}

// multistatus is the answer to all of them.
type multistatus struct {
	XMLName   xml.Name   `xml:"DAV: multistatus"`
	Responses []response `xml:"DAV: response"`
	SyncToken string     `xml:"DAV: sync-token"`
}

// response is about one address: a status for all of it, or its properties
// in groups with a status each (those found, those it does not have).
type response struct {
	Href      string     `xml:"DAV: href"`
	Status    string     `xml:"DAV: status"`
	Propstats []propstat `xml:"DAV: propstat"`
}

type propstat struct {
	Status string `xml:"DAV: status"`
	Prop   prop   `xml:"DAV: prop"`
}

type prop struct {
	ResourceType struct {
		Collection *struct{} `xml:"DAV: collection"`
		Calendar   *struct{} `xml:"urn:ietf:params:xml:ns:caldav calendar"`
	} `xml:"DAV: resourcetype"`
	DisplayName string `xml:"DAV: displayname"`
	Privileges  *struct {
		List []struct {
			All          *struct{} `xml:"DAV: all"`
			Write        *struct{} `xml:"DAV: write"`
			WriteContent *struct{} `xml:"DAV: write-content"`
		} `xml:"DAV: privilege"`
	} `xml:"DAV: current-user-privilege-set"`
	SyncToken  string `xml:"DAV: sync-token"`
	Components *struct {
		List []struct {
			Name string `xml:"name,attr"`
		} `xml:"urn:ietf:params:xml:ns:caldav comp"`
	} `xml:"urn:ietf:params:xml:ns:caldav supported-calendar-component-set"`
	CTag  string `xml:"http://calendarserver.org/ns/ getctag"`
	Color string `xml:"http://apple.com/ns/ical/ calendar-color"`

	HomeSet struct {
		Hrefs []string `xml:"DAV: href"`
	} `xml:"urn:ietf:params:xml:ns:caldav calendar-home-set"`
	Principal struct {
		Href string `xml:"DAV: href"`
	} `xml:"DAV: current-user-principal"`

	ETag string `xml:"DAV: getetag"`
	Data string `xml:"urn:ietf:params:xml:ns:caldav calendar-data"`
}

// parseStatus reads the number out of "HTTP/1.1 404 Not Found"; 0 if there
// is none.
func parseStatus(s string) int {
	fields := strings.Fields(s)
	if len(fields) < 2 {
		return 0
	}
	code, _ := strconv.Atoi(fields[1])
	return code
}

// prop returns the properties the server found.
func (r response) prop() prop {
	for _, ps := range r.Propstats {
		if code := parseStatus(ps.Status); code == 0 || code/100 == 2 {
			return ps.Prop
		}
	}
	return prop{}
}

// status is the status of the whole response. Servers that give none mean
// 200, but for one whose every property has another.
func (r response) status() int {
	if code := parseStatus(r.Status); code != 0 {
		return code
	}
	worst := http.StatusOK
	for _, ps := range r.Propstats {
		code := parseStatus(ps.Status)
		if code == 0 || code/100 == 2 {
			return http.StatusOK
		}
		worst = code
	}
	return worst
}

// holdsEvents is false for a list of tasks. A calendar that does not say
// what it holds may hold events.
func (p prop) holdsEvents() bool {
	if p.Components == nil || len(p.Components.List) == 0 {
		return true
	}
	for _, c := range p.Components.List {
		if strings.EqualFold(c.Name, "VEVENT") {
			return true
		}
	}
	return false
}

// readOnly says whether the user may not write there. A server that does
// not say is taken to allow it: trying will tell.
func (p prop) readOnly() bool {
	if p.Privileges == nil || len(p.Privileges.List) == 0 {
		return false
	}
	for _, priv := range p.Privileges.List {
		if priv.All != nil || priv.Write != nil || priv.WriteContent != nil {
			return false
		}
	}
	return true
}

// version changes whenever something in the calendar does: the ctag, or on
// servers without one the sync token.
func (p prop) version() string {
	if v := strings.TrimSpace(p.CTag); v != "" {
		return v
	}
	return strings.TrimSpace(p.SyncToken)
}

var hexColor = regexp.MustCompile(`^#[0-9a-fA-F]{6}([0-9a-fA-F]{2})?$`)

// parseColor returns the colour as #rrggbb. Apple's form has two digits
// more, for how opaque it is.
func parseColor(s string) string {
	s = strings.TrimSpace(s)
	if !hexColor.MatchString(s) {
		return ""
	}
	return strings.ToLower(s[:7])
}
