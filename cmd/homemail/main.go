package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	// The time zone database, built into the program (about 450 KB). The
	// start page counts mail by day in the browser's time zone, and a small
	// container image may have no zone files of its own.
	_ "time/tzdata"

	"github.com/vedranw/homemail/internal/accounts"
	"github.com/vedranw/homemail/internal/actions"
	"github.com/vedranw/homemail/internal/config"
	"github.com/vedranw/homemail/internal/imap"
	"github.com/vedranw/homemail/internal/mail"
	"github.com/vedranw/homemail/internal/search"
	"github.com/vedranw/homemail/internal/store"
	"github.com/vedranw/homemail/internal/syncer"
	"github.com/vedranw/homemail/internal/version"
)

const (
	mailbox   = "INBOX"
	listCount = 20

	shortTimeout = 30 * time.Second
	syncTimeout  = 10 * time.Minute

	usage = `usage: homemail [command]
  list [--account <address>] | show <id> | sync | migrate | serve | version
  users | passwd <username>
  search <words and operators, such as from:john is:unread>
  accounts | add-account <address> [options] | remove-account <address>
  read|unread|star|unstar <id>...
  calendar [--days <number>]
  mailboxes [--account <address>] | move <id> <mailbox> | delete <id>...
  send --to <addresses> --subject <text> [--cc <addresses>] [--body <text>] [--from <address>] [--dry-run]
  reply <id> [--all] [--body <text>] [--dry-run]`
)

// command is one subcommand together with the time it may take. A zero
// timeout means no limit: the command runs until it is stopped.
type command struct {
	run     func(ctx context.Context, cfg config.Config) error
	timeout time.Duration
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

// run holds the program logic so main can turn any error into one exit code.
func run(args []string) error {
	// Needs no configuration: it must work also where there is none yet.
	if len(args) == 1 && (args[0] == "version" || args[0] == "--version") {
		fmt.Println("homemail", version.String())
		return nil
	}

	// Reject bad arguments before touching the network.
	cmd, err := parseArgs(args)
	if err != nil {
		return err
	}

	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	// Ctrl+C (SIGINT) or a polite kill (SIGTERM, also sent by docker stop)
	// cancels ctx; the timeout bounds the whole run.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if cmd.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, cmd.timeout)
		defer cancel()
	}

	return cmd.run(ctx, cfg)
}

// parseArgs turns the command line into a command. No arguments means list.
func parseArgs(args []string) (command, error) {
	if len(args) == 0 {
		return accountCommand("list", nil, list)
	}

	noArgs := func(c command) (command, error) {
		if len(args) != 1 {
			return command{}, fmt.Errorf("%s takes no arguments\n%s", args[0], usage)
		}
		return c, nil
	}

	switch args[0] {
	case "list":
		return accountCommand("list", args[1:], list)
	case "migrate":
		return noArgs(command{run: migrate, timeout: shortTimeout})
	case "sync":
		return noArgs(command{run: syncMailbox, timeout: syncTimeout})
	case "serve":
		return noArgs(command{run: serve}) // no timeout: runs until stopped
	case "show":
		if len(args) != 2 {
			return command{}, fmt.Errorf("show needs exactly one message id\n%s", usage)
		}
		id, err := strconv.ParseInt(args[1], 10, 64)
		if err != nil || id < 1 {
			return command{}, fmt.Errorf("invalid message id %q: must be a positive number", args[1])
		}
		// The function remembers id (a closure).
		run := func(ctx context.Context, cfg config.Config) error {
			return show(ctx, cfg, id)
		}
		return command{run: run, timeout: shortTimeout}, nil
	case "send":
		return parseSend(args[1:])
	case "reply":
		return parseReply(args[1:])
	case "passwd":
		return parsePasswd(args[1:])
	case "search":
		if len(args) < 2 {
			return command{}, fmt.Errorf("search needs something to look for\n%s", usage)
		}
		// The words may come as one argument or several:
		// homemail search from:john "exact phrase"
		q := strings.Join(args[1:], " ")
		run := func(ctx context.Context, cfg config.Config) error {
			return searchMail(ctx, cfg, q)
		}
		return command{run: run, timeout: shortTimeout}, nil
	case "calendar":
		return parseCalendar(args[1:])
	case "accounts":
		return noArgs(command{run: listAccounts, timeout: shortTimeout})
	case "users":
		return noArgs(command{run: listUsers, timeout: shortTimeout})
	case "add-account":
		return parseAddAccount(args[1:])
	case "remove-account":
		if len(args) != 2 {
			return command{}, fmt.Errorf("remove-account needs exactly one address\n%s", usage)
		}
		email := args[1]
		run := func(ctx context.Context, cfg config.Config) error {
			return removeAccount(ctx, cfg, email)
		}
		return command{run: run, timeout: shortTimeout}, nil
	case "mailboxes":
		return accountCommand("mailboxes", args[1:], listMailboxes)
	case "move":
		if len(args) != 3 {
			return command{}, fmt.Errorf("move needs a message id and a mailbox\n%s", usage)
		}
		id, err := strconv.ParseInt(args[1], 10, 64)
		if err != nil || id < 1 {
			return command{}, fmt.Errorf("invalid message id %q: must be a positive number", args[1])
		}
		dest := args[2]
		run := onMessages([]int64{id}, func(ctx context.Context, a *actions.Actions, id int64) error {
			if err := a.Move(ctx, id, dest); err != nil {
				return err
			}
			fmt.Printf("%d: moved to %s\n", id, dest)
			return nil
		})
		return command{run: run, timeout: shortTimeout}, nil
	case "delete":
		ids, err := parseIDs(args[1:])
		if err != nil {
			return command{}, fmt.Errorf("delete: %w\n%s", err, usage)
		}
		run := onMessages(ids, func(ctx context.Context, a *actions.Actions, id int64) error {
			trash, err := a.Delete(ctx, id)
			if err != nil {
				return err
			}
			fmt.Printf("%d: moved to %s\n", id, trash)
			return nil
		})
		return command{run: run, timeout: shortTimeout}, nil
	case "read", "unread", "star", "unstar":
		ids, err := parseIDs(args[1:])
		if err != nil {
			return command{}, fmt.Errorf("%s: %w\n%s", args[0], err, usage)
		}
		return flagCommand(args[0], ids), nil
	default:
		return command{}, fmt.Errorf("unknown command %q\n%s", args[0], usage)
	}
}

