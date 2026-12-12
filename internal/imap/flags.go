package imap

import (
	"context"
	"errors"
	"slices"

	goimap "github.com/emersion/go-imap/v2"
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
	stop := c.watch(ctx)
	defer stop()

	if err := c.selectWritable(ctx, mailbox, uidValidity); err != nil {
		return nil, err
	}

	storeOp := goimap.StoreFlagsAdd
	if op == RemoveFlags {
		storeOp = goimap.StoreFlagsDel
	}
	list := make([]goimap.Flag, len(flags))
	for i, f := range flags {
		list[i] = goimap.Flag(f)
	}
	uidSet := goimap.UIDSetNum(goimap.UID(uid))

	// Not silent, so the server answers with the resulting flags.
	msgs, err := c.c.Store(uidSet, &goimap.StoreFlags{Op: storeOp, Flags: list}, nil).Collect()
	if err != nil {
		return nil, c.fail(ctx, "imap store flags", err)
	}
	for _, m := range msgs {
		if uint32(m.UID) == uid {
			return flagStrings(m.Flags), nil
		}
	}

	// Some servers send no update when nothing changed. Ask explicitly; if the
	// message is not there either, it is gone.
	return c.flagsOf(ctx, uid)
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
