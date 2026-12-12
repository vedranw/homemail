package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vedranw/homemail/internal/compose"
	"github.com/vedranw/homemail/internal/mail"
)

func TestParseSendOptions(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		wantErr string
		check   func(t *testing.T, o sendOptions)
	}{
		{
			name: "minimal with a body",
			args: []string{"--to", "a@example.com", "--subject", "Hi", "--body", "Hello"},
			check: func(t *testing.T, o sendOptions) {
				if len(o.to) != 1 || o.to[0].Email != "a@example.com" {
					t.Errorf("to = %v", o.to)
				}
				if o.subject != "Hi" || o.body != "Hello" || !o.hasBody || o.dryRun {
					t.Errorf("options = %+v", o)
				}
			},
		},
		{
			name: "several recipients, names, cc and dry run",
			args: []string{"--to", `a@example.com, Jane Smith <jane@example.com>`, "--cc", "c@example.com", "--subject", "Hi", "--dry-run"},
			check: func(t *testing.T, o sendOptions) {
				if len(o.to) != 2 || o.to[1] != (mail.Address{Name: "Jane Smith", Email: "jane@example.com"}) {
					t.Errorf("to = %v", o.to)
				}
				if len(o.cc) != 1 || o.cc[0].Email != "c@example.com" {
					t.Errorf("cc = %v", o.cc)
				}
				if o.hasBody || !o.dryRun {
					t.Errorf("options = %+v, want body from stdin and a dry run", o)
				}
			},
		},
		{
			name: "an empty body is still a body",
			args: []string{"--to", "a@example.com", "--subject", "Hi", "--body", ""},
			check: func(t *testing.T, o sendOptions) {
				if !o.hasBody || o.body != "" {
					t.Errorf("options = %+v, want an explicit empty body (no waiting on stdin)", o)
				}
			},
		},
		{name: "to is required", args: []string{"--subject", "Hi"}, wantErr: "--to is required"},
		{name: "subject is required", args: []string{"--to", "a@example.com"}, wantErr: "--subject is required"},
		{name: "blank subject", args: []string{"--to", "a@example.com", "--subject", "  "}, wantErr: "--subject is required"},
		{name: "bad recipient", args: []string{"--to", "not an address", "--subject", "Hi"}, wantErr: "--to:"},
		{name: "bad cc", args: []string{"--to", "a@example.com", "--cc", "@@", "--subject", "Hi"}, wantErr: "--cc:"},
		{name: "unquoted words", args: []string{"--to", "a@example.com", "--subject", "Hello", "there"}, wantErr: `unexpected argument "there"`},
		{
			name: "bcc and files",
			args: []string{"--to", "a@example.com", "--bcc", "b@example.com, c@example.com", "--subject", "Hi",
				"--attach", "plan.pdf", "--attach", "photos/beach.jpg"},
			check: func(t *testing.T, o sendOptions) {
				if len(o.bcc) != 2 || o.bcc[1].Email != "c@example.com" {
					t.Errorf("bcc = %v", o.bcc)
				}
				if len(o.attach) != 2 || o.attach[0] != "plan.pdf" || o.attach[1] != "photos/beach.jpg" {
					t.Errorf("attach = %v, want both files in order", o.attach)
				}
			},
		},
		{name: "bad bcc", args: []string{"--to", "a@example.com", "--bcc", "@@", "--subject", "Hi"}, wantErr: "--bcc:"},
		{name: "unknown flag", args: []string{"--to", "a@example.com", "--subject", "Hi", "--bc", "x@example.com"}, wantErr: "bc"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseSendOptions(tt.args)

			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("error = %v, want it to contain %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			tt.check(t, got)
		})
	}
}

func TestParseArgsSend(t *testing.T) {
	if _, err := parseArgs([]string{"send", "--to", "a@example.com", "--subject", "Hi", "--body", "x"}); err != nil {
		t.Errorf("valid send: %v", err)
	}

	_, err := parseArgs([]string{"send"})
	if err == nil || !strings.Contains(err.Error(), "usage: homemail send") {
		t.Errorf("send without options: error = %v, want the send usage text", err)
	}
}

func TestParseSendFrom(t *testing.T) {
	o, err := parseSendOptions([]string{"--to", "a@example.org", "--subject", "Hi", "--body", "x", "--from", "jane@work.example"})
	if err != nil || o.from != "jane@work.example" {
		t.Errorf("options = %+v, %v; want from jane@work.example", o, err)
	}
}

func TestReadFiles(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, data []byte) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, data, 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	pdf := write("résumé.pdf", []byte("%PDF-1.7 ..."))
	noExt := write("scan", []byte("%PDF-1.4 ..."))

	files, err := readFiles([]string{pdf, noExt})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 || files[0].Filename != "résumé.pdf" || files[0].ContentType != "application/pdf" || string(files[0].Data) != "%PDF-1.7 ..." {
		t.Errorf("first file = %+v, want résumé.pdf by its extension", files[0])
	}
	if files[1].Filename != "scan" || files[1].ContentType != "application/pdf" {
		t.Errorf("second file = %+v, want application/pdf guessed from the content", files[1])
	}

	if _, err := readFiles([]string{filepath.Join(dir, "missing.txt")}); err == nil || !strings.Contains(err.Error(), "missing.txt") {
		t.Errorf("missing file: error = %v, want it named", err)
	}
	if _, err := readFiles([]string{dir}); err == nil || !strings.Contains(err.Error(), "not a file") {
		t.Errorf("folder: error = %v, want not a file", err)
	}

	// A sparse file: large by its size, but nothing is written to disk.
	big := filepath.Join(dir, "big.bin")
	f, err := os.Create(big)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(compose.MaxAttachments + 1); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if _, err := readFiles([]string{big}); err == nil || !strings.Contains(err.Error(), "at most 25 MB") {
		t.Errorf("too large: error = %v, want the 25 MB limit", err)
	}
}

func TestSizeText(t *testing.T) {
	for n, want := range map[int]string{0: "0 B", 1023: "1023 B", 1024: "1 KB", 1535: "1 KB", 1536: "2 KB", 5 << 20: "5.0 MB", 34 << 20: "34.0 MB"} {
		if got := sizeText(n); got != want {
			t.Errorf("sizeText(%d) = %q, want %q", n, got, want)
		}
	}
}
