package api

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/vedranw/homemail/internal/caldav"
	"github.com/vedranw/homemail/internal/calendar"
	"github.com/vedranw/homemail/internal/compose"
	"github.com/vedranw/homemail/internal/mail"
	"github.com/vedranw/homemail/internal/store"
)

// personDTO is someone an event names.
type personDTO struct {
	Name  string `json:"name"`
	Email string `json:"email"`
	// What a guest answered: needs-action, accepted, tentative, declined or
	// delegated; absent for the organizer and for a room.
	Answer string `json:"answer,omitempty"`
}

func toPersonDTO(p *calendar.Person) *personDTO {
	if p == nil {
		return nil
	}
	return &personDTO{Name: p.Name, Email: p.Email, Answer: string(p.Answer)}
}

func toPeopleDTO(list []calendar.Person) []personDTO {
	out := make([]personDTO, len(list))
	for i := range list {
		out[i] = *toPersonDTO(&list[i])
	}
	return out
}

// self is the user as events name them: by the account's address.
func self(a *Account) calendar.Person {
	return calendar.Person{Email: strings.ToLower(a.Self.Email)}
}

// roleOf says who the user is at an event: its organizer, a guest, or ""
// for neither, and what they answered, if they are asked.
func roleOf(organizer *calendar.Person, guests []calendar.Person, me calendar.Person) (role string, answer calendar.Answer) {
	for _, g := range guests {
		if calendar.SameAddress(g.Email, me.Email) {
			role, answer = "guest", g.Answer
		}
	}
	if organizer != nil && calendar.SameAddress(organizer.Email, me.Email) {
		role = "organizer"
	}
	return role, answer
}

// invitationDTO is the event a message brings.
type invitationDTO struct {
	// request (an invitation, or a change of one), cancel, reply (a
	// guest's answer), publish (only an event), or another iTIP method, in
	// lower case; "" if it does not say.
	Method      string       `json:"method"`
	Title       string       `json:"title"`
	Location    string       `json:"location"`
	Description string       `json:"description"`
	Start       string       `json:"start"` // as in GET /api/calendar/events
	End         string       `json:"end"`
	AllDay      bool         `json:"all_day"`
	Repeats     bool         `json:"repeats"`
	Repeat      *repeatDTO   `json:"repeat"`
	Cancelled   bool         `json:"cancelled"`
	Organizer   *personDTO   `json:"organizer"`
	Guests      []personDTO  `json:"guests"`
	Role        string       `json:"role"`   // the user's: organizer, guest or ""
	Answer      string       `json:"answer"` // the user's, if a guest; from the calendar if it is there
	Event       *eventRefDTO `json:"event"`  // the same event in the user's calendar, or null
	// Newer says that the calendar has a later version of the event than
	// this message: it was changed since.
	Newer bool `json:"newer"`
}

// eventRefDTO names an event in GET /api/calendar/events.
type eventRefDTO struct {
	ID       int64  `json:"id"`
	Calendar int64  `json:"calendar"`
	Version  string `json:"version"`
}

// isCalendarPart says whether an attachment is an event (iCalendar).
func isCalendarPart(a mail.Attachment) bool {
	ct := strings.ToLower(a.ContentType)
	return a.OnServer == nil && (ct == "text/calendar" || ct == "application/ics")
}

// invitationOf reads the event a message brings. ok is false if it brings
// none this can read.
func (h *handler) invitationOf(ctx context.Context, msg *store.StoredMessage) (inv calendar.Invitation, data []byte, ok bool, err error) {
	at := -1
	for i, a := range msg.Attachments {
		if isCalendarPart(a) {
			at = i
			break
		}
	}
	if at < 0 {
		return calendar.Invitation{}, nil, false, nil
	}
	raw, err := h.db.GetRaw(ctx, msg.ID)
	if err != nil {
		return calendar.Invitation{}, nil, false, err
	}
	_, data, err = mail.AttachmentContent(bytes.NewReader(raw), at)
	if err != nil {
		h.log.Warn("read the event in a message", "message", msg.ID, "err", err)
		return calendar.Invitation{}, nil, false, nil
	}
	inv, err = calendar.ReadInvitation(data)
	if err != nil {
		h.log.Warn("read the event in a message", "message", msg.ID, "err", err)
		return calendar.Invitation{}, nil, false, nil
	}
	return inv, data, true, nil
}

