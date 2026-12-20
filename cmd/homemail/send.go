package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/vedranw/homemail/internal/accounts"
	"github.com/vedranw/homemail/internal/actions"
	"github.com/vedranw/homemail/internal/compose"
	"github.com/vedranw/homemail/internal/config"
	"github.com/vedranw/homemail/internal/imap"
	"github.com/vedranw/homemail/internal/mail"
	"github.com/vedranw/homemail/internal/sender"
	"github.com/vedranw/homemail/internal/store"
)

const sendUsage = `usage: homemail send --to <addresses> --subject <text> [--cc <addresses>] [--bcc <addresses>]
                       [--attach <file>]... [--body <text>] [--from <address>] [--dry-run]
  Addresses are comma-separated, e.g. "a@example.com, John Doe <john.doe@example.com>".
  --bcc also sends to these addresses, without the message naming them.
  --attach adds a file; repeat it for more, at most 25 MB together.
  Without --body the message is read from standard input.
  --from is the address of the account to send from; without it, the first.
  --dry-run prints the message instead of sending it.`

// attachTimeout bounds a send or reply with files, which can take minutes
// to upload over a slow connection.
const attachTimeout = 10 * time.Minute

// sendOptions are the settings of one send command line.
type sendOptions struct {
	from        string // the address of the account to send from; "" for the first
	to, cc, bcc []mail.Address
	subject     string
	body        string
	hasBody     bool     // --body was given; otherwise the body comes from stdin
	attach      []string // paths of the files to send
	dryRun      bool
}

// parseSend reads the command line of the send command.
func parseSend(args []string) (command, error) {
	opts, err := parseSendOptions(args)
	if err != nil {
		return command{}, fmt.Errorf("send: %w\n%s", err, sendUsage)
	}

	run := func(ctx context.Context, cfg config.Config) error {
		return runSend(ctx, cfg, opts, os.Stdin)
	}
	timeout := shortTimeout
	if len(opts.attach) > 0 {
		timeout = attachTimeout
	}
	return command{run: run, timeout: timeout}, nil
}

func parseSendOptions(args []string) (sendOptions, error) {
	var (
		opts        sendOptions
		to, cc, bcc string
		subject     string
	)

	fs := flag.NewFlagSet("send", flag.ContinueOnError)
	fs.SetOutput(io.Discard) // errors are reported by the caller with the usage text
	fs.StringVar(&to, "to", "", "")
	fs.StringVar(&cc, "cc", "", "")
	fs.StringVar(&bcc, "bcc", "", "")
	fs.StringVar(&subject, "subject", "", "")
	fs.Func("attach", "", func(v string) error {
		opts.attach = append(opts.attach, v)
		return nil
	})
	fs.StringVar(&opts.from, "from", "", "")
	fs.BoolVar(&opts.dryRun, "dry-run", false, "")
	fs.Func("body", "", func(v string) error {
		opts.body, opts.hasBody = v, true
		return nil
	})
	if err := fs.Parse(args); err != nil {
		return sendOptions{}, err
	}
	if fs.NArg() > 0 {
		return sendOptions{}, fmt.Errorf("unexpected argument %q (put text with spaces in quotes)", fs.Arg(0))
	}

	var err error
	if opts.to, err = mail.ParseAddressList(to); err != nil {
		return sendOptions{}, fmt.Errorf("--to: %w", err)
	}
	if len(opts.to) == 0 {
		return sendOptions{}, errors.New("--to is required")
	}
	if opts.cc, err = mail.ParseAddressList(cc); err != nil {
		return sendOptions{}, fmt.Errorf("--cc: %w", err)
	}
	if opts.bcc, err = mail.ParseAddressList(bcc); err != nil {
		return sendOptions{}, fmt.Errorf("--bcc: %w", err)
	}
	if strings.TrimSpace(subject) == "" {
		return sendOptions{}, errors.New("--subject is required")
	}
	opts.subject = subject
	return opts, nil
}

