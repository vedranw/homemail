package imap

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	goimap "github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/emersion/go-message/textproto"

	"github.com/vedranw/homemail/internal/mail"
)

// Most mail is small and is downloaded whole. A message larger than
// wholeLimit is downloaded in pieces instead: its header, its text and
// every part up to partLimit, but not the large attachments. Those stay on
// the server until someone opens them (ReadPart); a 17 MB video then no
// longer holds up the sync for half a minute.
const (
	wholeLimit = 512 << 10 // 512 KiB
	partLimit  = 128 << 10 // 128 KiB: logos, small pictures, calendar invites
)

// MessageInfo is what Describe learns about a message without downloading
// it: enough to recognise it (see store.CopyKey) and to know what of it to
// download.
type MessageInfo struct {
	UID       uint32
	Flags     []string  // such as \Seen and \Flagged
	Size      int64     // RFC822.SIZE: the whole message, in bytes
	Date      time.Time // INTERNALDATE: when it arrived on the server
	MessageID string    // its Message-ID, without < >; "" if it has none

	plan *piece // which parts to download; nil: the whole message
}

// Fetch downloads the messages with the given UIDs from the selected
// mailbox, ascending by UID, without their large attachments (see
// wholeLimit). UIDs that no longer exist are left out. Messages are not
// marked as read. It is Describe and FetchDescribed in one.
func (c *Client) Fetch(ctx context.Context, uids []uint32) ([]RawMessage, error) {
	infos, err := c.Describe(ctx, uids)
	if err != nil {
		return nil, err
	}
	return c.FetchDescribed(ctx, infos)
}

// Describe asks, in one command, what each message with the given UIDs is:
// its flags, size, arrival date and Message-ID, and its structure, the list
// of its parts with their types and sizes. That is a few hundred bytes a
// message and one round trip. It says which messages are stored here
// already, in another mailbox, and of the others which to download whole
// and which parts to leave on the server. UIDs that no longer exist are
// left out; the rest come ascending by UID.
func (c *Client) Describe(ctx context.Context, uids []uint32) ([]MessageInfo, error) {
	if len(uids) == 0 {
		return nil, nil
	}
	stop := c.watch(ctx)
	defer stop()

	var set goimap.UIDSet
	for _, uid := range uids {
		set.AddNum(goimap.UID(uid))
	}
	idHeader := &goimap.FetchItemBodySection{
		Specifier:    goimap.PartSpecifierHeader,
		HeaderFields: []string{"Message-ID"},
		Peek:         true,
	}
	opts := &goimap.FetchOptions{
		UID:           true,
		Flags:         true,
		RFC822Size:    true,
		InternalDate:  true,
		BodySection:   []*goimap.FetchItemBodySection{idHeader},
		BodyStructure: &goimap.FetchItemBodyStructure{Extended: true},
	}
	msgs, err := c.c.Fetch(set, opts).Collect()
	if err != nil && c.serverAnswer(err) {
		// The server could not describe them; some fail at unusual
		// structures. Without it, every message is downloaded whole.
		opts.BodyStructure = nil
		msgs, err = c.c.Fetch(set, opts).Collect()
	}
	if err != nil {
		return nil, c.fail(ctx, "imap describe messages", err)
	}

	out := make([]MessageInfo, 0, len(msgs))
	for _, m := range msgs {
		info := MessageInfo{
			UID:       uint32(m.UID),
			Flags:     flagStrings(m.Flags),
			Size:      m.RFC822Size,
			Date:      m.InternalDate,
			MessageID: mail.HeaderMessageID(m.FindBodySection(idHeader)),
		}
		if m.RFC822Size > wholeLimit && m.BodyStructure != nil {
			if root := planPiece(m.BodyStructure, nil); root.omitsSomething() {
				info.plan = root
			} // else every part is wanted anyway: whole
		}
		out = append(out, info)
	}
	slices.SortFunc(out, func(a, b MessageInfo) int {
		return cmp.Compare(a.UID, b.UID)
	})
	return out, nil
}

