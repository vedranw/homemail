package imap

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"math/rand/v2"
	"strconv"
	"strings"
	"testing"

	goimap "github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"

	"github.com/vedranw/homemail/internal/mail"
)

// randomBytes returns n bytes that do not compress, like a real video.
func randomBytes(n int) []byte {
	r := rand.New(rand.NewPCG(1, 2))
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(r.Uint32())
	}
	return b
}

// base64Lines encodes b the way mail does: lines of 76 characters.
func base64Lines(b []byte) string {
	s := base64.StdEncoding.EncodeToString(b)
	var out strings.Builder
	for len(s) > 76 {
		out.WriteString(s[:76] + "\r\n")
		s = s[76:]
	}
	out.WriteString(s + "\r\n")
	return out.String()
}

// largeMessage is a newsletter-like mail: text and HTML, a small inline logo
// and a large PDF.
func largeMessage(logo, pdf []byte) string {
	return "From: shop@example.com\r\n" +
		"Subject: Your invoice\r\n" +
		"Content-Type: multipart/mixed; boundary=outer\r\n" +
		"\r\n" +
		"This is a multi-part message.\r\n" +
		"--outer\r\n" +
		"Content-Type: multipart/alternative; boundary=\"inner\"\r\n" +
		"\r\n" +
		"--inner\r\n" +
		"Content-Type: text/plain; charset=utf-8\r\n" +
		"\r\n" +
		"Your invoice is attached.\r\n" +
		"--inner\r\n" +
		"Content-Type: text/html; charset=utf-8\r\n" +
		"\r\n" +
		"<p>Your invoice is attached. <img src=\"cid:logo\"></p>\r\n" +
		"--inner--\r\n" +
		"--outer\r\n" +
		"Content-Type: image/png\r\n" +
		"Content-Disposition: inline\r\n" +
		"Content-Id: <logo>\r\n" +
		"Content-Transfer-Encoding: base64\r\n" +
		"\r\n" +
		base64Lines(logo) +
		"--outer\r\n" +
		"Content-Type: application/pdf; name=\"invoice.pdf\"\r\n" +
		"Content-Disposition: attachment; filename=\"invoice.pdf\"\r\n" +
		"Content-Transfer-Encoding: base64\r\n" +
		"\r\n" +
		base64Lines(pdf) +
		"--outer--\r\n"
}

