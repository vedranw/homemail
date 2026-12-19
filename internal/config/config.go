// Package config loads application settings from the environment.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/joho/godotenv"

	"github.com/vedranw/homemail/internal/secret"
)

const (
	defaultIMAPPort         = 993
	defaultIMAPTLS          = true
	defaultSyncInitialLimit = 50
	defaultSyncInterval     = 5 * time.Minute
	defaultSMTPHost         = "smtp.gmail.com"
	defaultSMTPPort         = 465
	defaultSMTPTLS          = true

	// minSyncInterval keeps a typo such as "5s" from asking the mail server
	// every few seconds, which providers may answer by blocking the account.
	minSyncInterval = 30 * time.Second

	// Only this machine can reach the server until there is a login.
	defaultHTTPAddr = "127.0.0.1:8080"
)

// Config holds all application settings.
type Config struct {
	IMAP     IMAP
	Database Database
	Sync     Sync
	SMTP     SMTP
	HTTP     HTTP
	Update   Update
	// SecretKey encrypts the passwords of accounts kept in the database
	// (see internal/secret): SECRET_KEY, or else the key kept in
	// SecretKeyFile; nil if neither is there yet. The account in this file
	// does not need it.
	SecretKey []byte
	// SecretKeyFile is where the key is kept without SECRET_KEY:
	// SECRET_KEY_FILE, or secret.DefaultKeyFile. EnsureSecretKey makes it.
	SecretKeyFile string
}

// EnsureSecretKey makes a secret key if there is none, and keeps it in
// SecretKeyFile, so that accounts can be added without anyone making a key
// by hand. It reports whether it made one. The commands that add accounts
// call it; the others only read the key that is there.
func (c *Config) EnsureSecretKey() (made bool, err error) {
	if c.SecretKey != nil {
		return false, nil
	}
	if c.SecretKeyFile == "" {
		return false, errors.New("no SECRET_KEY, and no folder to keep one in: set SECRET_KEY_FILE or SECRET_KEY")
	}
	key, err := secret.MakeKeyFile(c.SecretKeyFile)
	if err != nil {
		return false, err
	}
	c.SecretKey = key
	return true, nil
}

// HTTP holds the settings of the web server started by the serve command.
type HTTP struct {
	// Addr is the host:port the server listens on, e.g. 127.0.0.1:8080.
	Addr string
	// PublicURLs are the addresses the interface is reached at from other
	// devices, through a reverse proxy or Tailscale, such as
	// https://mail.example.com: requests to their host names are let in,
	// and over https the session cookie is sent over https only. Empty:
	// only by IP address or as localhost.
	PublicURLs []*url.URL
	// TrustedProxies are the IP addresses or networks (CIDR) of reverse
	// proxies in front of the server. Their X-Forwarded-For header names
	// the real client, whose address failed logins are counted by. Empty:
	// none, every request is from the address it comes from.
	TrustedProxies []string
	// WebDir, if set, is a folder the browser interface is read from instead
	// of the copy built into the program, so that changes to it show without
	// a new build. For development: WEB_DIR=web.
	WebDir string
}

// Update holds the settings of the admin's Updates dialog (internal/update).
type Update struct {
	// Check lets the server ask GitHub whether a newer release is out, at
	// most once a day and only when an admin looks: UPDATE_CHECK,
	// true unless set to false.
	Check bool
	// Dir is the folder shared with the machine's updater (UPDATE_DIR);
	// "" for none. The Compose file sets it.
	Dir string
}

// SMTP holds the settings needed to send mail. Username and Password default
// to the IMAP ones, which is right for providers such as Gmail.
type SMTP struct {
	Host     string
	Port     int
	Username string
	Password string
	TLS      bool // implicit TLS (port 465)
	// StartTLS, with TLS false, starts in plain text and switches to TLS
	// before logging in (port 587), as iCloud and Outlook want. Without
	// either the connection stays plain text: for local test servers only.
	StartTLS bool
}

// Sync holds the settings of the mailbox synchronisation.
type Sync struct {
	// InitialLimit is how many of the newest messages the very first sync
	// of a mailbox downloads, so that it does not take hours on a big one.
	// Older messages are fetched when the list is scrolled to them.
	InitialLimit int
	// Interval is how often the serve command syncs on its own; 0 turns that
	// off, leaving the Sync button and the sync command.
	Interval time.Duration
	// Mailboxes, if not empty, are the only mailboxes synced besides INBOX.
	// Empty means every mailbox the server has.
	Mailboxes []string
}

// Database holds the settings needed to connect to Postgres.
type Database struct {
	// URL is a connection string such as
	// postgres://user:password@host:5432/dbname?sslmode=disable
	URL string
}

// IMAP holds the settings needed to connect to an IMAP server.
type IMAP struct {
	Host     string
	Port     int
	Username string
	Password string
	TLS      bool
}

