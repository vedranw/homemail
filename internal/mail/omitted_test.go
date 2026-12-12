package mail

import (
	"io"
	"strings"
	"testing"
)

// omittedMessage has a text part, an attachment the sync left on the server
// (empty, with the marker) and one whose sender wrote the marker himself.
const omittedMessage = "From: a@example.com\r\n" +
	"Subject: Big\r\n" +
	"Content-Type: multipart/mixed; boundary=b\r\n" +
	"\r\n" +
	"--b\r\n" +
	"Content-Type: text/plain\r\n" +
	"\r\n" +
	"See the video.\r\n" +
	"--b\r\n" +
	"Content-Type: video/mp4\r\n" +
	"Content-Disposition: attachment; filename=holiday.mp4\r\n" +
	"Content-Transfer-Encoding: base64\r\n" +
	"X-Homemail-Omitted: omitted; part=2; encoding=base64; size=17301504\r\n" +
	"\r\n" +
	"\r\n" +
	"--b\r\n" +
	"Content-Type: text/csv\r\n" +
	"Content-Disposition: attachment; filename=data.csv\r\n" +
	"X-Homemail-Omitted: omitted; part=1; encoding=7bit; size=999\r\n" +
	"\r\n" +
	"a,b\r\n" +
	"--b--\r\n"

func TestOmittedPartIsOnServer(t *testing.T) {
	msg, err := Parse(strings.NewReader(omittedMessage))
	if err != nil {
		t.Fatal(err)
	}
	if msg.TextBody != "See the video." {
		t.Errorf("text = %q", msg.TextBody)
	}
	if len(msg.Attachments) != 2 {
		t.Fatalf("attachments = %+v, want 2", msg.Attachments)
	}

	video := msg.Attachments[0]
	want := ServerPart{Part: "2", Encoding: "base64"}
	if video.OnServer == nil || *video.OnServer != want || video.Size != 17301504 {
		t.Errorf("video: on server %+v, size %d; want %+v and the size from the header", video.OnServer, video.Size, want)
	}
	// Content is there, so the header the sender wrote changes nothing.
	if csv := msg.Attachments[1]; csv.OnServer != nil || csv.Size != 3 {
		t.Errorf("csv: on server %+v, size %d; want nil and 3", csv.OnServer, csv.Size)
	}
}

// Messages synced before the program was called HomeMail carry the old name.
func TestOldOmittedHeaderIsRead(t *testing.T) {
	old := strings.ReplaceAll(omittedMessage, OmittedHeader, oldOmittedHeader)
	msg, err := Parse(strings.NewReader(old))
	if err != nil {
		t.Fatal(err)
	}
	if video := msg.Attachments[0]; video.OnServer == nil || video.Size != 17301504 {
		t.Errorf("video: on server %+v, size %d; want on the server, with the size from the header", video.OnServer, video.Size)
	}
}

func TestOmittedHeaderRoundTrip(t *testing.T) {
	v := FormatOmitted("1.3", "BASE64", 1234)
	sp, size, ok := parseOmitted(v)
	if !ok || sp.Part != "1.3" || sp.Encoding != "base64" || size != 1234 {
		t.Errorf("parseOmitted(%q) = %+v, %d, %t", v, sp, size, ok)
	}
	for _, bad := range []string{"", "omitted", "omitted; part=0", "omitted; part=2..1", "omitted; part=../x", "other; part=2"} {
		if _, _, ok := parseOmitted(bad); ok {
			t.Errorf("parseOmitted(%q) accepted", bad)
		}
	}
}

func TestDecodeContent(t *testing.T) {
	tests := []struct {
		encoding, in, want string
	}{
		{"base64", "aGVsbG8g\r\nd29ybGQ=\r\n", "hello world"}, // line breaks between the lines
		{"Base64", "aGk=", "hi"},
		{"quoted-printable", "caf=C3=A9 au=\r\n lait", "café au lait"},
		{"7bit", "plain", "plain"},
		{"", "plain", "plain"},
		{"x-unknown", "as is", "as is"},
	}
	for _, tt := range tests {
		got, err := io.ReadAll(DecodeContent(tt.encoding, strings.NewReader(tt.in)))
		if err != nil || string(got) != tt.want {
			t.Errorf("%s %q: got %q, %v; want %q", tt.encoding, tt.in, got, err, tt.want)
		}
	}
}
