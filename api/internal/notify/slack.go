package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"syscall"
	"time"
)

// slackHosts are the only hosts a webhook may point to: Slack's incoming
// webhook hosts. Allowing only these names, plus refusing non-public
// addresses at connect time, keeps a saved URL from reaching internal
// services.
var slackHosts = []string{"hooks.slack.com", "hooks.slack-gov.com"}

// slackPath is the path of an incoming webhook: /services/T…/B…/secret.
var slackPath = regexp.MustCompile(`^/services/T[A-Za-z0-9]{2,32}/B[A-Za-z0-9]{2,32}/[A-Za-z0-9]{8,64}$`)

const maxWebhookURLLen = 200

// PurposeSlackWebhook is the purpose in the encryption context of a sealed
// Slack webhook URL.
const PurposeSlackWebhook = "slack-webhook"

// WebhookContext is the encryption context a tenant's webhook URL is sealed
// under, so a sealed URL opens only for the tenant it belongs to.
func WebhookContext(tenantID string) map[string]string {
	return map[string]string{"tenant": tenantID, "purpose": PurposeSlackWebhook}
}

// ErrBadWebhookURL is a URL that is not a Slack incoming webhook. Its text
// never includes the URL.
var ErrBadWebhookURL = errors.New("notify: not a Slack incoming webhook URL")

// SlackHost validates raw as a Slack incoming webhook URL and returns its
// host. The URL must be https on a Slack webhook host, with no port, user
// info, query or fragment, and a /services/T…/B…/… path.
func SlackHost(raw string) (string, error) {
	if len(raw) == 0 || len(raw) > maxWebhookURLLen || raw != strings.TrimSpace(raw) {
		return "", ErrBadWebhookURL
	}
	for _, r := range raw {
		if r <= ' ' || r > '~' {
			return "", ErrBadWebhookURL
		}
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Opaque != "" ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(raw, "#") ||
		u.Port() != "" || strings.HasSuffix(u.Host, ":") {
		return "", ErrBadWebhookURL
	}
	host := u.Hostname()
	if host != strings.ToLower(host) || !contains(slackHosts, host) {
		return "", ErrBadWebhookURL
	}
	if u.EscapedPath() != u.Path || !slackPath.MatchString(u.Path) {
		return "", ErrBadWebhookURL
	}
	return host, nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// publicAddr reports whether ip may be connected to: a global unicast
// address that is not loopback, private, link-local, multicast,
// unspecified, or carrier-grade NAT.
func publicAddr(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || !ip.IsGlobalUnicast() || ip.IsLoopback() || ip.IsPrivate() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return false
	}
	cgnat := netip.MustParsePrefix("100.64.0.0/10")
	return !cgnat.Contains(ip)
}

// ErrBlockedAddress is a connection refused because the host resolved to a
// non-public address.
var ErrBlockedAddress = errors.New("notify: the address is not public")

// guardedControl refuses to connect to a non-public address. It runs after
// name resolution, on the address about to be dialed, so a DNS answer cannot
// point an allowed name at an internal address.
func guardedControl(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil || !publicAddr(ap.Addr()) {
		return ErrBlockedAddress
	}
	return nil
}

const (
	slackTimeout   = 15 * time.Second
	maxSlackText   = 3000
	maxSlackReply  = 1 << 10
	slackUserAgent = "opsvision-notify"
)

type slackSender struct {
	client   *http.Client
	validate func(string) (string, error)
}

// NewSlack returns a Slack that posts to webhooks SlackHost accepts, over a
// connection that refuses non-public addresses and follows no redirects.
func NewSlack() Slack {
	d := &net.Dialer{Timeout: 10 * time.Second, Control: guardedControl}
	tr := &http.Transport{
		DialContext:         d.DialContext,
		Proxy:               nil,
		TLSHandshakeTimeout: 10 * time.Second,
		MaxIdleConns:        2,
		ForceAttemptHTTP2:   true,
	}
	return &slackSender{
		client: &http.Client{
			Transport:     tr,
			Timeout:       slackTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		validate: SlackHost,
	}
}

// EscapeSlack escapes the three characters Slack's mrkdwn treats as markup
// in text that is not meant to be: & < >. Without it a name such as <!channel>
// would notify everyone.
func EscapeSlack(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

// Post implements Slack. An error never contains webhookURL.
func (s *slackSender) Post(ctx context.Context, webhookURL, text string) error {
	if _, err := s.validate(webhookURL); err != nil {
		return err
	}
	if r := []rune(text); len(r) > maxSlackText {
		text = string(r[:maxSlackText-1]) + "…"
	}
	body, err := json.Marshal(struct {
		Text string `json:"text"`
	}{text})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, webhookURL, bytes.NewReader(body))
	if err != nil {
		return errors.New("notify: could not build the Slack request")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", slackUserAgent)
	resp, err := s.client.Do(req)
	if err != nil {
		// A *url.Error carries the URL; report only the cause class.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		if errors.Is(err, ErrBlockedAddress) {
			return ErrBlockedAddress
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("notify: could not reach Slack")
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxSlackReply))
	if resp.StatusCode/100 != 2 {
		return &SlackStatusError{Status: resp.StatusCode}
	}
	return nil
}

// SlackStatusError is a Slack answer other than success. 403, 404 and 410
// mean the webhook is revoked or wrong.
type SlackStatusError struct{ Status int }

func (e *SlackStatusError) Error() string {
	return fmt.Sprintf("notify: Slack answered HTTP %d", e.Status)
}

// Rejected reports whether the webhook itself is refused, as opposed to a
// temporary failure.
func (e *SlackStatusError) Rejected() bool {
	return e.Status == http.StatusForbidden || e.Status == http.StatusNotFound || e.Status == http.StatusGone
}
