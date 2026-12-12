package mail

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// update rewrites the golden files: go test ./internal/mail -run Golden -update
// Always review the resulting diff before committing it.
var update = flag.Bool("update", false, "rewrite golden files")

// TestParseGolden parses every testdata/*.eml and compares the result with the
// matching .golden.json file.
func TestParseGolden(t *testing.T) {
	files, err := filepath.Glob("testdata/*.eml")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("no testdata/*.eml files found")
	}

	for _, file := range files {
		name := strings.TrimSuffix(filepath.Base(file), ".eml")
		t.Run(name, func(t *testing.T) {
			raw, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			// Real mail uses CRLF line endings. The files are stored with LF so
			// editors and Git never alter them, and converted here.
			raw = bytes.ReplaceAll(raw, []byte("\n"), []byte("\r\n"))

			msg, err := Parse(bytes.NewReader(raw))
			if err != nil {
				t.Fatalf("Parse() error: %v", err)
			}

			got := marshal(t, msg)
			golden := strings.TrimSuffix(file, ".eml") + ".golden.json"

			if *update {
				if err := os.WriteFile(golden, got, 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}

			want, err := os.ReadFile(golden)
			if err != nil {
				t.Fatalf("read golden file (create it with -update): %v", err)
			}
			if !bytes.Equal(got, want) {
				t.Errorf("result differs from %s\n--- got ---\n%s\n--- want ---\n%s", golden, got, want)
			}
		})
	}
}

func marshal(t *testing.T, msg *Message) []byte {
	t.Helper()

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false) // keep < > & readable in the golden files
	enc.SetIndent("", "  ")
	if err := enc.Encode(msg); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
