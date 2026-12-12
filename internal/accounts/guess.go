package accounts

import (
	"context"
	"errors"
	"net"
	"strings"
	"time"

	"github.com/vedranw/homemail/internal/store"
)

// Servers is where an account's mail is: its IMAP and SMTP servers.
type Servers struct {
	IMAPHost string
	IMAPPort int
	IMAPTLS  bool

	SMTPHost     string
	SMTPPort     int
	SMTPSecurity string // store.SMTPTLS, store.SMTPStartTLS or store.SMTPPlain
}

// Provider is what is known of a mail provider: its name, and what it takes
// to log in to it from a program like this one. The zero Provider is an
// unknown one.
type Provider struct {
	ID   string // "gmail", "icloud", ...; "" for an unknown provider
	Name string // "Gmail"
	// AppPassword is true when the account's own password does not work
	// over IMAP and a separate app password has to be made for it.
	AppPassword bool
	// Steps say how to get a password that works, or what to turn on
	// first; empty when the account's own password is all it takes.
	Steps []string
	// HelpURL is the provider's page for it; "" if there is no good one.
	HelpURL string
	// Unsupported is true when password logins do not work at all.
	Unsupported bool
}

// Discovery is where the mail of an address probably is, and who runs it.
type Discovery struct {
	Servers  Servers
	Provider Provider
}

// provider is one entry of the table below.
type provider struct {
	servers Servers
	info    Provider
}

var (
	gmail = provider{
		Servers{"imap.gmail.com", 993, true, "smtp.gmail.com", 465, store.SMTPTLS},
		Provider{
			ID: "gmail", Name: "Gmail", AppPassword: true,
			Steps: []string{
				"Turn on 2-Step Verification for your Google account, if it is not on yet.",
				"Open App passwords and create one; name it, for example, HomeMail.",
				"Paste the 16 letters it shows here.",
			},
			HelpURL: "https://myaccount.google.com/apppasswords",
		},
	}
	// A company's own domain at Google, found by its MX records.
	googleWorkspace = provider{
		gmail.servers,
		Provider{
			ID: "google-workspace", Name: "Google Workspace", AppPassword: true,
			Steps: []string{
				"Turn on 2-Step Verification for your Google account, if it is not on yet.",
				"Open App passwords and create one; name it, for example, HomeMail.",
				"Paste the 16 letters it shows here. If App passwords is missing, your administrator has turned it off.",
			},
			HelpURL: "https://myaccount.google.com/apppasswords",
		},
	}
	// Microsoft turned password logins off for most of its accounts; they
	// need OAuth, which this program cannot do yet.
	microsoft = provider{
		Servers{"outlook.office365.com", 993, true, "smtp-mail.outlook.com", 587, store.SMTPStartTLS},
		Provider{
			ID: "microsoft", Name: "Outlook / Microsoft 365", Unsupported: true,
			Steps: []string{
				"Microsoft no longer accepts passwords from mail programs for most accounts; " +
					"they need a sign-in through Microsoft (OAuth), which this program cannot do yet.",
			},
		},
	}
	yahoo = provider{
		Servers{"imap.mail.yahoo.com", 993, true, "smtp.mail.yahoo.com", 465, store.SMTPTLS},
		Provider{
			ID: "yahoo", Name: "Yahoo Mail", AppPassword: true,
			Steps: []string{
				"Open Account security and choose Generate app password.",
				"Paste the password it shows here.",
			},
			HelpURL: "https://login.yahoo.com/account/security",
		},
	}
	icloud = provider{
		Servers{"imap.mail.me.com", 993, true, "smtp.mail.me.com", 587, store.SMTPStartTLS},
		Provider{
			ID: "icloud", Name: "iCloud Mail", AppPassword: true,
			Steps: []string{
				"Sign in to your Apple Account and open Sign-In and Security.",
				"Choose App-Specific Passwords and create one.",
				"Paste the password it shows here.",
			},
			HelpURL: "https://account.apple.com",
		},
	}
	gmx = provider{
		Servers{"imap.gmx.net", 993, true, "mail.gmx.net", 465, store.SMTPTLS},
		Provider{
			ID: "gmx", Name: "GMX",
			Steps: []string{
				"Turn on IMAP first, in GMX's e-mail settings under POP3 & IMAP.",
				"Then use your GMX password.",
			},
		},
	}
	aol = provider{
		Servers{"imap.aol.com", 993, true, "smtp.aol.com", 465, store.SMTPTLS},
		Provider{
			ID: "aol", Name: "AOL Mail", AppPassword: true,
			Steps: []string{
				"Open Account security and choose Generate app password.",
				"Paste the password it shows here.",
			},
			HelpURL: "https://login.aol.com/account/security",
		},
	}
	fastmail = provider{
		Servers{"imap.fastmail.com", 993, true, "smtp.fastmail.com", 465, store.SMTPTLS},
		Provider{
			ID: "fastmail", Name: "Fastmail", AppPassword: true,
			Steps: []string{
				"In Fastmail's settings, open Privacy & Security and create an app password for IMAP and SMTP.",
				"Paste the password it shows here.",
			},
		},
	}
	zoho = provider{
		Servers{"imap.zoho.com", 993, true, "smtp.zoho.com", 465, store.SMTPTLS},
		Provider{ID: "zoho", Name: "Zoho Mail"},
	}
	mailcom = provider{
		Servers{"imap.mail.com", 993, true, "smtp.mail.com", 465, store.SMTPTLS},
		Provider{ID: "mailcom", Name: "mail.com"},
	}
	yandex = provider{
		Servers{"imap.yandex.com", 993, true, "smtp.yandex.com", 465, store.SMTPTLS},
		Provider{ID: "yandex", Name: "Yandex Mail"},
	}
)

