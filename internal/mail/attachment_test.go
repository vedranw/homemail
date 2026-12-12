package mail

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// readSample reads testdata/name.eml with the CRLF line endings of real mail.
func readSample(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name+".eml"))
	if err != nil {
		t.Fatal(err)
	}
	return bytes.ReplaceAll(raw, []byte("\n"), []byte("\r\n"))
}

func TestAttachmentContent(t *testing.T) {
	tests := []struct {
		sample string
		index  int
		want   Attachment
		data   string
	}{
		{"attachment", 0, Attachment{Filename: "résumé.pdf", ContentType: "application/pdf", Size: 18}, "Hello, attachment!"},
		{"attachment", 1, Attachment{Filename: "café-invoice.txt", ContentType: "text/plain", Size: 12}, "invoice text"},
		{"inline-image", 0, Attachment{Filename: "logo.png", ContentType: "image/png", Size: 70, Inline: true, ContentID: "logo123"}, "\x89PNG"},
	}

	for _, tt := range tests {
		att, data, err := AttachmentContent(bytes.NewReader(readSample(t, tt.sample)), tt.index)
		if err != nil {
			t.Errorf("%s #%d: error %v", tt.sample, tt.index, err)
			continue
		}
		if att != tt.want {
			t.Errorf("%s #%d: attachment = %+v, want %+v", tt.sample, tt.index, att, tt.want)
		}
		// The PNG is checked by its signature; the text ones completely.
		if !bytes.HasPrefix(data, []byte(tt.data)) || (tt.sample == "attachment" && string(data) != tt.data) {
			t.Errorf("%s #%d: content = %q, want %q", tt.sample, tt.index, data, tt.data)
		}
		if int64(len(data)) != att.Size {
			t.Errorf("%s #%d: %d bytes, but Size says %d", tt.sample, tt.index, len(data), att.Size)
		}
	}
}

// For every sample, each attachment AttachmentContent finds must be the one
// Parse lists at the same position: the API relies on these numbers.
func TestAttachmentContentMatchesParse(t *testing.T) {
	files, err := filepath.Glob("testdata/*.eml")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		name := strings.TrimSuffix(filepath.Base(file), ".eml")
		raw := readSample(t, name)
		msg, err := Parse(bytes.NewReader(raw))
		if err != nil {
			t.Fatalf("%s: Parse: %v", name, err)
		}
		for i, want := range msg.Attachments {
			got, data, err := AttachmentContent(bytes.NewReader(raw), i)
			if err != nil || got != want || int64(len(data)) != want.Size {
				t.Errorf("%s #%d: got %+v with %d bytes, %v; want %+v", name, i, got, len(data), err, want)
			}
		}
	}
}

func TestAttachmentContentNoSuchIndex(t *testing.T) {
	raw := readSample(t, "attachment") // has two attachments
	for _, index := range []int{2, -1} {
		if _, _, err := AttachmentContent(bytes.NewReader(raw), index); !errors.Is(err, ErrNoAttachment) {
			t.Errorf("index %d: error = %v, want ErrNoAttachment", index, err)
		}
	}
}
