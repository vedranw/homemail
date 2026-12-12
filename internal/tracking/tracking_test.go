package tracking

import (
	"strings"
	"testing"
)

func TestStrip(t *testing.T) {
	tests := []struct {
		name   string
		html   string
		pixels int
	}{
		{"1x1 by attributes", `<p>Hi</p><img src="https://t.example/o.gif" width="1" height="1">`, 1},
		{"0x0", `<img src="https://t.example/o.gif" width="0" height="0" alt="">`, 1},
		{"1x1 by style", `<img src="https://t.example/o.gif" style="width:1px;height:1px;border:0">`, 1},
		{"hidden", `<img src="https://t.example/o.gif" style="display:none">`, 1},
		{"invisible", `<img src="https://t.example/o.gif" style="opacity: 0; width: 600px">`, 1},
		{"only a width of 1", `<img src="https://t.example/o.gif" width="1">`, 1},
		{"known tracker of any size", `<img src="https://mailtrack.io/trace/mail/abc.png" width="600" height="20">`, 1},
		{"sendgrid", `<img src="https://u123.ct.sendgrid.net/wf/open?upn=abc" alt="">`, 1},
		{"mailchimp", `<img src="https://example.us1.list-manage.com/track/open.php?u=1&id=2">`, 1},
		{"two", `<img src="https://a.example/p" width="1" height="1"><img src="https://b.example/p" width="1" height="1">`, 2},

		{"a picture", `<img src="https://shop.example/sale.jpg" width="600" height="300">`, 0},
		{"a picture of unknown size", `<img src="https://shop.example/sale.jpg">`, 0},
		{"a spacer line", `<img src="https://shop.example/spacer.gif" width="600" height="1">`, 0},
		{"a wide image with max-width", `<img src="https://shop.example/a.jpg" style="max-width:100%;height:auto">`, 0},
		{"inside the message", `<img src="cid:logo" width="1" height="1"><img src="data:image/gif;base64,R0lG" width="1" height="1">`, 0},
		{"no image", `<p>Hello</p>`, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, n := Strip(tt.html)
			if n != tt.pixels {
				t.Errorf("Strip() found %d pixels, want %d:\n%s", n, tt.pixels, got)
			}
			if n == 0 && got != tt.html {
				t.Errorf("Strip() changed mail without pixels:\n%s", got)
			}
			if n > 0 && (strings.Contains(got, "t.example") || strings.Contains(got, "mailtrack") || strings.Contains(got, "/wf/open") || strings.Contains(got, "list-manage")) {
				t.Errorf("a pixel is left:\n%s", got)
			}
		})
	}
}

func TestStripKeepsTheRest(t *testing.T) {
	got, n := Strip(`<p>Sale!</p><img src="https://shop.example/sale.jpg" width="600"><img src="https://t.example/o.gif" width="1" height="1">`)
	if n != 1 || !strings.Contains(got, "<p>Sale!</p>") || !strings.Contains(got, "sale.jpg") {
		t.Errorf("Strip() = %d pixels,\n%s\nwant the text and the picture kept", n, got)
	}
}
