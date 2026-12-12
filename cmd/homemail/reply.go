package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"

	"github.com/vedranw/homemail/internal/compose"
	"github.com/vedranw/homemail/internal/config"
	"github.com/vedranw/homemail/internal/mail"
)

const replyUsage = `usage: homemail reply <id> [--all] [--attach <file>]... [--body <text>] [--dry-run]
  Answers the message with the given id (see: homemail list), quoting it.
  --all also writes to the other recipients of the original.
  --attach adds a file; repeat it for more, at most 25 MB together.
  Without --body the answer is read from standard input.
  --dry-run prints the message instead of sending it.`

// replyOptions are the settings of one reply command line.
type replyOptions struct {
	id      int64
	all     bool
	body    string
	hasBody bool     // --body was given; otherwise the text comes from stdin
	attach  []string // paths of the files to send
	dryRun  bool
}

// parseReply reads the command line of the reply command.
func parseReply(args []string) (command, error) {
	opts, err := parseReplyOptions(args)
	if err != nil {
		return command{}, fmt.Errorf("reply: %w\n%s", err, replyUsage)
	}

	run := func(ctx context.Context, cfg config.Config) error {
		return runReply(ctx, cfg, opts, os.Stdin)
	}
	timeout := shortTimeout
	if len(opts.attach) > 0 {
		timeout = attachTimeout
	}
	return command{run: run, timeout: timeout}, nil
}

func parseReplyOptions(args []string) (replyOptions, error) {
	if len(args) == 0 {
		return replyOptions{}, errors.New("needs a message id")
	}
	id, err := strconv.ParseInt(args[0], 10, 64)
	if err != nil || id < 1 {
		return replyOptions{}, fmt.Errorf("invalid message id %q: must be a positive number", args[0])
	}

	opts := replyOptions{id: id}
	fs := flag.NewFlagSet("reply", flag.ContinueOnError)
	fs.SetOutput(io.Discard) // errors are reported by the caller with the usage text
	fs.BoolVar(&opts.all, "all", false, "")
	fs.BoolVar(&opts.dryRun, "dry-run", false, "")
	fs.Func("body", "", func(v string) error {
		opts.body, opts.hasBody = v, true
		return nil
	})
	fs.Func("attach", "", func(v string) error {
		opts.attach = append(opts.attach, v)
		return nil
	})
	if err := fs.Parse(args[1:]); err != nil {
		return replyOptions{}, err
	}
	if fs.NArg() > 0 {
		return replyOptions{}, fmt.Errorf("unexpected argument %q (put text with spaces in quotes)", fs.Arg(0))
	}
	return opts, nil
}

func runReply(ctx context.Context, cfg config.Config, opts replyOptions, stdin *os.File) error {
	files, err := readFiles(opts.attach)
	if err != nil {
		return err
	}
	st, err := openStore(ctx, cfg)
	if err != nil {
		return err
	}
	defer st.Close()

	// The answer goes out from the account the message came to.
	ref, err := st.GetMessageRef(ctx, opts.id)
	if err != nil {
		return err
	}
	acct, err := accountByID(ctx, cfg, st, ref.AccountID)
	if err != nil {
		return fmt.Errorf("message %d: %w", opts.id, err)
	}
	raw, err := st.GetRaw(ctx, opts.id)
	if err != nil {
		return err
	}
	// Parsing is best effort; a partly readable original can still be answered.
	orig, err := mail.Parse(bytes.NewReader(raw))
	if orig == nil {
		return fmt.Errorf("message %d cannot be read: %w", opts.id, err)
	}

	body := opts.body
	if !opts.hasBody {
		if body, err = readBody(stdin); err != nil {
			return err
		}
	}

	draft, err := compose.Reply(orig, mail.Address{Email: acct.Address()}, body, opts.all)
	if err != nil {
		return err
	}
	draft.Attachments = files
	return deliver(ctx, acct.SMTP, draft, opts.dryRun)
}
