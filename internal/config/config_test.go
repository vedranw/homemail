package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoad(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		want    IMAP
		wantErr []string // substrings that must all appear in the error
	}{
		{
			name: "all values set",
			env: map[string]string{
				"IMAP_HOST":     "imap.example.com",
				"IMAP_PORT":     "143",
				"IMAP_USERNAME": "jane",
				"IMAP_PASSWORD": "secret",
				"IMAP_TLS":      "false",
			},
			want: IMAP{Host: "imap.example.com", Port: 143, Username: "jane", Password: "secret", TLS: false},
		},
		{
			name: "defaults for port and tls",
			env: map[string]string{
				"IMAP_HOST":     "imap.example.com",
				"IMAP_USERNAME": "jane",
				"IMAP_PASSWORD": "secret",
			},
			want: IMAP{Host: "imap.example.com", Port: 993, Username: "jane", Password: "secret", TLS: true},
		},
		{
			name: "missing host",
			env: map[string]string{
				"IMAP_USERNAME": "jane",
				"IMAP_PASSWORD": "secret",
			},
			wantErr: []string{"IMAP_HOST is required"},
		},
		{
			name: "no account in .env is fine",
			env:  map[string]string{},
			want: IMAP{Port: 993, TLS: true},
		},
		{
			name:    "the missing ones of an account are reported together",
			env:     map[string]string{"IMAP_HOST": "imap.example.com"},
			wantErr: []string{"IMAP_USERNAME is required", "IMAP_PASSWORD is required"},
		},
		{
			name: "invalid port",
			env: map[string]string{
				"IMAP_HOST":     "imap.example.com",
				"IMAP_PORT":     "abc",
				"IMAP_USERNAME": "jane",
				"IMAP_PASSWORD": "secret",
			},
			wantErr: []string{"IMAP_PORT"},
		},
		{
			name: "port out of range",
			env: map[string]string{
				"IMAP_HOST":     "imap.example.com",
				"IMAP_PORT":     "70000",
				"IMAP_USERNAME": "jane",
				"IMAP_PASSWORD": "secret",
			},
			wantErr: []string{"IMAP_PORT"},
		},
		{
			name: "invalid tls",
			env: map[string]string{
				"IMAP_HOST":     "imap.example.com",
				"IMAP_USERNAME": "jane",
				"IMAP_PASSWORD": "secret",
				"IMAP_TLS":      "maybe",
			},
			wantErr: []string{"IMAP_TLS"},
		},
	}

	keys := []string{"IMAP_HOST", "IMAP_PORT", "IMAP_USERNAME", "IMAP_PASSWORD", "IMAP_TLS", "DATABASE_URL"}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Start from a clean slate: empty counts as unset, and t.Setenv
			// restores the original values when the subtest ends.
			for _, k := range keys {
				t.Setenv(k, "")
			}
			// These cases are about IMAP, so give them a valid database URL.
			t.Setenv("DATABASE_URL", testDatabaseURL)
			for k, v := range tt.env {
				t.Setenv(k, v)
			}

			got, err := Load()

			if len(tt.wantErr) > 0 {
				if err == nil {
					t.Fatalf("Load() error = nil, want error containing %v", tt.wantErr)
				}
				for _, s := range tt.wantErr {
					if !strings.Contains(err.Error(), s) {
						t.Errorf("Load() error = %q, want it to contain %q", err, s)
					}
				}
				return
			}

			if err != nil {
				t.Fatalf("Load() unexpected error: %v", err)
			}
			if got.IMAP != tt.want {
				t.Errorf("Load() = %+v, want %+v", got.IMAP, tt.want)
			}
		})
	}
}

const testDatabaseURL = "postgres://user:dbsecret@127.0.0.1:5432/app?sslmode=disable"

