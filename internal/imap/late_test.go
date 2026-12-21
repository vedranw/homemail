package imap

import (
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	"testing"

	goimap "github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"
)

// lateSession behaves like Dovecot, where the in-memory server is kinder: a
// session does not know new mail until the server has told it (EXISTS, with
// the answer to a command), and until then ignores its UID without an error.
type lateSession struct {
	imapserver.SessionIMAP4rev2
	mailbox string
	known   goimap.UID // the newest message this session has been told of
}

func (s *lateSession) learn() error {
	st, err := s.Status(s.mailbox, &goimap.StatusOptions{UIDNext: true})
	if err == nil {
		s.known = st.UIDNext - 1
	}
	return err
}

func (s *lateSession) Select(name string, o *goimap.SelectOptions) (*goimap.SelectData, error) {
	data, err := s.SessionIMAP4rev2.Select(name, o)
	if err != nil {
		return nil, err
	}
	s.mailbox = name
	return data, s.learn()
}

// Poll runs at the end of every command: that is when the session is told.
func (s *lateSession) Poll(w *imapserver.UpdateWriter, allowExpunge bool) error {
	if err := s.SessionIMAP4rev2.Poll(w, allowExpunge); err != nil || s.mailbox == "" {
		return err
	}
	return s.learn()
}

func (s *lateSession) only(set goimap.NumSet) goimap.NumSet {
	uids, ok := set.(goimap.UIDSet)
	if !ok {
		return set
	}
	nums, _ := uids.Nums()
	return goimap.UIDSetNum(slices.DeleteFunc(nums, func(u goimap.UID) bool { return u > s.known })...)
}

func (s *lateSession) Fetch(w *imapserver.FetchWriter, set goimap.NumSet, o *goimap.FetchOptions) error {
	return s.SessionIMAP4rev2.Fetch(w, s.only(set), o)
}

func (s *lateSession) Store(w *imapserver.FetchWriter, set goimap.NumSet, f *goimap.StoreFlags, o *goimap.StoreOptions) error {
	return s.SessionIMAP4rev2.Store(w, s.only(set), f, o)
}

// lateServer starts such a server and returns a client that has had INBOX
// selected for changes since before message 2 arrived.
func lateServer(t *testing.T) (*Client, uint32, *imapmemserver.User) {
	t.Helper()
	cfg, _, user := startServerWith(t, func(s imapserver.Session) imapserver.Session {
		return &lateSession{SessionIMAP4rev2: s.(imapserver.SessionIMAP4rev2)}
	})
	c, uidValidity := dialTest(t, cfg)
	if err := c.SelectForChanges(context.Background(), "INBOX"); err != nil {
		t.Fatal(err)
	}
	msg := "From: bob@example.com\r\nSubject: News\r\nContent-Type: text/plain\r\n\r\nHello\r\n"
	if _, err := user.Append("INBOX", bytes.NewReader([]byte(msg)), &goimap.AppendOptions{}); err != nil {
		t.Fatal(err)
	}
	return c, uidValidity, user
}

func TestFirstChangeToMailThatJustArrived(t *testing.T) {
	ctx := context.Background()
	left := func(t *testing.T, user *imapmemserver.User, want uint32) {
		t.Helper()
		st, err := user.Status("INBOX", &goimap.StatusOptions{NumMessages: true})
		if err != nil {
			t.Fatal(err)
		}
		if *st.NumMessages != want {
			t.Errorf("INBOX has %d messages, want %d", *st.NumMessages, want)
		}
	}
	tests := map[string]func(t *testing.T, c *Client, v uint32, user *imapmemserver.User) error{
		"flag": func(t *testing.T, c *Client, v uint32, _ *imapmemserver.User) error {
			f, err := c.UpdateFlags(ctx, "INBOX", v, 2, AddFlags, `\Seen`)
			if !slices.Contains(f, `\Seen`) {
				t.Errorf("flags = %v, want \\Seen", f)
			}
			return err
		},
		"flags of an old and a new one": func(t *testing.T, c *Client, v uint32, _ *imapmemserver.User) error {
			f, err := c.UpdateFlagsOf(ctx, "INBOX", v, []uint32{1, 2}, AddFlags, `\Seen`)
			if !slices.Contains(f[1], `\Seen`) || !slices.Contains(f[2], `\Seen`) {
				t.Errorf("flags = %v, want \\Seen on both", f)
			}
			return err
		},
		"move": func(t *testing.T, c *Client, v uint32, u *imapmemserver.User) error {
			defer left(t, u, 1)
			return c.Move(ctx, "INBOX", v, 2, "Archive")
		},
		"move an old and a new one": func(t *testing.T, c *Client, v uint32, u *imapmemserver.User) error {
			defer left(t, u, 0)
			gone, err := c.MoveMessages(ctx, "INBOX", v, []uint32{1, 2}, "Archive")
			if len(gone) > 0 {
				t.Errorf("gone = %v, want none", gone)
			}
			return err
		},
		"copy": func(t *testing.T, c *Client, v uint32, _ *imapmemserver.User) error {
			_, _, err := c.Copy(ctx, "INBOX", v, 2, "Archive")
			return err
		},
		"delete for good": func(t *testing.T, c *Client, v uint32, u *imapmemserver.User) error {
			defer left(t, u, 1)
			return c.DeleteForever(ctx, "INBOX", v, 2)
		},
		"read a part": func(t *testing.T, c *Client, v uint32, _ *imapmemserver.User) error {
			var got []byte
			err := c.ReadPart(ctx, "INBOX", v, 2, "1", func(r io.Reader) (err error) {
				got, err = io.ReadAll(r)
				return err
			})
			if string(got) != "Hello\r\n" {
				t.Errorf("part = %q", got)
			}
			return err
		},
	}
	for name, act := range tests {
		t.Run(name, func(t *testing.T) {
			c, v, user := lateServer(t)
			if err := act(t, c, v, user); err != nil {
				t.Error(err)
			}
		})
	}
	t.Run("one that is gone is still gone", func(t *testing.T) {
		c, v, _ := lateServer(t)
		if err := c.Move(ctx, "INBOX", v, 99, "Archive"); !errors.Is(err, ErrMessageGone) {
			t.Errorf("err = %v, want ErrMessageGone", err)
		}
		if _, err := c.UpdateFlags(ctx, "INBOX", v, 99, AddFlags, `\Seen`); !errors.Is(err, ErrMessageGone) {
			t.Errorf("err = %v, want ErrMessageGone", err)
		}
	})
}