// Load reads settings from the environment. A local .env file is loaded
// first if it exists; variables already set in the environment win over it.
// All problems are reported at once, not just the first one.
func Load() (Config, error) {
	// A missing .env is normal (production sets real environment variables).
	if err := godotenv.Load(); err != nil && !errors.Is(err, os.ErrNotExist) {
		return Config{}, fmt.Errorf("load .env: %w", err)
	}

	var errs []error

	// An account in .env is optional: accounts can be added in the web
	// interface instead. Its three settings come together or not at all.
	imap := IMAP{
		Host:     get("IMAP_HOST"),
		Username: get("IMAP_USERNAME"),
		Password: get("IMAP_PASSWORD"),
		Port:     defaultIMAPPort,
		TLS:      defaultIMAPTLS,
	}
	if imap.Host != "" || imap.Username != "" || imap.Password != "" {
		for key, v := range map[string]string{"IMAP_HOST": imap.Host, "IMAP_USERNAME": imap.Username, "IMAP_PASSWORD": imap.Password} {
			if v == "" {
				errs = append(errs, fmt.Errorf("%s is required with the other IMAP_ settings, for an account in .env", key))
			}
		}
	}

	if v := get("IMAP_PORT"); v != "" {
		port, err := strconv.Atoi(v)
		if err != nil || port < 1 || port > 65535 {
			errs = append(errs, fmt.Errorf("IMAP_PORT: %q is not a valid port", v))
		} else {
			imap.Port = port
		}
	}

	if v := get("IMAP_TLS"); v != "" {
		tls, err := strconv.ParseBool(v)
		if err != nil {
			errs = append(errs, fmt.Errorf("IMAP_TLS: %q is not a valid boolean", v))
		} else {
			imap.TLS = tls
		}
	}

	db := Database{URL: required("DATABASE_URL", &errs)}

	sync := Sync{InitialLimit: defaultSyncInitialLimit, Interval: defaultSyncInterval}
	if v := get("SYNC_INITIAL_LIMIT"); v != "" {
		limit, err := strconv.Atoi(v)
		if err != nil || limit < 1 {
			errs = append(errs, fmt.Errorf("SYNC_INITIAL_LIMIT: %q is not a positive number", v))
		} else {
			sync.InitialLimit = limit
		}
	}
	// Comma-separated, as the server names them: "[Gmail]/Sent Mail, Work".
	for _, name := range strings.Split(get("SYNC_MAILBOXES"), ",") {
		if name = strings.TrimSpace(name); name != "" {
			sync.Mailboxes = append(sync.Mailboxes, name)
		}
	}
	if v := get("SYNC_INTERVAL"); v != "" {
		// Durations as Go writes them: "90s", "5m", "1h30m"; "0" for off.
		d, err := time.ParseDuration(v)
		switch {
		case err != nil:
			errs = append(errs, fmt.Errorf("SYNC_INTERVAL: %q is not a duration such as 5m", v))
		case d != 0 && d < minSyncInterval:
			errs = append(errs, fmt.Errorf("SYNC_INTERVAL: %s is too often; use at least %s, or 0 for off", d, minSyncInterval))
		default:
			sync.Interval = d
		}
	}

	smtp := SMTP{
		Host:     defaultSMTPHost,
		Port:     defaultSMTPPort,
		Username: imap.Username,
		Password: imap.Password,
		TLS:      defaultSMTPTLS,
	}
	if v := get("SMTP_HOST"); v != "" {
		smtp.Host = v
	}
	if v := get("SMTP_USERNAME"); v != "" {
		smtp.Username = v
	}
	if v := get("SMTP_PASSWORD"); v != "" {
		smtp.Password = v
	}
	if v := get("SMTP_PORT"); v != "" {
		port, err := strconv.Atoi(v)
		if err != nil || port < 1 || port > 65535 {
			errs = append(errs, fmt.Errorf("SMTP_PORT: %q is not a valid port", v))
		} else {
			smtp.Port = port
		}
	}
	if v := get("SMTP_TLS"); v != "" {
		tls, err := strconv.ParseBool(v)
		if err != nil {
			errs = append(errs, fmt.Errorf("SMTP_TLS: %q is not a valid boolean", v))
		} else {
			smtp.TLS = tls
		}
	}
	if v := get("SMTP_STARTTLS"); v != "" {
		on, err := strconv.ParseBool(v)
		switch {
		case err != nil:
			errs = append(errs, fmt.Errorf("SMTP_STARTTLS: %q is not a valid boolean", v))
		case on && smtp.TLS:
			errs = append(errs, errors.New("SMTP_STARTTLS: set SMTP_TLS=false as well; STARTTLS starts without TLS"))
		default:
			smtp.StartTLS = on
		}
	}

	// The key: SECRET_KEY if set, else the one kept in the key file, if it
	// is there yet.
	var secretKey []byte
	keyFile := get("SECRET_KEY_FILE")
	if keyFile == "" {
		keyFile = secret.DefaultKeyFile()
	}
	if v := get("SECRET_KEY"); v != "" {
		key, err := secret.ParseKey(v)
		if err != nil {
			errs = append(errs, fmt.Errorf("SECRET_KEY: %w", err))
		} else {
			secretKey = key
		}
	} else if keyFile != "" {
		key, err := secret.ReadKeyFile(keyFile)
		switch {
		case err == nil:
			secretKey = key
		case !errors.Is(err, fs.ErrNotExist):
			errs = append(errs, err)
		}
	}

	httpCfg := HTTP{Addr: defaultHTTPAddr, WebDir: get("WEB_DIR")}
	for _, v := range list(get("PUBLIC_URL")) {
		u, err := url.Parse(v)
		switch {
		case err != nil, u.Scheme != "http" && u.Scheme != "https", u.Hostname() == "":
			errs = append(errs, fmt.Errorf("PUBLIC_URL: %q is not an address such as https://mail.example.com", v))
		case u.Path != "" && u.Path != "/":
			errs = append(errs, fmt.Errorf("PUBLIC_URL: %q has a path; the interface must be at the root of its address", v))
		default:
			httpCfg.PublicURLs = append(httpCfg.PublicURLs, u)
		}
	}
	for _, v := range list(get("TRUSTED_PROXIES")) {
		if _, _, err := net.ParseCIDR(v); err != nil && net.ParseIP(v) == nil {
			errs = append(errs, fmt.Errorf("TRUSTED_PROXIES: %q is not an IP address or a network such as 10.0.0.0/8", v))
			continue
		}
		httpCfg.TrustedProxies = append(httpCfg.TrustedProxies, v)
	}
	if v := get("HTTP_ADDR"); v != "" {
		if _, port, err := net.SplitHostPort(v); err != nil || !validPort(port) {
			errs = append(errs, fmt.Errorf("HTTP_ADDR: %q is not a valid host:port", v))
		} else {
			httpCfg.Addr = v
		}
	}

	update := Update{Check: true, Dir: get("UPDATE_DIR")}
	if v := get("UPDATE_CHECK"); v != "" {
		check, err := strconv.ParseBool(v)
		if err != nil {
			errs = append(errs, fmt.Errorf("UPDATE_CHECK: %q is not a valid boolean", v))
		} else {
			update.Check = check
		}
	}

	if err := errors.Join(errs...); err != nil {
		return Config{}, err
	}
	return Config{IMAP: imap, Database: db, Sync: sync, SMTP: smtp, HTTP: httpCfg, Update: update, SecretKey: secretKey, SecretKeyFile: keyFile}, nil
}

