package main

import (
	"io"
	"os"
	"strings"
	"testing"
)

func TestFirstLine(t *testing.T) {
	tests := map[string]string{
		"secret password\n":         "secret password",
		"secret password\r\n":       "secret password",
		"no newline at the end":     "no newline at the end",
		"first line\nsecond line\n": "first line",
		"  spaces are kept  \n":     "  spaces are kept  ",
		"":                          "",
	}
	for in, want := range tests {
		got, err := firstLine(strings.NewReader(in))
		if err != nil || got != want {
			t.Errorf("firstLine(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}

func TestReadNewPasswordFromAPipe(t *testing.T) {
	// Not a terminal: one line is read, nothing is asked.
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		io.WriteString(w, "from a script\n")
		w.Close()
	}()
	var prompt strings.Builder

	got, err := readNewPassword(r, &prompt)

	if err != nil || got != "from a script" {
		t.Errorf("readNewPassword = %q, %v", got, err)
	}
	if prompt.Len() != 0 {
		t.Errorf("asked %q although the input is a pipe", prompt.String())
	}
}
