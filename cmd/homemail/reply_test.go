package main

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseReplyOptions(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		wantErr string
		want    replyOptions
	}{
		{name: "id only", args: []string{"4"}, want: replyOptions{id: 4}},
		{name: "all options", args: []string{"4", "--all", "--body", "Thanks", "--dry-run"},
			want: replyOptions{id: 4, all: true, body: "Thanks", hasBody: true, dryRun: true}},
		{name: "files", args: []string{"4", "--attach", "a.pdf", "--attach", "b.png"},
			want: replyOptions{id: 4, attach: []string{"a.pdf", "b.png"}}},
		{name: "no id", args: nil, wantErr: "needs a message id"},
		{name: "flag instead of id", args: []string{"--all"}, wantErr: "invalid message id"},
		{name: "bad id", args: []string{"x"}, wantErr: "invalid message id"},
		{name: "zero id", args: []string{"0"}, wantErr: "invalid message id"},
		{name: "unquoted words", args: []string{"4", "--body", "Thanks", "a lot"}, wantErr: `unexpected argument "a lot"`},
		{name: "unknown flag", args: []string{"4", "--bcc", "x"}, wantErr: "bcc"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseReplyOptions(tt.args)

			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("error = %v, want it to contain %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			// reflect.DeepEqual also compares the slice inside, which != cannot.
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("options = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestParseArgsReply(t *testing.T) {
	if _, err := parseArgs([]string{"reply", "4", "--body", "x"}); err != nil {
		t.Errorf("valid reply: %v", err)
	}

	_, err := parseArgs([]string{"reply"})
	if err == nil || !strings.Contains(err.Error(), "usage: homemail reply") {
		t.Errorf("reply without id: error = %v, want the reply usage text", err)
	}
}
