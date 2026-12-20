// Package accounts adds mail accounts, and turns the stored ones into the
// settings the IMAP and SMTP code logs in with.
//
// The account in .env stays there. Every other one is kept in the database,
// its password encrypted with SECRET_KEY (see internal/secret).
package accounts

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/mail"
	"os"
	"strings"
	"sync"

	"github.com/vedranw/homemail/internal/config"
	"github.com/vedranw/homemail/internal/imap"
	"github.com/vedranw/homemail/internal/secret"
	"github.com/vedranw/homemail/internal/sender"
	"github.com/vedranw/homemail/internal/store"
)

// Errors a caller may want to tell apart, for example to answer with the
// right HTTP status. They are wrapped, so compare with errors.Is.
var (
	// ErrNoKey is returned when an account's password is to be encrypted
	// or decrypted but SECRET_KEY is not set.
	ErrNoKey = errors.New("no secret key for the passwords of mail accounts: the server could not make one (see its log); " +
		"or set SECRET_KEY in .env, made with: openssl rand -base64 32")
	// ErrInvalid means what was given to add an account is not usable: not
	// an address, an empty password, a missing server.
	ErrInvalid = errors.New("invalid account settings")
	// ErrLogin means a server refused the login or could not be reached.
	ErrLogin = errors.New("login failed")
	// ErrFromConfig is returned for removing the account set up in .env:
	// it would come back the next time the program starts.
	ErrFromConfig = errors.New("this account is set up in .env; take it out there")
	// ErrBadOrder is returned for an order of the accounts that does not
	// name each of them once: one was added or removed meanwhile.
	ErrBadOrder = errors.New("the order must name every account once")
)

// CheckOrder reports whether order names each of the accounts in have
// exactly once, and nothing else; else an error wrapping ErrBadOrder.
func CheckOrder(have, order []int64) error {
	if len(order) != len(have) {
		return fmt.Errorf("%w: %d accounts named, there are %d", ErrBadOrder, len(order), len(have))
	}
	left := make(map[int64]bool, len(have))
	for _, id := range have {
		left[id] = true
	}
	for _, id := range order {
		if !left[id] {
			return fmt.Errorf("%w: account %d is unknown or named twice", ErrBadOrder, id)
		}
		delete(left, id)
	}
	return nil
}

// Input is what someone gives to add an account. Only Email and Password are
// needed; empty server fields are guessed (see Guess), and an empty Username
// is the address.
type Input struct {
	Email    string
	Password string
	Name     string
	Username string
	Owner    int64 // the user whose account it is; 0 for none yet

	IMAPHost     string
	IMAPPort     int
	SMTPHost     string
	SMTPPort     int
	SMTPSecurity string
}

