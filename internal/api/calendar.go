package api

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/vedranw/homemail/internal/calendar"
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
	Tentative bool   `json:"tentative"`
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
			AllDay: o.AllDay, Repeats: o.Repeats, Tentative: o.Tentative,
		}
	}
	c.JSON(http.StatusOK, gin.H{"events": dtos})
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