func runSend(ctx context.Context, cfg config.Config, opts sendOptions, stdin *os.File) error {
	// The files first: a wrong path should fail before anything else.
	files, err := readFiles(opts.attach)
	if err != nil {
		return err
	}
	st, err := openStore(ctx, cfg)
	if err != nil {
		return err
	}
	defer st.Close()
	acct, err := pickAccount(ctx, cfg, st, opts.from)
	if err != nil {
		return err
	}

	body := opts.body
	if !opts.hasBody {
		var err error
		if body, err = readBody(stdin); err != nil {
			return err
		}
	}

	draft := compose.Draft{
		From:        mail.Address{Email: acct.Address()},
		To:          opts.to,
		Cc:          opts.cc,
		Bcc:         opts.bcc,
		Subject:     opts.subject,
		Body:        body,
		Attachments: files,
	}
	return deliver(ctx, st, acct, draft, opts.dryRun)
}

// readFiles reads the files to attach. Their sizes are checked first, so
// that a wrong path to a huge file fails at once instead of filling memory.
func readFiles(paths []string) ([]compose.Attachment, error) {
	var total int64
	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil {
			return nil, fmt.Errorf("--attach: %w", err)
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("--attach %s: not a file", p)
		}
		total += info.Size()
	}
	if total > compose.MaxAttachments {
		return nil, fmt.Errorf("--attach: the files are %s together; mail servers take at most 25 MB", sizeText(int(total)))
	}

	files := make([]compose.Attachment, 0, len(paths))
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			return nil, fmt.Errorf("--attach: %w", err)
		}
		// The type by the extension, as the system knows it; else guessed
		// from the first bytes (a PDF starts with "%PDF-").
		ct := mime.TypeByExtension(filepath.Ext(p))
		if ct == "" {
			ct = http.DetectContentType(data)
		}
		files = append(files, compose.Attachment{Filename: filepath.Base(p), ContentType: ct, Data: data})
	}
	return files, nil
}

// deliver builds the draft and sends it through the account's SMTP server,
// then puts a copy in Sent unless the server does; or for a dry run it just
// prints it.
func deliver(ctx context.Context, st *store.Store, acct accounts.Account, draft compose.Draft, dryRun bool) error {
	now := time.Now()
	raw, err := compose.Build(draft, now)
	if err != nil {
		return err
	}

	if dryRun {
		fmt.Printf("%s\n--- dry run: nothing was sent (would go to %s) ---\n",
			raw, strings.Join(draft.Recipients(), ", "))
		return nil
	}

	if err := sender.New(acct.SMTP).Send(ctx, draft.From.Email, draft.Recipients(), raw); err != nil {
		return err
	}
	files := ""
	if n := len(draft.Attachments); n > 0 {
		files = fmt.Sprintf(" with %d file(s), %s in all", n, sizeText(len(raw)))
	}
	fmt.Printf("sent to %s%s\n", strings.Join(draft.Recipients(), ", "), files)
	if !acct.SavesSent() {
		return nil
	}
	// The message is out. Failing now would make a script send it again.
	saved, err := saveSent(ctx, st, acct, compose.WithBcc(raw, draft.Bcc), now)
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: no copy could be put in Sent: %v\n", err)
		return nil
	}
	fmt.Printf("saved a copy in %s\n", saved)
	return nil
}

// saveSent puts a copy of a message sent into the account's Sent mailbox,
// over a connection of its own.
func saveSent(ctx context.Context, st *store.Store, acct accounts.Account, msg []byte, date time.Time) (string, error) {
	client, err := imap.Dial(ctx, acct.IMAP)
	if err != nil {
		return "", err
	}
	defer client.Close()
	return actions.New(client, st, acct.ID).SaveSent(ctx, msg, date)
}

// sizeText writes a size for people: "512 B", "48 KB", "3.2 MB".
func sizeText(n int) string {
	switch {
	case n < 1<<10:
		return fmt.Sprintf("%d B", n)
	case n < 1<<20:
		return fmt.Sprintf("%d KB", (n+1<<9)>>10) // rounded
	}
	return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
}

// readBody reads the message text from stdin. When stdin is a terminal it
// says so, instead of waiting silently.
func readBody(stdin *os.File) (string, error) {
	if info, err := stdin.Stat(); err == nil && info.Mode()&os.ModeCharDevice != 0 {
		fmt.Fprintln(os.Stderr, "Type the message; finish with Ctrl+D on an empty line:")
	}
	b, err := io.ReadAll(stdin)
	if err != nil {
		return "", fmt.Errorf("read message from standard input: %w", err)
	}
	return string(b), nil
}
