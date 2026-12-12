package api

import (
	"encoding/base64"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/vedranw/homemail/internal/store"
)

var errInvalidCursor = errors.New("invalid cursor")

// encodeCursor turns a place in a message list into the string clients get
// as next_cursor and send back as ?cursor=. Clients must treat it as opaque:
// base64 makes it URL-safe and signals that the format is ours to change.
func encodeCursor(c store.Cursor) string {
	date := "" // a message without a date
	if !c.SentAt.IsZero() {
		date = c.SentAt.UTC().Format(time.RFC3339Nano)
	}
	return base64.RawURLEncoding.EncodeToString([]byte(date + "," + strconv.FormatInt(c.ID, 10)))
}

// decodeCursor reverses encodeCursor. The empty string is the start of the
// list. Anything else that encodeCursor could not have made is an error.
func decodeCursor(s string) (store.Cursor, error) {
	if s == "" {
		return store.Cursor{}, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return store.Cursor{}, errInvalidCursor
	}
	date, idText, ok := strings.Cut(string(raw), ",")
	if !ok {
		return store.Cursor{}, errInvalidCursor
	}
	id, err := strconv.ParseInt(idText, 10, 64)
	if err != nil || id < 1 {
		return store.Cursor{}, errInvalidCursor
	}

	c := store.Cursor{ID: id}
	if date != "" {
		if c.SentAt, err = time.Parse(time.RFC3339Nano, date); err != nil {
			return store.Cursor{}, errInvalidCursor
		}
	}
	return c, nil
}
