package main

import (
	"os"
	"regexp"
	"testing"
)

// The README's Go badge is written by hand, as shields.io cannot read
// go.mod while the repository is private; it must name the Go version
// go.mod asks for (its first two numbers), or it would go stale unnoticed.
func TestReadmeGoBadgeMatchesGoMod(t *testing.T) {
	mod, err := os.ReadFile("../../go.mod")
	if err != nil {
		t.Fatal(err)
	}
	readme, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	want := regexp.MustCompile(`(?m)^go (\d+\.\d+)`).FindSubmatch(mod)
	if want == nil {
		t.Fatal("found no go directive in go.mod")
	}
	got := regexp.MustCompile(`img\.shields\.io/badge/Go-(\d+\.\d+)-`).FindSubmatch(readme)
	if got == nil {
		t.Fatal("found no Go badge in README.md")
	}
	if string(got[1]) != string(want[1]) {
		t.Errorf("the README's Go badge says %s, go.mod asks for Go %s: change the badge", got[1], want[1])
	}
}