// FetchDescribed downloads the messages Describe described, ascending by
// UID, without their large attachments (see wholeLimit). Messages gone
// meanwhile are left out.
//
// Every download is sent at once: one command for all the whole messages,
// and one for the wanted parts of each large message. They travel down the
// connection one after another without waiting for each other's answers
// (pipelining), so ten large messages cost about one round trip, not ten.
func (c *Client) FetchDescribed(ctx context.Context, infos []MessageInfo) ([]RawMessage, error) {
	if len(infos) == 0 {
		return nil, nil
	}
	stop := c.watch(ctx)
	defer stop()

	byUID := make(map[uint32]MessageInfo, len(infos))
	var whole goimap.UIDSet
	var large []*inParts
	for _, info := range infos {
		byUID[info.UID] = info
		if info.plan == nil {
			whole.AddNum(goimap.UID(info.UID))
		} else {
			large = append(large, &inParts{uid: info.UID, root: info.plan})
		}
	}

	// PEEK leaves the \Seen flag alone; plain BODY[] would mark every
	// downloaded message as read.
	section := &goimap.FetchItemBodySection{Peek: true}
	var wholeCmd *imapclient.FetchCommand
	if len(whole) > 0 {
		wholeCmd = c.c.Fetch(whole, &goimap.FetchOptions{
			UID:         true,
			BodySection: []*goimap.FetchItemBodySection{section},
		})
	}
	for _, p := range large {
		p.cmd = c.c.Fetch(goimap.UIDSetNum(goimap.UID(p.uid)), &goimap.FetchOptions{
			UID:         true,
			BodySection: p.root.sections(nil),
		})
	}
	// The answers are read side by side. One connection carries them all,
	// and a message's bytes wait on it until they are read: reading one
	// command's answers to the end before the next could wait forever, if
	// the server sent the next one's in between.
	var wholeMsgs []*imapclient.FetchMessageBuffer
	var wholeErr error
	var wg sync.WaitGroup
	if wholeCmd != nil {
		wg.Go(func() { wholeMsgs, wholeErr = wholeCmd.Collect() })
	}
	for _, p := range large {
		wg.Go(func() { p.got, p.err = p.cmd.Collect() })
	}
	wg.Wait()

	if wholeErr != nil {
		return nil, c.fail(ctx, "imap fetch messages", wholeErr)
	}
	// The raw message, with what Describe learnt about it.
	described := func(uid uint32, raw []byte) RawMessage {
		info := byUID[uid]
		return RawMessage{UID: uid, Raw: raw, Flags: info.Flags, Size: info.Size, Date: info.Date}
	}
	out := make([]RawMessage, 0, len(infos))
	for _, m := range wholeMsgs {
		raw := m.FindBodySection(section)
		if raw == nil {
			return nil, fmt.Errorf("imap fetch uid %d: server sent no body", m.UID)
		}
		out = append(out, described(uint32(m.UID), raw))
	}
	for _, p := range large {
		raw, err := c.putTogether(ctx, p)
		if err != nil {
			return nil, err
		}
		if raw != nil { // nil: deleted in the meantime
			out = append(out, described(p.uid, raw))
		}
	}
	slices.SortFunc(out, func(a, b RawMessage) int {
		return cmp.Compare(a.UID, b.UID)
	})
	return out, nil
}

// inParts is a large message that FetchDescribed downloads without its
// large parts.
type inParts struct {
	uid  uint32
	root *piece // what to download, and how to put it back together
	cmd  *imapclient.FetchCommand
	got  []*imapclient.FetchMessageBuffer
	err  error
}

// putTogether makes a message out of the parts downloaded for p, a message
// with the same parts as the original, where each part left on the server
// is empty and marked with mail.OmittedHeader. If that cannot be done, the
// message is downloaded whole. nil if it is gone.
func (c *Client) putTogether(ctx context.Context, p *inParts) ([]byte, error) {
	if p.err != nil {
		if !c.serverAnswer(p.err) {
			return nil, c.fail(ctx, "imap fetch message parts", p.err)
		}
		return c.fetchWhole(ctx, p.uid)
	}
	if len(p.got) == 0 {
		return nil, nil
	}
	var raw bytes.Buffer
	if err := p.root.write(&raw, p.got[0]); err != nil {
		// Something the structure promised was not there; take it whole.
		return c.fetchWhole(ctx, p.uid)
	}
	return raw.Bytes(), nil
}

// serverAnswer reports whether err is the server's own NO or BAD answer,
// after which the connection is still fine.
func (c *Client) serverAnswer(err error) bool {
	var answer *goimap.Error
	return errors.As(err, &answer)
}

