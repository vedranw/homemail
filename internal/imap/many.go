package imap

import (
	"context"
	"fmt"
	"maps"
	"slices"

	goimap "github.com/emersion/go-imap/v2"
)

// The commands for several messages of one mailbox at once: one round trip
// to the server for all of them, where one command each would take one
// each, a few hundred milliseconds apiece with Gmail. As with the commands
// for one message, uidValidity is the value stored at the last sync; if the
// server's differs, nothing is changed and ErrUIDValidityChanged is
// returned.

// UpdateFlagsOf adds or removes flags on several messages of the mailbox
// and returns the flags the server reports afterwards for each. A UID
// missing from the answer is gone from the server.
func (c *Client) UpdateFlagsOf(ctx context.Context, mailbox string, uidValidity uint32, uids []uint32, op FlagOp, flags ...string) (map[uint32][]string, error) {
	stop := c.watch(ctx)
	defer stop()

	reused, err := c.selectWritable(ctx, mailbox, uidValidity)
	if err != nil {
		return nil, err
	}
	got, err := c.storeFlags(ctx, uids, op, flags)
	if err != nil {
		return nil, err
	}
	if missing := without(uids, got); reused && len(missing) > 0 {
		// Perhaps new mail this connection had not heard of, whose change
		// the server ignored: make it again.
		if err := c.selectAnew(ctx, mailbox, uidValidity); err != nil {
			return nil, err
		}
		more, err := c.storeFlags(ctx, missing, op, flags)
		if err != nil {
			return nil, err
		}
		maps.Copy(got, more)
	}
	// Some servers send no update for a message whose flags did not change.
	// Ask for those; what is not there either is gone.
	if silent := without(uids, got); len(silent) > 0 {
		rest, err := c.flagsOfMany(ctx, silent)
		if err != nil {
			return nil, err
		}
		maps.Copy(got, rest)
	}
	return got, nil
}

// storeFlags adds or removes flags on messages of the selected mailbox and
// returns the flags of those the server answers for, by UID.
func (c *Client) storeFlags(ctx context.Context, uids []uint32, op FlagOp, flags []string) (map[uint32][]string, error) {
	storeOp := goimap.StoreFlagsAdd
	if op == RemoveFlags {
		storeOp = goimap.StoreFlagsDel
	}
	list := make([]goimap.Flag, len(flags))
	for i, f := range flags {
		list[i] = goimap.Flag(f)
	}
	// Not silent, so the server answers with the resulting flags.
	msgs, err := c.c.Store(uidSetOf(uids), &goimap.StoreFlags{Op: storeOp, Flags: list}, nil).Collect()
	if err != nil {
		return nil, c.fail(ctx, "imap store flags", err)
	}
	got := map[uint32][]string{}
	for _, m := range msgs {
		if slices.Contains(uids, uint32(m.UID)) {
			got[uint32(m.UID)] = flagStrings(m.Flags)
		}
	}
	return got, nil
}

// without returns the uids that got has nothing for.
func without(uids []uint32, got map[uint32][]string) []uint32 {
	var missing []uint32
	for _, uid := range uids {
		if _, ok := got[uid]; !ok {
			missing = append(missing, uid)
		}
	}
	return missing
}

// MoveMessages moves several messages of the mailbox to dest and returns
// the UIDs that were not there any more; the others are moved.
func (c *Client) MoveMessages(ctx context.Context, mailbox string, uidValidity uint32, uids []uint32, dest string) (gone []uint32, err error) {
	stop := c.watch(ctx)
	defer stop()

	present, gone, err := c.presentOf(ctx, mailbox, uidValidity, uids)
	if err != nil || len(present) == 0 {
		return gone, err
	}
	if _, err := c.c.Move(uidSetOf(present), dest).Wait(); err != nil {
		return nil, c.fail(ctx, fmt.Sprintf("imap move %d messages to %q", len(present), dest), err)
	}
	return gone, nil
}

// DeleteForeverMessages deletes several messages of the mailbox for good,
// as DeleteForever does one, and returns the UIDs that were not there any
// more.
func (c *Client) DeleteForeverMessages(ctx context.Context, mailbox string, uidValidity uint32, uids []uint32) (gone []uint32, err error) {
	stop := c.watch(ctx)
	defer stop()

	// As in DeleteForever: without UIDPLUS, EXPUNGE would take along every
	// message marked \Deleted, also those another program marked.
	if !c.c.Caps().Has(goimap.CapUIDPlus) {
		return nil, fmt.Errorf("imap delete %d messages: the server cannot expunge single messages (no UIDPLUS)", len(uids))
	}
	present, gone, err := c.presentOf(ctx, mailbox, uidValidity, uids)
	if err != nil || len(present) == 0 {
		return gone, err
	}
	set := uidSetOf(present)
	deleted := &goimap.StoreFlags{Op: goimap.StoreFlagsAdd, Silent: true, Flags: []goimap.Flag{goimap.FlagDeleted}}
	if err := c.c.Store(set, deleted, nil).Close(); err != nil {
		return nil, c.fail(ctx, fmt.Sprintf("imap mark %d messages deleted", len(present)), err)
	}
	if _, err := c.c.UIDExpunge(set).Collect(); err != nil {
		return nil, c.fail(ctx, fmt.Sprintf("imap expunge %d messages", len(present)), err)
	}
	return gone, nil
}

// presentOf selects the mailbox read-write and splits uids into those
// still there and those gone, so that a command on them all changes only
// what exists and the caller can say which were gone.
func (c *Client) presentOf(ctx context.Context, mailbox string, uidValidity uint32, uids []uint32) (present, gone []uint32, err error) {
	reused, err := c.selectWritable(ctx, mailbox, uidValidity)
	if err != nil {
		return nil, nil, err
	}
	there, err := c.flagsOfMany(ctx, uids)
	if err != nil {
		return nil, nil, err
	}
	if reused && len(without(uids, there)) > 0 {
		// Perhaps new mail this connection had not heard of: look again.
		if err := c.selectAnew(ctx, mailbox, uidValidity); err != nil {
			return nil, nil, err
		}
		if there, err = c.flagsOfMany(ctx, uids); err != nil {
			return nil, nil, err
		}
	}
	for _, uid := range uids {
		if _, ok := there[uid]; ok {
			present = append(present, uid)
		} else {
			gone = append(gone, uid)
		}
	}
	return present, gone, nil
}

// flagsOfMany returns the flags of those messages of the selected mailbox
// that exist, by UID.
func (c *Client) flagsOfMany(ctx context.Context, uids []uint32) (map[uint32][]string, error) {
	msgs, err := c.c.Fetch(uidSetOf(uids), &goimap.FetchOptions{UID: true, Flags: true}).Collect()
	if err != nil {
		return nil, c.fail(ctx, "imap fetch flags", err)
	}
	got := make(map[uint32][]string, len(msgs))
	for _, m := range msgs {
		// "UID FETCH n:*" style quirks aside, a server may answer for a
		// message not asked about; only those asked for count.
		if slices.Contains(uids, uint32(m.UID)) {
			got[uint32(m.UID)] = flagStrings(m.Flags)
		}
	}
	return got, nil
}

func uidSetOf(uids []uint32) goimap.UIDSet {
	var set goimap.UIDSet
	for _, uid := range uids {
		set.AddNum(goimap.UID(uid))
	}
	return set
}
