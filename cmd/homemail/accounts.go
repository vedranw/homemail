package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"

	"golang.org/x/term"

	"github.com/vedranw/homemail/internal/accounts"
	"github.com/vedranw/homemail/internal/config"
	"github.com/vedranw/homemail/internal/secret"
	"github.com/vedranw/homemail/internal/store"
)

const addAccountUsage = `usage: homemail add-account <address> [--user <username>] [--name <text>]
         [--username <name>] [--imap-host <host>] [--imap-port <port>]
         [--smtp-host <host>] [--smtp-port <port>] [--smtp-security tls|starttls|plain]
  Adds a mail account. The servers are guessed from the address; the options
  change the guess. It asks for the password (for Gmail an app password),
  logs in to both servers to check it, and stores it encrypted with the
  secret key: SECRET_KEY, or the one kept in SECRET_KEY_FILE, made the first
  time it is needed. Nothing is downloaded yet. The account is the admin's,
  or with --user that user's: only they see it in the web interface.`

// addAccountOptions are the settings of one add-account command line.
type addAccountOptions struct {
	email, name, username string
	user                  string // whose account it is; "" for the admin
	imapHost, smtpHost    string
	imapPort, smtpPort    int
	smtpSecurity          string
}

func parseAddAccount(args []string) (command, error) {
	opts, err := parseAddAccountOptions(args)
	if err != nil {
		return command{}, fmt.Errorf("add-account: %w\n%s", err, addAccountUsage)
	}
	run := func(ctx context.Context, cfg config.Config) error {
		return runAddAccount(ctx, cfg, opts, os.Stdin, os.Stderr)
	}
	return command{run: run, timeout: passwdTimeout}, nil
}

func parseAddAccountOptions(args []string) (addAccountOptions, error) {
	var opts addAccountOptions
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return opts, errors.New("the address comes first")
	}
	opts.email = args[0]

	fs := flag.NewFlagSet("add-account", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&opts.user, "user", "", "")
	fs.StringVar(&opts.name, "name", "", "")
	fs.StringVar(&opts.username, "username", "", "")
	fs.StringVar(&opts.imapHost, "imap-host", "", "")
	fs.IntVar(&opts.imapPort, "imap-port", 0, "")
	fs.StringVar(&opts.smtpHost, "smtp-host", "", "")
	fs.IntVar(&opts.smtpPort, "smtp-port", 0, "")
	fs.StringVar(&opts.smtpSecurity, "smtp-security", "", "")
	if err := fs.Parse(args[1:]); err != nil {
		return opts, err
	}
	if fs.NArg() > 0 {
		return opts, fmt.Errorf("unexpected %q", fs.Arg(0))
	}
	return opts, nil
}

