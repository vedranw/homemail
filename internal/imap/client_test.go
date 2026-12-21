package imap

import (
	"bytes"
	"context"
	"errors"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	goimap "github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"

	"github.com/vedranw/homemail/internal/config"
)

// traffic records what the test server receives and sends.
type traffic struct {
	mu  sync.Mutex
	buf strings.Builder
}

func (t *traffic) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.buf.Write(p)
}

// String is everything recorded, for a failure message.
func (t *traffic) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.buf.String()
}

// count returns how often command was sent, e.g. "SELECT".
func (t *traffic) count(command string) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := 0
	for _, line := range strings.Split(t.buf.String(), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && strings.EqualFold(fields[1], command) {
			n++
		}
	}
	return n
}

type quietLogger struct{}

func (quietLogger) Printf(string, ...any) {}

// startServer runs an in-memory IMAP server with one message (UID 1) in
// INBOX and an Archive mailbox, and returns settings to reach it.
func startServer(t *testing.T) (config.IMAP, *traffic) {
	t.Helper()
	cfg, tr, _ := startServerUser(t)
	return cfg, tr
}

// startServerUser is startServer that also returns the server's user, so a
// test can deliver new mail with user.Append.
func startServerUser(t *testing.T) (config.IMAP, *traffic, *imapmemserver.User) {
	t.Helper()
	return startServerWith(t, func(s imapserver.Session) imapserver.Session { return s })
}

// startServerWith is startServerUser whose sessions go through wrap, so a
// test can make the server behave differently.
func startServerWith(t *testing.T, wrap func(imapserver.Session) imapserver.Session) (config.IMAP, *traffic, *imapmemserver.User) {
	t.Helper()
	user := imapmemserver.NewUser("jane", "secret")
	for _, name := range []string{"INBOX", "Archive"} {
		if err := user.Create(name, nil); err != nil {
			t.Fatal(err)
		}
	}
	msg := "From: bob@example.com\r\nSubject: Hi\r\n\r\nHello\r\n"
	if _, err := user.Append("INBOX", bytes.NewReader([]byte(msg)), &goimap.AppendOptions{}); err != nil {
		t.Fatal(err)
	}
	mem := imapmemserver.New()
	mem.AddUser(user)

	tr := &traffic{}
	srv := imapserver.New(&imapserver.Options{
		NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			return wrap(mem.NewSession()), nil, nil
		},
		Caps:         goimap.CapSet{goimap.CapIMAP4rev1: {}, goimap.CapIMAP4rev2: {}},
		InsecureAuth: true, // plain text login; this server only listens on 127.0.0.1
		DebugWriter:  tr,
		Logger:       quietLogger{},
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve(ln) //nolint:errcheck // ends with Close
	t.Cleanup(func() { srv.Close() })

	host, portText, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portText)
	return config.IMAP{Host: host, Port: port, Username: "jane", Password: "secret", TLS: false}, tr, user
}