// known holds common providers, by the domain of the address.
var known = map[string]provider{
	"gmail.com":      gmail,
	"googlemail.com": gmail,
	"outlook.com":    microsoft,
	"hotmail.com":    microsoft,
	"live.com":       microsoft,
	"msn.com":        microsoft,
	"yahoo.com":      yahoo,
	"ymail.com":      yahoo,
	"icloud.com":     icloud,
	"me.com":         icloud,
	"mac.com":        icloud,
	"gmx.com":        gmx,
	"gmx.net":        gmx,
	"gmx.de":         gmx,
	"gmx.at":         gmx,
	"aol.com":        aol,
	"mail.com":       mailcom,
	"zoho.com":       zoho,
	"fastmail.com":   fastmail,
	"yandex.com":     yandex,
}

// byMX recognises providers that host the mail of other domains, such as a
// company's own domain at Google Workspace or Microsoft 365, by the servers
// the domain's MX records name.
var byMX = []struct {
	suffix   string
	provider provider
}{
	{".google.com", googleWorkspace},
	{".googlemail.com", googleWorkspace},
	{".mail.protection.outlook.com", microsoft},
}

// mxTimeout bounds the MX lookup; without an answer the guess goes on
// without it.
const mxTimeout = 3 * time.Second

// Resolver looks up the MX records of a domain. *net.Resolver is one; tests
// use a fake.
type Resolver interface {
	LookupMX(ctx context.Context, name string) ([]*net.MX, error)
}

// ErrNoDomain is returned for an address without a domain.
var ErrNoDomain = errors.New("not an e-mail address: the part after @ is missing")

// Discover returns where the mail of the address probably is, and who runs
// it: a known provider, or the provider the domain's MX records point to,
// or else imap.<domain> and smtp.<domain>, which many hosts use, at an
// unknown provider. r may be nil, to skip the MX lookup. It is a guess: the
// login check tells whether it was right, and every part of it can be
// changed.
func Discover(ctx context.Context, r Resolver, email string) (Discovery, error) {
	_, domain, ok := strings.Cut(strings.ToLower(strings.TrimSpace(email)), "@")
	if !ok || domain == "" || strings.Contains(domain, "@") {
		return Discovery{}, ErrNoDomain
	}
	if p, ok := known[domain]; ok {
		return Discovery{p.servers, p.info}, nil
	}
	if r != nil {
		ctx, cancel := context.WithTimeout(ctx, mxTimeout)
		defer cancel()
		if records, err := r.LookupMX(ctx, domain); err == nil {
			for _, mx := range records {
				host := strings.TrimSuffix(strings.ToLower(mx.Host), ".")
				for _, p := range byMX {
					if strings.HasSuffix(host, p.suffix) {
						return Discovery{p.provider.servers, p.provider.info}, nil
					}
				}
			}
		}
	}
	return Discovery{
		Servers: Servers{"imap." + domain, 993, true, "smtp." + domain, 465, store.SMTPTLS},
	}, nil
}

// Guess returns where the mail of the address probably is, see Discover.
func Guess(ctx context.Context, r Resolver, email string) (Servers, error) {
	d, err := Discover(ctx, r, email)
	return d.Servers, err
}
