package accounts

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/vedranw/homemail/internal/config"
	"github.com/vedranw/homemail/internal/imap"
	"github.com/vedranw/homemail/internal/secret"
	"github.com/vedranw/homemail/internal/sender"
	"github.com/vedranw/homemail/internal/store"
)

// fakeResolver answers MX lookups from a map.
type fakeResolver map[string][]*net.MX

func (f fakeResolver) LookupMX(_ context.Context, name string) ([]*net.MX, error) {
	if mx, ok := f[name]; ok {
		return mx, nil
	}
	return nil, errors.New("no such host")
}

func TestGuess(t *testing.T) {
	r := fakeResolver{
		"company.example": {{Host: "ASPMX.L.GOOGLE.COM.", Pref: 1}},
		"firm.example":    {{Host: "firm-example.mail.protection.outlook.com.", Pref: 0}},
		"own.example":     {{Host: "mx.own.example.", Pref: 10}},
	}
	tests := []struct {
		email string
		want  Servers
	}{
		{"Jane@Gmail.com", gmail.servers},
		{"jane@icloud.com", icloud.servers},
		{"jane@company.example", gmail.servers},  // Google Workspace, found by MX
		{"jane@firm.example", microsoft.servers}, // Microsoft 365, found by MX
		{"jane@own.example", Servers{"imap.own.example", 993, true, "smtp.own.example", 465, store.SMTPTLS}},
		{"jane@nomx.example", Servers{"imap.nomx.example", 993, true, "smtp.nomx.example", 465, store.SMTPTLS}},
	}
	for _, tt := range tests {
		got, err := Guess(context.Background(), r, tt.email)
		if err != nil || got != tt.want {
			t.Errorf("Guess(%q) = %+v, %v; want %+v", tt.email, got, err, tt.want)
		}
	}
	for _, bad := range []string{"jane", "jane@", "a@b@c"} {
		if _, err := Guess(context.Background(), nil, bad); !errors.Is(err, ErrNoDomain) {
			t.Errorf("Guess(%q): err = %v, want ErrNoDomain", bad, err)
		}
	}
}

func TestDiscoverProvider(t *testing.T) {
	r := fakeResolver{"company.example": {{Host: "aspmx.l.google.com.", Pref: 1}}}
	tests := []struct {
		email       string
		id          string
		appPassword bool
		unsupported bool
	}{
		{"jane@gmail.com", "gmail", true, false},
		{"jane@company.example", "google-workspace", true, false},
		{"jane@hotmail.com", "microsoft", false, true},
		{"jane@gmx.net", "gmx", false, false},
		{"jane@own.example", "", false, false},
	}
	for _, tt := range tests {
		d, err := Discover(context.Background(), r, tt.email)
		if err != nil {
			t.Fatal(err)
		}
		p := d.Provider
		if p.ID != tt.id || p.AppPassword != tt.appPassword || p.Unsupported != tt.unsupported {
			t.Errorf("Discover(%q).Provider = %+v", tt.email, p)
		}
		if p.ID != "" && (p.Name == "" || (p.AppPassword && len(p.Steps) == 0)) {
			t.Errorf("Discover(%q): provider %q has no name or no steps", tt.email, p.ID)
		}
	}
}

func TestNew(t *testing.T) {
	a, err := New(" Jane@Work.example ", " Work ", "", "app password", icloud.servers)
	if err != nil {
		t.Fatal(err)
	}
	if a.Email != "jane@work.example" || a.Name != "Work" || a.IMAP.Username != "jane@work.example" ||
		a.SMTP.Username != "jane@work.example" || a.SMTP.Password != "app password" {
		t.Errorf("account = %+v", a)
	}
	if a.SMTP.TLS || !a.SMTP.StartTLS || a.SMTP.Port != 587 {
		t.Errorf("SMTP = %+v, want STARTTLS on 587 as for iCloud", a.SMTP)
	}

	noHost := gmail.servers
	noHost.SMTPHost = ""
	badSecurity := gmail.servers
	badSecurity.SMTPSecurity = "ssl"
	for name, f := range map[string]func() (Account, error){
		"not an address": func() (Account, error) { return New("jane", "", "", "pw", gmail.servers) },
		"empty password": func() (Account, error) { return New("jane@gmail.com", "", "", "", gmail.servers) },
		"missing server": func() (Account, error) { return New("jane@gmail.com", "", "", "pw", noHost) },
		"bad security":   func() (Account, error) { return New("jane@gmail.com", "", "", "pw", badSecurity) },
	} {
		if _, err := f(); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", name, err)
		}
	}
}