// list splits a comma-separated value, leaving out empty parts.
func list(v string) []string {
	var out []string
	for _, part := range strings.Split(v, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

// HasAccount reports whether .env sets up a mail account (IMAP_HOST and the
// others). Without one, accounts are added in the web interface.
func (c Config) HasAccount() bool {
	return c.IMAP.Host != ""
}

// get returns the trimmed value of an environment variable, or "" if unset.
func get(key string) string {
	return strings.TrimSpace(os.Getenv(key))
}

// validPort reports whether s is a port number from 1 to 65535.
func validPort(s string) bool {
	n, err := strconv.Atoi(s)
	return err == nil && n >= 1 && n <= 65535
}

// required returns the value of key and records an error if it is empty.
func required(key string, errs *[]error) string {
	v := get(key)
	if v == "" {
		*errs = append(*errs, fmt.Errorf("%s is required", key))
	}
	return v
}

// String masks the password so a Config can be printed or logged safely.
func (i IMAP) String() string {
	password := "(empty)"
	if i.Password != "" {
		password = "***"
	}
	return fmt.Sprintf("host=%s port=%d user=%s password=%s tls=%t",
		i.Host, i.Port, i.Username, password, i.TLS)
}

// String hides the password inside the connection URL.
func (d Database) String() string {
	u, err := url.Parse(d.URL)
	if err != nil {
		// Do not echo a value we cannot parse; it may contain the password.
		return "url=(invalid)"
	}
	return "url=" + u.Redacted()
}

// String masks the password so the SMTP settings can be printed safely.
func (s SMTP) String() string {
	password := "(empty)"
	if s.Password != "" {
		password = "***"
	}
	return fmt.Sprintf("host=%s port=%d user=%s password=%s tls=%t starttls=%t",
		s.Host, s.Port, s.Username, password, s.TLS, s.StartTLS)
}

// String prints the config without secrets.
func (c Config) String() string {
	return "imap{" + c.IMAP.String() + "} database{" + c.Database.String() + "} smtp{" + c.SMTP.String() + "} http{addr=" + c.HTTP.Addr + "}"
}
