// Package sender delivers outgoing messages through an SMTP server.
package sender

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/smtp"
	"net/textproto"
	"strconv"
	"strings"
	"time"

	"github.com/vedranw/homemail/internal/config"
)

// Errors a caller may want to tell apart; compare with errors.Is.
var (
	// ErrLoginRefused means the server answered the login with an error:
	// the user name or password is wrong, or an app password is needed.
	ErrLoginRefused = errors.New("the SMTP server refused the login")
	// ErrTooLarge means the message is larger than the server takes.
	ErrTooLarge = errors.New("the message is too large for the mail server")
	// ErrRefused means the server read the message and refused it: for a
	// file type it blocks (Gmail refuses .exe and the like, also inside
	// a .zip), as spam, or for another rule of its own.
	ErrRefused = errors.New("the mail server refused the message")
)

// Sender sends messages through one SMTP server.
type Sender struct {
	cfg config.SMTP
}

// New creates a Sender for the given server settings.
func New(cfg config.SMTP) *Sender {
	return &Sender{cfg: cfg}
}

// Send delivers msg, a complete RFC 5322 message with CRLF line endings, from
// the envelope sender to every address in to. If ctx ends first, Send gives up.
//
// The password is only sent over an encrypted connection: the standard
// library's PlainAuth refuses to send it over plain text, except to localhost.
func (s *Sender) Send(ctx context.Context, from string, to []string, msg []byte) error {
	if len(to) == 0 {
		return errors.New("smtp: no recipients")
	}
	return s.session(ctx, func(client *smtp.Client) error {
		return deliver(client, from, to, msg)
	})
}

// Check logs in to the server and out again without sending anything: it
// tells whether the settings and the password work.
func (s *Sender) Check(ctx context.Context) error {
	return s.session(ctx, func(*smtp.Client) error { return nil })
}

// session connects, logs in, runs do and says goodbye.
func (s *Sender) session(ctx context.Context, do func(*smtp.Client) error) error {
	addr := net.JoinHostPort(s.cfg.Host, strconv.Itoa(s.cfg.Port))
	conn, err := s.dial(ctx, addr)
	if err != nil {
		return fmt.Errorf("smtp connect to %s: %w", addr, err)
	}
	defer conn.Close()

	// The smtp package does not take a context. A connection deadline in the
	// past makes every blocked read or write fail as soon as ctx is done.
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Now()) })
	defer stop()

	if err := s.login(conn, do); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return fmt.Errorf("smtp: %w", ctxErr)
		}
		return err
	}
	return nil
}

func (s *Sender) dial(ctx context.Context, addr string) (net.Conn, error) {
	if s.cfg.TLS {
		d := tls.Dialer{}
		return d.DialContext(ctx, "tcp", addr)
	}
	// Plain text: only for local test servers.
	var d net.Dialer
	return d.DialContext(ctx, "tcp", addr)
}

// login speaks SMTP on an open connection up to the login, runs do and
// quits.
func (s *Sender) login(conn net.Conn, do func(*smtp.Client) error) error {
	client, err := smtp.NewClient(conn, s.cfg.Host)
	if err != nil {
		return fmt.Errorf("smtp greeting: %w", err)
	}
	defer client.Close()

	if s.cfg.StartTLS {
		// Switch the plain connection to TLS before the password is sent. A
		// server that does not offer it is refused rather than sent the
		// password in plain text.
		if ok, _ := client.Extension("STARTTLS"); !ok {
			return errors.New("smtp starttls: the server does not offer it")
		}
		if err := client.StartTLS(&tls.Config{ServerName: s.cfg.Host}); err != nil {
			return fmt.Errorf("smtp starttls: %w", err)
		}
	}

	auth := smtp.PlainAuth("", s.cfg.Username, s.cfg.Password, s.cfg.Host)
	if err := client.Auth(auth); err != nil {
		// A 5xx answer, such as 535 "credentials not accepted", is the
		// server saying no. Other errors, such as PlainAuth refusing to
		// send the password unencrypted, are not about the password.
		var answer *textproto.Error
		if errors.As(err, &answer) && answer.Code >= 500 {
			return fmt.Errorf("%w: smtp login: %w", ErrLoginRefused, err)
		}
		return fmt.Errorf("smtp login: %w", err)
	}
	if err := do(client); err != nil {
		return err
	}
	return client.Quit()
}

// deliver sends one message over a logged-in client.
func deliver(client *smtp.Client, from string, to []string, msg []byte) error {
	// The server may say up front how large a message it takes (SIZE, RFC
	// 1870). Checking first saves uploading megabytes only to be refused.
	if ok, param := client.Extension("SIZE"); ok {
		if most, err := strconv.Atoi(param); err == nil && most > 0 && len(msg) > most {
			return fmt.Errorf("%w: %d bytes, it takes at most %d", ErrTooLarge, len(msg), most)
		}
	}
	if err := client.Mail(from); err != nil {
		return fmt.Errorf("smtp sender %s: %w", from, err)
	}
	for _, rcpt := range to {
		if err := client.Rcpt(rcpt); err != nil {
			return fmt.Errorf("smtp recipient %s: %w", rcpt, err)
		}
	}

	w, err := client.Data()
	if err != nil {
		return fmt.Errorf("smtp data: %w", err)
	}
	if _, err := w.Write(msg); err != nil {
		return fmt.Errorf("smtp write message: %w", err)
	}
	// The server accepts the message only when Close reports success.
	if err := w.Close(); err != nil {
		var answer *textproto.Error
		switch {
		case errors.As(err, &answer) && tooLarge(answer):
			return fmt.Errorf("%w: %w", ErrTooLarge, err)
		case errors.As(err, &answer) && answer.Code >= 500:
			return fmt.Errorf("%w: %w", ErrRefused, err)
		}
		return fmt.Errorf("smtp message rejected: %w", err)
	}
	return nil
}

// tooLarge reports whether the server's answer to a message says it is too
// large. Most servers add a detailed code (RFC 3463) after the number: 5.3.4
// "too big for the system", 5.2.3 "longer than allowed". Without one, 552
// means the same.
func tooLarge(answer *textproto.Error) bool {
	switch {
	case strings.HasPrefix(answer.Msg, "5.3.4"), strings.HasPrefix(answer.Msg, "5.2.3"):
		return true
	case strings.HasPrefix(answer.Msg, "5."):
		return false // another reason, such as 5.7.0 for a blocked file
	}
	return answer.Code == 552
}