// parseIDs reads one or more positive message ids.
func parseIDs(args []string) ([]int64, error) {
	if len(args) == 0 {
		return nil, errors.New("needs at least one message id")
	}
	ids := make([]int64, 0, len(args))
	for _, a := range args {
		id, err := strconv.ParseInt(a, 10, 64)
		if err != nil || id < 1 {
			return nil, fmt.Errorf("invalid message id %q: must be a positive number", a)
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// flagCommand builds read, unread, star and unstar, which differ only in the
// flag they change and whether they turn it on or off.
func flagCommand(name string, ids []int64) command {
	flag, on, done := actions.FlagSeen, true, "marked as read"
	switch name {
	case "unread":
		on, done = false, "marked as unread"
	case "star":
		flag, done = actions.FlagStarred, "starred"
	case "unstar":
		flag, on, done = actions.FlagStarred, false, "unstarred"
	}

	run := onMessages(ids, func(ctx context.Context, a *actions.Actions, id int64) error {
		if err := a.SetFlag(ctx, id, flag, on); err != nil {
			return err
		}
		fmt.Printf("%d: %s\n", id, done)
		return nil
	})
	return command{run: run, timeout: shortTimeout}
}

// onMessages turns a change of messages into a command: for each message it
// finds the account the message belongs to, connects to that account's
// mail server (once for every account) and runs fn there.
func onMessages(ids []int64, fn func(ctx context.Context, a *actions.Actions, id int64) error) func(ctx context.Context, cfg config.Config) error {
	return func(ctx context.Context, cfg config.Config) error {
		st, err := openStore(ctx, cfg)
		if err != nil {
			return err
		}
		defer st.Close()

		byID := map[int64]*actions.Actions{}
		for _, id := range ids {
			ref, err := st.GetMessageRef(ctx, id)
			if err != nil {
				return err
			}
			a := byID[ref.AccountID]
			if a == nil {
				acct, err := accountByID(ctx, cfg, st, ref.AccountID)
				if err != nil {
					return fmt.Errorf("message %d: %w", id, err)
				}
				client, closeIMAP, err := connectIMAP(ctx, acct.IMAP)
				if err != nil {
					return err
				}
				defer closeIMAP()
				a = actions.New(client, st, acct.ID)
				byID[ref.AccountID] = a
			}
			if err := fn(ctx, a, id); err != nil {
				return err
			}
		}
		return nil
	}
}

// listMailboxes prints the mailboxes on the server of an account.
func listMailboxes(ctx context.Context, cfg config.Config, acct accounts.Account, _ *store.Store) error {
	client, closeIMAP, err := connectIMAP(ctx, acct.IMAP)
	if err != nil {
		return err
	}
	defer closeIMAP()

	boxes, err := client.ListMailboxes(ctx)
	if err != nil {
		return err
	}
	for _, b := range boxes {
		fmt.Printf("%-32s %s\n", b.Name, strings.Join(b.Attrs, " "))
	}
	return nil
}

// connectIMAP opens the IMAP connection. The returned function closes it and
// must be called, normally with defer.
func connectIMAP(ctx context.Context, cfg config.IMAP) (*imap.Client, func(), error) {
	client, err := imap.Dial(ctx, cfg)
	if err != nil {
		return nil, nil, err
	}
	closeIMAP := func() {
		if err := client.Close(); err != nil {
			fmt.Fprintln(os.Stderr, "warning: close connection:", err)
		}
	}
	return client, closeIMAP, nil
}

// openStore applies pending migrations and connects to the database.
// The caller must call Close on the result.
func openStore(ctx context.Context, cfg config.Config) (*store.Store, error) {
	if _, err := store.Migrate(ctx, cfg.Database.URL); err != nil {
		return nil, err
	}
	return store.New(ctx, cfg.Database.URL)
}

func migrate(ctx context.Context, cfg config.Config) error {
	n, err := store.Migrate(ctx, cfg.Database.URL)
	if err != nil {
		return err
	}
	if n == 0 {
		fmt.Println("database is up to date")
	} else {
		fmt.Printf("applied %d migration(s)\n", n)
	}
	return nil
}

// syncMailbox syncs every account, its mail and then its calendars, one
// after the other: the one in .env first, then those added with add-account.
func syncMailbox(ctx context.Context, cfg config.Config) error {
	st, err := openStore(ctx, cfg)
	if err != nil {
		return err
	}
	defer st.Close()

	list, skipped, err := accounts.All(ctx, st, cfg)
	if err != nil {
		return err
	}
	if skipped != nil {
		fmt.Fprintln(os.Stderr, "warning:", skipped)
	}
	if len(list) == 0 {
		return errors.New("no mail account yet; add one in the web interface or with: homemail add-account <address>")
	}

	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	var errs []error
	for _, acct := range list {
		log := logger.With("account", acct.ID)
		res, err := runSync(ctx, cfg, acct, st, log, dialer(acct.IMAP), nil)
		switch {
		case errors.Is(err, store.ErrLocked):
			err = errors.New("another sync of this account is running, perhaps the server's; try again in a moment")
		case err != nil:
			err = fmt.Errorf("%d new before the error: %w", res.New, err)
		default:
			fmt.Printf("%s: %d new, %d updated, %d removed\n", acct.Email, res.New, res.Updated, res.Removed)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("sync %s: %w", acct.Email, err))
		}

		if cals := newCalendars(acct, st, log); cals != nil {
			res, err := cals.sync(ctx)
			if err != nil {
				errs = append(errs, fmt.Errorf("sync the calendars of %s: %w", acct.Email, err))
			} else {
				fmt.Printf("%s: %d calendars, %d events new or changed, %d removed\n", acct.Email, res.Calendars, res.Saved, res.Removed)
			}
		}
	}
	return errors.Join(errs...)
}

// connector gives runSync its connection to the mail server, and the
// function to call when the sync is done with it.
type connector func(ctx context.Context) (*imap.Client, func(), error)

// dialer is the connector that logs in anew and closes the connection after,
// for the sync command, which runs once.
func dialer(cfg config.IMAP) connector {
	return func(ctx context.Context) (*imap.Client, func(), error) {
		return connectIMAP(ctx, cfg)
	}
}

// runSync brings the local copy of every mailbox of the account in line with
// its mail server, INBOX first, over the connection connect gives.
// SYNC_MAILBOXES, which names mailboxes as one server calls them, limits only
// the account in .env. onDone, if not nil, hears about each mailbox as it is
// done. The sync command and the server's background sync share this. It
// returns store.ErrLocked if another sync of the account is running, also in
// another process.
func runSync(ctx context.Context, cfg config.Config, acct accounts.Account, st *store.Store, logger *slog.Logger,
	connect connector, onDone func(mailbox string, res syncer.Result)) (syncer.Result, error) {
	unlock, err := st.LockSync(ctx, acct.ID)
	if err != nil {
		return syncer.Result{}, err
	}
	defer unlock()

	client, done, err := connect(ctx)
	if err != nil {
		return syncer.Result{}, err
	}
	defer done()

	opts := syncer.Options{InitialLimit: cfg.Sync.InitialLimit, Logger: logger}
	// More connections, to sync the mailboxes after INBOX side by side.
	opts.Connect = func(ctx context.Context) (syncer.MailSource, func(), error) {
		client, closeIMAP, err := connectIMAP(ctx, acct.IMAP)
		if err != nil {
			return nil, nil, err // not client: a nil *imap.Client would be a MailSource that is not nil
		}
		return client, closeIMAP, nil
	}
	if acct.FromConfig {
		opts.Mailboxes = cfg.Sync.Mailboxes
	}
	return syncer.New(client, st, acct.ID, opts).SyncAll(ctx, onDone)
}

// searchMail prints the newest messages of every account that match q, as
// the search box of the web interface finds them.
func searchMail(ctx context.Context, cfg config.Config, q string) error {
	st, err := openStore(ctx, cfg)
	if err != nil {
		return err
	}
	defer st.Close()

	accounts, err := st.ListAccounts(ctx)
	if err != nil {
		return err
	}
	ids := make([]int64, len(accounts))
	for i, a := range accounts {
		ids[i] = a.ID
	}
	found, err := st.Search(ctx, ids, search.Parse(q), listCount, store.Cursor{})
	if err != nil {
		return err
	}
	if len(found) == 0 {
		fmt.Println("(nothing found)")
		return nil
	}
	for _, m := range found {
		fmt.Printf("%7d %s  %s  %s  %s  [%s]\n", m.ID, flagMarks(m.Flags), formatDate(m.SentAt), m.From, m.Subject, m.Mailbox)
	}
	if len(found) == listCount {
		fmt.Printf("(the newest %d; say more to find fewer)\n", listCount)
	}
	return nil
}

// list prints the newest messages of an account's INBOX.
func list(ctx context.Context, cfg config.Config, acct accounts.Account, st *store.Store) error {
	accountID := acct.ID
	mb, err := st.GetMailbox(ctx, accountID, mailbox)
	if errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("%s has not been synced yet; run: homemail sync", mailbox)
	}
	if err != nil {
		return err
	}

	msgs, err := st.ListMessages(ctx, mb.ID, listCount, store.Cursor{})
	if err != nil {
		return err
	}
	if len(msgs) == 0 {
		fmt.Println("(no messages)")
		return nil
	}
	for _, m := range msgs {
		fmt.Printf("%7d %s  %s  %s  %s\n", m.ID, flagMarks(m.Flags), formatDate(m.SentAt), m.From, m.Subject)
	}
	return nil
}

func show(ctx context.Context, cfg config.Config, id int64) error {
	st, err := openStore(ctx, cfg)
	if err != nil {
		return err
	}
	defer st.Close()

	msg, err := st.GetMessage(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("there is no message with id %d (ids are shown by: homemail list)", id)
	}
	if err != nil {
		return err
	}

	printMessage(os.Stdout, msg)
	return nil
}

func printMessage(w io.Writer, m *store.StoredMessage) {
	fmt.Fprintf(w, "From:    %s\n", m.From)
	fmt.Fprintf(w, "To:      %s\n", joinAddresses(m.To))
	if len(m.Cc) > 0 {
		fmt.Fprintf(w, "Cc:      %s\n", joinAddresses(m.Cc))
	}
	fmt.Fprintf(w, "Date:    %s\n", formatDate(m.SentAt))
	fmt.Fprintf(w, "Subject: %s\n", m.Subject)
	fmt.Fprintf(w, "ID:      %s\n", m.MessageID)
	fmt.Fprintln(w)

	text := mail.PlainText(&mail.Message{TextBody: m.TextBody, HTMLBody: m.HTMLBody})
	if text = strings.TrimRight(text, "\r\n"); text != "" {
		fmt.Fprintln(w, text)
	} else {
		fmt.Fprintln(w, "(no text)")
	}

	if len(m.Attachments) > 0 {
		fmt.Fprintf(w, "\nAttachments (%d):\n", len(m.Attachments))
		for _, a := range m.Attachments {
			kind := ""
			if a.Inline {
				kind = " [inline]"
			}
			fmt.Fprintf(w, "  %s  %s  %d bytes%s\n", a.Filename, a.ContentType, a.Size, kind)
		}
	}
}

// joinAddresses formats addresses as "Name <addr>, addr2".
func joinAddresses(list []mail.Address) string {
	parts := make([]string, 0, len(list))
	for _, a := range list {
		parts = append(parts, a.String())
	}
	return strings.Join(parts, ", ")
}

// flagMarks is a two-character summary of a message's flags for list output:
// N = not read yet, * = starred.
func flagMarks(flags []string) string {
	marks := []byte("  ")
	if !slices.Contains(flags, `\Seen`) {
		marks[0] = 'N'
	}
	if slices.Contains(flags, `\Flagged`) {
		marks[1] = '*'
	}
	return string(marks)
}

// formatDate shows a message date in local time; a message without a Date
// header has the zero time.
func formatDate(t time.Time) string {
	if t.IsZero() {
		return "(no date)       "
	}
	return t.Local().Format("2006-01-02 15:04")
}
