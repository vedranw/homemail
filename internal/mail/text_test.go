package mail

import "testing"

func TestPlainText(t *testing.T) {
	tests := []struct {
		name string
		msg  Message
		want string
	}{
		{
			name: "text body wins over html",
			msg:  Message{TextBody: "plain", HTMLBody: "<p>html</p>"},
			want: "plain",
		},
		{
			name: "empty",
			msg:  Message{},
			want: "",
		},
		{
			name: "whitespace-only text falls back to html",
			msg:  Message{TextBody: " \r\n", HTMLBody: "<p>html</p>"},
			want: "html",
		},
		{
			name: "paragraphs and line breaks",
			msg:  Message{HTMLBody: "<p>First line<br>second line</p><p>Next paragraph</p>"},
			want: "First line\nsecond line\n\nNext paragraph",
		},
		{
			name: "source newlines are not breaks",
			msg:  Message{HTMLBody: "<p>one\n   two\n</p>"},
			want: "one two",
		},
		{
			name: "script style head and comments are dropped",
			msg: Message{HTMLBody: "<html><head><title>T</title><style>p{color:red}</style></head>" +
				"<body><!-- hidden --><script>alert(1)</script><p>visible</p></body></html>"},
			want: "visible",
		},
		{
			name: "entities",
			msg:  Message{HTMLBody: "<p>Tom &amp; Jerry &lt;3&nbsp;&#269;&scaron;</p>"},
			want: "Tom & Jerry <3 čš",
		},
		{
			name: "tag attributes with angle bracket text",
			msg:  Message{HTMLBody: `<a href="http://example.com/?a=1&amp;b=2">link</a> text`},
			want: "link text",
		},
		{
			name: "many blank lines collapse",
			msg:  Message{HTMLBody: "<p>a</p><p></p><p></p><p></p><p>b</p>"},
			want: "a\n\nb",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := PlainText(&tt.msg); got != tt.want {
				t.Errorf("PlainText() = %q, want %q", got, tt.want)
			}
		})
	}
}
