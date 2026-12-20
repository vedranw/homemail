package main

import (
	"testing"
	"time"

	"github.com/vedranw/homemail/internal/calendar"
)

func TestFormatEventTime(t *testing.T) {
	at := func(day, hour, minute int) time.Time { return time.Date(2026, 12, day, hour, minute, 0, 0, time.UTC) }
	for _, tt := range []struct {
		o    calendar.Occurrence
		want string
	}{
		{calendar.Occurrence{Start: at(21, 9, 0), End: at(21, 10, 30)}, "2026-12-21  09:00-10:30"},
		{calendar.Occurrence{Start: at(21, 22, 0), End: at(22, 1, 0)}, "2026-12-21  22:00 to 2026-12-22 01:00"},
		{calendar.Occurrence{Start: at(24, 0, 0), End: at(25, 0, 0), AllDay: true}, "2026-12-24  all day    "},
		{calendar.Occurrence{Start: at(24, 0, 0), End: at(27, 0, 0), AllDay: true}, "2026-12-24 to 2026-12-26"},
	} {
		if got := formatEventTime(tt.o); got != tt.want {
			t.Errorf("formatEventTime = %q, want %q", got, tt.want)
		}
	}
	if got := eventLine(calendar.Occurrence{Title: "Tea\nand cake", Location: "Main Street 1,\n10000 Zagreb"}); got != "Tea and cake  @ Main Street 1, 10000 Zagreb" {
		t.Errorf("eventLine = %q", got)
	}
}
