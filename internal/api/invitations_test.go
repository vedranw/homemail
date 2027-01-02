package api

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/vedranw/homemail/internal/caldav"
	"github.com/vedranw/homemail/internal/mail"
	"github.com/vedranw/homemail/internal/store"
)

// invitationEvent is the event of an invitation from ana@example.com to
// the user (testSelf) and Bob.
func invitationEvent(method, sequence, me string) string {
	return strings.ReplaceAll(`BEGIN:VCALENDAR
VERSION:2.0
PRODID:-//Test//EN
`+method+`BEGIN:VEVENT
UID:lunch-7@example.com
SEQUENCE:`+sequence+`
DTSTART:20270105T110000Z
DTEND:20270105T120000Z
SUMMARY:Team lunch
LOCATION:Cafe Central
ORGANIZER;CN=Ana:mailto:ana@example.com
ATTENDEE;CN=Ana;PARTSTAT=ACCEPTED:mailto:ana@example.com
ATTENDEE;CN=Jane Me;PARTSTAT=`+me+`;RSVP=TRUE:mailto:me@example.com
ATTENDEE;CN=Bob;PARTSTAT=DECLINED:mailto:bob@example.com
END:VEVENT
END:VCALENDAR
`, "\n", "\r\n")
}

// invitationMail is a message with the event in it, as Gmail sends one.
func invitationMail(event string) []byte {
	return []byte(strings.ReplaceAll(`From: Ana <ana@example.com>
To: me@example.com
Subject: Invitation: Team lunch
Message-ID: <abc@example.com>
MIME-Version: 1.0
Content-Type: multipart/alternative; boundary="b"

--b
Content-Type: text/plain; charset=utf-8

You are invited.
--b
Content-Type: text/calendar; charset=utf-8; method=REQUEST

`, "\n", "\r\n") + event + "\r\n--b--\r\n")
}

// invitationStore is a database with an invitation in message 5, and with
// the event in calendar 1 if copy is not "".
func invitationStore(event, copy string) *fakeStore {
	msg := testMessage()
	msg.Attachments = []mail.Attachment{{Filename: "invite.ics", ContentType: "text/calendar", Inline: true}}
	db := &fakeStore{message: msg, raw: invitationMail(event), calendars: []store.Calendar{{ID: 1, AccountID: testAccountID}}}
	if copy != "" {
		db.calEvents = []store.CalendarEvent{{ID: 9, CalendarID: 1, Href: "/cal/lunch.ics", ETag: `"e1"`, ICS: []byte(copy)}}
	}
	return db
}

func getInvitation(t *testing.T, db *fakeStore) *invitationDTO {
	t.Helper()
	rec := serve(t, db, http.MethodGet, "/api/messages/5")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; body %s", rec.Code, rec.Body)
	}
	return decodeJSON[messageDTO](t, rec.Body.String()).Invitation
}

func TestGetInvitation(t *testing.T) {
	if got := getInvitation(t, &fakeStore{message: testMessage()}); got != nil {
		t.Errorf("invitation = %+v in a message without one", got)
	}

	request := invitationEvent("METHOD:REQUEST\n", "1", "NEEDS-ACTION")
	got := getInvitation(t, invitationStore(request, ""))
	if got == nil || got.Method != "request" || got.Title != "Team lunch" || got.Location != "Cafe Central" ||
		got.Start != "2027-01-05T11:00:00Z" || got.End != "2027-01-05T12:00:00Z" || got.Role != "guest" ||
		got.Answer != "needs-action" || got.Event != nil || got.Newer || got.Cancelled {
		t.Fatalf("invitation = %+v", got)
	}
	if got.Organizer == nil || got.Organizer.Email != "ana@example.com" || len(got.Guests) != 3 || got.Guests[2].Answer != "declined" {
		t.Errorf("organizer %+v, guests %+v", got.Organizer, got.Guests)
	}

	// In the calendar, answered there, and changed since.
	got = getInvitation(t, invitationStore(request, invitationEvent("", "2", "ACCEPTED")))
	if got == nil || got.Event == nil || *got.Event != (eventRefDTO{ID: 9, Calendar: 1, Version: `"e1"`}) ||
		got.Answer != "accepted" || !got.Newer {
		t.Errorf("with the calendar's copy: %+v, event %+v", got, got.Event)
	}

	// Cancelled.
	cancel := strings.Replace(invitationEvent("METHOD:CANCEL\n", "2", "NEEDS-ACTION"), "SUMMARY:", "STATUS:CANCELLED\r\nSUMMARY:", 1)
	if got := getInvitation(t, invitationStore(cancel, "")); got == nil || got.Method != "cancel" || !got.Cancelled {
		t.Errorf("a cancelled one: %+v", got)
	}

	// Sent by the user.
	db := invitationStore(request, "")
	db.message.From = testSelf
	db.raw = []byte(strings.Replace(string(db.raw), "ORGANIZER;CN=Ana:mailto:ana@", "ORGANIZER:mailto:me@", 1))
	if got := getInvitation(t, db); got == nil || got.Role != "organizer" {
		t.Errorf("the user's own: %+v", got)
	}

	// Broken, or something else: no invitation, but the message still opens.
	db = invitationStore("BEGIN:VCALENDAR\r\nnothing", "")
	if got := getInvitation(t, db); got != nil {
		t.Errorf("a broken event: %+v", got)
	}
}