func runAddAccount(ctx context.Context, cfg config.Config, opts addAccountOptions, in *os.File, out io.Writer) error {
	// Before asking for anything: without a key the password cannot be
	// kept. Without SECRET_KEY one is made, as serve does.
	made, err := cfg.EnsureSecretKey()
	if err != nil {
		return err
	}
	if made {
		fmt.Fprintf(out, "made a new secret key in %s; back it up with the database\n", cfg.SecretKeyFile)
	}
	box, err := secret.New(cfg.SecretKey)
	if err != nil {
		return err
	}
	st, err := openStore(ctx, cfg)
	if err != nil {
		return err
	}
	defer st.Close()

	owner, err := accountOwner(ctx, st, opts.user)
	if err != nil {
		return err
	}
	// A former .env account with the address is taken over, with its mail.
	place, err := accounts.Place(ctx, st, cfg, opts.email, owner)
	if errors.Is(err, store.ErrExists) {
		return fmt.Errorf("%s is added already; see: homemail accounts", opts.email)
	}
	if err != nil {
		return err
	}

	servers, err := accounts.Guess(ctx, net.DefaultResolver, opts.email)
	if err != nil {
		return err
	}
	if opts.imapHost != "" {
		servers.IMAPHost = opts.imapHost
	}
	if opts.imapPort != 0 {
		servers.IMAPPort = opts.imapPort
	}
	if opts.smtpHost != "" {
		servers.SMTPHost = opts.smtpHost
	}
	if opts.smtpPort != 0 {
		servers.SMTPPort = opts.smtpPort
	}
	if opts.smtpSecurity != "" {
		servers.SMTPSecurity = opts.smtpSecurity
	}
	fmt.Fprintf(out, "IMAP %s:%d, SMTP %s:%d %s\n",
		servers.IMAPHost, servers.IMAPPort, servers.SMTPHost, servers.SMTPPort, servers.SMTPSecurity)

	password, err := readPassword(in, out, "Password for "+opts.email+": ")
	if err != nil {
		return err
	}
	a, err := accounts.New(opts.email, opts.name, opts.username, password, servers)
	if err != nil {
		return err
	}
	a.Owner = owner

	fmt.Fprint(out, "Logging in to both servers... ")
	if err := accounts.Check(ctx, a); err != nil {
		fmt.Fprintln(out, "failed")
		return fmt.Errorf("%w\nNothing was stored. Check the password (Gmail, iCloud and Yahoo need an app password) or the servers", err)
	}
	fmt.Fprintln(out, "ok")

	id, err := accounts.Save(ctx, st, box, place, a)
	if err != nil {
		return err
	}
	if place != 0 {
		fmt.Printf("account %d: %s taken over from .env, with its mail\n", id, a.Email)
	} else {
		fmt.Printf("account %d: %s added\n", id, a.Email)
	}
	return nil
}

// accountOwner returns the id of the user named, or without a name the
// admin's: 0 when there is no user yet, and the first one takes the account.
func accountOwner(ctx context.Context, st *store.Store, username string) (int64, error) {
	if username == "" {
		return st.AdminID(ctx)
	}
	u, err := st.GetUser(ctx, username)
	if errors.Is(err, store.ErrNotFound) {
		return 0, fmt.Errorf("there is no user %s; see: homemail users", store.NormalizeUsername(username))
	}
	return u.ID, err
}

// readPassword reads a password once. On a terminal what is typed is not
// shown; from a pipe it is the first line.
func readPassword(in *os.File, prompt io.Writer, label string) (string, error) {
	fd := int(in.Fd())
	if !term.IsTerminal(fd) {
		return firstLine(in)
	}
	fmt.Fprint(prompt, label)
	b, err := term.ReadPassword(fd)
	fmt.Fprintln(prompt)
	if err != nil {
		return "", fmt.Errorf("read password: %w", err)
	}
	return string(b), nil
}

// listAccounts prints every account and where its mail is.
func listAccounts(ctx context.Context, cfg config.Config) error {
	st, err := openStore(ctx, cfg)
	if err != nil {
		return err
	}
	defer st.Close()

	list, err := st.ListAccounts(ctx)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		fmt.Println("no accounts yet; the one in .env is added by the first sync or serve")
		return nil
	}
	users, err := st.ListUsers(ctx)
	if err != nil {
		return err
	}
	names := make(map[int64]string, len(users))
	for _, u := range users {
		names[u.ID] = u.Username
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tADDRESS\tNAME\tUSER\tIMAP\tSMTP\tSET UP IN")
	for _, a := range list {
		imapAddr := net.JoinHostPort(a.IMAPHost, strconv.Itoa(a.IMAPPort))
		smtpAddr := net.JoinHostPort(a.SMTPHost, strconv.Itoa(a.SMTPPort)) + " " + a.SMTPSecurity
		where := "database"
		if a.FromConfig() {
			// Its settings are the ones in .env, not the columns.
			imapAddr = net.JoinHostPort(cfg.IMAP.Host, strconv.Itoa(cfg.IMAP.Port))
			smtpAddr = net.JoinHostPort(cfg.SMTP.Host, strconv.Itoa(cfg.SMTP.Port))
			where = ".env"
		}
		owner := names[a.UserID]
		if owner == "" {
			owner = "-" // nobody yet: the first user takes it
		}
		fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\t%s\t%s\n", a.ID, a.Email, a.Name, owner, imapAddr, smtpAddr, where)
	}
	return w.Flush()
}

