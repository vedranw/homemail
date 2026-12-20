package accounts

import (
	"net/url"
	"strings"

	"github.com/vedranw/homemail/internal/caldav"
)

// CalendarServer returns where the account's calendars are, with the login
// there, or false if its provider has none we know of.
//
// Gmail: Google wants OAuth at its present CalDAV address, which every user
// would have to set up for themselves. The older address still takes the app
// password that the mail uses. Google no longer supports it, so one day it
// may stop; only this function would have to change then.
func (a Account) CalendarServer() (caldav.Server, bool) {
	switch strings.ToLower(a.IMAP.Host) {
	case "imap.gmail.com", "imap.googlemail.com":
	default:
		return caldav.Server{}, false
	}
	address := a.IMAP.Username
	if !strings.Contains(address, "@") { // Google also takes the name alone
		address = a.Address()
	}
	if !strings.Contains(address, "@") {
		return caldav.Server{}, false
	}
	return caldav.Server{
		URL:      "https://www.google.com/calendar/dav/" + url.PathEscape(address) + "/user",
		Username: address,
		// Google shows an app password in four groups; IMAP takes it with
		// the spaces, here it is safer without them.
		Password: strings.ReplaceAll(a.IMAP.Password, " ", ""),
	}, true
}