// Prepare turns Input into an Account, ready for Check and Add: it guesses
// the servers that are not given. r may be nil, to skip the MX lookup.
func Prepare(ctx context.Context, r Resolver, in Input) (Account, error) {
	servers, err := Guess(ctx, r, in.Email)
	if err != nil {
		return Account{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if in.IMAPHost != "" {
		servers.IMAPHost = strings.TrimSpace(in.IMAPHost)
	}
	if in.IMAPPort != 0 {
		servers.IMAPPort = in.IMAPPort
	}
	if in.SMTPHost != "" {
		servers.SMTPHost = strings.TrimSpace(in.SMTPHost)
	}
	if in.SMTPPort != 0 {
		servers.SMTPPort = in.SMTPPort
	}
	if in.SMTPSecurity != "" {
		servers.SMTPSecurity = in.SMTPSecurity
	}
	a, err := New(in.Email, in.Name, in.Username, in.Password, servers)
	a.Owner = in.Owner
	return a, err
}

// Account is an account with everything needed to log in to its servers.
type Account struct {
	ID    int64
	Email string
	Name  string
	IMAP  config.IMAP
	SMTP  config.SMTP
	// FromConfig is true for the account set up in .env.
	FromConfig bool
	// Owner is the user whose account it is, the only one who sees it; 0
	// for none yet (the account in .env before the first user), which the
	// admins see.
	Owner int64
	// SaveSent is the user's choice of whether sent mail is copied into
	// Sent; nil if they made none. See SavesSent.
	SaveSent *bool
}

// SavesSent reports whether HomeMail puts a copy of every message sent from
// the account into its Sent mailbox: as the user chose, or else unless the
// mail server does it by itself. Gmail does; most others, Dovecot among
// them, keep only what a mail program puts there.
func (a Account) SavesSent() bool {
	if a.SaveSent != nil {
		return *a.SaveSent
	}
	switch strings.ToLower(a.IMAP.Host) {
	case "imap.gmail.com", "imap.googlemail.com":
		return false
	}
	return true
}

// New is what it takes to add an account. Username may be empty: most
// providers log in with the address.
func New(email, name, username, password string, s Servers) (Account, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	if addr, err := mail.ParseAddress(email); err != nil || addr.Address != email {
		return Account{}, fmt.Errorf("%w: %q is not an e-mail address", ErrInvalid, email)
	}
	if password == "" {
		return Account{}, fmt.Errorf("%w: the password is empty", ErrInvalid)
	}
	if username = strings.TrimSpace(username); username == "" {
		username = email
	}
	smtp := config.SMTP{Host: s.SMTPHost, Port: s.SMTPPort, Username: username, Password: password}
	switch s.SMTPSecurity {
	case store.SMTPTLS:
		smtp.TLS = true
	case store.SMTPStartTLS:
		smtp.StartTLS = true
	case store.SMTPPlain:
	default:
		return Account{}, fmt.Errorf("%w: SMTP security %q: use %s, %s or %s",
			ErrInvalid, s.SMTPSecurity, store.SMTPTLS, store.SMTPStartTLS, store.SMTPPlain)
	}
	if s.IMAPHost == "" || s.SMTPHost == "" || !validPort(s.IMAPPort) || !validPort(s.SMTPPort) {
		return Account{}, fmt.Errorf("%w: a server or port is missing", ErrInvalid)
	}
	return Account{
		Email: email,
		Name:  strings.TrimSpace(name),
		IMAP:  config.IMAP{Host: s.IMAPHost, Port: s.IMAPPort, Username: username, Password: password, TLS: s.IMAPTLS},
		SMTP:  smtp,
	}, nil
}

func validPort(p int) bool { return p >= 1 && p <= 65535 }

// LoginError is what Check returns when a server refused the login or could
// not be reached. It says how each of the two went, so a form can say what
// to fix. It matches ErrLogin with errors.Is.
type LoginError struct {
	IMAPHost, SMTPHost string
	IMAP, SMTP         error // nil for the one that worked
}

func (e *LoginError) Error() string {
	var parts []string
	if e.IMAP != nil {
		parts = append(parts, fmt.Sprintf("IMAP %s: %v", e.IMAPHost, e.IMAP))
	}
	if e.SMTP != nil {
		parts = append(parts, fmt.Sprintf("SMTP %s: %v", e.SMTPHost, e.SMTP))
	}
	return "login failed: " + strings.Join(parts, "; ")
}

// Is makes errors.Is(err, ErrLogin) true for a *LoginError.
func (e *LoginError) Is(target error) bool { return target == ErrLogin }

// Check logs in to the account's IMAP and SMTP servers, both at once, and
// out again, without changing or sending anything: whether the servers and
// the password are right. A failure is a *LoginError.
func Check(ctx context.Context, a Account) error {
	// Two goroutines: the two logins take a second or two each, and nothing
	// makes one wait for the other. WaitGroup.Go starts a function and
	// counts it; Wait returns when every one has returned.
	var (
		wg      sync.WaitGroup
		imapErr error
		smtpErr error
	)
	wg.Go(func() {
		c, err := imap.Dial(ctx, a.IMAP)
		if err == nil {
			_ = c.Close()
		}
		imapErr = err
	})
	wg.Go(func() {
		smtpErr = sender.New(a.SMTP).Check(ctx)
	})
	wg.Wait()

	if imapErr == nil && smtpErr == nil {
		return nil
	}
	return &LoginError{IMAPHost: a.IMAP.Host, SMTPHost: a.SMTP.Host, IMAP: imapErr, SMTP: smtpErr}
}

// What went wrong with a login, as Problem names it.
const (
	ProblemPassword    = "password"    // the server said no: wrong password, or an app password is needed
	ProblemUnreachable = "unreachable" // no such server, or it did not answer on that port
	ProblemSecurity    = "security"    // TLS did not work: the wrong port for it, or STARTTLS missing
	ProblemOther       = "other"
)

// Problem names what went wrong with a login, so that a form can say what
// to fix; "" for nil.
func Problem(err error) string {
	var (
		dns     *net.DNSError
		op      *net.OpError
		record  tls.RecordHeaderError
		cert    *tls.CertificateVerificationError
		unknown x509.UnknownAuthorityError
	)
	switch {
	case err == nil:
		return ""
	case errors.Is(err, imap.ErrLoginRefused), errors.Is(err, sender.ErrLoginRefused):
		return ProblemPassword
	// TLS spoken to a port that does not speak it, a certificate that does
	// not fit, or a server that does not offer STARTTLS.
	case errors.As(err, &record), errors.As(err, &cert), errors.As(err, &unknown),
		strings.Contains(err.Error(), "starttls"), strings.Contains(err.Error(), "tls:"):
		return ProblemSecurity
	case errors.As(err, &dns), errors.As(err, &op),
		errors.Is(err, context.DeadlineExceeded), errors.Is(err, os.ErrDeadlineExceeded):
		return ProblemUnreachable
	default:
		return ProblemOther
	}
}

// Store is the part of the database accounts need.
type Store interface {
	CreateAccount(ctx context.Context, a store.Account) (int64, error)
	AdoptAccount(ctx context.Context, id int64, a store.Account) error
	GetAccountByEmail(ctx context.Context, email string) (store.Account, error)
}

// Place decides where a new account with this address is stored: as a new
// one (0), or, for a former .env account, in its place, with the mail
// stored for it (its id): taking an account out of .env and adding it in
// the web interface keeps its mail. Any other account with the address
// gives store.ErrExists, as does a former .env account of another user than
// owner. Call it before Check, which takes seconds.
func Place(ctx context.Context, db Store, cfg config.Config, email string, owner int64) (int64, error) {
	existing, err := db.GetAccountByEmail(ctx, email)
	if errors.Is(err, store.ErrNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	inEnv := cfg.HasAccount() && strings.EqualFold(existing.Email, cfg.IMAP.Username)
	if existing.FromConfig() && !inEnv && (existing.UserID == 0 || existing.UserID == owner) {
		return existing.ID, nil
	}
	return 0, fmt.Errorf("account %s: %w", email, store.ErrExists)
}

// Save stores the account with its password encrypted, as a new one, or in
// the place of the former .env account with the id from Place, and returns
// its id. It does not log in; call Check first.
func Save(ctx context.Context, db Store, box *secret.Box, place int64, a Account) (int64, error) {
	if box == nil {
		return 0, ErrNoKey
	}
	sa := sealed(box, a)
	if place != 0 {
		if err := db.AdoptAccount(ctx, place, sa); err != nil {
			return 0, err
		}
		return place, nil
	}
	return db.CreateAccount(ctx, sa)
}

// Add stores the account as a new one; see Save. store.ErrExists means an
// account with the address is there already.
func Add(ctx context.Context, db Store, box *secret.Box, a Account) (int64, error) {
	return Save(ctx, db, box, 0, a)
}

// sealed is the account as the database keeps it, the password encrypted.
func sealed(box *secret.Box, a Account) store.Account {
	s := a.Servers()
	return store.Account{
		Email:        a.Email,
		Name:         a.Name,
		Username:     a.IMAP.Username,
		IMAPHost:     s.IMAPHost,
		IMAPPort:     s.IMAPPort,
		IMAPTLS:      s.IMAPTLS,
		SMTPHost:     s.SMTPHost,
		SMTPPort:     s.SMTPPort,
		SMTPSecurity: s.SMTPSecurity,
		UserID:       a.Owner,
		// The address is the context: this ciphertext decrypts only as the
		// password of this account.
		Password: box.Seal([]byte(a.IMAP.Password), a.Email),
	}
}

// Open turns a stored account into one that can log in. The account from
// the configuration gets its settings from cfg; the others have their
// password decrypted with box.
func Open(a store.Account, cfg config.Config, box *secret.Box) (Account, error) {
	if a.FromConfig() {
		return Account{ID: a.ID, Email: a.Email, Name: a.Name, IMAP: cfg.IMAP, SMTP: cfg.SMTP, FromConfig: true, Owner: a.UserID, SaveSent: a.SaveSent}, nil
	}
	if box == nil {
		return Account{}, fmt.Errorf("account %s: %w", a.Email, ErrNoKey)
	}
	password, err := box.Open(a.Password, a.Email)
	if err != nil {
		return Account{}, fmt.Errorf("account %s: %w", a.Email, err)
	}
	opened, err := New(a.Email, a.Name, a.Username, string(password), Servers{
		IMAPHost: a.IMAPHost, IMAPPort: a.IMAPPort, IMAPTLS: a.IMAPTLS,
		SMTPHost: a.SMTPHost, SMTPPort: a.SMTPPort, SMTPSecurity: a.SMTPSecurity,
	})
	if err != nil {
		return Account{}, fmt.Errorf("account %s: %w", a.Email, err)
	}
	opened.ID = a.ID
	opened.Owner = a.UserID
	opened.SaveSent = a.SaveSent
	return opened, nil
}

// Servers returns where the account's mail is.
func (a Account) Servers() Servers {
	security := store.SMTPPlain
	switch {
	case a.SMTP.TLS:
		security = store.SMTPTLS
	case a.SMTP.StartTLS:
		security = store.SMTPStartTLS
	}
	return Servers{
		IMAPHost: a.IMAP.Host, IMAPPort: a.IMAP.Port, IMAPTLS: a.IMAP.TLS,
		SMTPHost: a.SMTP.Host, SMTPPort: a.SMTP.Port, SMTPSecurity: security,
	}
}

// Address is the account's own address: the sender of what it sends, and
// how mail sent by the user is told from mail received. For the account in
// .env that is the SMTP login, as before there were more accounts.
func (a Account) Address() string {
	if a.FromConfig {
		return a.SMTP.Username
	}
	return a.Email
}

// AllStore is the part of the database All needs.
type AllStore interface {
	UpsertAccount(ctx context.Context, email, imapHost string) (int64, error)
	ListAccounts(ctx context.Context) ([]store.Account, error)
}

// All returns every account, ready to log in, in the order chosen in the
// web interface. Until one is chosen, the one in .env comes first, if there
// is one (it is created in the database the first time), then the added
// ones, oldest first. An account that cannot be opened, for want of
// the right SECRET_KEY or because it left .env, is left out and reported in
// skipped; the others are still returned. err is for the database failing.
func All(ctx context.Context, db AllStore, cfg config.Config) (list []Account, skipped error, err error) {
	var configID int64
	if cfg.HasAccount() {
		if configID, err = db.UpsertAccount(ctx, cfg.IMAP.Username, cfg.IMAP.Host); err != nil {
			return nil, nil, err
		}
	}
	stored, err := db.ListAccounts(ctx)
	if err != nil {
		return nil, nil, err
	}
	var box *secret.Box
	if cfg.SecretKey != nil {
		if box, err = secret.New(cfg.SecretKey); err != nil {
			return nil, nil, err
		}
	}

	var errs []error
	for _, sa := range stored {
		if sa.FromConfig() && sa.ID != configID {
			// An account from .env that is not there now: its password
			// went with it. Its mail is still stored.
			errs = append(errs, fmt.Errorf("account %s: no longer in .env; add it in the web interface "+
				"to go on with its mail stored here, or remove it with: homemail remove-account %s", sa.Email, sa.Email))
			continue
		}
		a, err := Open(sa, cfg, box)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if a.FromConfig && sa.Position == 0 {
			list = append([]Account{a}, list...) // never put in order: first, whatever its id
		} else {
			list = append(list, a)
		}
	}
	return list, errors.Join(errs...), nil
}
