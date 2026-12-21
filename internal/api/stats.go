package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/vedranw/homemail/internal/stats"
)

const (
	// defaultStatsDays is the period the start page shows first: a week.
	defaultStatsDays = 7
	// maxStatsDays bounds ?days=. Counting reads every header of the period
	// from the mail server once; a quarter of a year is plenty for a start page.
	maxStatsDays = 90
	// countTimeout bounds one count. A month on Gmail takes seconds; the
	// first count of a large mailbox, longer.
	countTimeout = 2 * time.Minute
)

// Stats counts the mail of the last days for the start page, see
// stats.Counter.
type Stats interface {
	Report(ctx context.Context, since time.Time, loc *time.Location) (stats.Report, error)
	Count(ctx context.Context, since time.Time) error
}

// The real type must satisfy the interface; this fails to compile if not.
var _ Stats = (*stats.Counter)(nil)

// statsPeriod reads the period from ?days= (default 7) and ?tz=, the time
// zone the browser is in, such as Europe/Zagreb (default UTC): days begin at
// midnight there. It returns when the period begins. On bad input it answers
// 400 itself and returns false.
func statsPeriod(c *gin.Context) (time.Time, *time.Location, bool) {
	days := defaultStatsDays
	if v := c.Query("days"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > maxStatsDays {
			abortWithError(c, http.StatusBadRequest, "days must be a number from 1 to "+strconv.Itoa(maxStatsDays))
			return time.Time{}, nil, false
		}
		days = n
	}
	loc, ok := timeZone(c)
	if !ok {
		return time.Time{}, nil, false
	}
	return stats.PeriodStart(time.Now(), days, loc), loc, true
}

// timeZone reads ?tz=, the time zone the browser is in (default UTC). For
// one that does not exist it answers 400 itself and returns false.
func timeZone(c *gin.Context) (*time.Location, bool) {
	return zoneNamed(c, c.DefaultQuery("tz", "UTC"))
}

// zoneNamed is timeZone for a name that came another way.
func zoneNamed(c *gin.Context, tz string) (*time.Location, bool) {
	// "Local" would be the server's own zone, under a name the database
	// does not know; the browser always sends a real name.
	loc, err := time.LoadLocation(tz)
	if err != nil || tz == "" || tz == "Local" {
		abortWithError(c, http.StatusBadRequest, "unknown time zone")
		return nil, false
	}
	return loc, true
}

// statsAccount returns the account named by ?account=, if it has a
// dashboard. On failure it has answered.
func (h *handler) statsAccount(c *gin.Context) (*Account, bool) {
	a, ok := h.queryAccount(c)
	if ok && a.Stats == nil {
		abortWithCode(c, http.StatusNotFound, "no_dashboard", "no dashboard for this account", nil)
		return nil, false
	}
	return a, ok
}

// getStats answers GET /api/stats?account=<id>: what arrived in the period,
// from what has been counted so far. It never waits for the mail server, so
// it is fast.
// "complete": false says the count does not reach back far enough yet;
// POST /api/stats/refresh then counts the rest.
func (h *handler) getStats(c *gin.Context) {
	a, ok := h.statsAccount(c)
	if !ok {
		return
	}
	since, loc, ok := statsPeriod(c)
	if !ok {
		return
	}
	r, err := a.Stats.Report(c.Request.Context(), since, loc)
	if err != nil {
		h.internalError(c, "stats report", err)
		return
	}
	c.JSON(http.StatusOK, toStatsDTO(r))
}

// refreshStats answers POST /api/stats/refresh: it asks the mail server
// about the period, the whole of it the first time and only what is new
// after that, and answers 204 when the counts are up to date. It is POST
// because it changes what is stored.
func (h *handler) refreshStats(c *gin.Context) {
	a, ok := h.statsAccount(c)
	if !ok {
		return
	}
	since, _, ok := statsPeriod(c)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), countTimeout)
	defer cancel()

	err := a.Stats.Count(ctx, since)
	switch {
	case errors.Is(err, stats.ErrNothingToCount):
		abortWithCode(c, http.StatusConflict, "nothing_to_count", stats.ErrNothingToCount.Error(), nil)
	case err != nil:
		h.log.Error("count mail", "since", since, "err", err)
		abortWithCode(c, http.StatusBadGateway, "count_failed", "could not count mail on the mail server", nil)
	default:
		c.Status(http.StatusNoContent)
	}
}
