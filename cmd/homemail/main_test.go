package main

import (
	"strings"
	"testing"
)

func TestParseArgs(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		wantErr string // substring of the error; empty means success
		forever bool   // the command runs until stopped, without a timeout
	}{
		{name: "no arguments means list", args: nil},
		{name: "list", args: []string{"list"}},
		{name: "list takes no arguments", args: []string{"list", "x"}, wantErr: "takes no arguments"},
		{name: "list of an account", args: []string{"list", "--account", "jane@example.com"}},
		{name: "mailboxes of an account", args: []string{"mailboxes", "--account=jane@example.com"}},
		{name: "list with an unknown option", args: []string{"list", "--acount", "x"}, wantErr: "acount"},
		{name: "sync", args: []string{"sync"}},
		{name: "migrate", args: []string{"migrate"}},
		{name: "serve", args: []string{"serve"}, forever: true},
		{name: "serve takes no arguments", args: []string{"serve", "8080"}, wantErr: "takes no arguments"},
		{name: "show", args: []string{"show", "3"}},
		{name: "show needs an id", args: []string{"show"}, wantErr: "exactly one message id"},
		{name: "show rejects text", args: []string{"show", "abc"}, wantErr: "invalid message id"},
		{name: "show rejects zero", args: []string{"show", "0"}, wantErr: "invalid message id"},
		{name: "show rejects negative", args: []string{"show", "-4"}, wantErr: "invalid message id"},
		{name: "read one", args: []string{"read", "3"}},
		{name: "read several", args: []string{"read", "1", "2", "3"}},
		{name: "unread", args: []string{"unread", "3"}},
		{name: "star", args: []string{"star", "3"}},
		{name: "unstar", args: []string{"unstar", "3"}},
		{name: "read needs an id", args: []string{"read"}, wantErr: "at least one message id"},
		{name: "read rejects text", args: []string{"read", "1", "x"}, wantErr: "invalid message id"},
		{name: "star rejects zero", args: []string{"star", "0"}, wantErr: "invalid message id"},
		{name: "mailboxes", args: []string{"mailboxes"}},
		{name: "search", args: []string{"search", "from:jane", "invoice"}},
		{name: "search needs words", args: []string{"search"}, wantErr: "something to look for"},
		{name: "accounts", args: []string{"accounts"}},
		{name: "accounts takes no arguments", args: []string{"accounts", "x"}, wantErr: "takes no arguments"},
		{name: "add-account", args: []string{"add-account", "jane@example.com"}},
		{name: "add-account with options", args: []string{"add-account", "jane@example.com", "--name", "Work",
			"--imap-host", "mail.example.com", "--smtp-port", "587", "--smtp-security", "starttls"}},
		{name: "add-account needs the address first", args: []string{"add-account", "--name", "Work"}, wantErr: "address comes first"},
		{name: "add-account needs an address", args: []string{"add-account"}, wantErr: "address comes first"},
		{name: "add-account rejects a bad port", args: []string{"add-account", "a@b.c", "--imap-port", "x"}, wantErr: "imap-port"},
		{name: "add-account rejects extra words", args: []string{"add-account", "a@b.c", "x"}, wantErr: "unexpected"},
		{name: "remove-account", args: []string{"remove-account", "jane@example.com"}},
		{name: "remove-account needs an address", args: []string{"remove-account"}, wantErr: "exactly one address"},
		{name: "mailboxes takes no arguments", args: []string{"mailboxes", "x"}, wantErr: "takes no arguments"},
		{name: "move", args: []string{"move", "3", "[Gmail]/All Mail"}},
		{name: "move needs a mailbox", args: []string{"move", "3"}, wantErr: "id and a mailbox"},
		{name: "move rejects a bad id", args: []string{"move", "x", "Archive"}, wantErr: "invalid message id"},
		{name: "delete one", args: []string{"delete", "3"}},
		{name: "delete several", args: []string{"delete", "1", "2"}},
		{name: "delete needs an id", args: []string{"delete"}, wantErr: "at least one message id"},
		{name: "passwd", args: []string{"passwd", "Jane"}},
		{name: "passwd with an e-mail address", args: []string{"passwd", "jane@example.com"}},
		{name: "passwd needs a username", args: []string{"passwd"}, wantErr: "exactly one username"},
		{name: "passwd rejects spaces", args: []string{"passwd", "jane smith"}, wantErr: "not a valid username"},
		{name: "calendar", args: []string{"calendar"}},
		{name: "calendar with days", args: []string{"calendar", "--days", "30"}},
		{name: "calendar for no days", args: []string{"calendar", "--days", "0"}, wantErr: "--days must be from 1"},
		{name: "calendar rejects arguments", args: []string{"calendar", "tomorrow"}, wantErr: "takes no arguments but --days"},
		{name: "unknown command", args: []string{"frobnicate"}, wantErr: "unknown command"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd, err := parseArgs(tt.args)

			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("parseArgs(%v) error = %v, want it to contain %q", tt.args, err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseArgs(%v) unexpected error: %v", tt.args, err)
			}
			if cmd.run == nil {
				t.Fatalf("parseArgs(%v) returned no function to run", tt.args)
			}
			if tt.forever && cmd.timeout != 0 {
				t.Errorf("parseArgs(%v) timeout = %v, want none", tt.args, cmd.timeout)
			}
			if !tt.forever && cmd.timeout <= 0 {
				t.Errorf("parseArgs(%v) timeout = %v, want a positive timeout", tt.args, cmd.timeout)
			}
		})
	}
}

func TestFlagMarks(t *testing.T) {
	tests := []struct {
		name  string
		flags []string
		want  string
	}{
		{name: "unread", flags: nil, want: "N "},
		{name: "read", flags: []string{`\Seen`}, want: "  "},
		{name: "unread and starred", flags: []string{`\Flagged`}, want: "N*"},
		{name: "read and starred", flags: []string{`\Seen`, `\Flagged`}, want: " *"},
		{name: "other flags are ignored", flags: []string{`\Seen`, `$Forwarded`}, want: "  "},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := flagMarks(tt.flags); got != tt.want {
				t.Errorf("flagMarks(%q) = %q, want %q", tt.flags, got, tt.want)
			}
		})
	}
}
