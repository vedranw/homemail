package imap

import "testing"

func TestMarkArchive(t *testing.T) {
	archived := func(boxes []MailboxInfo) string {
		markArchive(boxes)
		for _, b := range boxes {
			if b.Role() == "archive" {
				return b.Name
			}
		}
		return ""
	}
	tests := []struct {
		name  string
		boxes []MailboxInfo
		want  string
	}{
		{"unmarked Archive", []MailboxInfo{{Name: "INBOX", Delim: '/'}, {Name: "Archive", Delim: '/'}, {Name: "Work", Delim: '/'}}, "Archive"},
		{"under INBOX", []MailboxInfo{{Name: "INBOX", Delim: '.'}, {Name: "INBOX.Archive", Delim: '.'}, {Name: "INBOX.Sent", Delim: '.'}}, "INBOX.Archive"},
		{"marked elsewhere", []MailboxInfo{{Name: "INBOX"}, {Name: "Archive"}, {Name: "Old", Attrs: []string{`\Archive`}}}, "Old"},
		{"Gmail keeps a label Archive", []MailboxInfo{{Name: "INBOX"}, {Name: "Archive"}, {Name: "[Gmail]/All Mail", Attrs: []string{`\All`}}}, ""},
		{"none", []MailboxInfo{{Name: "INBOX"}, {Name: "Work"}}, ""},
		{"not selectable", []MailboxInfo{{Name: "INBOX"}, {Name: "Archive", Attrs: []string{`\Noselect`}}}, ""},
	}
	for _, tt := range tests {
		if got := archived(tt.boxes); got != tt.want {
			t.Errorf("%s: archive = %q, want %q", tt.name, got, tt.want)
		}
	}
}

func TestArchiveName(t *testing.T) {
	if got := ArchiveName([]MailboxInfo{{Name: "INBOX", Delim: '/'}, {Name: "Sent", Delim: '/'}}); got != "Archive" {
		t.Errorf("top level: %q", got)
	}
	if got := ArchiveName([]MailboxInfo{{Name: "INBOX", Delim: '.'}, {Name: "INBOX.Sent", Delim: '.'}, {Name: "INBOX.Trash", Delim: '.'}}); got != "INBOX.Archive" {
		t.Errorf("under INBOX: %q", got)
	}
	if got := ArchiveName([]MailboxInfo{{Name: "INBOX", Delim: '.'}}); got != "Archive" {
		t.Errorf("only INBOX: %q", got)
	}
}