// copyOf finds the event with this UID in the account's calendars, or
// returns false.
func (h *handler) copyOf(ctx context.Context, a *Account, uid string) (store.CalendarEvent, store.Calendar, bool, error) {
	list, err := h.db.EventsWithUID(ctx, a.ID, uid)
	if err != nil {
		return store.CalendarEvent{}, store.Calendar{}, false, err
	}
	for _, e := range list {
		if got, _ := calendar.UIDOf(e.ICS); got != uid {
			continue
		}
		cal, err := h.db.GetCalendar(ctx, e.CalendarID)
		if err != nil {
			return store.CalendarEvent{}, store.Calendar{}, false, err
		}
		return e, cal, true, nil
	}
	return store.CalendarEvent{}, store.Calendar{}, false, nil
}

// invitationInfo is what GET /api/messages/:id says of the event in the
// message, or nil.
func (h *handler) invitationInfo(ctx context.Context, msg *store.StoredMessage, a *Account) (*invitationDTO, error) {
	inv, _, ok, err := h.invitationOf(ctx, msg)
	if err != nil || !ok {
		return nil, err
	}
	layout := time.RFC3339
	if inv.AllDay {
		layout = time.DateOnly
	}
	dto := &invitationDTO{
		Method: strings.ToLower(inv.Method),
		Title:  inv.Title, Location: inv.Location, Description: inv.Description,
		Start: inv.Start.Format(layout), End: inv.End.Format(layout), AllDay: inv.AllDay,
		Repeats: inv.Repeats, Repeat: toRepeatDTO(inv.Repeat), Cancelled: inv.Cancelled,
		Organizer: toPersonDTO(inv.Organizer), Guests: toPeopleDTO(inv.Guests),
	}
	me := self(a)
	role, answer := roleOf(inv.Organizer, inv.Guests, me)
	dto.Role, dto.Answer = role, string(answer)
	e, cal, found, err := h.copyOf(ctx, a, inv.UID)
	if err != nil || !found {
		return dto, err
	}
	dto.Event = &eventRefDTO{ID: e.ID, Calendar: cal.ID, Version: e.ETag}
	if copied, err := calendar.ReadInvitation(e.ICS); err == nil {
		dto.Newer = copied.Sequence > inv.Sequence
		if g := copied.Guest(me.Email); g != nil && role == "guest" {
			dto.Answer = string(g.Answer) // what the calendar has is what counts
		}
	}
	return dto, nil
}

// answerRequest is the body of POST /api/messages/:id/invitation and of
// POST /api/calendar/events/:id/answer.
type answerRequest struct {
	Answer  string `json:"answer"`  // accepted, tentative or declined
	Version string `json:"version"` // of the event, as GET gave it; only for the calendar's
}

func (r answerRequest) answer(c *gin.Context) (calendar.Answer, bool) {
	a := calendar.Answer(r.Answer)
	if !calendar.CanAnswer(a) {
		abortWithError(c, http.StatusBadRequest, "answer must be accepted, tentative or declined")
		return "", false
	}
	return a, true
}

// answerInvitation answers POST /api/messages/:id/invitation: the user's
// answer to the invitation in the message. If the event is in one of the
// account's calendars, the answer goes there, and the calendar server tells
// the organizer; else, or if the server will not take it, it goes to the
// organizer by mail. The answer says which: {"sent": "calendar"} or
// {"sent": "mail"}.
func (h *handler) answerInvitation(c *gin.Context) {
	var req answerRequest
	if !bindJSONUpTo(c, &req, 1<<10) {
		return
	}
	answer, ok := req.answer(c)
	if !ok {
		return
	}
	msg, a, _, ok := h.loadMessageIn(c)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), calendarTimeout)
	defer cancel()
	inv, data, found, err := h.invitationOf(ctx, msg)
	if err != nil {
		h.internalError(c, "read invitation", err)
		return
	}
	if !found || (inv.Method != "REQUEST" && inv.Method != "") || inv.Cancelled {
		abortWithCode(c, http.StatusConflict, "no_invitation", "the message brings no invitation to answer", nil)
		return
	}
	me := self(a)
	if inv.Guest(me.Email) == nil {
		abortWithCode(c, http.StatusConflict, "not_invited", calendar.ErrNotInvited.Error(), nil)
		return
	}
	e, cal, inCalendar, err := h.copyOf(ctx, a, inv.UID)
	if err != nil {
		h.internalError(c, "find the invitation's event", err)
		return
	}
	if inCalendar && a.Calendar != nil && !cal.ReadOnly {
		err := a.Calendar.Answer(ctx, cal, e, answer)
		if errors.Is(err, caldav.ErrChanged) {
			// The copy was older than the server's, and is new now.
			if e, cal, inCalendar, err = h.copyOf(ctx, a, inv.UID); err == nil && inCalendar {
				err = a.Calendar.Answer(ctx, cal, e, answer)
			}
		}
		switch {
		case err == nil:
			h.log.Info("answered an invitation", "account", a.ID, "event", e.ID, "by", "calendar")
			c.JSON(http.StatusOK, gin.H{"sent": "calendar"})
			return
		case !refusedByServer(err):
			h.calendarError(c, "answer invitation", err)
			return
		}
		h.log.Warn("the calendar server did not take an answer; it goes by mail", "account", a.ID, "err", err)
	}
	h.mailAnswer(c, a, data, answer, inv, msg.MessageID)
}