// listUsers prints who may log in to the web interface.
func listUsers(ctx context.Context, cfg config.Config) error {
	st, err := openStore(ctx, cfg)
	if err != nil {
		return err
	}
	defer st.Close()

	list, err := st.ListUsers(ctx)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		fmt.Println("no users yet; make one with: homemail passwd <username>")
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tUSERNAME\tADMIN\tACCOUNTS\tCREATED\tPASSWORD")
	for _, u := range list {
		admin, password := "", "own"
		if u.IsAdmin {
			admin = "yes"
		}
		if u.MustChangePassword {
			password = "to be changed"
		}
		fmt.Fprintf(w, "%d\t%s\t%s\t%d\t%s\t%s\n", u.ID, u.Username, admin, u.Accounts, u.CreatedAt.Format("2006-01-02"), password)
	}
	return w.Flush()
}

// removeAccount deletes an added account and its local copy of the mail.
// Nothing changes on the mail server.
func removeAccount(ctx context.Context, cfg config.Config, email string) error {
	st, err := openStore(ctx, cfg)
	if err != nil {
		return err
	}
	defer st.Close()

	a, err := st.GetAccountByEmail(ctx, email)
	if err != nil {
		return err
	}
	if strings.EqualFold(a.Email, cfg.IMAP.Username) {
		return fmt.Errorf("%s is set up in .env; it comes back with the next sync while it is there", a.Email)
	}
	if err := st.DeleteAccount(ctx, a.ID); err != nil {
		return err
	}
	fmt.Printf("account %d: %s removed, with its local copy; nothing changed on the mail server\n", a.ID, a.Email)
	return nil
}

// accountCommand builds a command that works on one account: the one named
// with --account <address>, or the first one, from .env if there is one.
// It opens the database for run and closes it afterwards.
func accountCommand(name string, args []string, run func(ctx context.Context, cfg config.Config, acct accounts.Account, st *store.Store) error) (command, error) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	email := fs.String("account", "", "")
	if err := fs.Parse(args); err != nil {
		return command{}, fmt.Errorf("%s: %w\n%s", name, err, usage)
	}
	if fs.NArg() > 0 {
		return command{}, fmt.Errorf("%s takes no arguments but --account <address>\n%s", name, usage)
	}
	return command{
		run: func(ctx context.Context, cfg config.Config) error {
			st, err := openStore(ctx, cfg)
			if err != nil {
				return err
			}
			defer st.Close()
			acct, err := pickAccount(ctx, cfg, st, *email)
			if err != nil {
				return err
			}
			return run(ctx, cfg, acct, st)
		},
		timeout: shortTimeout,
	}, nil
}

// pickAccount returns the account with the address, or with "" the first
// one: the one in .env if there is one, else the oldest added.
func pickAccount(ctx context.Context, cfg config.Config, st *store.Store, email string) (accounts.Account, error) {
	list, skipped, err := accounts.All(ctx, st, cfg)
	if err != nil {
		return accounts.Account{}, err
	}
	for _, a := range list {
		if email == "" || strings.EqualFold(a.Email, email) {
			return a, nil
		}
	}
	if email == "" {
		return accounts.Account{}, errors.New("no mail account yet; add one in the web interface or with: homemail add-account <address>")
	}
	if skipped != nil {
		return accounts.Account{}, fmt.Errorf("no account %s that can log in: %w", email, skipped)
	}
	return accounts.Account{}, fmt.Errorf("no account %s; see: homemail accounts", email)
}

// accountByID returns the account with the id, ready to log in.
func accountByID(ctx context.Context, cfg config.Config, st *store.Store, id int64) (accounts.Account, error) {
	list, skipped, err := accounts.All(ctx, st, cfg)
	if err != nil {
		return accounts.Account{}, err
	}
	for _, a := range list {
		if a.ID == id {
			return a, nil
		}
	}
	if skipped != nil {
		return accounts.Account{}, fmt.Errorf("its account cannot log in: %w", skipped)
	}
	return accounts.Account{}, fmt.Errorf("account %d: %w", id, store.ErrNotFound)
}
