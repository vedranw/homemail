package imap

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"time"

	goimap "github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
)

// MailboxState is what the server reports about a mailbox when it is selected.
type MailboxState struct {
	// UIDValidity identifies the numbering of UIDs. If it changes, every UID
	// stored earlier is meaningless and the mailbox has to be downloaded again.
	UIDValidity uint32
	// UIDNext is the UID the next arriving message will get.
	UIDNext     uint32
	NumMessages uint32
}

// RawMessage is a message exactly as the server stores it, not yet parsed.
type RawMessage struct {
	UID   uint32
	Raw   []byte
	Flags []string  // such as \Seen and \Flagged
	Size  int64     // RFC822.SIZE on the server; Raw may be less, see wholeLimit
	Date  time.Time // INTERNALDATE: when it arrived on the server
}

// Select opens mailbox read-only and makes it the one UIDsAfter, LatestUIDs
// and Fetch work on. It must be called before them.
func (c *Client) Select(ctx context.Context, mailbox string) (MailboxState, error) {
	stop := c.watch(ctx)
	defer stop()

	sel, err := c.selectReadOnly(ctx, mailbox)
	if err != nil {
		return MailboxState{}, err
	}
	return MailboxState{
		UIDValidity: sel.UIDValidity,
		UIDNext:     uint32(sel.UIDNext),
		NumMessages: sel.NumMessages,
	}, nil
}

// UIDsAfter returns the UIDs of the selected mailbox that are greater than
// after, in ascending order.
func (c *Client) UIDsAfter(ctx context.Context, after uint32) ([]uint32, error) {
	if after == math.MaxUint32 {
		return nil, nil // no UID can be greater
	}

	var set goimap.UIDSet
	set.AddRange(goimap.UID(after)+1, 0) // "after+1:*"
	return c.fetchUIDs(ctx, set, after)
}

// LatestUIDs returns the UIDs of the n newest messages of the selected
// mailbox, in ascending order.
func (c *Client) LatestUIDs(ctx context.Context, n int) ([]uint32, error) {
	if n <= 0 {
		return nil, fmt.Errorf("imap latest uids: n must be positive, got %d", n)
	}
	if c.selected == "" {
		return nil, errors.New("imap latest uids: no mailbox selected")
	}
	total := c.selectedCount
	if total == 0 {
		return nil, nil
	}

	first := uint32(1)
	if total > uint32(n) {
		first = total - uint32(n) + 1
	}
	var set goimap.SeqSet
	set.AddRange(first, total)
	return c.fetchUIDs(ctx, set, 0)
}

// UIDsBefore returns the UIDs of up to n messages of the selected mailbox
// that are older than the one with UID before: the n with the highest UIDs
// below it, in ascending order. It is how older mail is fetched bit by bit.
//
// It asks for the sequence number of before (its position in the mailbox)
// and then for the n positions in front of it, so a mailbox with a hundred
// thousand messages costs no more than one with a hundred. If before no
// longer exists on the server, it asks by UID range instead.
func (c *Client) UIDsBefore(ctx context.Context, before uint32, n int) ([]uint32, error) {
	if n <= 0 || before <= 1 {
		return nil, nil
	}
	stop := c.watch(ctx)
	defer stop()

	msgs, err := c.c.Fetch(goimap.UIDSetNum(goimap.UID(before)), &goimap.FetchOptions{UID: true}).Collect()
	if err != nil {
		return nil, c.fail(ctx, "imap fetch uid", err)
	}
	var seq uint32
	for _, m := range msgs {
		if uint32(m.UID) == before {
			seq = m.SeqNum
		}
	}

	var uids []uint32
	switch {
	case seq == 1: // the oldest message there is
		return nil, nil
	case seq > 1:
		first := uint32(1)
		if seq-1 > uint32(n) {
			first = seq - uint32(n)
		}
		var set goimap.SeqSet
		set.AddRange(first, seq-1)
		uids, err = c.fetchUIDs(ctx, set, 0)
	default: // before was deleted meanwhile: every UID below it, keep the last n
		var set goimap.UIDSet
		set.AddRange(1, goimap.UID(before-1))
		uids, err = c.fetchUIDs(ctx, set, 0)
	}
	if err != nil {
		return nil, err
	}
	uids = slices.DeleteFunc(uids, func(uid uint32) bool { return uid >= before })
	if len(uids) > n {
		uids = uids[len(uids)-n:]
	}
	return uids, nil
}

