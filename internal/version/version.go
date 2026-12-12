// Package version says which version of the program this is.
//
// A release is built from a git tag such as v0.2.0, and the build writes
// the tag into Version:
//
//	go build -ldflags "-X github.com/vedranw/homemail/internal/version.Version=v0.2.0" ./cmd/homemail
//
// The release workflow (.github/workflows/release.yml) and the Dockerfile
// do that. Without it, as with go build or go run in a clone of the
// repository, String asks git which release the code is at or after.
package version

import (
	"context"
	"os/exec"
	"regexp"
	"runtime/debug"
	"strings"
	"sync"
	"time"
)

// Version is set at build time; "" when it was not.
var Version = ""

// String is the version to show: the one set at build time; else, from
// git, the last release and how far the code is past it, such as v0.2.1
// on the release itself or "v0.2.1+5 (9ab14ae)" five commits later;
// else the version go build recorded; else "dev".
func String() string {
	if Version != "" {
		return Version
	}
	return fromBuild()
}

// fromBuild works the version out once: it asks git, which takes a moment.
var fromBuild = sync.OnceValue(func() string {
	revision, modified, version := buildInfo()
	if v := describe(revision, modified); v != "" {
		return v
	}
	if version != "" {
		return version
	}
	return "dev"
})

// buildInfo returns what go build recorded: the commit, whether there
// were changes not committed, and Go's own name for the version. go run
// records none of them.
func buildInfo() (revision string, modified bool, version string) {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "", false, ""
	}
	if v := info.Main.Version; v != "" && v != "(devel)" {
		version = v
	}
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			revision = s.Value
		case "vcs.modified":
			modified = s.Value == "true"
		}
	}
	return revision, modified, version
}

// gitDescribe runs git describe; a variable, so that tests need no git.
var gitDescribe = func(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "git", append([]string{"describe", "--tags", "--long", "--match", "v*"}, args...)...).Output()
	return strings.TrimSpace(string(out)), err
}

// describe asks git where the commit the program was built from stands
// against the releases. Without a recorded commit (go run), it is the one
// checked out now, which go run has just built. "" if git cannot say: no
// git, not a clone, or no release yet.
func describe(revision string, modified bool) string {
	var out string
	var err error
	if revision != "" {
		out, err = gitDescribe(revision)
	} else {
		out, err = gitDescribe("--dirty")
		modified = strings.HasSuffix(out, "-dirty")
	}
	if err != nil {
		return ""
	}
	return format(out, modified)
}

// described is git describe --long: the tag, the commits since, the commit.
var described = regexp.MustCompile(`^(v\d+\.\d+\.\d+\S*?)-(\d+)-g([0-9a-f]+)(-dirty)?$`)

// format turns "v0.2.1-5-g9ab14ae" into "v0.2.1+5 (9ab14ae)", and
// "v0.2.1-0-g9ab14ae" into "v0.2.1"; modified adds that there were
// changes not committed. "" if out is not such a description.
func format(out string, modified bool) string {
	m := described.FindStringSubmatch(out)
	if m == nil {
		return ""
	}
	tag, commits, hash := m[1], m[2], m[3]
	if len(hash) > 7 {
		hash = hash[:7]
	}
	v := tag
	if commits != "0" {
		v += "+" + commits
	}
	switch {
	case commits != "0" && modified:
		v += " (" + hash + ", modified)"
	case commits != "0":
		v += " (" + hash + ")"
	case modified:
		v += " (modified)"
	}
	return v
}