func postInvitation(t *testing.T, db *fakeStore, cal *fakeCalendar, m *fakeMailer, body string) *httptest.ResponseRecorder {
	t.Helper()
	env := testEnv{db: db, mailer: m}
	if cal != nil {
		env.calendar = cal
	}
	return env.do(t, newRequest(http.MethodPost, "/api/messages/5/invitation", body))
}

func TestAnswerInvitation(t *testing.T) {
	request := invitationEvent("METHOD:REQUEST\n", "1", "NEEDS-ACTION")

	// In the calendar: the answer goes there.
	cal, m := &fakeCalendar{}, &fakeMailer{}
	rec := postInvitation(t, invitationStore(request, invitationEvent("", "1", "NEEDS-ACTION")), cal, m, `{"answer":"accepted"}`)
	if rec.Code != http.StatusOK || rec.Body.String() != `{"sent":"calendar"}` || strings.Join(cal.did, ";") != "9: answer accepted" || m.calls != 0 {
		t.Errorf("%d %s; calendar %v, mails %d", rec.Code, rec.Body, cal.did, m.calls)
	}

	// The server will not take it: it goes by mail.
	cal, m = &fakeCalendar{err: &caldav.StatusError{Method: "PUT", Code: http.StatusForbidden}}, &fakeMailer{}
	rec = postInvitation(t, invitationStore(request, invitationEvent("", "1", "NEEDS-ACTION")), cal, m, `{"answer":"declined"}`)
	if rec.Code != http.StatusOK || rec.Body.String() != `{"sent":"mail"}` || len(cal.did) != 1 {
		t.Fatalf("refused: %d %s; calendar %v", rec.Code, rec.Body, cal.did)
	}
	raw := strings.ReplaceAll(m.raw, "=\r\n", "")
	if m.from != testSelf.Email || strings.Join(m.to, ",") != "ana@example.com" || !strings.Contains(m.raw, "Subject: Declined: Team lunch") ||
		!strings.Contains(raw, "METHOD:REPLY") || !strings.Contains(raw, "PARTSTAT=3DDECLINED:mailto:me@example.com") ||
		strings.Contains(raw, "bob@example.com") || !strings.Contains(m.raw, "In-Reply-To: <abc@example.com>") ||
		!strings.Contains(m.raw, `From: "Jane Me" <me@example.com>`) {
		t.Errorf("the mail, from %s to %v:\n%s", m.from, m.to, m.raw)
	}

	// Not in the calendar, or no calendars: by mail.
	for _, cal := range []*fakeCalendar{{}, nil} {
		m := &fakeMailer{}
		rec := postInvitation(t, invitationStore(request, ""), cal, m, `{"answer":"tentative"}`)
		if rec.Code != http.StatusOK || rec.Body.String() != `{"sent":"mail"}` || !strings.Contains(m.raw, "Subject: Tentatively accepted: Team lunch") {
			t.Errorf("without a copy: %d %s", rec.Code, rec.Body)
		}
	}

	// The mail server does not take it.
	m = &fakeMailer{err: errors.New("the server is down")}
	if rec := postInvitation(t, invitationStore(request, ""), nil, m, `{"answer":"accepted"}`); rec.Code != http.StatusBadGateway ||
		!strings.Contains(rec.Body.String(), "not_taken_by_server") {
		t.Errorf("no mail server: %d %s", rec.Code, rec.Body)
	}

	// The calendar server does not answer: not by mail, the answer may be
	// there. Nor with the login refused: the user is to see that.
	for _, err := range []error{errors.New("connection reset"), caldav.ErrRefused} {
		cal, m = &fakeCalendar{err: err}, &fakeMailer{}
		if rec := postInvitation(t, invitationStore(request, request), cal, m, `{"answer":"accepted"}`); rec.Code != http.StatusBadGateway || m.calls != 0 {
			t.Errorf("%v: %d %s, mails %d", err, rec.Code, rec.Body, m.calls)
		}
	}

	for _, tt := range []struct {
		name, event, body, code string
		status                  int
	}{
		{"maybe", request, `{"answer":"maybe"}`, "", http.StatusBadRequest},
		{"needs-action", request, `{"answer":"needs-action"}`, "", http.StatusBadRequest},
		{"cancelled", invitationEvent("METHOD:CANCEL\n", "1", "ACCEPTED"), `{"answer":"accepted"}`, "no_invitation", http.StatusConflict},
		{"an answer", invitationEvent("METHOD:REPLY\n", "1", "ACCEPTED"), `{"answer":"accepted"}`, "no_invitation", http.StatusConflict},
		{"not me", strings.ReplaceAll(request, "mailto:me@", "mailto:eve@"), `{"answer":"accepted"}`, "not_invited", http.StatusConflict},
		{"no organizer", strings.Replace(request, "ORGANIZER;CN=Ana:mailto:ana@example.com\r\n", "", 1), `{"answer":"accepted"}`, "no_organizer", http.StatusConflict},
	} {
		m := &fakeMailer{}
		rec := postInvitation(t, invitationStore(tt.event, ""), nil, m, tt.body)
		if rec.Code != tt.status || !strings.Contains(rec.Body.String(), tt.code) || m.calls != 0 {
			t.Errorf("%s: %d %s, mails %d", tt.name, rec.Code, rec.Body, m.calls)
		}
	}
	if rec := postInvitation(t, &fakeStore{message: testMessage()}, nil, &fakeMailer{}, `{"answer":"accepted"}`); rec.Code != http.StatusConflict {
		t.Errorf("a message without one: %d %s", rec.Code, rec.Body)
	}
}