func TestLoadDatabase(t *testing.T) {
	setIMAP := func(t *testing.T) {
		t.Helper()
		t.Setenv("IMAP_HOST", "imap.example.com")
		t.Setenv("IMAP_USERNAME", "jane")
		t.Setenv("IMAP_PASSWORD", "secret")
	}

	t.Run("url is read", func(t *testing.T) {
		setIMAP(t)
		t.Setenv("DATABASE_URL", testDatabaseURL)

		got, err := Load()
		if err != nil {
			t.Fatalf("Load() unexpected error: %v", err)
		}
		if got.Database.URL != testDatabaseURL {
			t.Errorf("Database.URL = %q, want %q", got.Database.URL, testDatabaseURL)
		}
	})

	t.Run("url is required", func(t *testing.T) {
		setIMAP(t)
		t.Setenv("DATABASE_URL", "")

		_, err := Load()
		if err == nil || !strings.Contains(err.Error(), "DATABASE_URL is required") {
			t.Errorf("Load() error = %v, want it to mention DATABASE_URL", err)
		}
	})
}

func TestLoadSyncInitialLimit(t *testing.T) {
	tests := []struct {
		name    string
		value   string
		want    int
		wantErr bool
	}{
		{name: "default", value: "", want: 50},
		{name: "custom", value: "50", want: 50},
		{name: "zero", value: "0", wantErr: true},
		{name: "negative", value: "-3", wantErr: true},
		{name: "not a number", value: "many", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("IMAP_HOST", "imap.example.com")
			t.Setenv("IMAP_USERNAME", "jane")
			t.Setenv("IMAP_PASSWORD", "secret")
			t.Setenv("DATABASE_URL", testDatabaseURL)
			t.Setenv("SYNC_INITIAL_LIMIT", tt.value)

			got, err := Load()

			if tt.wantErr {
				if err == nil || !strings.Contains(err.Error(), "SYNC_INITIAL_LIMIT") {
					t.Errorf("Load() error = %v, want it to mention SYNC_INITIAL_LIMIT", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Load() unexpected error: %v", err)
			}
			if got.Sync.InitialLimit != tt.want {
				t.Errorf("InitialLimit = %d, want %d", got.Sync.InitialLimit, tt.want)
			}
		})
	}
}

func TestLoadHTTPAddr(t *testing.T) {
	tests := []struct {
		name    string
		value   string
		want    string
		wantErr bool
	}{
		{name: "default", value: "", want: "127.0.0.1:8080"},
		{name: "custom", value: "0.0.0.0:9000", want: "0.0.0.0:9000"},
		{name: "all interfaces", value: ":8080", want: ":8080"},
		{name: "no port", value: "127.0.0.1", wantErr: true},
		{name: "port not a number", value: "127.0.0.1:http", wantErr: true},
		{name: "port too big", value: "127.0.0.1:70000", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("IMAP_HOST", "imap.example.com")
			t.Setenv("IMAP_USERNAME", "jane")
			t.Setenv("IMAP_PASSWORD", "secret")
			t.Setenv("DATABASE_URL", testDatabaseURL)
			t.Setenv("HTTP_ADDR", tt.value)

			got, err := Load()

			if tt.wantErr {
				if err == nil || !strings.Contains(err.Error(), "HTTP_ADDR") {
					t.Errorf("Load() error = %v, want it to mention HTTP_ADDR", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Load() unexpected error: %v", err)
			}
			if got.HTTP.Addr != tt.want {
				t.Errorf("HTTP.Addr = %q, want %q", got.HTTP.Addr, tt.want)
			}
		})
	}
}

func TestLoadSyncInterval(t *testing.T) {
	tests := []struct {
		value   string
		want    time.Duration
		wantErr bool
	}{
		{value: "", want: 5 * time.Minute},
		{value: "2m", want: 2 * time.Minute},
		{value: "1h30m", want: 90 * time.Minute},
		{value: "0", want: 0}, // off
		{value: "5s", wantErr: true},
		{value: "-5m", wantErr: true},
		{value: "five minutes", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.value, func(t *testing.T) {
			t.Setenv("IMAP_HOST", "imap.example.com")
			t.Setenv("IMAP_USERNAME", "jane")
			t.Setenv("IMAP_PASSWORD", "secret")
			t.Setenv("DATABASE_URL", testDatabaseURL)
			t.Setenv("SYNC_INTERVAL", tt.value)

			got, err := Load()

			if tt.wantErr {
				if err == nil || !strings.Contains(err.Error(), "SYNC_INTERVAL") {
					t.Errorf("Load() error = %v, want it to mention SYNC_INTERVAL", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.Sync.Interval != tt.want {
				t.Errorf("Interval = %v, want %v", got.Sync.Interval, tt.want)
			}
		})
	}
}

func TestLoadSyncMailboxes(t *testing.T) {
	t.Setenv("IMAP_HOST", "imap.example.com")
	t.Setenv("IMAP_USERNAME", "jane")
	t.Setenv("IMAP_PASSWORD", "secret")
	t.Setenv("DATABASE_URL", testDatabaseURL)

	t.Setenv("SYNC_MAILBOXES", "")
	if got, _ := Load(); got.Sync.Mailboxes != nil {
		t.Errorf("unset: Mailboxes = %q, want all (nil)", got.Sync.Mailboxes)
	}
	t.Setenv("SYNC_MAILBOXES", " [Gmail]/Sent Mail ,Work,, ")
	got, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"[Gmail]/Sent Mail", "Work"}; strings.Join(got.Sync.Mailboxes, "|") != strings.Join(want, "|") {
		t.Errorf("Mailboxes = %q, want %q", got.Sync.Mailboxes, want)
	}
}

func TestLoadWebDir(t *testing.T) {
	t.Setenv("IMAP_HOST", "imap.example.com")
	t.Setenv("IMAP_USERNAME", "jane")
	t.Setenv("IMAP_PASSWORD", "secret")
	t.Setenv("DATABASE_URL", testDatabaseURL)

	for _, tt := range []struct{ value, want string }{{"", ""}, {"web", "web"}, {"  web  ", "web"}} {
		t.Setenv("WEB_DIR", tt.value)
		got, err := Load()
		if err != nil {
			t.Fatal(err)
		}
		if got.HTTP.WebDir != tt.want {
			t.Errorf("WEB_DIR=%q: WebDir = %q, want %q", tt.value, got.HTTP.WebDir, tt.want)
		}
	}
}

func TestLoadUpdate(t *testing.T) {
	t.Setenv("DATABASE_URL", testDatabaseURL)
	for _, tt := range []struct {
		check, dir string
		want       Update
		wantErr    bool
	}{
		{"", "", Update{Check: true}, false},
		{"false", "/update", Update{Check: false, Dir: "/update"}, false},
		{"true", "", Update{Check: true}, false},
		{"sometimes", "", Update{}, true},
	} {
		t.Setenv("UPDATE_CHECK", tt.check)
		t.Setenv("UPDATE_DIR", tt.dir)
		got, err := Load()
		if tt.wantErr {
			if err == nil || !strings.Contains(err.Error(), "UPDATE_CHECK") {
				t.Errorf("UPDATE_CHECK=%q: error = %v, want it to mention UPDATE_CHECK", tt.check, err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if got.Update != tt.want {
			t.Errorf("UPDATE_CHECK=%q UPDATE_DIR=%q: %+v, want %+v", tt.check, tt.dir, got.Update, tt.want)
		}
	}
}

func TestLoadSMTP(t *testing.T) {
	setBase := func(t *testing.T) {
		t.Helper()
		t.Setenv("IMAP_HOST", "imap.example.com")
		t.Setenv("IMAP_USERNAME", "jane@example.com")
		t.Setenv("IMAP_PASSWORD", "imapsecret")
		t.Setenv("DATABASE_URL", testDatabaseURL)
		for _, k := range []string{"SMTP_HOST", "SMTP_PORT", "SMTP_USERNAME", "SMTP_PASSWORD", "SMTP_TLS", "SMTP_STARTTLS"} {
			t.Setenv(k, "")
		}
	}

	t.Run("defaults come from Gmail and the IMAP login", func(t *testing.T) {
		setBase(t)

		got, err := Load()
		if err != nil {
			t.Fatal(err)
		}

		want := SMTP{Host: "smtp.gmail.com", Port: 465, Username: "jane@example.com", Password: "imapsecret", TLS: true}
		if got.SMTP != want {
			t.Errorf("SMTP = %+v, want %+v", got.SMTP, want)
		}
	})

	t.Run("everything can be overridden", func(t *testing.T) {
		setBase(t)
		t.Setenv("SMTP_HOST", "smtp.example.com")
		t.Setenv("SMTP_PORT", "2525")
		t.Setenv("SMTP_USERNAME", "sender")
		t.Setenv("SMTP_PASSWORD", "smtpsecret")
		t.Setenv("SMTP_TLS", "false")

		got, err := Load()
		if err != nil {
			t.Fatal(err)
		}

		want := SMTP{Host: "smtp.example.com", Port: 2525, Username: "sender", Password: "smtpsecret", TLS: false}
		if got.SMTP != want {
			t.Errorf("SMTP = %+v, want %+v", got.SMTP, want)
		}
	})

	t.Run("STARTTLS", func(t *testing.T) {
		setBase(t)
		t.Setenv("SMTP_PORT", "587")
		t.Setenv("SMTP_TLS", "false")
		t.Setenv("SMTP_STARTTLS", "true")

		got, err := Load()
		if err != nil {
			t.Fatal(err)
		}
		if got.SMTP.TLS || !got.SMTP.StartTLS || got.SMTP.Port != 587 {
			t.Errorf("SMTP = %+v, want STARTTLS on port 587", got.SMTP)
		}
	})

	for _, tt := range []struct{ key, value string }{
		{"SMTP_PORT", "abc"},
		{"SMTP_PORT", "70000"},
		{"SMTP_TLS", "maybe"},
		{"SMTP_STARTTLS", "maybe"},
		{"SMTP_STARTTLS", "true"}, // with SMTP_TLS still true
	} {
		t.Run("invalid "+tt.key+"="+tt.value, func(t *testing.T) {
			setBase(t)
			t.Setenv(tt.key, tt.value)

			_, err := Load()

			if err == nil || !strings.Contains(err.Error(), tt.key) {
				t.Errorf("Load() error = %v, want it to mention %s", err, tt.key)
			}
		})
	}
}

// TestMain points the user's configuration folder at an empty one, so that
// no test reads a secret key kept on this machine (see SecretKeyFile).
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "config-test")
	if err != nil {
		panic(err)
	}
	os.Setenv("XDG_CONFIG_HOME", dir)
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// Without SECRET_KEY the key is kept in a file: none at first, made by
// EnsureSecretKey, and read from then on. SECRET_KEY still wins.
func TestSecretKeyFile(t *testing.T) {
	t.Setenv("DATABASE_URL", testDatabaseURL)
	t.Setenv("SECRET_KEY", "")
	file := filepath.Join(t.TempDir(), "folder", "secret.key")
	t.Setenv("SECRET_KEY_FILE", file)

	cfg, err := Load()
	if err != nil || cfg.SecretKey != nil || cfg.SecretKeyFile != file {
		t.Fatalf("before the file: key %v, file %q, err %v; want no key, the file, no error", cfg.SecretKey, cfg.SecretKeyFile, err)
	}
	made, err := cfg.EnsureSecretKey()
	if err != nil || !made || len(cfg.SecretKey) != 32 {
		t.Fatalf("EnsureSecretKey = %t, %v, key of %d bytes; want a new 32-byte key", made, err, len(cfg.SecretKey))
	}
	if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("key file: %v, %v; want it readable by its owner only", info, err)
	}
	if made, err := cfg.EnsureSecretKey(); made || err != nil {
		t.Errorf("EnsureSecretKey with a key = %t, %v; want nothing made", made, err)
	}

	again, err := Load()
	if err != nil || string(again.SecretKey) != string(cfg.SecretKey) {
		t.Errorf("the next start: key %v, err %v; want the kept one", again.SecretKey, err)
	}

	t.Setenv("SECRET_KEY", "AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE=")
	if got, err := Load(); err != nil || got.SecretKey[0] != 1 {
		t.Errorf("with SECRET_KEY: key %v, err %v; want SECRET_KEY's", got.SecretKey, err)
	}

	t.Setenv("SECRET_KEY", "")
	if err := os.WriteFile(file, []byte("not a key\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), file) {
		t.Errorf("with a broken key file: err %v, want one naming the file", err)
	}
}

func TestLoadSecretKey(t *testing.T) {
	setBase := func(t *testing.T) {
		t.Helper()
		t.Setenv("IMAP_HOST", "imap.example.com")
		t.Setenv("IMAP_USERNAME", "jane@example.com")
		t.Setenv("IMAP_PASSWORD", "imapsecret")
		t.Setenv("DATABASE_URL", testDatabaseURL)
	}

	setBase(t)
	t.Setenv("SECRET_KEY", "")
	got, err := Load()
	if err != nil || got.SecretKey != nil {
		t.Errorf("without SECRET_KEY: key %v, err %v; want none and no error", got.SecretKey, err)
	}

	// 32 bytes of 0x01 in base64.
	t.Setenv("SECRET_KEY", "AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE=")
	got, err = Load()
	if err != nil || len(got.SecretKey) != 32 || got.SecretKey[0] != 1 {
		t.Errorf("with a good SECRET_KEY: key %v, err %v", got.SecretKey, err)
	}
	if strings.Contains(got.String(), "AQEB") {
		t.Errorf("String() shows the key: %s", got)
	}

	t.Setenv("SECRET_KEY", "c2hvcnQ=") // "short"
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "SECRET_KEY") {
		t.Errorf("with a short SECRET_KEY: err %v, want one about SECRET_KEY", err)
	}
}

func TestStringMasksSecrets(t *testing.T) {
	cfg := Config{
		IMAP:     IMAP{Host: "h", Port: 993, Username: "u", Password: "topsecret", TLS: true},
		Database: Database{URL: testDatabaseURL},
		SMTP:     SMTP{Host: "h", Port: 465, Username: "u", Password: "smtpsecret", TLS: true},
	}

	got := cfg.String()

	for _, secret := range []string{"topsecret", "dbsecret", "smtpsecret"} {
		if strings.Contains(got, secret) {
			t.Errorf("String() leaks %q: %s", secret, got)
		}
	}
	if !strings.Contains(got, "password=***") {
		t.Errorf("String() = %q, want masked IMAP password", got)
	}
	if !strings.Contains(got, "@127.0.0.1:5432/app") {
		t.Errorf("String() = %q, want the rest of the database URL kept", got)
	}
}

func TestDatabaseStringInvalidURL(t *testing.T) {
	// A control character makes url.Parse fail; the raw value must not be echoed.
	got := Database{URL: "postgres://user:dbsecret@host/\x7f"}.String()

	if strings.Contains(got, "dbsecret") {
		t.Errorf("String() leaks the password for an invalid URL: %q", got)
	}
}

func TestLoadPublicAccess(t *testing.T) {
	set := func(t *testing.T, public, proxies string) (Config, error) {
		t.Helper()
		t.Setenv("IMAP_HOST", "imap.example.com")
		t.Setenv("IMAP_USERNAME", "jane")
		t.Setenv("IMAP_PASSWORD", "secret")
		t.Setenv("DATABASE_URL", testDatabaseURL)
		t.Setenv("PUBLIC_URL", public)
		t.Setenv("TRUSTED_PROXIES", proxies)
		return Load()
	}

	got, err := set(t, "", "")
	if err != nil || got.HTTP.PublicURLs != nil || got.HTTP.TrustedProxies != nil {
		t.Errorf("unset: %+v, %v; want none", got.HTTP, err)
	}

	got, err = set(t, "https://mail.example.com, http://laptop.tail1234.ts.net:8081/", "127.0.0.1, 172.16.0.0/12")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.HTTP.PublicURLs) != 2 || got.HTTP.PublicURLs[0].Host != "mail.example.com" ||
		got.HTTP.PublicURLs[1].Port() != "8081" {
		t.Errorf("PublicURLs = %v", got.HTTP.PublicURLs)
	}
	if len(got.HTTP.TrustedProxies) != 2 || got.HTTP.TrustedProxies[1] != "172.16.0.0/12" {
		t.Errorf("TrustedProxies = %v", got.HTTP.TrustedProxies)
	}

	for _, tt := range []struct{ key, public, proxies string }{
		{"PUBLIC_URL", "mail.example.com", ""},
		{"PUBLIC_URL", "ftp://mail.example.com", ""},
		{"PUBLIC_URL", "https://example.com/mail", ""},
		{"TRUSTED_PROXIES", "", "localhost"},
		{"TRUSTED_PROXIES", "", "10.0.0.0/99"},
	} {
		if _, err := set(t, tt.public, tt.proxies); err == nil || !strings.Contains(err.Error(), tt.key) {
			t.Errorf("%s=%q %q: err = %v, want one about %s", tt.key, tt.public, tt.proxies, err, tt.key)
		}
	}
}