func TestPrepare(t *testing.T) {
	// Guessed, with the SMTP port and security given.
	a, err := Prepare(context.Background(), nil, Input{
		Email: "jane@own.example", Password: "pw", SMTPPort: 587, SMTPSecurity: store.SMTPStartTLS,
	})
	if err != nil {
		t.Fatal(err)
	}
	if a.IMAP.Host != "imap.own.example" || a.SMTP.Host != "smtp.own.example" || a.SMTP.Port != 587 || !a.SMTP.StartTLS {
		t.Errorf("account = %+v", a)
	}
	if _, err := Prepare(context.Background(), nil, Input{Email: "jane", Password: "pw"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("not an address: err = %v, want ErrInvalid", err)
	}
}

// fakeStore keeps the account Add stores.
type fakeStore struct {
	saved    store.Account
	existing []store.Account // for GetAccountByEmail
}

func (f *fakeStore) CreateAccount(_ context.Context, a store.Account) (int64, error) {
	f.saved = a
	return 7, nil
}

func (f *fakeStore) AdoptAccount(_ context.Context, id int64, a store.Account) error {
	a.ID = id
	f.saved = a
	return nil
}

func (f *fakeStore) GetAccountByEmail(_ context.Context, email string) (store.Account, error) {
	for _, a := range f.existing {
		if strings.EqualFold(a.Email, email) {
			return a, nil
		}
	}
	return store.Account{}, store.ErrNotFound
}

func TestAddAndOpen(t *testing.T) {
	box, err := secret.New(bytes.Repeat([]byte{3}, secret.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	a, err := New("jane@work.example", "Work", "jane", "app password", icloud.servers)
	if err != nil {
		t.Fatal(err)
	}
	db := &fakeStore{}

	if _, err := Add(context.Background(), db, nil, a); !errors.Is(err, ErrNoKey) {
		t.Errorf("Add without a key: err = %v, want ErrNoKey", err)
	}
	id, err := Add(context.Background(), db, box, a)
	if err != nil || id != 7 {
		t.Fatalf("Add = %d, %v", id, err)
	}
	if bytes.Contains(db.saved.Password, []byte("app password")) {
		t.Fatal("the password is stored as typed")
	}
	if db.saved.SMTPSecurity != store.SMTPStartTLS || db.saved.Username != "jane" {
		t.Errorf("stored = %+v", db.saved)
	}

	db.saved.ID = id
	opened, err := Open(db.saved, config.Config{}, box)
	if err != nil {
		t.Fatal(err)
	}
	a.ID = id
	if opened != a {
		t.Errorf("Open = %+v, want %+v", opened, a)
	}

	other, _ := secret.New(bytes.Repeat([]byte{4}, secret.KeySize))
	if _, err := Open(db.saved, config.Config{}, other); !errors.Is(err, secret.ErrWrongKey) {
		t.Errorf("Open with another key: err = %v, want ErrWrongKey", err)
	}
	if _, err := Open(db.saved, config.Config{}, nil); !errors.Is(err, ErrNoKey) {
		t.Errorf("Open without a key: err = %v, want ErrNoKey", err)
	}

	// The account from .env takes its settings from the configuration.
	cfg := config.Config{IMAP: config.IMAP{Host: "imap.example.com", Password: "env"}, SMTP: config.SMTP{Host: "smtp.example.com"}}
	fromEnv, err := Open(store.Account{ID: 1, Email: "me@example.com"}, cfg, nil)
	if err != nil || !fromEnv.FromConfig || fromEnv.IMAP != cfg.IMAP || fromEnv.SMTP != cfg.SMTP {
		t.Errorf("Open of the configured account = %+v, %v", fromEnv, err)
	}
}

func TestCheckNamesTheServerThatFailed(t *testing.T) {
	// A port nothing listens on: the IMAP login fails at once.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().(*net.TCPAddr)
	ln.Close()

	// Both refuse the connection; both are reported.
	a := Account{
		IMAP: config.IMAP{Host: "127.0.0.1", Port: addr.Port},
		SMTP: config.SMTP{Host: "127.0.0.1", Port: addr.Port},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err = Check(ctx, a)
	var login *LoginError
	if !errors.Is(err, ErrLogin) || !errors.As(err, &login) {
		t.Fatalf("err = %v, want a *LoginError", err)
	}
	if Problem(login.IMAP) != ProblemUnreachable || Problem(login.SMTP) != ProblemUnreachable {
		t.Errorf("problems: IMAP %q, SMTP %q; want both unreachable (%v)", Problem(login.IMAP), Problem(login.SMTP), err)
	}
	if !strings.Contains(err.Error(), "IMAP 127.0.0.1") || !strings.Contains(err.Error(), "SMTP 127.0.0.1") {
		t.Errorf("err = %v, want it to name both servers", err)
	}
}

func TestProblem(t *testing.T) {
	tests := []struct {
		err  error
		want string
	}{
		{nil, ""},
		{fmt.Errorf("%w: imap: NO [AUTHENTICATIONFAILED]", imap.ErrLoginRefused), ProblemPassword},
		{fmt.Errorf("%w: smtp login: 535", sender.ErrLoginRefused), ProblemPassword},
		{fmt.Errorf("imap dial: %w", &net.DNSError{Err: "no such host", Name: "imap.x.invalid"}), ProblemUnreachable},
		{fmt.Errorf("smtp connect: %w", &net.OpError{Op: "dial", Err: errors.New("connection refused")}), ProblemUnreachable},
		{fmt.Errorf("imap greeting: %w", context.DeadlineExceeded), ProblemUnreachable},
		{fmt.Errorf("smtp connect: %w", tls.RecordHeaderError{Msg: "first record does not look like a TLS handshake"}), ProblemSecurity},
		{errors.New("smtp starttls: the server does not offer it"), ProblemSecurity},
		{errors.New("something else"), ProblemOther},
	}
	for _, tt := range tests {
		if got := Problem(tt.err); got != tt.want {
			t.Errorf("Problem(%v) = %q, want %q", tt.err, got, tt.want)
		}
	}
}

// fakeAllStore has the account from .env and whatever the test adds.
type fakeAllStore struct {
	accounts []store.Account
}

func (f *fakeAllStore) UpsertAccount(_ context.Context, email, _ string) (int64, error) {
	for _, a := range f.accounts {
		if a.Email == email {
			return a.ID, nil
		}
	}
	id := int64(len(f.accounts) + 1)
	f.accounts = append(f.accounts, store.Account{ID: id, Email: email})
	return id, nil
}

func (f *fakeAllStore) ListAccounts(context.Context) ([]store.Account, error) {
	return f.accounts, nil
}

func TestAll(t *testing.T) {
	key := bytes.Repeat([]byte{5}, secret.KeySize)
	box, _ := secret.New(key)
	work, _ := New("jane@work.example", "Work", "", "pw", icloud.servers)
	db := &fakeAllStore{accounts: []store.Account{
		{ID: 1, Email: "old@example.com"}, // from an older .env
	}}
	saver := &fakeStore{}
	if _, err := Add(context.Background(), saver, box, work); err != nil {
		t.Fatal(err)
	}
	saver.saved.ID = 2
	db.accounts = append(db.accounts, saver.saved)

	cfg := config.Config{
		IMAP:      config.IMAP{Host: "imap.example.com", Username: "me@example.com", Password: "env"},
		SMTP:      config.SMTP{Username: "me@example.com"},
		SecretKey: key,
	}
	list, err, dbErr := All(context.Background(), db, cfg)
	if dbErr != nil {
		t.Fatal(dbErr)
	}
	if len(list) != 2 || list[0].Email != "me@example.com" || !list[0].FromConfig || list[1].Email != "jane@work.example" {
		t.Fatalf("All = %+v, want the .env account, then Work", list)
	}
	if list[1].IMAP.Password != "pw" || list[0].Address() != "me@example.com" || list[1].Address() != "jane@work.example" {
		t.Errorf("accounts = %+v", list)
	}
	// The account from an older .env is reported, not returned.
	if err == nil || !strings.Contains(err.Error(), "old@example.com") {
		t.Errorf("err = %v, want it to name the old account", err)
	}

	// Without the key the added account is left out, the .env one stays.
	cfg.SecretKey = nil
	list, err, _ = All(context.Background(), db, cfg)
	if len(list) != 1 || !list[0].FromConfig || !errors.Is(err, ErrNoKey) {
		t.Errorf("without a key: %+v, %v; want the .env account and ErrNoKey", list, err)
	}

	// No account in .env: only the added one, and the former .env one is
	// reported, not created again.
	cfg.SecretKey = key
	cfg.IMAP = config.IMAP{}
	before := len(db.accounts)
	list, err, _ = All(context.Background(), db, cfg)
	if len(list) != 1 || list[0].Email != "jane@work.example" || len(db.accounts) != before {
		t.Errorf("without .env account: %+v, %d stored (was %d)", list, len(db.accounts), before)
	}
	if err == nil || !strings.Contains(err.Error(), "me@example.com") {
		t.Errorf("err = %v, want it to name the former .env account", err)
	}
}

// Once the accounts are put in order, the one in .env keeps its place
// there instead of coming first.
func TestAllKeepsChosenOrder(t *testing.T) {
	key := bytes.Repeat([]byte{5}, secret.KeySize)
	box, _ := secret.New(key)
	work, _ := New("jane@work.example", "Work", "", "pw", icloud.servers)
	saver := &fakeStore{}
	if _, err := Add(context.Background(), saver, box, work); err != nil {
		t.Fatal(err)
	}
	saver.saved.ID, saver.saved.Position = 2, 1
	// As ListAccounts returns them: by position.
	db := &fakeAllStore{accounts: []store.Account{saver.saved, {ID: 1, Email: "me@example.com", Position: 2}}}
	cfg := config.Config{
		IMAP:      config.IMAP{Host: "imap.example.com", Username: "me@example.com", Password: "env"},
		SMTP:      config.SMTP{Username: "me@example.com"},
		SecretKey: key,
	}
	list, err, dbErr := All(context.Background(), db, cfg)
	if dbErr != nil || err != nil {
		t.Fatal(dbErr, err)
	}
	if len(list) != 2 || list[0].Email != "jane@work.example" || !list[1].FromConfig {
		t.Errorf("All = %+v, want Work, then the .env account", list)
	}
}

func TestCheckOrder(t *testing.T) {
	have := []int64{1, 2, 3}
	tests := []struct {
		order []int64
		ok    bool
	}{
		{[]int64{3, 1, 2}, true},
		{[]int64{1, 2, 3}, true},
		{[]int64{1, 2}, false},       // one left out
		{[]int64{1, 2, 3, 4}, false}, // one too many
		{[]int64{1, 1, 2}, false},    // one twice
		{[]int64{1, 2, 9}, false},    // an unknown one
		{nil, false},
	}
	for _, tt := range tests {
		err := CheckOrder(have, tt.order)
		if (err == nil) != tt.ok || (err != nil && !errors.Is(err, ErrBadOrder)) {
			t.Errorf("CheckOrder(%v) = %v; want ok %v", tt.order, err, tt.ok)
		}
	}
}

func TestPlace(t *testing.T) {
	ctx := context.Background()
	db := &fakeStore{existing: []store.Account{
		{ID: 1, Email: "env@example.com"},                        // in .env now
		{ID: 2, Email: "former@example.com"},                     // was in .env
		{ID: 3, Email: "added@example.com", Password: []byte{1}}, // added here
		{ID: 4, Email: "johns@example.com", UserID: 5},           // was in .env, john's
	}}
	cfg := config.Config{IMAP: config.IMAP{Host: "imap.example.com", Username: "env@example.com"}}

	// The user who adds it is 1.
	tests := []struct {
		email string
		place int64
		err   error
	}{
		{"new@example.com", 0, nil},
		{"Former@Example.com", 2, nil},
		{"env@example.com", 0, store.ErrExists},
		{"added@example.com", 0, store.ErrExists},
		{"johns@example.com", 0, store.ErrExists}, // john's mail stays his
	}
	for _, tt := range tests {
		place, err := Place(ctx, db, cfg, tt.email, 1)
		if place != tt.place || !errors.Is(err, tt.err) {
			t.Errorf("Place(%s) = %d, %v; want %d, %v", tt.email, place, err, tt.place, tt.err)
		}
	}

	// Saving in the place of the former .env account keeps its id.
	box, _ := secret.New(bytes.Repeat([]byte{6}, secret.KeySize))
	a, _ := New("former@example.com", "", "", "pw", gmail.servers)
	id, err := Save(ctx, db, box, 2, a)
	if err != nil || id != 2 || db.saved.ID != 2 || db.saved.Password == nil {
		t.Errorf("Save in place = %d, %v, stored %+v", id, err, db.saved)
	}
}

func TestSavesSent(t *testing.T) {
	yes, no := true, false
	for _, tt := range []struct {
		host   string
		choice *bool
		want   bool
	}{
		{"imap.gmail.com", nil, false}, // Gmail keeps the copy itself
		{"IMAP.googlemail.com", nil, false},
		{"mail.example.org", nil, true},
		{"imap.gmail.com", &yes, true},
		{"mail.example.org", &no, false},
	} {
		a := Account{IMAP: config.IMAP{Host: tt.host}, SaveSent: tt.choice}
		if got := a.SavesSent(); got != tt.want {
			t.Errorf("SavesSent of %s with %v = %v, want %v", tt.host, tt.choice, got, tt.want)
		}
	}
}