// fetchWhole downloads one complete message; nil if it is gone.
func (c *Client) fetchWhole(ctx context.Context, uid uint32) ([]byte, error) {
	section := &goimap.FetchItemBodySection{Peek: true}
	msgs, err := c.c.Fetch(goimap.UIDSetNum(goimap.UID(uid)), &goimap.FetchOptions{
		UID:         true,
		BodySection: []*goimap.FetchItemBodySection{section},
	}).Collect()
	if err != nil {
		return nil, c.fail(ctx, "imap fetch message", err)
	}
	if len(msgs) == 0 {
		return nil, nil
	}
	return msgs[0].FindBodySection(section), nil
}

// piece is one node of a message's MIME tree: what to fetch for it and how
// to write it back.
type piece struct {
	header   *goimap.FetchItemBodySection // its header: HEADER for the message, MIME for a part
	body     *goimap.FetchItemBodySection // its content; nil for a multipart or an omitted part
	omitted  string                       // the mail.OmittedHeader value of an omitted part
	children []*piece                     // the parts of a multipart
}

// planPiece decides, for the part bs at path (nil for the message itself),
// what to download.
func planPiece(bs goimap.BodyStructure, path []int) *piece {
	p := &piece{header: &goimap.FetchItemBodySection{Specifier: goimap.PartSpecifierMIME, Part: path, Peek: true}}
	if path == nil {
		p.header = &goimap.FetchItemBodySection{Specifier: goimap.PartSpecifierHeader, Peek: true}
	}

	switch bs := bs.(type) {
	case *goimap.BodyStructureMultiPart:
		for i, child := range bs.Children {
			p.children = append(p.children, planPiece(child, append(slices.Clone(path), i+1)))
		}
	case *goimap.BodyStructureSinglePart:
		// A message that is not multipart has a single part 1, its body.
		number := "1"
		if path != nil {
			number = partString(path)
		}
		switch {
		case wanted(bs) && path == nil:
			p.body = &goimap.FetchItemBodySection{Specifier: goimap.PartSpecifierText, Peek: true}
		case wanted(bs):
			p.body = &goimap.FetchItemBodySection{Part: path, Peek: true}
		default:
			p.omitted = mail.FormatOmitted(number, bs.Encoding, decodedSize(bs.Encoding, int64(bs.Size)))
		}
	}
	return p
}

// wanted reports whether a part is downloaded with the message: anything
// small, and the text of the message however long. A forwarded message
// (message/rfc822) is one part here, like an attachment.
func wanted(bs *goimap.BodyStructureSinglePart) bool {
	if bs.Size <= partLimit {
		return true
	}
	d := bs.Disposition()
	attachment := d != nil && strings.EqualFold(d.Value, "attachment")
	mt := bs.MediaType()
	return !attachment && (mt == "text/plain" || mt == "text/html")
}

// decodedSize estimates the size of the content once decoded. Base64 turns
// 3 bytes into 4 characters, in lines of 76 plus a line break.
func decodedSize(encoding string, size int64) int64 {
	if strings.EqualFold(encoding, "base64") {
		return size * 3 / 4 * 76 / 78
	}
	return size
}

func (p *piece) omitsSomething() bool {
	if p.omitted != "" {
		return true
	}
	return slices.ContainsFunc(p.children, (*piece).omitsSomething)
}

// sections lists every section to fetch for p and its parts.
func (p *piece) sections(list []*goimap.FetchItemBodySection) []*goimap.FetchItemBodySection {
	list = append(list, p.header)
	if p.body != nil {
		list = append(list, p.body)
	}
	for _, child := range p.children {
		list = child.sections(list)
	}
	return list
}

// write puts p back together from the fetched sections: its header, then
// its content, or for a multipart each part between boundary lines.
func (p *piece) write(w *bytes.Buffer, got *imapclient.FetchMessageBuffer) error {
	header := got.FindBodySection(p.header)
	if header == nil {
		return errors.New("header missing")
	}
	// A header ends with an empty line; the marker goes in just before it.
	if h := bytes.TrimRight(header, "\r\n"); len(h) > 0 {
		w.Write(h)
		w.WriteString("\r\n")
	}
	if p.omitted != "" {
		w.WriteString(mail.OmittedHeader + ": " + p.omitted + "\r\n")
	}
	w.WriteString("\r\n")

	if p.children == nil {
		if p.body != nil {
			body := got.FindBodySection(p.body)
			if body == nil {
				return errors.New("part missing")
			}
			w.Write(body)
		}
		return nil
	}

	boundary, err := boundaryOf(header)
	if err != nil {
		return err
	}
	for _, child := range p.children {
		w.WriteString("--" + boundary + "\r\n")
		if err := child.write(w, got); err != nil {
			return err
		}
		w.WriteString("\r\n") // the line break before a boundary belongs to it
	}
	w.WriteString("--" + boundary + "--\r\n")
	return nil
}

