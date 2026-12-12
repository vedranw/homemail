package sender

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vedranw/homemail/internal/config"
)

// received is what the fake server saw in one session.
type received struct {
	login string // "user:password" from AUTH PLAIN
	from  string
	rcpts []string
	data  string // message body as the server got it, dot-unstuffed
}

// fakeServer is a minimal SMTP server for tests.
type fakeServer struct {
	addr string

	rejectLogin bool
	rejectRcpt  string // this recipient gets a 550
	silent      bool   // accept the connection, then say nothing
	maxSize     int    // > 0: offer SIZE with this many bytes
	dataReply   string // the answer to a message; "" for 250 queued

	mu   sync.Mutex
	got  received
	done chan struct{}
}

func startFakeServer(t *testing.T, configure func(*fakeServer)) *fakeServer {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })

	s := &fakeServer{addr: ln.Addr().String(), done: make(chan struct{})}
	if configure != nil {
		configure(s)
	}
	go func() {
		defer close(s.done)
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		if s.silent {
			time.Sleep(5 * time.Second)
			return
		}
		s.serve(conn)
	}()
	return s
}

func (s *fakeServer) serve(conn net.Conn) {
	r := bufio.NewReader(conn)
	reply := func(line string) { conn.Write([]byte(line + "\r\n")) }
	reply("220 fake ready")

	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		cmd := strings.ToUpper(line)

		s.mu.Lock()
		switch {
		case strings.HasPrefix(cmd, "EHLO"):
			// The first line greets; the extensions follow it.
			ext := "250-fake\r\n250-AUTH PLAIN\r\n"
			if s.maxSize > 0 {
				ext += fmt.Sprintf("250-SIZE %d\r\n", s.maxSize)
			}
			reply(ext + "250 8BITMIME")
		case strings.HasPrefix(cmd, "AUTH PLAIN"):
			raw, _ := base64.StdEncoding.DecodeString(strings.Fields(line)[2])
			parts := strings.Split(string(raw), "\x00") // identity, user, password
			if s.rejectLogin || len(parts) != 3 {
				reply("535 5.7.8 credentials not accepted")
			} else {
				s.got.login = parts[1] + ":" + parts[2]
				reply("235 ok")
			}
		case strings.HasPrefix(cmd, "MAIL FROM:"):
			s.got.from = angle(line)
			reply("250 ok")
		case strings.HasPrefix(cmd, "RCPT TO:"):
			rcpt := angle(line)
			if rcpt == s.rejectRcpt {
				reply("550 no such user")
			} else {
				s.got.rcpts = append(s.got.rcpts, rcpt)
				reply("250 ok")
			}
		case cmd == "DATA":
			reply("354 go ahead")
			var data strings.Builder
			for {
				l, err := r.ReadString('\n')
				if err != nil {
					s.mu.Unlock()
					return
				}
				if l == ".\r\n" {
					break
				}
				data.WriteString(strings.TrimPrefix(l, ".")) // undo dot-stuffing
			}
			s.got.data = data.String()
			if s.dataReply != "" {
				reply(s.dataReply)
			} else {
				reply("250 queued")
			}
		case cmd == "QUIT":
			reply("221 bye")
			s.mu.Unlock()
			return
		default:
			reply("500 unknown command")
		}
		s.mu.Unlock()
	}
}

// angle returns the address between < and > in a MAIL FROM or RCPT TO line,
// ignoring parameters such as BODY=8BITMIME after it.
func angle(line string) string {
	_, rest, _ := strings.Cut(line, "<")
	addr, _, _ := strings.Cut(rest, ">")
	return addr
}

func (s *fakeServer) result() received {
	<-s.done
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.got
}

func (s *fakeServer) config(t *testing.T) config.SMTP {
	t.Helper()
	host, portStr, _ := net.SplitHostPort(s.addr)
	port, _ := strconv.Atoi(portStr)
	return config.SMTP{Host: host, Port: port, Username: "jane", Password: "s3cret", TLS: false}
}

func TestSendDeliversTheMessage(t *testing.T) {
	srv := startFakeServer(t, nil)
	msg := "Subject: Hi\r\n\r\nline one\r\n.starts with a dot\r\n"

	err := New(srv.config(t)).Send(context.Background(), "me@example.com",
		[]string{"a@example.org", "b@example.org"}, []byte(msg))

	if err != nil {
		t.Fatal(err)
	}
	got := srv.result()
	if got.login != "jane:s3cret" {
		t.Errorf("login = %q, want jane:s3cret", got.login)
	}
	if got.from != "me@example.com" {
		t.Errorf("sender = %q", got.from)
	}
	if len(got.rcpts) != 2 || got.rcpts[0] != "a@example.org" || got.rcpts[1] != "b@example.org" {
		t.Errorf("recipients = %v", got.rcpts)
	}
	if got.data != msg {
		t.Errorf("data = %q, want %q (a line starting with a dot must survive)", got.data, msg)
	}
}

func TestSendRejectedLogin(t *testing.T) {
	srv := startFakeServer(t, func(s *fakeServer) { s.rejectLogin = true })

	err := New(srv.config(t)).Send(context.Background(), "me@example.com", []string{"a@example.org"}, []byte("x\r\n"))

	if !errors.Is(err, ErrLoginRefused) || !strings.Contains(err.Error(), "smtp login") || !strings.Contains(err.Error(), "535") {
		t.Fatalf("error = %v, want ErrLoginRefused with the server's 535", err)
	}
	if strings.Contains(err.Error(), "s3cret") {
		t.Errorf("error leaks the password: %v", err)
	}
}