// fetchUIDs asks the server for the UIDs of the messages in set and returns
// those greater than after, ascending.
func (c *Client) fetchUIDs(ctx context.Context, set goimap.NumSet, after uint32) ([]uint32, error) {
	stop := c.watch(ctx)
	defer stop()

	msgs, err := c.c.Fetch(set, &goimap.FetchOptions{UID: true}).Collect()
	if err != nil {
		return nil, c.fail(ctx, "imap fetch uids", err)
	}

	uids := make([]uint32, 0, len(msgs))
	for _, m := range msgs {
		// "n:*" always includes the newest message, even if its UID is below n.
		// Without this filter an up-to-date mailbox would look like it has news.
		if uid := uint32(m.UID); uid > after {
			uids = append(uids, uid)
		}
	}
	slices.Sort(uids)
	return uids, nil
}

// Flags returns the flags of every message in the selected mailbox with a
// UID of from or higher, by UID. No message content is transferred, but on
// a mailbox with tens of thousands of messages the answer is still large,
// so ask only for the range that is stored locally.
func (c *Client) Flags(ctx context.Context, from uint32) (map[uint32][]string, error) {
	stop := c.watch(ctx)
	defer stop()

	var set goimap.UIDSet
	set.AddRange(goimap.UID(max(from, 1)), 0) // "from:*"
	msgs, err := c.c.Fetch(set, &goimap.FetchOptions{UID: true, Flags: true}).Collect()
	if err != nil {
		return nil, c.fail(ctx, "imap fetch flags", err)
	}

	flags := make(map[uint32][]string, len(msgs))
	for _, m := range msgs {
		flags[uint32(m.UID)] = flagStrings(m.Flags)
	}
	return flags, nil
}

func flagStrings(flags []goimap.Flag) []string {
	out := make([]string, len(flags))
	for i, f := range flags {
		out[i] = string(f)
	}
	return out
}

// MailboxStatus is what STATUS tells of a mailbox, without selecting it:
// enough to see that nothing in it changed since the last look.
type MailboxStatus struct {
	UIDValidity uint32
	UIDNext     uint32 // the UID the next message will get: it grows when mail arrives
	Messages    uint32 // how many there are: it shrinks when mail is deleted
	// ModSeq is the mailbox's HIGHESTMODSEQ, which grows with every change
	// in it, a flag set or cleared included (CONDSTORE, RFC 7162); 0 when
	// the server does not keep one.
	ModSeq uint64
}

// Statuses asks for the status of each named mailbox, all at once: the
// commands go out together and the answers come back together, one round
// trip for them all. A mailbox the server refuses to describe (one deleted
// meanwhile) is left out of the answer; a failed connection is an error.
//
// STATUS must not be asked of the selected mailbox (RFC 9051), so whatever
// is selected is closed first: with UNSELECT, which expunges nothing.
func (c *Client) Statuses(ctx context.Context, names []string) (map[string]MailboxStatus, error) {
	stop := c.watch(ctx)
	defer stop()

	caps := c.c.Caps()
	if c.selected != "" || c.writable != "" || c.watching != "" {
		if !caps.Has(goimap.CapUnselect) {
			return nil, errors.New("imap status: a mailbox is selected and the server cannot unselect it")
		}
		if err := c.c.Unselect().Wait(); err != nil {
			return nil, c.fail(ctx, "imap unselect", err)
		}
		c.selected, c.selectedCount, c.writable, c.watching = "", 0, "", ""
	}

	opts := &goimap.StatusOptions{UIDValidity: true, UIDNext: true, NumMessages: true}
	opts.HighestModSeq = caps.Has(goimap.CapCondStore)
	cmds := make([]*imapclient.StatusCommand, len(names))
	for i, name := range names {
		cmds[i] = c.c.Status(name, opts)
	}
	out := make(map[string]MailboxStatus, len(names))
	var failed error
	for i, cmd := range cmds {
		data, err := cmd.Wait()
		var answer *goimap.Error
		switch {
		case errors.As(err, &answer):
			continue // a NO for this mailbox: it is just not described
		case err != nil:
			failed = c.fail(ctx, "imap status "+names[i], err)
			continue // the others still have to be read from the connection
		}
		st := MailboxStatus{UIDValidity: data.UIDValidity, UIDNext: uint32(data.UIDNext), ModSeq: data.HighestModSeq}
		if data.NumMessages != nil {
			st.Messages = *data.NumMessages
		}
		out[names[i]] = st
	}
	if failed != nil {
		return nil, failed
	}
	return out, nil
}
