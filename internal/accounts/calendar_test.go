package accounts

import (
	"testing"

	"github.com/vedranw/homemail/internal/caldav"
	"github.com/vedranw/homemail/internal/config"
)

func TestCalendarServer(t *testing.T) {
	account := func(host, username string) Account {
		return Account{Email: "jane@example.com", IMAP: config.IMAP{Host: host, Username: username, Password: "abcd efgh ijkl mnop"}}
	}
	want := func(address string) caldav.Server {
		return caldav.Server{URL: "https://www.google.com/calendar/dav/" + address + "/user", Username: address, Password: "abcdefghijklmnop"}
	}
	for _, tt := range []struct {
		name string
		a    Account
		want caldav.Server // zero: none
	}{
		{"Gmail", account("imap.gmail.com", "jane.doe@gmail.com"), want("jane.doe@gmail.com")},
		{"Gmail by the name alone", account("IMAP.gmail.com", "jane"), want("jane@example.com")},
		{"another provider", account("imap.example.com", "jane@example.com"), caldav.Server{}},
	} {
		got, ok := tt.a.CalendarServer()
		if got != tt.want || ok != (tt.want != caldav.Server{}) {
			t.Errorf("%s: %+v, %v, want %+v", tt.name, got, ok, tt.want)
		}
	}
}
