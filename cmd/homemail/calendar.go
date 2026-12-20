package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"

	"github.com/vedranw/homemail/internal/accounts"
	"github.com/vedranw/homemail/internal/caldav"
	"github.com/vedranw/homemail/internal/calendar"
	"github.com/vedranw/homemail/internal/config"
	"github.com/vedranw/homemail/internal/store"
	"github.com/vedranw/homemail/internal/syncer"
)

const (
	defaultCalendarDays = 7
	maxCalendarDays     = 366
	// calendarTimeout bounds the server's sync of an account's calendars.
	// The first one of a calendar with thousands of events takes a minute.
	calendarTimeout = 5 * time.Minute
)

// calendars syncs the calendars of one account after its mail.
type calendars struct {
	account int64
	client  *caldav.Client
	st      *store.Store
	log     *slog.Logger
	// changed, if set, is told of a sync in the background that changed
	// something.
	changed func(calendar.Result)
	// lastErr is what went wrong the last time. A sync runs every few
	// minutes and after each new mail; the log says it once.
	lastErr string
}

// newCalendars returns nil for an account without calendars.
func newCalendars(acct accounts.Account, st *store.Store, log *slog.Logger) *calendars {
	server, ok := acct.CalendarServer()
	if !ok {
		return nil
	}
	client, err := caldav.New(server)
	if err != nil {
		log.Error("calendar server", "err", err)
		return nil
	}
	return &calendars{account: acct.ID, client: client, st: st, log: log}
}

// sync copies what changed on the server.
func (c *calendars) sync(ctx context.Context) (calendar.Result, error) {
	return calendar.Sync(ctx, c.client, c.st, c.account, c.log)
}

// syncInBackground is sync for the server, where nobody waits for the
// answer. The mail does not depend on it: an account whose provider refuses
// the calendar goes on as before. It is a syncer.RunFunc; the Runner calls
// it one at a time.
func (c *calendars) syncInBackground(ctx context.Context) (syncer.Result, error) {
	res, err := c.sync(ctx)
	if errors.Is(err, context.Canceled) {
		return syncer.Result{}, err // the server stops
	}
	if res.Saved+res.Removed > 0 {
		c.log.Info("calendar synced", "calendars", res.Calendars, "saved", res.Saved, "removed", res.Removed)
		if c.changed != nil {
			c.changed(res)
		}
	}
	problem := ""
	if err != nil {
		problem = err.Error()
	}
	if problem != "" && problem != c.lastErr {
		c.log.Warn("calendar sync failed", "err", err)
	}
	c.lastErr = problem
	return syncer.Result{New: res.Saved, Removed: res.Removed}, err
}

func parseCalendar(args []string) (command, error) {
	fs := flag.NewFlagSet("calendar", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	days := fs.Int("days", defaultCalendarDays, "")
	if err := fs.Parse(args); err != nil {
		return command{}, fmt.Errorf("calendar: %w\n%s", err, usage)
	}
	if fs.NArg() > 0 {
		return command{}, fmt.Errorf("calendar takes no arguments but --days <number>\n%s", usage)
	}
	if *days < 1 || *days > maxCalendarDays {
		return command{}, fmt.Errorf("calendar: --days must be from 1 to %d", maxCalendarDays)
	}
	run := func(ctx context.Context, cfg config.Config) error {
		return listEvents(ctx, cfg, *days)
	}
	return command{run: run, timeout: shortTimeout}, nil
}

// listEvents prints the events of every account from today on, from the
// local copy.
func listEvents(ctx context.Context, cfg config.Config, days int) error {
	st, err := openStore(ctx, cfg)
	if err != nil {
		return err
	}
	defer st.Close()

	accts, err := st.ListAccounts(ctx)
	if err != nil {
		return err
	}
	ids := make([]int64, len(accts))
	for i, a := range accts {
		ids[i] = a.ID
	}
	cals, err := st.ListCalendars(ctx, ids)
	if err != nil {
		return err
	}
	if len(cals) == 0 {
		return errors.New("no calendars yet; run: homemail sync (calendars come with Gmail accounts)")
	}
	names := make(map[int64]string, len(cals))
	for _, c := range cals {
		names[c.ID] = c.Name
	}

	y, m, d := time.Now().Date()
	from := time.Date(y, m, d, 0, 0, 0, 0, time.Local)
	to := from.AddDate(0, 0, days)
	stored, err := st.EventsBetween(ctx, ids, from, to)
	if err != nil {
		return err
	}
	list, skipped := calendar.List(stored, from, to, time.Local)
	if len(list) == 0 {
		fmt.Println("(no events)")
	}
	for _, o := range list {
		fmt.Printf("%s  %s  [%s]\n", formatEventTime(o), eventLine(o), names[o.CalendarID])
	}
	if skipped > 0 {
		fmt.Printf("(%d events could not be read)\n", skipped)
	}
	return nil
}

func eventLine(o calendar.Occurrence) string {
	title := strings.Join(strings.Fields(o.Title), " ")
	if title == "" {
		title = "(no title)"
	}
	if o.Location != "" {
		title += "  @ " + strings.Join(strings.Fields(o.Location), " ")
	}
	return title
}

// formatEventTime is when it takes place, always equally wide unless it ends
// on another day.
func formatEventTime(o calendar.Occurrence) string {
	const day = "2006-01-02"
	if o.AllDay {
		last := o.End.AddDate(0, 0, -1)
		if last.Format(day) != o.Start.Format(day) {
			return o.Start.Format(day) + " to " + last.Format(day)
		}
		return o.Start.Format(day) + "  all day    "
	}
	if o.End.Format(day) != o.Start.Format(day) {
		return o.Start.Format(day+"  15:04") + " to " + o.End.Format(day+" 15:04")
	}
	return o.Start.Format(day+"  15:04") + o.End.Format("-15:04")
}
