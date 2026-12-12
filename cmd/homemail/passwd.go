package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/vedranw/homemail/internal/auth"
	"github.com/vedranw/homemail/internal/config"
	"github.com/vedranw/homemail/internal/store"
)

const passwdUsage = `usage: homemail passwd <username>
  Sets the password for logging in to the web interface, and creates the user
  if there is none of that name. On a terminal it asks twice and does not show
  what is typed; otherwise it reads the first line of standard input.`

// passwdTimeout leaves time to type the password twice.
const passwdTimeout = 5 * time.Minute

func parsePasswd(args []string) (command, error) {
	if len(args) != 1 {
		return command{}, fmt.Errorf("passwd: needs exactly one username\n%s", passwdUsage)
	}
	username := store.NormalizeUsername(args[0])
	if err := auth.CheckUsername(username); err != nil {
		return command{}, fmt.Errorf("passwd: %w", err)
	}
	run := func(ctx context.Context, cfg config.Config) error {
		return runPasswd(ctx, cfg, username, os.Stdin, os.Stderr)
	}
	return command{run: run, timeout: passwdTimeout}, nil
}

func runPasswd(ctx context.Context, cfg config.Config, username string, in *os.File, prompt io.Writer) error {
	password, err := readNewPassword(in, prompt)
	if err != nil {
		return err
	}
	if err := auth.CheckNewPassword(password); err != nil {
		return err
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		return err
	}

	st, err := openStore(ctx, cfg)
	if err != nil {
		return err
	}
	defer st.Close()

	created, err := st.SetPassword(ctx, username, hash)
	if err != nil {
		return err
	}
	if created {
		fmt.Printf("user %s created; they can log in now\n", username)
		return nil
	}
	// A new password ends every login made with the old one: if the old one
	// leaked, whoever used it is out now.
	n, err := st.DeleteUserSessions(ctx, username)
	if err != nil {
		return err
	}
	fmt.Printf("password of %s changed; %d logged-in browser(s) logged out\n", username, n)
	return nil
}

// readNewPassword reads the new password. On a terminal it asks twice, with
// echo turned off, so the password is neither shown nor left in the
// terminal's scrollback; a typo shows as a difference between the two. From
// a pipe or a file (scripts, "docker compose exec -T") it reads one line.
func readNewPassword(in *os.File, prompt io.Writer) (string, error) {
	fd := int(in.Fd())
	if !term.IsTerminal(fd) {
		return firstLine(in)
	}

	fmt.Fprint(prompt, "New password: ")
	first, err := term.ReadPassword(fd)
	fmt.Fprintln(prompt)
	if err != nil {
		return "", fmt.Errorf("read password: %w", err)
	}
	fmt.Fprint(prompt, "Repeat it: ")
	second, err := term.ReadPassword(fd)
	fmt.Fprintln(prompt)
	if err != nil {
		return "", fmt.Errorf("read password: %w", err)
	}
	if !bytes.Equal(first, second) {
		return "", errors.New("the two passwords differ; nothing was changed")
	}
	return string(first), nil
}

// firstLine reads one line of r, without the line ending.
func firstLine(r io.Reader) (string, error) {
	line, err := bufio.NewReader(io.LimitReader(r, 4096)).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("read password: %w", err)
	}
	return strings.TrimRight(line, "\r\n"), nil
}
