package imap

import (
	"context"
	"errors"
	"fmt"
	"slices"
)

// FlagOp says what UpdateFlags does with the given flags.
type FlagOp int

const (
	AddFlags FlagOp = iota
	RemoveFlags
)

var (
	// ErrUIDValidityChanged means the server renumbered the mailbox since the
	// last sync, so a stored UID can no longer be trusted.
	ErrUIDValidityChanged = errors.New("the mailbox was renumbered on the server; run sync first")

	// ErrMessageGone means the message no longer exists in the mailbox.
	ErrMessageGone = errors.New("the message no longer exists on the server; run sync")
)

// UpdateFlags adds or removes flags on one message and returns the flags the
// server reports afterwards. uidValidity is the value stored at the last sync;
// if the server's differs, nothing is changed and ErrUIDValidityChanged is
// returned. Without this check a stale UID could change a different message.
func (c *Client) UpdateFlags(ctx context.Context, mailbox string, uidValidity, uid uint32, op FlagOp, flags ...string) ([]string, error) {
	got, err := c.UpdateFlagsOf(ctx, mailbox, uidValidity, []uint32{uid}, op, flags...)
	if err != nil {
		return nil, err
	}
	f, ok := got[uid]
	if !ok {
		return nil, fmt.Errorf("uid %d: %w", uid, ErrMessageGone)
	}
	return f, nil
}

// NormalizeFlags returns the flags sorted and without duplicates, so two lists
// with the same content compare equal whatever order the server used. \Recent
// is dropped: it describes the session, not the message.
func NormalizeFlags(flags []string) []string {
	out := make([]string, 0, len(flags))
	for _, f := range flags {
		if f != `\Recent` {
			out = append(out, f)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}
