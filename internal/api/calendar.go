package api

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	netmail "net/mail"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/vedranw/homemail/internal/caldav"
	"github.com/vedranw/homemail/internal/calendar"
	"github.com/vedranw/homemail/internal/store"
)

// maxCalendarSpan bounds the time GET /api/calendar/events lists: a year,
// and some days to fill its first and last weeks.
const maxCalendarSpan = 380 * 24 * time.Hour

type calendarDTO struct {
	ID       int64      `json:"id"`
	Account  int64      `json:"account"`
	Name     string     `json:"name"`
	Color    string     `json:"color"` // #rrggbb, or ""
	ReadOnly bool       `json:"read_only"`
	SyncedAt *time.Time `json:"synced_at"` // when something in it last changed; null until the first sync
}

// listCalendars answers GET /api/calendars: those of all the user's
// accounts, in the order of the accounts.
func (h *handler) listCalendars(c *gin.Context) {
	ids := h.myAccountIDs(c)
	list, err := h.db.ListCalendars(c.Request.Context(), ids)
	if err != nil {
		h.internalError(c, "list calendars", err)
		return
	}
	dtos := make([]calendarDTO, 0, len(list))
	for _, id := range ids {
		for _, cal := range list {
			if cal.AccountID != id {
				continue
			}
			d := calendarDTO{ID: cal.ID, Account: cal.AccountID, Name: cal.Name, Color: cal.Color, ReadOnly: cal.ReadOnly}
			if !cal.SyncedAt.IsZero() {
				at := cal.SyncedAt.UTC()
				d.SyncedAt = &at
			}
			dtos = append(dtos, d)
		}
	}
	c.JSON(http.StatusOK, gin.H{"calendars": dtos})
}

