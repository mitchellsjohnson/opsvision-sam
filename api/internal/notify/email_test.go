package notify

import (
	"bufio"
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"
)

// fakeSMTP accepts one connection and records the dialog, answering every
// command with success.
func fakeSMTP(t *testing.T) (addr string, got func() string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	done := make(chan string, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			done <- ""
			return
		}
		defer conn.Close()
		var log strings.Builder
		r := bufio.NewReader(conn)
		say := func(s string) { _, _ = conn.Write([]byte(s + "\r\n")) }
		say("220 fake ESMTP")
		inData := false
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				break
			}
			log.WriteString(line)
			cmd := strings.ToUpper(strings.TrimSpace(line))
			switch {
			case inData:
				if strings.TrimSpace(line) == "." {
					inData = false
					say("250 queued")
				}
			case strings.HasPrefix(cmd, "EHLO"):
				say("250 fake")
			case cmd == "DATA":
				inData = true
				say("354 go")
			case cmd == "QUIT":
				say("221 bye")
				done <- log.String()
				return
			default:
				say("250 ok")
			}
		}
		done <- log.String()
	}()
	return ln.Addr().String(), func() string {
		select {
		case s := <-done:
			return s
		case <-time.After(5 * time.Second):
			t.Fatal("the fake mail server saw no QUIT")
			return ""
		}
	}
}

func TestSMTPSend(t *testing.T) {
	addr, got := fakeSMTP(t)
	e, err := NewSMTP(SMTPConfig{Addr: addr, From: "close@example.test"})
	if err != nil {
		t.Fatal(err)
	}
	err = e.Send(context.Background(), EmailMessage{
		To:      []string{"ann@example.test", "not an address", "bad@example.test\r\nBcc: x@evil.test"},
		Subject: "Reminder\r\nBcc: evil@example.test",
		Body:    "Line one\n.\nLine three",
	})
	if err != nil {
		t.Fatal(err)
	}
	log := got()
	for _, want := range []string{"MAIL FROM:<close@example.test>", "RCPT TO:<ann@example.test>", "Subject: Reminder Bcc: evil@example.test", "Content-Type: text/plain", "Line three"} {
		if !strings.Contains(log, want) {
			t.Errorf("the dialog lacks %q:\n%s", want, log)
		}
	}
	if strings.Contains(log, "evil.test\r\n") && strings.Contains(log, "\r\nBcc:") {
		t.Errorf("a header was injected:\n%s", log)
	}
	if strings.Count(log, "RCPT TO") != 1 {
		t.Errorf("only the valid recipient should be sent to:\n%s", log)
	}
}

func TestSMTPNoRecipient(t *testing.T) {
	e, err := NewSMTP(SMTPConfig{Addr: "127.0.0.1:2525", From: "close@example.test"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Send(context.Background(), EmailMessage{To: []string{"", "x"}, Subject: "s"}); !errors.Is(err, ErrNoRecipient) {
		t.Errorf("err = %v", err)
	}
}

func TestSMTPRefusesPlainRemoteServer(t *testing.T) {
	addr, _ := fakeSMTP(t)
	s := mustSender(t, SMTPConfig{Addr: addr, From: "close@example.test", Username: "u", Password: "p"})
	// Pretend the loopback server is a remote host: no STARTTLS offered.
	s.host = "mail.example.test"
	s.dial = func(ctx context.Context, n, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, n, addr)
	}
	err := s.Send(context.Background(), EmailMessage{To: []string{"ann@example.test"}, Subject: "s", Body: "b"})
	if err == nil || !strings.Contains(err.Error(), "STARTTLS") {
		t.Errorf("err = %v", err)
	}
}

func mustSender(t *testing.T, cfg SMTPConfig) *smtpSender {
	t.Helper()
	e, err := NewSMTP(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return e.(*smtpSender)
}

func TestNewSMTPValidates(t *testing.T) {
	for name, cfg := range map[string]SMTPConfig{
		"no port":        {Addr: "mail.example.test", From: "a@example.test"},
		"no host":        {Addr: ":25", From: "a@example.test"},
		"no sender":      {Addr: "m.example.test:25"},
		"named sender":   {Addr: "m.example.test:25", From: "Ops <a@example.test>"},
		"injected":       {Addr: "m.example.test:25", From: "a@example.test\r\nBcc: b@example.test"},
		"half sign-in":   {Addr: "m.example.test:25", From: "a@example.test", Username: "u"},
		"half sign-in 2": {Addr: "m.example.test:25", From: "a@example.test", Password: "p"},
	} {
		if _, err := NewSMTP(cfg); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