// dialTest connects to the test server and returns the client and the
// mailbox's UIDVALIDITY.
func dialTest(t *testing.T, cfg config.IMAP) (*Client, uint32) {
	t.Helper()
	ctx := context.Background()
	c, err := Dial(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	st, err := c.Select(ctx, "INBOX")
	if err != nil {
		t.Fatal(err)
	}
	return c, st.UIDValidity
}

func TestSecondChangeNeedsNoSelect(t *testing.T) {
	cfg, tr := startServer(t)
	c, uidValidity := dialTest(t, cfg)
	ctx := context.Background()
	selectsBefore := tr.count("SELECT") + tr.count("EXAMINE")

	flags, err := c.UpdateFlags(ctx, "INBOX", uidValidity, 1, AddFlags, `\Flagged`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(flags, " "), `\Flagged`) {
		t.Errorf("flags after adding = %v, want \\Flagged", flags)
	}
	if _, err := c.UpdateFlags(ctx, "INBOX", uidValidity, 1, RemoveFlags, `\Flagged`); err != nil {
		t.Fatal(err)
	}
	if _, err := c.UpdateFlags(ctx, "INBOX", uidValidity, 1, AddFlags, `\Seen`); err != nil {
		t.Fatal(err)
	}

	// The read-only Select of dial does not count: changes need read-write.
	// Three changes, one SELECT.
	if got := tr.count("SELECT") + tr.count("EXAMINE") - selectsBefore; got != 1 {
		t.Errorf("SELECTs for three changes = %d, want 1", got)
	}
	if !c.Usable() {
		t.Error("Usable() = false after successful changes")
	}
}

func TestSelectForChangesAhead(t *testing.T) {
	cfg, tr := startServer(t)
	c, uidValidity := dialTest(t, cfg)
	ctx := context.Background()

	if err := c.SelectForChanges(ctx, "INBOX"); err != nil {
		t.Fatal(err)
	}
	before := tr.count("SELECT")
	if _, err := c.UpdateFlags(ctx, "INBOX", uidValidity, 1, AddFlags, `\Seen`); err != nil {
		t.Fatal(err)
	}
	if got := tr.count("SELECT") - before; got != 0 {
		t.Errorf("SELECTs for the first change after SelectForChanges = %d, want 0", got)
	}
}

func TestReadOnlySelectForgetsTheWritableOne(t *testing.T) {
	cfg, tr := startServer(t)
	c, uidValidity := dialTest(t, cfg)
	ctx := context.Background()

	if _, err := c.UpdateFlags(ctx, "INBOX", uidValidity, 1, AddFlags, `\Seen`); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Select(ctx, "INBOX"); err != nil { // read-only, as sync does
		t.Fatal(err)
	}
	before := tr.count("SELECT")
	if _, err := c.UpdateFlags(ctx, "INBOX", uidValidity, 1, RemoveFlags, `\Seen`); err != nil {
		t.Fatal(err)
	}
	if got := tr.count("SELECT") - before; got != 1 {
		t.Errorf("SELECTs after a read-only select = %d, want 1: the mailbox must be selected read-write again", got)
	}
}

func TestStaleUIDValidityIsCaughtWithoutSelect(t *testing.T) {
	cfg, _ := startServer(t)
	c, uidValidity := dialTest(t, cfg)
	ctx := context.Background()

	if _, err := c.UpdateFlags(ctx, "INBOX", uidValidity, 1, AddFlags, `\Seen`); err != nil {
		t.Fatal(err)
	}
	_, err := c.UpdateFlags(ctx, "INBOX", uidValidity+1, 1, AddFlags, `\Seen`)
	if !errors.Is(err, ErrUIDValidityChanged) {
		t.Errorf("error = %v, want ErrUIDValidityChanged", err)
	}
}

func TestServerRefusalKeepsTheConnection(t *testing.T) {
	cfg, _ := startServer(t)
	c, uidValidity := dialTest(t, cfg)

	// The server answers NO: there is no such mailbox. The connection itself
	// is fine and must stay in use.
	err := c.Move(context.Background(), "INBOX", uidValidity, 1, "Nowhere")
	if err == nil {
		t.Fatal("Move to a missing mailbox: error = nil")
	}
	if !c.Usable() {
		t.Error("Usable() = false after a plain NO from the server")
	}
	if err := c.Noop(context.Background()); err != nil {
		t.Errorf("Noop after the refusal: %v", err)
	}
}

func TestInterruptedOperationBreaksTheConnection(t *testing.T) {
	cfg, _ := startServer(t)
	c, uidValidity := dialTest(t, cfg)

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // the request was given up, e.g. the browser tab closed

	// Whether the command still got through is not certain (see watch), so
	// only the part that matters is checked: the connection is not reused.
	_, _ = c.UpdateFlags(ctx, "INBOX", uidValidity, 1, AddFlags, `\Seen`)
	if c.Usable() {
		t.Error("Usable() = true after an interrupted operation; a half-sent command may be pending")
	}
}

func TestNoop(t *testing.T) {
	cfg, tr := startServer(t)
	c, _ := dialTest(t, cfg)

	if err := c.Noop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if tr.count("NOOP") != 1 {
		t.Errorf("NOOPs sent = %d, want 1", tr.count("NOOP"))
	}
}

func TestMailboxRoleAndSelectable(t *testing.T) {
	tests := []struct {
		info       MailboxInfo
		role       string
		selectable bool
	}{
		{MailboxInfo{Name: "INBOX"}, "inbox", true},
		{MailboxInfo{Name: "inbox"}, "inbox", true},
		{MailboxInfo{Name: "[Gmail]/Spam", Attrs: []string{`\HasNoChildren`, `\Junk`}}, "junk", true},
		{MailboxInfo{Name: "[Gmail]/Trash", Attrs: []string{`\TRASH`}}, "trash", true}, // case-insensitive
		{MailboxInfo{Name: "[Gmail]/Important", Attrs: []string{`\Important`}}, "important", true},
		{MailboxInfo{Name: "[Gmail]", Attrs: []string{`\HasChildren`, `\Noselect`}}, "", false},
		{MailboxInfo{Name: "Travel"}, "", true},
	}
	for _, tt := range tests {
		if got := tt.info.Role(); got != tt.role {
			t.Errorf("%s: Role() = %q, want %q", tt.info.Name, got, tt.role)
		}
		if got := tt.info.Selectable(); got != tt.selectable {
			t.Errorf("%s: Selectable() = %t, want %t", tt.info.Name, got, tt.selectable)
		}
	}
}

func TestWrongPasswordIsARefusedLogin(t *testing.T) {
	cfg, _ := startServer(t)
	cfg.Password = "wrong"

	_, err := Dial(context.Background(), cfg)
	if !errors.Is(err, ErrLoginRefused) {
		t.Errorf("err = %v, want ErrLoginRefused", err)
	}
}

func TestDeleteForeverAndEmpty(t *testing.T) {
	cfg, _, user := startServerUser(t)
	for range 3 {
		if _, err := user.Append("Archive", bytes.NewReader([]byte("Subject: x\r\n\r\nx\r\n")), &goimap.AppendOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	c, uidValidity := dialTest(t, cfg) // INBOX holds UID 1
	ctx := context.Background()

	if err := c.DeleteForever(ctx, "INBOX", uidValidity, 1); err != nil {
		t.Fatal(err)
	}
	st, err := c.Select(ctx, "INBOX")
	if err != nil || st.NumMessages != 0 {
		t.Errorf("INBOX after deleting forever: %d messages, %v; want 0", st.NumMessages, err)
	}
	if err := c.DeleteForever(ctx, "INBOX", uidValidity, 1); !errors.Is(err, ErrMessageGone) {
		t.Errorf("deleting it again: err = %v, want ErrMessageGone", err)
	}
	if err := c.DeleteForever(ctx, "INBOX", uidValidity+1, 1); !errors.Is(err, ErrUIDValidityChanged) {
		t.Errorf("stale UIDVALIDITY: err = %v, want ErrUIDValidityChanged", err)
	}

	n, err := c.Empty(ctx, "Archive")
	if err != nil || n != 3 {
		t.Fatalf("Empty = %d, %v; want 3", n, err)
	}
	if st, _ := c.Select(ctx, "Archive"); st.NumMessages != 0 {
		t.Errorf("Archive after emptying: %d messages", st.NumMessages)
	}
	if n, err := c.Empty(ctx, "Archive"); err != nil || n != 0 {
		t.Errorf("emptying an empty mailbox = %d, %v", n, err)
	}
}

func TestCountsAreOfTheMailboxJustSelected(t *testing.T) {
	// go-imap's SELECT returns before its Mailbox() names the new mailbox.
	// Counting by Mailbox() right after one could use the mailbox before:
	// an empty INBOX, and Archive's newest messages would never be asked
	// for. Many rounds, as it shows only now and then.
	cfg, _, user := startServerUser(t)
	for range 3 {
		if _, err := user.Append("Archive", bytes.NewReader([]byte("Subject: x\r\n\r\nx\r\n")), &goimap.AppendOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	c, uidValidity := dialTest(t, cfg) // INBOX holds UID 1
	ctx := context.Background()
	if err := c.DeleteForever(ctx, "INBOX", uidValidity, 1); err != nil {
		t.Fatal(err)
	}

	for i := range 200 {
		if _, err := c.Select(ctx, "INBOX"); err != nil {
			t.Fatal(err)
		}
		if _, err := c.Select(ctx, "Archive"); err != nil {
			t.Fatal(err)
		}
		if uids, err := c.LatestUIDs(ctx, 2); err != nil || len(uids) != 2 {
			t.Fatalf("round %d: LatestUIDs(2) = %v, %v; want Archive's newest two", i, uids, err)
		}
	}
}

func TestStatuses(t *testing.T) {
	cfg, tr, user := startServerUser(t)
	for range 3 {
		if _, err := user.Append("Archive", bytes.NewReader([]byte("Subject: x\r\n\r\nx\r\n")), &goimap.AppendOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	c, uidValidity := dialTest(t, cfg) // INBOX is selected, holding UID 1
	ctx := context.Background()

	got, err := c.Statuses(ctx, []string{"INBOX", "Archive", "Gone"})
	if err != nil {
		t.Fatal(err)
	}
	inbox, archive := got["INBOX"], got["Archive"]
	if inbox.UIDValidity != uidValidity || inbox.UIDNext != 2 || inbox.Messages != 1 {
		t.Errorf("INBOX = %+v, want UIDVALIDITY %d, UIDNEXT 2, 1 message", inbox, uidValidity)
	}
	if archive.UIDNext != 4 || archive.Messages != 3 {
		t.Errorf("Archive = %+v, want UIDNEXT 4, 3 messages", archive)
	}
	if _, ok := got["Gone"]; ok || len(got) != 2 {
		t.Errorf("statuses = %+v, want INBOX and Archive only", got)
	}
	// INBOX was selected: it was closed first, and STATUS went out once per
	// mailbox. This server keeps no HIGHESTMODSEQ, so it was not asked for.
	if tr.count("UNSELECT") != 1 || tr.count("STATUS") < 3 || strings.Contains(tr.String(), "HIGHESTMODSEQ") {
		t.Errorf("traffic:\n%s", tr)
	}
	if inbox.ModSeq != 0 {
		t.Errorf("ModSeq = %d without CONDSTORE, want 0", inbox.ModSeq)
	}
	// The connection is still good for selecting.
	if _, err := c.Select(ctx, "Archive"); err != nil {
		t.Fatal(err)
	}
	if uids, err := c.LatestUIDs(ctx, 5); err != nil || len(uids) != 3 {
		t.Errorf("LatestUIDs after = %v, %v; want Archive's 3", uids, err)
	}
}

func TestCopy(t *testing.T) {
	cfg, _ := startServer(t)
	c, uidValidity := dialTest(t, cfg) // INBOX holds UID 1
	ctx := context.Background()

	destValidity, destUID, err := c.Copy(ctx, "INBOX", uidValidity, 1, "Archive")
	if err != nil {
		t.Fatal(err)
	}
	archive, err := c.Select(ctx, "Archive")
	if err != nil {
		t.Fatal(err)
	}
	if archive.NumMessages != 1 {
		t.Errorf("Archive after the copy: %d messages, want 1", archive.NumMessages)
	}
	// The test server speaks IMAP4rev2, which reports where the copy went.
	if destValidity != archive.UIDValidity || destUID != 1 {
		t.Errorf("Copy = (%d, %d), want (%d, 1)", destValidity, destUID, archive.UIDValidity)
	}
	if inbox, _ := c.Select(ctx, "INBOX"); inbox.NumMessages != 1 {
		t.Errorf("INBOX after the copy: %d messages, want the message still there", inbox.NumMessages)
	}

	if _, _, err := c.Copy(ctx, "INBOX", uidValidity, 99, "Archive"); !errors.Is(err, ErrMessageGone) {
		t.Errorf("copying a missing message: err = %v, want ErrMessageGone", err)
	}
	if _, _, err := c.Copy(ctx, "INBOX", uidValidity+1, 1, "Archive"); !errors.Is(err, ErrUIDValidityChanged) {
		t.Errorf("stale UIDVALIDITY: err = %v, want ErrUIDValidityChanged", err)
	}
	if _, _, err := c.Copy(ctx, "INBOX", uidValidity, 1, "Nowhere"); err == nil {
		t.Error("copying into a mailbox that does not exist: no error")
	}
}

func TestManyAtOnce(t *testing.T) {
	cfg, tr, user := startServerUser(t)
	for range 3 {
		if _, err := user.Append("INBOX", bytes.NewReader([]byte("Subject: x\r\n\r\nx\r\n")), &goimap.AppendOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	c, uidValidity := dialTest(t, cfg) // INBOX holds UIDs 1 to 4
	ctx := context.Background()

	stores := tr.count("STORE") + tr.count("UID")
	flags, err := c.UpdateFlagsOf(ctx, "INBOX", uidValidity, []uint32{1, 2, 3, 99}, AddFlags, `\Flagged`)
	if err != nil {
		t.Fatal(err)
	}
	if len(flags) != 3 {
		t.Errorf("flags for %d messages, want 3 (99 is not there): %v", len(flags), flags)
	}
	for uid, f := range flags {
		if !slices.Contains(f, `\Flagged`) {
			t.Errorf("uid %d flags %v, want \\Flagged", uid, f)
		}
	}
	// Starred already: the server may say nothing, the answer is still there.
	if again, err := c.UpdateFlagsOf(ctx, "INBOX", uidValidity, []uint32{1, 2}, AddFlags, `\Flagged`); err != nil || len(again) != 2 {
		t.Errorf("starring again = %v, %v; want both", again, err)
	}
	if n := tr.count("STORE") + tr.count("UID") - stores; n > 6 {
		t.Errorf("%d commands for two changes of several messages; want one each, with a fetch at most", n)
	}

	gone, err := c.MoveMessages(ctx, "INBOX", uidValidity, []uint32{1, 2, 99}, "Archive")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(gone, []uint32{99}) {
		t.Errorf("gone = %v, want [99]", gone)
	}
	if st, _ := c.Select(ctx, "Archive"); st.NumMessages != 2 {
		t.Errorf("Archive holds %d messages, want the 2 moved", st.NumMessages)
	}

	gone, err = c.DeleteForeverMessages(ctx, "INBOX", uidValidity, []uint32{3, 4, 1})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(gone, []uint32{1}) {
		t.Errorf("gone = %v, want [1], moved before", gone)
	}
	if st, _ := c.Select(ctx, "INBOX"); st.NumMessages != 0 {
		t.Errorf("INBOX holds %d messages, want none", st.NumMessages)
	}
	if _, err := c.MoveMessages(ctx, "INBOX", uidValidity+1, []uint32{1}, "Archive"); !errors.Is(err, ErrUIDValidityChanged) {
		t.Errorf("stale UIDVALIDITY: err = %v, want ErrUIDValidityChanged", err)
	}
}

func TestAppend(t *testing.T) {
	cfg, _ := startServer(t)
	c, _ := dialTest(t, cfg)
	ctx := context.Background()
	msg := []byte("From: jane@example.com\r\nSubject: Sent\r\n\r\nA copy.\r\n")
	when := time.Date(2026, 12, 20, 18, 30, 0, 0, time.UTC)

	if err := c.Append(ctx, "Archive", msg, []string{`\Seen`}, when); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Select(ctx, "Archive"); err != nil {
		t.Fatal(err)
	}
	got, err := c.Fetch(ctx, []uint32{1})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || string(got[0].Raw) != string(msg) || !slices.Contains(got[0].Flags, `\Seen`) || !got[0].Date.Equal(when) {
		t.Errorf("Archive holds %+v, want the message, read, of %v", got, when)
	}
	if err := c.Append(ctx, "Nowhere", msg, nil, when); err == nil {
		t.Error("appending to a mailbox that does not exist: no error")
	}
	if !c.Usable() {
		t.Error("the server's NO broke the connection")
	}
}