type occurrenceDTO struct {
	Event       int64  `json:"event"` // every repeat of an event has the same
	Calendar    int64  `json:"calendar"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Location    string `json:"location"`
	// With all_day dates, such as 2026-12-24, and end is the day after the
	// last one; else moments in the time zone asked for.
	Start     string `json:"start"`
	End       string `json:"end"`
	AllDay    bool   `json:"all_day"`
	Repeats   bool   `json:"repeats"`
	Guests    bool   `json:"guests"` // others are invited, or the user is
	Tentative bool   `json:"tentative"`
	// Who invites, and who is invited, the organizer too if the server
	// writes it so (Google does). Role is the user's: organizer, guest, or
	// "" for an event without guests; Answer is what they said, as a guest.
	Organizer *personDTO  `json:"organizer"`
	Attendees []personDTO `json:"attendees"`
	Role      string      `json:"role"`
	Answer    string      `json:"answer,omitempty"`
	// Occurrence says which of a repeating event this is, for a change of
	// it; "" for an event that does not repeat, which has no Repeat either.
	Occurrence string     `json:"occurrence"`
	Repeat     *repeatDTO `json:"repeat"`
	// Version changes whenever the event does. A change of the event that
	// names it is refused if there is another by then.
	Version string `json:"version"`
}

// repeatDTO is how an event repeats, as GET gives it and a change takes it.
type repeatDTO struct {
	// daily, weekly, monthly or yearly. In a change also never, and from GET
	// also other, for a rule that this cannot say, such as the last Friday
	// of the month; the rest is empty then.
	Freq     string   `json:"freq"`
	Interval int      `json:"interval,omitempty"` // every so many of them
	Days     []string `json:"days,omitempty"`     // MO, TU, ... if weekly
	// When it ends, one of the two, or neither.
	Until string `json:"until,omitempty"` // the last day, such as 2027-06-30
	Count int    `json:"count,omitempty"` // after so many times
}

// weekdays are the days as repeatDTO names them, by time.Weekday.
var weekdays = []string{"SU", "MO", "TU", "WE", "TH", "FR", "SA"}

func toRepeatDTO(r *calendar.Repeat) *repeatDTO {
	if r == nil {
		return nil
	}
	dto := &repeatDTO{Freq: string(r.Freq), Interval: r.Interval, Count: r.Count}
	for _, d := range r.Days {
		dto.Days = append(dto.Days, weekdays[d])
	}
	if !r.Until.IsZero() {
		dto.Until = r.Until.Format(time.DateOnly)
	}
	return dto
}

// maxRepeat bounds the interval and the number of repeats of a new rule.
const maxRepeat = 999

// repeat reads it for a change. ok is false if it makes no sense.
func (dto *repeatDTO) repeat() (r *calendar.Repeat, ok bool) {
	if dto == nil {
		return nil, true
	}
	r = &calendar.Repeat{Freq: calendar.Freq(dto.Freq), Interval: dto.Interval, Count: dto.Count}
	switch r.Freq {
	case calendar.Never:
		return r, dto.Interval == 0 && dto.Days == nil && dto.Until == "" && dto.Count == 0
	case calendar.Daily, calendar.Weekly, calendar.Monthly, calendar.Yearly:
	default:
		return nil, false
	}
	for _, name := range dto.Days {
		day := slices.Index(weekdays, name)
		if day < 0 || r.Freq != calendar.Weekly {
			return nil, false
		}
		r.Days = append(r.Days, time.Weekday(day))
	}
	if dto.Until != "" {
		var err error
		if r.Until, err = time.Parse(time.DateOnly, dto.Until); err != nil || dto.Count != 0 {
			return nil, false
		}
	}
	return r, dto.Interval >= 0 && dto.Interval <= maxRepeat && dto.Count >= 0 && dto.Count <= maxRepeat
}

// listEvents answers GET /api/calendar/events?from=2026-12-01&to=2027-01-01
// &tz=Europe/Zagreb: what takes place from the first day up to the second,
// which is not included, repeats one by one.
func (h *handler) listEvents(c *gin.Context) {
	loc, ok := timeZone(c)
	if !ok {
		return
	}
	from, err1 := time.ParseInLocation(time.DateOnly, c.Query("from"), loc)
	to, err2 := time.ParseInLocation(time.DateOnly, c.Query("to"), loc)
	if err1 != nil || err2 != nil {
		abortWithError(c, http.StatusBadRequest, "from and to must be days such as 2026-12-31")
		return
	}
	if !from.Before(to) || to.Sub(from) > maxCalendarSpan {
		abortWithError(c, http.StatusBadRequest, "to must be after from, by a year at most")
		return
	}
	stored, err := h.db.EventsBetween(c.Request.Context(), h.myAccountIDs(c), from, to)
	if err != nil {
		h.internalError(c, "list events", err)
		return
	}
	list, skipped := calendar.List(stored, from, to, loc)
	if skipped > 0 {
		h.log.Warn("some events cannot be read", "count", skipped)
	}
	// Who the user is in each calendar: the account's address.
	owners := map[int64]calendar.Person{}
	if len(list) > 0 {
		cals, err := h.db.ListCalendars(c.Request.Context(), h.myAccountIDs(c))
		if err != nil {
			h.internalError(c, "list calendars", err)
			return
		}
		for _, cal := range cals {
			if a, ok := h.myAccount(c, cal.AccountID); ok {
				owners[cal.ID] = self(a)
			}
		}
	}
	dtos := make([]occurrenceDTO, len(list))
	for i, o := range list {
		layout := time.RFC3339
		if o.AllDay {
			layout = time.DateOnly
		}
		dtos[i] = occurrenceDTO{
			Event: o.EventID, Calendar: o.CalendarID,
			Title: o.Title, Description: o.Description, Location: o.Location,
			Start: o.Start.Format(layout), End: o.End.Format(layout),
			AllDay: o.AllDay, Repeats: o.Repeats, Guests: o.Guests, Tentative: o.Tentative,
			Occurrence: o.ID, Repeat: toRepeatDTO(o.Repeat), Version: o.Version,
			Organizer: toPersonDTO(o.Organizer), Attendees: toPeopleDTO(o.People),
		}
		if o.Guests {
			role, answer := roleOf(o.Organizer, o.People, owners[o.CalendarID])
			dtos[i].Role, dtos[i].Answer = role, string(answer)
		}
	}
	c.JSON(http.StatusOK, gin.H{"events": dtos})
}

// calendarTimeout bounds a change of an event: a request to the calendar
// server that makes it and one that reads it back.
const calendarTimeout = 45 * time.Second

// Calendar changes the events of an account's calendars, on the calendar
// server and here. Its errors include those of calendar.Edit,
// caldav.ErrChanged and caldav.ErrGone.
type Calendar interface {
	Create(ctx context.Context, c store.Calendar, ch calendar.Change) error
	Change(ctx context.Context, c store.Calendar, e store.CalendarEvent, at calendar.Target, ch calendar.Change) error
	Delete(ctx context.Context, c store.Calendar, e store.CalendarEvent, at calendar.Target) error
	// Answer puts the user's answer to an invitation into the event.
	Answer(ctx context.Context, c store.Calendar, e store.CalendarEvent, a calendar.Answer) error
}

var _ Calendar = (*calendar.Writer)(nil)

// eventRequest is the body of POST /api/calendar/events, and of PATCH
// /api/calendar/events/:id, where only what is to change is given.
type eventRequest struct {
	Calendar    int64   `json:"calendar"` // for a new event: the calendar to put it in
	Title       *string `json:"title"`
	Description *string `json:"description"` // plain text
	Location    *string `json:"location"`
	// Both or neither, and as GET gives them: with all_day dates, the end
	// being the day after the last, else moments such as
	// 2026-12-21T09:00:00+01:00.
	Start  string `json:"start"`
	End    string `json:"end"`
	AllDay bool   `json:"all_day"`
	// TZ is where the user is. The event stays at the same hour there,
	// also if summer time should one day begin on another date.
	TZ     string     `json:"tz"`
	Repeat *repeatDTO `json:"repeat"`
	// Guests are who is to be invited, the user not among them; [] for
	// nobody. The calendar server writes to each (Google does).
	Guests *[]personDTO `json:"guests"`

	// Which event, as GET gave it, and for one that repeats, how much of it.
	Version    string `json:"version"`
	Occurrence string `json:"occurrence"`
	Scope      string `json:"scope"` // this, following or all
}

// change reads what to change. On failure it has answered.
func (r eventRequest) change(c *gin.Context) (calendar.Change, bool) {
	repeat, ok := r.Repeat.repeat()
	if !ok {
		abortWithError(c, http.StatusBadRequest, `repeat must be such as {"freq": "weekly", "interval": 2, "days": ["MO", "TH"], "until": "2027-06-30"}`)
		return calendar.Change{}, false
	}
	ch := calendar.Change{Title: r.Title, Description: r.Description, Location: r.Location, Repeat: repeat}
	if r.Guests != nil {
		guests, ok := readGuests(*r.Guests)
		if !ok {
			abortWithCode(c, http.StatusBadRequest, "invalid_guest", "guests must be such as [{\"email\": \"jane@example.com\"}], at most 200", nil)
			return ch, false
		}
		ch.Guests = &guests
	}
	if r.Start == "" && r.End == "" && !r.AllDay {
		return ch, true
	}
	loc, ok := zoneNamed(c, cmp.Or(r.TZ, "UTC"))
	if !ok {
		return ch, false
	}
	layout := time.RFC3339
	if r.AllDay {
		layout = time.DateOnly
	}
	start, err1 := time.Parse(layout, r.Start)
	end, err2 := time.Parse(layout, r.End)
	switch {
	case err1 != nil || err2 != nil:
		abortWithError(c, http.StatusBadRequest, "start and end must be moments such as 2026-12-31T09:00:00+01:00, or with all_day days such as 2026-12-31")
		return ch, false
	case end.Before(start) || r.AllDay && end.Equal(start):
		abortWithCode(c, http.StatusBadRequest, "event_ends_before", "the event must end after it begins; an all-day one ends the day after its last", nil)
		return ch, false
	}
	ch.Time = &calendar.Time{Start: start, End: end, AllDay: r.AllDay, Zone: loc}
	return ch, true
}

// maxNewGuests is how many guests one event may be given here.
const maxNewGuests = 200

// readGuests reads the guests of a change: addresses, each once, with a
// name if one is given. ok is false for one that is not an address.
func readGuests(list []personDTO) (guests []calendar.Person, ok bool) {
	if len(list) > maxNewGuests {
		return nil, false
	}
	guests = []calendar.Person{}
	for _, p := range list {
		email := strings.TrimSpace(p.Email)
		a, err := netmail.ParseAddress(email)
		if err != nil || a.Address != email || len(email) > 254 || len(p.Name) > 200 {
			return nil, false
		}
		if !slices.ContainsFunc(guests, func(g calendar.Person) bool { return calendar.SameAddress(g.Email, email) }) {
			guests = append(guests, calendar.Person{Name: strings.TrimSpace(p.Name), Email: strings.ToLower(email)})
		}
	}
	return guests, true
}

// createEvent answers POST /api/calendar/events: it puts a new event into
// one of the user's calendars.
func (h *handler) createEvent(c *gin.Context) {
	var req eventRequest
	if !bindJSON(c, &req) {
		return
	}
	ch, ok := req.change(c)
	if !ok {
		return
	}
	if ch.Time == nil {
		abortWithError(c, http.StatusBadRequest, "a new event needs start and end")
		return
	}
	if ch.Repeat != nil && ch.Repeat.Freq == calendar.Never {
		ch.Repeat = nil
	}
	cal, err := h.db.GetCalendar(c.Request.Context(), req.Calendar)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		h.internalError(c, "get calendar", err)
		return
	}
	// Another user's calendar is not there for this one.
	a, mine := h.myAccount(c, cal.AccountID)
	if err != nil || !mine {
		abortWithCode(c, http.StatusNotFound, "calendar_not_found", "calendar not found", nil)
		return
	}
	if !canWrite(c, a, cal) {
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), calendarTimeout)
	defer cancel()
	if err := a.Calendar.Create(ctx, cal, ch); err != nil {
		h.calendarError(c, "create event", err)
		return
	}
	h.log.Info("event created", "account", a.ID, "calendar", cal.ID)
	c.Status(http.StatusCreated)
}

// updateEvent answers PATCH /api/calendar/events/:id.
func (h *handler) updateEvent(c *gin.Context) {
	var req eventRequest
	if !bindJSON(c, &req) {
		return
	}
	ch, ok := req.change(c)
	if !ok {
		return
	}
	if req.Calendar != 0 {
		abortWithError(c, http.StatusBadRequest, "an event cannot be moved to another calendar")
		return
	}
	if ch == (calendar.Change{}) {
		abortWithError(c, http.StatusBadRequest, "nothing to change: give title, description, location, start and end, repeat, or guests")
		return
	}
	at, ok := target(c, req.Occurrence, req.Scope)
	if !ok {
		return
	}
	if at.Scope == calendar.This && ch.Repeat != nil {
		abortWithError(c, http.StatusBadRequest, "one occurrence alone cannot repeat")
		return
	}
	h.changeEvent(c, req.Version, "change event", func(ctx context.Context, a *Account, cal store.Calendar, e store.CalendarEvent) error {
		return a.Calendar.Change(ctx, cal, e, at, ch)
	})
}

// target reads how much of a repeating event is meant. On failure it has
// answered.
func target(c *gin.Context, occurrence, scope string) (calendar.Target, bool) {
	at := calendar.Target{Occurrence: occurrence, Scope: calendar.Scope(scope)}
	switch at.Scope {
	case "", calendar.This, calendar.Following, calendar.All:
		return at, true
	}
	abortWithError(c, http.StatusBadRequest, "scope must be this, following or all")
	return at, false
}

// deleteEvent answers DELETE /api/calendar/events/:id, with ?version=,
// ?occurrence= and ?scope= as PATCH has them.
func (h *handler) deleteEvent(c *gin.Context) {
	at, ok := target(c, c.Query("occurrence"), c.Query("scope"))
	if !ok {
		return
	}
	h.changeEvent(c, c.Query("version"), "delete event", func(ctx context.Context, a *Account, cal store.Calendar, e store.CalendarEvent) error {
		return a.Calendar.Delete(ctx, cal, e, at)
	})
}

// changeEvent finds the event the address names, calls do with it and
// answers. version, unless it is "", is the one the user has seen.
func (h *handler) changeEvent(c *gin.Context, version, doing string,
	do func(context.Context, *Account, store.Calendar, store.CalendarEvent) error) {
	id, ok := pathID(c, "invalid event id")
	if !ok {
		return
	}
	e, cal, err := h.db.GetEvent(c.Request.Context(), id)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		h.internalError(c, "get event", err)
		return
	}
	a, mine := h.myAccount(c, cal.AccountID)
	if err != nil || !mine {
		h.calendarError(c, doing, caldav.ErrGone)
		return
	}
	if !canWrite(c, a, cal) {
		return
	}
	if version != "" && version != e.ETag {
		h.calendarError(c, doing, caldav.ErrChanged) // a sync was faster than the user
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), calendarTimeout)
	defer cancel()
	if err := do(ctx, a, cal, e); err != nil {
		h.calendarError(c, doing, err)
		return
	}
	h.log.Info(doing, "account", a.ID, "event", e.ID)
	c.Status(http.StatusNoContent)
}

// canWrite reports whether events in the calendar can be changed. If not,
// it has answered.
func canWrite(c *gin.Context, a *Account, cal store.Calendar) bool {
	if a.Calendar == nil || cal.ReadOnly {
		abortWithCode(c, http.StatusConflict, "calendar_read_only", "this calendar can only be read", nil)
		return false
	}
	return true
}

// calendarError answers for a change of an event that was not made.
func (h *handler) calendarError(c *gin.Context, doing string, err error) {
	var refused *caldav.StatusError
	switch {
	case errors.Is(err, caldav.ErrGone), errors.Is(err, calendar.ErrOccurrence):
		abortWithCode(c, http.StatusNotFound, "event_not_found", "event not found", nil)
	case errors.Is(err, caldav.ErrChanged):
		abortWithCode(c, http.StatusConflict, "event_changed", "the event was changed elsewhere in the meantime", nil)
	case errors.Is(err, calendar.ErrRepeats):
		abortWithCode(c, http.StatusConflict, "event_repeats", err.Error(), nil)
	case errors.Is(err, calendar.ErrRule):
		abortWithCode(c, http.StatusConflict, "event_rule", err.Error(), nil)
	case errors.Is(err, calendar.ErrNever):
		abortWithCode(c, http.StatusBadRequest, "event_never", err.Error(), nil)
	case errors.Is(err, calendar.ErrGuests):
		abortWithCode(c, http.StatusConflict, "event_guests", err.Error(), nil)
	case errors.Is(err, calendar.ErrNotInvited):
		abortWithCode(c, http.StatusConflict, "not_invited", err.Error(), nil)
	case errors.Is(err, calendar.ErrNotEditable):
		abortWithCode(c, http.StatusConflict, "event_not_editable", err.Error(), nil)
	case errors.As(err, &refused), errors.Is(err, caldav.ErrRefused):
		h.log.Warn(doing, "err", err)
		abortWithCode(c, http.StatusBadGateway, "calendar_refused", "the calendar server refused the change", nil)
	default:
		h.log.Warn(doing, "err", err)
		abortWithCode(c, http.StatusBadGateway, "calendar_no_answer", "no answer from the calendar server; the change may or may not have been made", nil)
	}
}

// myAccountIDs returns the ids of myAccounts.
func (h *handler) myAccountIDs(c *gin.Context) []int64 {
	mine := h.myAccounts(c)
	ids := make([]int64, len(mine))
	for i, a := range mine {
		ids[i] = a.ID
	}
	return ids
}