func TestSendRejectedRecipient(t *testing.T) {
	srv := startFakeServer(t, func(s *fakeServer) { s.rejectRcpt = "bad@example.org" })

	err := New(srv.config(t)).Send(context.Background(), "me@example.com",
		[]string{"good@example.org", "bad@example.org"}, []byte("x\r\n"))

	if err == nil || !strings.Contains(err.Error(), "bad@example.org") {
		t.Fatalf("error = %v, want it to name the rejected recipient", err)
	}
	if got := srv.result(); got.data != "" {
		t.Errorf("the message was sent despite a rejected recipient: %q", got.data)
	}
}

func TestSendNoRecipients(t *testing.T) {
	err := New(config.SMTP{Host: "127.0.0.1", Port: 1}).Send(context.Background(), "me@example.com", nil, []byte("x"))

	if err == nil || !strings.Contains(err.Error(), "no recipients") {
		t.Errorf("error = %v, want a no-recipients error without any connection attempt", err)
	}
}

func TestSendUnreachableServer(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.SMTP{Host: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port}
	ln.Close() // nothing listens on this port any more

	err = New(cfg).Send(context.Background(), "me@example.com", []string{"a@example.org"}, []byte("x\r\n"))

	if err == nil || !strings.Contains(err.Error(), "smtp connect") {
		t.Errorf("error = %v, want a connection error", err)
	}
}

func TestSendGivesUpWhenTheServerStaysSilent(t *testing.T) {
	srv := startFakeServer(t, func(s *fakeServer) { s.silent = true })
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	start := time.Now()
	err := New(srv.config(t)).Send(ctx, "me@example.com", []string{"a@example.org"}, []byte("x\r\n"))

	if err == nil {
		t.Fatal("error = nil, want a timeout")
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Errorf("Send took %v, want it to stop at the 300ms deadline", elapsed)
	}
}

func TestCheckLogsInWithoutSending(t *testing.T) {
	srv := startFakeServer(t, nil)

	if err := New(srv.config(t)).Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	got := srv.result()
	if got.login != "jane:s3cret" || got.from != "" || got.data != "" {
		t.Errorf("server saw %+v, want a login and nothing sent", got)
	}
}

func TestCheckRejectedLogin(t *testing.T) {
	srv := startFakeServer(t, func(s *fakeServer) { s.rejectLogin = true })

	err := New(srv.config(t)).Check(context.Background())
	if err == nil || !strings.Contains(err.Error(), "smtp login") {
		t.Fatalf("error = %v, want a login failure", err)
	}
}

func TestStartTLSRefusesAServerWithoutIt(t *testing.T) {
	srv := startFakeServer(t, nil) // offers AUTH, but not STARTTLS
	cfg := srv.config(t)
	cfg.StartTLS = true

	err := New(cfg).Check(context.Background())
	if err == nil || !strings.Contains(err.Error(), "starttls") || errors.Is(err, ErrLoginRefused) {
		t.Fatalf("error = %v, want a STARTTLS failure, not a refused login", err)
	}
	if got := srv.result(); got.login != "" {
		t.Errorf("the password was sent without TLS: %q", got.login)
	}
}

func TestSendTooLargeForTheAnnouncedSize(t *testing.T) {
	srv := startFakeServer(t, func(s *fakeServer) { s.maxSize = 100 })

	err := New(srv.config(t)).Send(context.Background(), "me@example.com",
		[]string{"a@example.org"}, bytes.Repeat([]byte("x"), 101))

	if !errors.Is(err, ErrTooLarge) {
		t.Fatalf("error = %v, want ErrTooLarge", err)
	}
	if got := srv.result(); got.from != "" || got.data != "" {
		t.Errorf("the message was started anyway: %+v", got)
	}
}

func TestSendFitsTheAnnouncedSize(t *testing.T) {
	srv := startFakeServer(t, func(s *fakeServer) { s.maxSize = 100 })

	err := New(srv.config(t)).Send(context.Background(), "me@example.com",
		[]string{"a@example.org"}, []byte("small\r\n"))

	if err != nil {
		t.Fatalf("Send() error: %v", err)
	}
}

func TestSendRefusedMessage(t *testing.T) {
	tests := []struct {
		reply string
		want  error
	}{
		{"552-5.3.4 Your message exceeded the size limit\r\n552 5.3.4 Learn more", ErrTooLarge},
		{"552 message too big", ErrTooLarge},
		{"552-5.7.0 This message was blocked because its content presents a potential\r\n552 5.7.0 security issue.", ErrRefused},
		{"554 5.7.1 rejected as spam", ErrRefused},
	}
	for _, tt := range tests {
		srv := startFakeServer(t, func(s *fakeServer) { s.dataReply = tt.reply })

		err := New(srv.config(t)).Send(context.Background(), "me@example.com",
			[]string{"a@example.org"}, []byte("x\r\n"))

		if !errors.Is(err, tt.want) {
			t.Errorf("answer %q: error = %v, want %v", tt.reply, err, tt.want)
		}
	}
}