func TestAnswerEvent(t *testing.T) {
	copy := invitationEvent("", "1", "NEEDS-ACTION")
	post := func(cal *fakeCalendar, m *fakeMailer, id, body string) *httptest.ResponseRecorder {
		t.Helper()
		db := invitationStore(copy, copy)
		db.calendars = append(db.calendars, store.Calendar{ID: 2, AccountID: testAccountID, CalendarInfo: store.CalendarInfo{ReadOnly: true}})
		db.calEvents = append(db.calEvents, store.CalendarEvent{ID: 10, CalendarID: 2, ICS: []byte(copy)})
		return testEnv{db: db, calendar: cal, mailer: m}.do(t, newRequest(http.MethodPost, "/api/calendar/events/"+id+"/answer", body))
	}
	cal := &fakeCalendar{}
	if rec := post(cal, &fakeMailer{}, "9", `{"answer":"accepted","version":"\"e1\""}`); rec.Code != http.StatusOK || strings.Join(cal.did, ";") != "9: answer accepted" {
		t.Errorf("%d %s, %v", rec.Code, rec.Body, cal.did)
	}
	cal, m := &fakeCalendar{err: &caldav.StatusError{Method: "PUT", Code: http.StatusForbidden}}, &fakeMailer{}
	if rec := post(cal, m, "9", `{"answer":"declined"}`); rec.Code != http.StatusOK || rec.Body.String() != `{"sent":"mail"}` ||
		strings.Join(m.to, ",") != "ana@example.com" {
		t.Errorf("refused: %d %s, to %v", rec.Code, rec.Body, m.to)
	}
	for _, tt := range []struct {
		id, body string
		status   int
	}{
		{"9", `{"answer":"accepted","version":"\"old\""}`, http.StatusConflict},
		{"10", `{"answer":"accepted"}`, http.StatusConflict}, // can only be read
		{"11", `{"answer":"accepted"}`, http.StatusNotFound},
		{"9", `{"answer":"yes"}`, http.StatusBadRequest},
	} {
		cal := &fakeCalendar{}
		if rec := post(cal, &fakeMailer{}, tt.id, tt.body); rec.Code != tt.status || len(cal.did) != 0 {
			t.Errorf("%s %s: %d %s, %v", tt.id, tt.body, rec.Code, rec.Body, cal.did)
		}
	}
}

func TestEventGuests(t *testing.T) {
	db := &fakeStore{calendars: []store.Calendar{{ID: 1, AccountID: testAccountID}}}
	body := `{"calendar":1,"title":"Lunch","start":"2027-01-05T11:00:00Z","end":"2027-01-05T12:00:00Z","guests":[{"email":"ana@example.com","name":"Ana"},{"email":" bob@Example.com "},{"email":"ANA@example.com"}]}`
	cal := &fakeCalendar{}
	rec := testEnv{db: db, calendar: cal}.do(t, newRequest(http.MethodPost, "/api/calendar/events", body))
	if rec.Code != http.StatusCreated || len(cal.did) != 1 || !strings.HasSuffix(cal.did[0], " guests=[Ana ana@example.com, bob@example.com]") {
		t.Errorf("%d %s, %v", rec.Code, rec.Body, cal.did)
	}
	for _, guests := range []string{`[{"email":"nobody"}]`, `[{"email":"Ana <ana@example.com>"}]`, `[{"email":""}]`, `"ana@example.com"`} {
		cal := &fakeCalendar{}
		body := `{"calendar":1,"title":"Lunch","start":"2027-01-05T11:00:00Z","end":"2027-01-05T12:00:00Z","guests":` + guests + `}`
		if rec := (testEnv{db: db, calendar: cal}).do(t, newRequest(http.MethodPost, "/api/calendar/events", body)); rec.Code != http.StatusBadRequest || len(cal.did) != 0 {
			t.Errorf("guests %s: %d %s", guests, rec.Code, rec.Body)
		}
	}
}
