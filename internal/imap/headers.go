package imap

import (
	"cmp"
	"context"
	"slices"
	"time"

	goimap "github.com/emersion/go-imap/v2"
)

// MessageHeader is a few fields of a message's header, together with what
// the server itself knows about the message. See Headers.
type MessageHeader struct {
	UID          uint32
	InternalDate time.Time // when the server received the message
	Flags        []string
	Header       []byte // the fields asked for, as raw header lines
}

// UIDsSince returns the UIDs of the messages in the selected mailbox that the
// server received on the day of since or later, ascending.
//
// IMAP searches by day, not by time, and the server decides in which time
// zone a day begins. The caller asks for a day early and checks the exact
// InternalDate itself.
func (c *Client) UIDsSince(ctx context.Context, since time.Time) ([]uint32, error) {
	stop := c.watch(ctx)
	defer stop()

	data, err := c.c.UIDSearch(&goimap.SearchCriteria{Since: since}, nil).Wait()
	if err != nil {
		return nil, c.fail(ctx, "imap search since", err)
	}
	found := data.AllUIDs()
	uids := make([]uint32, len(found))
	for i, uid := range found {
		uids[i] = uint32(uid)
	}
	slices.Sort(uids)
	return uids, nil
}

// Headers returns the named header fields of the messages with the given
// UIDs in the selected mailbox, with their flags and the time the server
// received them. Only those fields cross the network, a few hundred bytes
// per message, however large the message is. UIDs that no longer exist are
// left out. Messages are not marked as read.
func (c *Client) Headers(ctx context.Context, uids []uint32, fields []string) ([]MessageHeader, error) {
	if len(uids) == 0 {
		return nil, nil
	}
	stop := c.watch(ctx)
	defer stop()

	var set goimap.UIDSet
	for _, uid := range uids {
		set.AddNum(goimap.UID(uid))
	}
	// BODY.PEEK[HEADER.FIELDS (FROM LIST-ID ...)]
	section := &goimap.FetchItemBodySection{
		Specifier:    goimap.PartSpecifierHeader,
		HeaderFields: fields,
		Peek:         true,
	}
	opts := &goimap.FetchOptions{
		UID:          true,
		Flags:        true,
		InternalDate: true,
		BodySection:  []*goimap.FetchItemBodySection{section},
	}
	msgs, err := c.c.Fetch(set, opts).Collect()
	if err != nil {
		return nil, c.fail(ctx, "imap fetch headers", err)
	}

	out := make([]MessageHeader, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, MessageHeader{
			UID:          uint32(m.UID),
			InternalDate: m.InternalDate,
			Flags:        flagStrings(m.Flags),
			Header:       m.FindBodySection(section),
		})
	}
	slices.SortFunc(out, func(a, b MessageHeader) int { return cmp.Compare(a.UID, b.UID) })
	return out, nil
}

// Criteria is what to look for with Search: every part given must match.
// Text is matched in the whole message, header and body; From, To and
// Subject in those header fields. As IMAP does it: a part matches anywhere
// in the text, not only at the start of a word, and ignoring the case of
// ASCII letters, but not accents.
type Criteria struct {
	Text    []string
	From    []string
	To      []string // To or Cc
	Subject []string
	Not     []string // in no part of the message

	Unseen, Seen, Flagged bool

	SentSince, SentBefore time.Time // zero for no bound
}

// Search returns the UIDs of the messages of the selected mailbox that match
// c, ascending. The server does the searching, also among the messages that
// are not stored here.
func (c *Client) Search(ctx context.Context, cr Criteria) ([]uint32, error) {
	stop := c.watch(ctx)
	defer stop()

	q := &goimap.SearchCriteria{
		Text:       cr.Text,
		SentSince:  cr.SentSince,
		SentBefore: cr.SentBefore,
	}
	for _, v := range cr.From {
		q.Header = append(q.Header, goimap.SearchCriteriaHeaderField{Key: "From", Value: v})
	}
	for _, v := range cr.Subject {
		q.Header = append(q.Header, goimap.SearchCriteriaHeaderField{Key: "Subject", Value: v})
	}
	for _, v := range cr.To {
		// TO v OR CC v
		q.Or = append(q.Or, [2]goimap.SearchCriteria{
			{Header: []goimap.SearchCriteriaHeaderField{{Key: "To", Value: v}}},
			{Header: []goimap.SearchCriteriaHeaderField{{Key: "Cc", Value: v}}},
		})
	}
	for _, v := range cr.Not {
		q.Not = append(q.Not, goimap.SearchCriteria{Text: []string{v}})
	}
	if cr.Unseen {
		q.NotFlag = append(q.NotFlag, goimap.FlagSeen)
	}
	if cr.Seen {
		q.Flag = append(q.Flag, goimap.FlagSeen)
	}
	if cr.Flagged {
		q.Flag = append(q.Flag, goimap.FlagFlagged)
	}

	data, err := c.c.UIDSearch(q, nil).Wait()
	if err != nil {
		return nil, c.fail(ctx, "imap search", err)
	}
	found := data.AllUIDs()
	uids := make([]uint32, len(found))
	for i, uid := range found {
		uids[i] = uint32(uid)
	}
	slices.Sort(uids)
	return uids, nil
}

// FlagsOf returns the flags of the messages with the given UIDs in the
// selected mailbox, by UID. UIDs that no longer exist are left out.
func (c *Client) FlagsOf(ctx context.Context, uids []uint32) (map[uint32][]string, error) {
	flags := map[uint32][]string{}
	if len(uids) == 0 {
		return flags, nil
	}
	stop := c.watch(ctx)
	defer stop()

	var set goimap.UIDSet
	for _, uid := range uids {
		set.AddNum(goimap.UID(uid))
	}
	msgs, err := c.c.Fetch(set, &goimap.FetchOptions{UID: true, Flags: true}).Collect()
	if err != nil {
		return nil, c.fail(ctx, "imap fetch flags", err)
	}
	for _, m := range msgs {
		flags[uint32(m.UID)] = flagStrings(m.Flags)
	}
	return flags, nil
}