// appendMessage stores raw in INBOX and returns its UID.
func appendMessage(t *testing.T, user *imapmemserver.User, raw string) uint32 {
	t.Helper()
	data, err := user.Append("INBOX", bytes.NewReader([]byte(raw)), &goimap.AppendOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return uint32(data.UID)
}

func fetchOne(t *testing.T, c *Client, uid uint32) []byte {
	t.Helper()
	msgs, err := c.Fetch(context.Background(), []uint32{uid})
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 {
		t.Fatalf("Fetch returned %d messages, want 1", len(msgs))
	}
	return msgs[0].Raw
}

func TestLargeMessageLeavesLargeAttachmentOnServer(t *testing.T) {
	cfg, _, user := startServerUser(t)
	logo, pdf := randomBytes(2_000), randomBytes(700_000)
	original := largeMessage(logo, pdf)
	uid := appendMessage(t, user, original)
	c, _ := dialTest(t, cfg)

	raw := fetchOne(t, c, uid)
	if len(raw) > 50_000 {
		t.Errorf("downloaded %d bytes of a %d byte message; the PDF should have stayed on the server", len(raw), len(original))
	}

	want, _ := mail.Parse(strings.NewReader(original))
	got, err := mail.Parse(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("the message put back together does not parse: %v\n%s", err, raw)
	}
	if got.Subject != want.Subject || got.TextBody != want.TextBody || got.HTMLBody != want.HTMLBody {
		t.Errorf("text differs:\n got %q / %q / %q\nwant %q / %q / %q",
			got.Subject, got.TextBody, got.HTMLBody, want.Subject, want.TextBody, want.HTMLBody)
	}
	// The same attachments in the same order, so the numbers in the stored
	// list mean the same as in the original.
	if len(got.Attachments) != 2 {
		t.Fatalf("attachments = %+v, want the logo and the PDF", got.Attachments)
	}
	if a := got.Attachments[0]; a.ContentID != "logo" || a.OnServer != nil || a.Size != int64(len(logo)) {
		t.Errorf("logo = %+v; want it downloaded, %d bytes", a, len(logo))
	}
	b := got.Attachments[1]
	if b.Filename != "invoice.pdf" || b.OnServer == nil || b.OnServer.Part != "3" || b.OnServer.Encoding != "base64" {
		t.Fatalf("pdf = %+v (on server %+v); want it left on the server as part 3, base64", b, b.OnServer)
	}
	if b.Size < 650_000 || b.Size > 710_000 {
		t.Errorf("pdf size estimate = %d, want about %d", b.Size, len(pdf))
	}
}

func TestReadPartGivesTheContent(t *testing.T) {
	cfg, _, user := startServerUser(t)
	pdf := randomBytes(700_000)
	uid := appendMessage(t, user, largeMessage(randomBytes(2_000), pdf))
	c, uidValidity := dialTest(t, cfg)

	var got []byte
	err := c.ReadPart(context.Background(), "INBOX", uidValidity, uid, "3", func(r io.Reader) error {
		var err error
		got, err = io.ReadAll(mail.DecodeContent("base64", r))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, pdf) {
		t.Errorf("read %d bytes that differ from the %d of the PDF", len(got), len(pdf))
	}
	if !c.Usable() {
		t.Error("Usable() = false after a complete read")
	}
}

func TestReadPartErrors(t *testing.T) {
	cfg, _, user := startServerUser(t)
	uid := appendMessage(t, user, largeMessage(randomBytes(100), randomBytes(1_000)))
	c, uidValidity := dialTest(t, cfg)
	ctx := context.Background()
	readAll := func(r io.Reader) error { _, err := io.Copy(io.Discard, r); return err }

	if err := c.ReadPart(ctx, "INBOX", uidValidity, 999, "3", readAll); !errors.Is(err, ErrMessageGone) {
		t.Errorf("missing message: error = %v, want ErrMessageGone", err)
	}
	if err := c.ReadPart(ctx, "INBOX", uidValidity+1, uid, "3", readAll); !errors.Is(err, ErrUIDValidityChanged) {
		t.Errorf("renumbered mailbox: error = %v, want ErrUIDValidityChanged", err)
	}
	if err := c.ReadPart(ctx, "INBOX", uidValidity, uid, "../3", readAll); err == nil {
		t.Error("invalid part number: error = nil")
	}
	if !c.Usable() {
		t.Fatal("Usable() = false after errors the server answered")
	}

	// The browser went away halfway: the rest is not waited for, and the
	// connection, with the rest still on its way, is not used again.
	stopped := errors.New("client went away")
	err := c.ReadPart(ctx, "INBOX", uidValidity, uid, "3", func(r io.Reader) error {
		_, _ = r.Read(make([]byte, 10))
		return stopped
	})
	if !errors.Is(err, stopped) {
		t.Errorf("error = %v, want the reader's", err)
	}
	if c.Usable() {
		t.Error("Usable() = true after a read was given up halfway")
	}
}

func TestLargeSinglePartMessage(t *testing.T) {
	// The whole message is the attachment: no multipart, so its content is
	// part 1.
	cfg, _, user := startServerUser(t)
	video := randomBytes(600_000)
	uid := appendMessage(t, user, "From: a@example.com\r\n"+
		"Subject: Video\r\n"+
		"Content-Type: video/mp4\r\n"+
		"Content-Disposition: attachment; filename=clip.mp4\r\n"+
		"Content-Transfer-Encoding: base64\r\n"+
		"\r\n"+base64Lines(video))
	c, uidValidity := dialTest(t, cfg)

	got, err := mail.Parse(bytes.NewReader(fetchOne(t, c, uid)))
	if err != nil {
		t.Fatal(err)
	}
	if got.Subject != "Video" || len(got.Attachments) != 1 || got.Attachments[0].OnServer == nil || got.Attachments[0].OnServer.Part != "1" {
		t.Fatalf("parsed = %+v; want the video left on the server as part 1", got)
	}
	var content []byte
	err = c.ReadPart(context.Background(), "INBOX", uidValidity, uid, "1", func(r io.Reader) error {
		content, err = io.ReadAll(mail.DecodeContent("base64", r))
		return err
	})
	if err != nil || !bytes.Equal(content, video) {
		t.Errorf("ReadPart = %d bytes, %v; want the video", len(content), err)
	}
}

func TestLargeTextIsDownloaded(t *testing.T) {
	// A long mail without attachments has nothing to leave out: it comes
	// whole, exactly as it is.
	cfg, _, user := startServerUser(t)
	original := "From: a@example.com\r\nSubject: Long\r\nContent-Type: text/plain\r\n\r\n" +
		strings.Repeat("All work and no play makes Jack a dull boy.\r\n", 15_000)
	uid := appendMessage(t, user, original)
	c, _ := dialTest(t, cfg)

	if raw := fetchOne(t, c, uid); string(raw) != original {
		t.Errorf("got %d bytes, want the %d of the original unchanged", len(raw), len(original))
	}
}

func TestSmallMessagesComeWhole(t *testing.T) {
	cfg, _, user := startServerUser(t)
	original := largeMessage(randomBytes(100), randomBytes(10_000))
	uid := appendMessage(t, user, original)
	c, _ := dialTest(t, cfg)

	if raw := fetchOne(t, c, uid); string(raw) != original {
		t.Errorf("got %d bytes, want the %d of the original unchanged", len(raw), len(original))
	}
}

func TestBatchOfSmallAndLargeMessages(t *testing.T) {
	// Fetch asks for all of them at once: the whole small ones in one
	// command and each large one's parts in its own. Every answer must end
	// up with its own message, and in UID order.
	cfg, _, user := startServerUser(t)
	var uids []uint32
	var originals []string
	for i := range 6 {
		raw := "From: a@example.com\r\nSubject: Small " + strconv.Itoa(i) + "\r\n\r\nHello.\r\n"
		if i%2 == 1 {
			raw = strings.Replace(largeMessage(randomBytes(1_000), randomBytes(600_000+i)),
				"Subject: Your invoice\r\n", "Subject: Large "+strconv.Itoa(i)+"\r\n", 1)
		}
		uids = append(uids, appendMessage(t, user, raw))
		originals = append(originals, raw)
	}
	c, _ := dialTest(t, cfg)

	msgs, err := c.Fetch(context.Background(), uids)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != len(uids) {
		t.Fatalf("Fetch returned %d messages, want %d", len(msgs), len(uids))
	}
	for i, m := range msgs {
		if m.UID != uids[i] {
			t.Errorf("message %d has UID %d, want %d", i, m.UID, uids[i])
		}
		want, _ := mail.Parse(strings.NewReader(originals[i]))
		got, err := mail.Parse(bytes.NewReader(m.Raw))
		if err != nil || got.Subject != want.Subject {
			t.Errorf("message %d: subject %q (%v), want %q", i, got.Subject, err, want.Subject)
		}
		if i%2 == 0 && string(m.Raw) != originals[i] {
			t.Errorf("small message %d is not unchanged", i)
		}
		if i%2 == 1 && len(m.Raw) > 50_000 {
			t.Errorf("large message %d: downloaded %d bytes; its PDF should have stayed on the server", i, len(m.Raw))
		}
	}
}

func TestDescribe(t *testing.T) {
	cfg, _, user := startServerUser(t)
	raw := "From: a@example.com\r\nMessage-ID: <offer.42@shop.example>\r\nSubject: Offer\r\n\r\nHello.\r\n"
	withID := appendMessage(t, user, raw)
	withoutID := appendMessage(t, user, "From: a@example.com\r\nSubject: Plain\r\n\r\nHi.\r\n")
	c, _ := dialTest(t, cfg)

	infos, err := c.Describe(context.Background(), []uint32{withoutID, withID, 999})
	if err != nil {
		t.Fatal(err)
	}
	if len(infos) != 2 || infos[0].UID != withID || infos[1].UID != withoutID {
		t.Fatalf("Describe = %+v, want the two messages in UID order, without 999", infos)
	}
	if got := infos[0]; got.MessageID != "offer.42@shop.example" || got.Size != int64(len(raw)) || got.Date.IsZero() {
		t.Errorf("described %+v; want its Message-ID without < >, size %d and arrival date", got, len(raw))
	}
	if infos[1].MessageID != "" {
		t.Errorf("Message-ID of a message without one = %q", infos[1].MessageID)
	}

	msgs, err := c.FetchDescribed(context.Background(), infos[:1])
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 || string(msgs[0].Raw) != raw || msgs[0].Size != int64(len(raw)) || !msgs[0].Date.Equal(infos[0].Date) {
		t.Errorf("FetchDescribed = %+v; want the message with what Describe learnt", msgs)
	}
}
