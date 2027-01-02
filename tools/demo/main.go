// Command demo fills a database with made-up mail, for the pictures in the
// README (docs/images): two accounts, a few dozen messages, three
// calendars, a month of counts for the start page, and the user jane, with the password
// demo-password, to log in with.
//
//	DATABASE_URL=postgres://.../homemail_demo go run ./tools/demo
//
// Every name and address is invented. The database's name must end in
// _demo, and it must have no user and no account yet, so that a real one
// is never touched. It uses the same secret key as the server (SECRET_KEY,
// or the key file), so that the server can open the accounts; they point
// at servers that do not exist, so run the server with SYNC_INTERVAL=0.
// How to take the pictures is in docs/development.md.
package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/vedranw/homemail/internal/auth"
	"github.com/vedranw/homemail/internal/config"
	"github.com/vedranw/homemail/internal/mail"
	"github.com/vedranw/homemail/internal/secret"
	"github.com/vedranw/homemail/internal/store"
)

// The login for the demo.
const (
	username = "jane"
	password = "demo-password"
)

func main() {
	if err := run(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, "demo:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if err := checkName(cfg.Database.URL); err != nil {
		return err
	}
	if _, err := store.Migrate(ctx, cfg.Database.URL); err != nil {
		return err
	}
	st, err := store.New(ctx, cfg.Database.URL)
	if err != nil {
		return err
	}
	defer st.Close()
	if err := checkEmpty(ctx, st); err != nil {
		return err
	}
	if _, err := cfg.EnsureSecretKey(); err != nil {
		return err
	}
	box, err := secret.New(cfg.SecretKey)
	if err != nil {
		return err
	}

	hash, err := auth.HashPassword(password)
	if err != nil {
		return err
	}
	if _, err := st.SetPassword(ctx, username, hash); err != nil {
		return err
	}
	user, err := st.GetUser(ctx, username)
	if err != nil {
		return err
	}
	d := demo{st: st, box: box, user: user.ID, now: time.Now()}
	if err := d.fill(ctx); err != nil {
		return err
	}
	fmt.Printf("Done. Log in as %s with the password %s.\n", username, password)
	return nil
}

// checkName refuses a database whose name does not end in _demo.
func checkName(databaseURL string) error {
	u, err := url.Parse(databaseURL)
	if err != nil || u.Scheme == "" {
		return errors.New("DATABASE_URL must be a URL such as postgres://user:password@localhost:5432/homemail_demo")
	}
	if name := strings.TrimPrefix(u.Path, "/"); !strings.HasSuffix(name, "_demo") {
		return fmt.Errorf("the database is %q; its name must end in _demo, so that a real one is never filled with made-up mail", name)
	}
	return nil
}

// checkEmpty refuses a database that has a user or an account already.
func checkEmpty(ctx context.Context, st *store.Store) error {
	accounts, err := st.ListAccounts(ctx)
	if err != nil {
		return err
	}
	users, err := st.CountUsers(ctx)
	if err != nil {
		return err
	}
	if len(accounts) > 0 || users > 0 {
		return errors.New("the database has users or accounts already; fill a new, empty one")
	}
	return nil
}

// demo is what fills the database.
type demo struct {
	st   *store.Store
	box  *secret.Box
	user int64 // whose the accounts are
	now  time.Time
}

// account adds an account whose servers do not exist.
func (d demo) account(ctx context.Context, email, name, host string) (int64, error) {
	return d.st.CreateAccount(ctx, store.Account{
		Email: email, Name: name, Username: email,
		IMAPHost: host, IMAPPort: 993, IMAPTLS: true,
		SMTPHost: host, SMTPPort: 465, SMTPSecurity: "tls",
		Password: d.box.Seal([]byte("not a real password"), email),
		UserID:   d.user,
	})
}

// mailbox adds a mailbox with its role ("" for a label) and its messages,
// newest first, and marks it synced.
func (d demo) mailbox(ctx context.Context, account int64, name, role string, msgs []message) (int64, error) {
	mb, err := d.st.UpsertMailbox(ctx, account, name)
	if err != nil {
		return 0, err
	}
	if role != "" {
		if err := d.st.SetMailboxRole(ctx, account, name, role); err != nil {
			return 0, err
		}
	}
	for i, m := range msgs {
		uid := uint32(len(msgs) - i) // the newest has the highest UID
		raw := m.raw(fmt.Sprintf("%d.%d", mb.ID, uid), d.now)
		parsed, err := mail.Parse(bytes.NewReader(raw))
		if err != nil {
			return 0, err
		}
		var flags []string
		if m.seen {
			flags = append(flags, `\Seen`)
		}
		if m.starred {
			flags = append(flags, `\Flagged`)
		}
		if _, err := d.st.SaveMessage(ctx, mb.ID, uid, raw, flags, parsed, store.ServerFacts{}); err != nil {
			return 0, err
		}
	}
	if err := d.st.UpdateMailboxState(ctx, mb.ID, 1, uint32(len(msgs))); err != nil {
		return 0, err
	}
	return mb.ID, d.st.SetHistoryComplete(ctx, mb.ID)
}

// message is a made-up mail.
type message struct {
	fromName, fromAddr, to, subject string
	ago                             time.Duration // how long before now it came
	body                            string
	files                           []file
	seen, starred                   bool
	invite                          *event // an invitation to it, in the mail
}

// file is an attachment: a name and that many zero bytes.
type file struct {
	name, contentType string
	size              int
}

// raw writes the message as a mail server would hand it out.
func (m message) raw(id string, now time.Time) []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "From: %s <%s>\r\nTo: %s\r\nSubject: %s\r\nDate: %s\r\nMessage-ID: <demo.%s@example.com>\r\nMIME-Version: 1.0\r\n",
		m.fromName, m.fromAddr, m.to, m.subject, now.Add(-m.ago).Format(time.RFC1123Z), id)
	body := strings.ReplaceAll(strings.TrimSpace(m.body), "\n", "\r\n") + "\r\n"
	if m.invite != nil {
		// As Google sends one: the text, and the event for calendars.
		b.WriteString("Content-Type: multipart/alternative; boundary=part\r\n\r\n")
		b.WriteString("--part\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n" + body)
		b.WriteString("--part\r\nContent-Type: text/calendar; charset=utf-8; method=REQUEST\r\n\r\n")
		b.Write(m.invite.ics(m.invite.uid, "REQUEST", now))
		b.WriteString("--part--\r\n")
		return b.Bytes()
	}
	if len(m.files) == 0 {
		b.WriteString("Content-Type: text/plain; charset=utf-8\r\n\r\n" + body)
		return b.Bytes()
	}
	b.WriteString("Content-Type: multipart/mixed; boundary=part\r\n\r\n")
	b.WriteString("--part\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n" + body)
	for _, f := range m.files {
		fmt.Fprintf(&b, "--part\r\nContent-Type: %s\r\nContent-Disposition: attachment; filename=%q\r\nContent-Transfer-Encoding: base64\r\n\r\n%s\r\n",
			f.contentType, f.name, base64.StdEncoding.EncodeToString(make([]byte, f.size)))
	}
	b.WriteString("--part--\r\n")
	return b.Bytes()
}