// refusedByServer says whether the calendar server said no to the change
// itself: Google may let only the organizer change an event. Not a refused
// login, which the user is to see, nor another version, nor no answer.
func refusedByServer(err error) bool {
	var status *caldav.StatusError
	return errors.As(err, &status)
}

// mailAnswer sends the answer to the organizer and answers the request.
func (h *handler) mailAnswer(c *gin.Context, a *Account, event []byte, answer calendar.Answer, inv calendar.Invitation, inReplyTo string) {
	if inv.Organizer == nil {
		abortWithCode(c, http.StatusConflict, "no_organizer", "the invitation does not say who sent it", nil)
		return
	}
	me := self(a)
	from := a.Self
	if g := inv.Guest(me.Email); from.Name == "" && g != nil && !strings.EqualFold(g.Name, g.Email) {
		from.Name = g.Name // as the organizer knows the user; Google writes the address if it knows no name
	}
	now := time.Now()
	reply, err := calendar.ReplyTo(event, me, answer, now)
	var raw []byte
	if err == nil {
		raw, err = compose.BuildAnswer(compose.AnswerDraft{
			From:      from,
			To:        mail.Address{Name: inv.Organizer.Name, Email: inv.Organizer.Email},
			Answer:    string(answer),
			Title:     inv.Title,
			Calendar:  reply,
			InReplyTo: inReplyTo,
		}, now)
	}
	if err != nil {
		h.internalError(c, "write the answer to an invitation", err)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), actionTimeout)
	defer cancel()
	if err := a.Mailer.Send(ctx, a.Self.Email, []string{inv.Organizer.Email}, raw); err != nil {
		h.log.Error("send the answer to an invitation", "err", err)
		abortWithCode(c, http.StatusBadGateway, "not_taken_by_server", "the mail server did not take the message", nil)
		return
	}
	h.log.Info("answered an invitation", "account", a.ID, "by", "mail")
	c.JSON(http.StatusOK, gin.H{"sent": "mail"})
}

// answerEvent answers POST /api/calendar/events/:id/answer: the user's
// answer to an invitation in their calendar, as POST
// /api/messages/:id/invitation does.
func (h *handler) answerEvent(c *gin.Context) {
	var req answerRequest
	if !bindJSONUpTo(c, &req, 1<<10) {
		return
	}
	answer, ok := req.answer(c)
	if !ok {
		return
	}
	id, ok := pathID(c, "invalid event id")
	if !ok {
		return
	}
	ctx := c.Request.Context()
	e, cal, err := h.db.GetEvent(ctx, id)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		h.internalError(c, "get event", err)
		return
	}
	a, mine := h.myAccount(c, cal.AccountID)
	if err != nil || !mine {
		h.calendarError(c, "answer invitation", caldav.ErrGone)
		return
	}
	if !canWrite(c, a, cal) {
		return
	}
	if req.Version != "" && req.Version != e.ETag {
		h.calendarError(c, "answer invitation", caldav.ErrChanged)
		return
	}
	writeCtx, cancel := context.WithTimeout(ctx, calendarTimeout)
	defer cancel()
	err = a.Calendar.Answer(writeCtx, cal, e, answer)
	switch {
	case err == nil:
		h.log.Info("answered an invitation", "account", a.ID, "event", e.ID, "by", "calendar")
		c.JSON(http.StatusOK, gin.H{"sent": "calendar"})
		return
	case !refusedByServer(err):
		h.calendarError(c, "answer invitation", err)
		return
	}
	h.log.Warn("the calendar server did not take an answer; it goes by mail", "account", a.ID, "err", err)
	inv, readErr := calendar.ReadInvitation(e.ICS)
	if readErr != nil {
		h.calendarError(c, "answer invitation", err)
		return
	}
	h.mailAnswer(c, a, e.ICS, answer, inv, "")
}
