package api

import (
	"encoding/base64"
	"testing"
	"time"

	"github.com/vedranw/homemail/internal/store"
)

func TestCursorRoundTrip(t *testing.T) {
	tests := []store.Cursor{
		{SentAt: time.Date(2026, 11, 5, 20, 30, 0, 0, time.UTC), ID: 42},
		// Postgres keeps microseconds; they must survive the round trip, or the
		// next page would start at the wrong message.
		{SentAt: time.Date(2026, 11, 5, 20, 30, 0, 123456000, time.UTC), ID: 7},
		{ID: 3}, // a message without a date
	}
	for _, want := range tests {
		got, err := decodeCursor(encodeCursor(want))
		if err != nil {
			t.Errorf("decodeCursor(encodeCursor(%+v)) error: %v", want, err)
			continue
		}
		if !got.SentAt.Equal(want.SentAt) || got.ID != want.ID {
			t.Errorf("round trip of %+v = %+v", want, got)
		}
	}
}

func TestCursorKeepsTheInstantFromOtherZones(t *testing.T) {
	local := time.Date(2026, 11, 5, 21, 30, 0, 0, time.FixedZone("CET", 3600))
	got, err := decodeCursor(encodeCursor(store.Cursor{SentAt: local, ID: 1}))
	if err != nil || !got.SentAt.Equal(local) {
		t.Errorf("round trip = %+v, %v, want the same instant as %v", got, err, local)
	}
}

func TestDecodeCursorEmptyIsStart(t *testing.T) {
	got, err := decodeCursor("")
	if err != nil || got != (store.Cursor{}) {
		t.Errorf("decodeCursor(\"\") = %+v, %v, want the zero cursor", got, err)
	}
}

func TestDecodeCursorRejectsGarbage(t *testing.T) {
	enc := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	tests := map[string]string{
		"not base64":   "%%%",
		"no comma":     enc("42"),
		"id missing":   enc("2026-11-05T20:30:00Z,"),
		"id not a num": enc("2026-11-05T20:30:00Z,abc"),
		"id zero":      enc(",0"),
		"id negative":  enc(",-5"),
		"bad date":     enc("yesterday,42"),
	}
	for name, s := range tests {
		if _, err := decodeCursor(s); err == nil {
			t.Errorf("%s: decodeCursor(%q) error = nil, want an error", name, s)
		}
	}
}
