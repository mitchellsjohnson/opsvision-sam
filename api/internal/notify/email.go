package notify

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"strings"
	"time"
)

// SMTPConfig is the SMTP server product email goes through.
type SMTPConfig struct {
	// Addr is host:port. Port 465 uses TLS from the first byte; any other
	// port must offer STARTTLS, which is required (the server's certificate
	// is verified), unless the host is a loopback address.
	Addr string
	// From is the sender's bare address.
	From string
	// Username and Password sign in with PLAIN when Username is set. They are
	// secrets and are never logged.
	Username, Password string
}

const smtpTimeout = 30 * time.Second

// ErrNoRecipient is a message with no valid recipient.
var ErrNoRecipient = errors.New("notify: no recipient")

type smtpSender struct {
	cfg     SMTPConfig
	host    string
	port    string
	dial    func(ctx context.Context, network, addr string) (net.Conn, error)
	now     func() time.Time
	tlsConf func(host string) *tls.Config
}

// NewSMTP returns an Email that sends through cfg. It returns an error for a
// malformed address.
func NewSMTP(cfg SMTPConfig) (Email, error) {
	host, port, err := net.SplitHostPort(cfg.Addr)
	if err != nil || host == "" || port == "" {
		return nil, errors.New("notify: the SMTP address must be host:port")
	}
	from, err := bareAddress(cfg.From)
	if err != nil {
		return nil, errors.New("notify: the sender must be an email address")
	}
	cfg.From = from
	if (cfg.Username == "") != (cfg.Password == "") {
		return nil, errors.New("notify: the SMTP username and password go together")
	}
	d := &net.Dialer{Timeout: smtpTimeout}
	return &smtpSender{
		cfg: cfg, host: host, port: port,
		dial:    d.DialContext,
		now:     time.Now,
		tlsConf: func(h string) *tls.Config { return &tls.Config{ServerName: h, MinVersion: tls.VersionTLS12} },
	}, nil
}

// bareAddress returns s as a lowercase-domain bare address, or an error when
// it is not exactly one address without a display name.
func bareAddress(s string) (string, error) {
	if strings.ContainsAny(s, "\r\n") {
		return "", errors.New("invalid address")
	}
	a, err := mail.ParseAddress(s)
	if err != nil || a.Address != strings.TrimSpace(s) {
		return "", errors.New("invalid address")
	}
	return a.Address, nil
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// Send implements Email. Invalid recipients are skipped; with none left it
// returns ErrNoRecipient. Header values are stripped of line breaks, so
// untrusted text cannot add headers.
func (s *smtpSender) Send(ctx context.Context, m EmailMessage) error {
	var to []string
	for _, r := range m.To {
		if a, err := bareAddress(r); err == nil {
			to = append(to, a)
		}
	}
	if len(to) == 0 {
		return ErrNoRecipient
	}
	msg, err := s.compose(to, m)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(ctx, smtpTimeout)
	defer cancel()
	conn, err := s.dial(ctx, "tcp", net.JoinHostPort(s.host, s.port))
	if err != nil {
		return fmt.Errorf("notify: connect to the mail server: %w", err)
	}
	defer conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	if s.port == "465" {
		conn = tls.Client(conn, s.tlsConf(s.host))
	}
	c, err := smtp.NewClient(conn, s.host)
	if err != nil {
		return fmt.Errorf("notify: mail server greeting: %w", err)
	}
	defer c.Close()

	if s.port != "465" {
		if ok, _ := c.Extension("STARTTLS"); ok {
			if err := c.StartTLS(s.tlsConf(s.host)); err != nil {
				return fmt.Errorf("notify: start TLS: %w", err)
			}
		} else if !isLoopback(s.host) {
			return errors.New("notify: the mail server does not offer STARTTLS")
		}
	}
	if s.cfg.Username != "" {
		// PlainAuth itself refuses to send the password over an unencrypted
		// connection to a non-loopback host.
		if err := c.Auth(smtp.PlainAuth("", s.cfg.Username, s.cfg.Password, s.host)); err != nil {
			return errors.New("notify: the mail server refused the sign-in")
		}
	}
	if err := c.Mail(s.cfg.From); err != nil {
		return fmt.Errorf("notify: sender refused: %w", err)
	}
	var accepted int
	var lastErr error
	for _, r := range to {
		if err := c.Rcpt(r); err != nil {
			lastErr = err
			continue
		}
		accepted++
	}
	if accepted == 0 {
		return fmt.Errorf("notify: recipients refused: %w", lastErr)
	}
	w, err := c.Data()
	if err != nil {
		return fmt.Errorf("notify: data: %w", err)
	}
	if _, err := w.Write(msg); err != nil {
		return fmt.Errorf("notify: write message: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("notify: message refused: %w", err)
	}
	return c.Quit()
}

func (s *smtpSender) compose(to []string, m EmailMessage) ([]byte, error) {
	id := make([]byte, 12)
	if _, err := rand.Read(id); err != nil {
		return nil, err
	}
	_, domain, _ := strings.Cut(s.cfg.From, "@")
	var b strings.Builder
	h := func(k, v string) { b.WriteString(k + ": " + v + "\r\n") }
	h("From", s.cfg.From)
	h("To", strings.Join(to, ", "))
	h("Subject", mime.QEncoding.Encode("utf-8", oneLine(m.Subject)))
	h("Date", s.now().UTC().Format(time.RFC1123Z))
	h("Message-ID", "<"+hex.EncodeToString(id)+"@"+domain+">")
	h("MIME-Version", "1.0")
	h("Content-Type", `text/plain; charset="utf-8"`)
	h("Content-Transfer-Encoding", "8bit")
	h("Auto-Submitted", "auto-generated")
	b.WriteString("\r\n")
	b.WriteString(crlf(m.Body))
	return []byte(b.String()), nil
}

// oneLine replaces line breaks with spaces.
func oneLine(s string) string {
	return strings.Join(strings.Fields(strings.NewReplacer("\r", " ", "\n", " ").Replace(s)), " ")
}

// crlf converts line endings to CRLF and guards against a lone "." line
// ending the message: net/smtp's data writer already dot-stuffs.
func crlf(s string) string {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
	s = strings.ReplaceAll(s, "\x00", "")
	return strings.ReplaceAll(s, "\n", "\r\n")
}
