package main

import (
	"slices"
	"testing"

	"github.com/vedranw/homemail/internal/store"
)

func TestServerSearchMailboxes(t *testing.T) {
	box := func(name, role string) store.MailboxStats {
		return store.MailboxStats{Mailbox: store.Mailbox{Name: name, Role: role}}
	}
	gmail := []store.MailboxStats{
		box("INBOX", "inbox"), box("[Gmail]/All Mail", "all"), box("[Gmail]/Sent Mail", "sent"),
		box("[Gmail]/Spam", "junk"), box("[Gmail]/Trash", "trash"), box("Work", ""),
	}
	other := []store.MailboxStats{
		box("INBOX", "inbox"), box("Sent", "sent"), box("Junk", "junk"), box("Trash", "trash"),
		box("Drafts", "drafts"), box("Projects", ""),
	}
	tests := []struct {
		name string
		list []store.MailboxStats
		in   string
		want []string
	}{
		{"gmail: all mail holds the rest", gmail, "", []string{"[Gmail]/All Mail"}},
		{"others: all but trash, spam and drafts", other, "", []string{"INBOX", "Sent", "Projects"}},
		{"in: by role", gmail, "spam", []string{"[Gmail]/Spam"}},
		{"in: by name", gmail, "work", []string{"Work"}},
		{"in: gmail name without [Gmail]/", gmail, "sent mail", []string{"[Gmail]/Sent Mail"}},
		{"in: nothing like it", other, "nowhere", nil},
	}
	for _, tt := range tests {
		if got := serverSearchMailboxes(tt.list, tt.in); !slices.Equal(got, tt.want) {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.want)
		}
	}
}