// boundaryOf reads the boundary of a multipart from its header.
func boundaryOf(header []byte) (string, error) {
	h, err := textproto.ReadHeader(bufio.NewReader(bytes.NewReader(append(bytes.TrimRight(header, "\r\n"), "\r\n\r\n"...))))
	if err != nil {
		return "", fmt.Errorf("read multipart header: %w", err)
	}
	_, params, err := mime.ParseMediaType(h.Get("Content-Type"))
	if err != nil || params["boundary"] == "" {
		return "", errors.New("multipart without boundary")
	}
	return params["boundary"], nil
}

// partString writes a part path the way IMAP does: [1 3] is "1.3".
func partString(path []int) string {
	s := make([]string, len(path))
	for i, n := range path {
		s[i] = strconv.Itoa(n)
	}
	return strings.Join(s, ".")
}

// parsePart is the opposite of partString.
func parsePart(s string) ([]int, error) {
	var path []int
	for _, field := range strings.Split(s, ".") {
		n, err := strconv.Atoi(field)
		if err != nil || n < 1 {
			return nil, fmt.Errorf("invalid part number %q", s)
		}
		path = append(path, n)
	}
	return path, nil
}

// ReadPart fetches one part of a message, numbered as IMAP does ("2",
// "1.3"), and hands its content to read as it arrives, still in its
// Content-Transfer-Encoding (mail.DecodeContent undoes that). read must
// consume it all; while it runs, the bytes are still coming from the
// server, so the first ones can be passed on before the last ones arrived.
//
// uidValidity is the value stored at the last sync; if the server's differs,
// ErrUIDValidityChanged is returned. ErrMessageGone means the message is not
// there any more.
func (c *Client) ReadPart(ctx context.Context, mailbox string, uidValidity, uid uint32, part string, read func(io.Reader) error) error {
	path, err := parsePart(part)
	if err != nil {
		return err
	}
	stop := c.watch(ctx)
	defer stop()

	// Read-write is fine: PEEK changes nothing. It saves a SELECT when the
	// next request is a change in the same mailbox.
	reused, err := c.selectWritable(ctx, mailbox, uidValidity)
	if err != nil {
		return err
	}
	found, err := c.readPart(ctx, uid, path, read)
	if err == nil && !found && reused {
		// Perhaps new mail this connection had not heard of: look again.
		// read has not been called yet.
		if err := c.selectAnew(ctx, mailbox, uidValidity); err != nil {
			return err
		}
		found, err = c.readPart(ctx, uid, path, read)
	}
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("uid %d: %w", uid, ErrMessageGone)
	}
	return nil
}

// readPart is ReadPart in the selected mailbox. found is false, and read
// not called, if the server knows no such message or part.
func (c *Client) readPart(ctx context.Context, uid uint32, path []int, read func(io.Reader) error) (found bool, err error) {
	section := &goimap.FetchItemBodySection{Part: path, Peek: true}
	cmd := c.c.Fetch(goimap.UIDSetNum(goimap.UID(uid)), &goimap.FetchOptions{
		UID:         true,
		BodySection: []*goimap.FetchItemBodySection{section},
	})
	for msg := cmd.Next(); msg != nil; msg = cmd.Next() {
		for item := msg.Next(); item != nil; item = msg.Next() {
			data, ok := item.(imapclient.FetchItemDataBodySection)
			if !ok || data.Literal == nil {
				continue
			}
			found = true
			err := read(data.Literal)
			if err == nil {
				_, err = io.Copy(io.Discard, data.Literal) // whatever read left
			}
			if err != nil {
				// The rest of the part is still on its way, and the
				// connection can carry nothing else until it has arrived.
				// Cut it off rather than wait; it is not used again.
				c.broken.Store(true)
				_ = c.conn.SetDeadline(time.Now())
				_ = cmd.Close()
				return found, fmt.Errorf("read part %s: %w", partString(path), err)
			}
		}
	}
	if err := cmd.Close(); err != nil {
		return found, c.fail(ctx, "imap fetch part", err)
	}
	return found, nil
}
