package notify

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
)

const goodHook = "https://hooks.slack.com/services/T0ABC123/B0DEF456/abcdEFGH1234ijklMNOP5678"

func TestSlackHost(t *testing.T) {
	if h, err := SlackHost(goodHook); err != nil || h != "hooks.slack.com" {
		t.Fatalf("good webhook: %q, %v", h, err)
	}
	if h, err := SlackHost("https://hooks.slack-gov.com/services/T0ABC123/B0DEF456/abcdEFGH1234"); err != nil || h != "hooks.slack-gov.com" {
		t.Fatalf("gov webhook: %q, %v", h, err)
	}
	bad := map[string]string{
		"empty":            "",
		"http":             "http://hooks.slack.com/services/T0ABC123/B0DEF456/abcdEFGH1234",
		"other host":       "https://example.com/services/T0ABC123/B0DEF456/abcdEFGH1234",
		"loopback":         "https://127.0.0.1/services/T0ABC123/B0DEF456/abcdEFGH1234",
		"ipv6 loopback":    "https://[::1]/services/T0ABC123/B0DEF456/abcdEFGH1234",
		"metadata":         "https://169.254.169.254/services/T0ABC123/B0DEF456/abcdEFGH1234",
		"private":          "https://10.0.0.5/services/T0ABC123/B0DEF456/abcdEFGH1234",
		"localhost":        "https://localhost/services/T0ABC123/B0DEF456/abcdEFGH1234",
		"suffix host":      "https://hooks.slack.com.evil.test/services/T0ABC123/B0DEF456/abcdEFGH1234",
		"prefix host":      "https://evilhooks.slack.com/services/T0ABC123/B0DEF456/abcdEFGH1234",
		"subdomain":        "https://a.hooks.slack.com/services/T0ABC123/B0DEF456/abcdEFGH1234",
		"user info":        "https://hooks.slack.com@evil.test/services/T0ABC123/B0DEF456/abcdEFGH1234",
		"user info 2":      "https://u:p@hooks.slack.com/services/T0ABC123/B0DEF456/abcdEFGH1234",
		"port":             "https://hooks.slack.com:8443/services/T0ABC123/B0DEF456/abcdEFGH1234",
		"empty port":       "https://hooks.slack.com:/services/T0ABC123/B0DEF456/abcdEFGH1234",
		"query":            goodHook + "?a=b",
		"empty query":      goodHook + "?",
		"fragment":         goodHook + "#x",
		"upper host":       "https://HOOKS.slack.com/services/T0ABC123/B0DEF456/abcdEFGH1234",
		"trailing slash":   goodHook + "/",
		"dot segments":     "https://hooks.slack.com/services/T0ABC123/B0DEF456/../abcdEFGH1234",
		"encoded":          "https://hooks.slack.com/services/T0ABC123/B0DEF456/abcd%45FGH1234",
		"wrong path":       "https://hooks.slack.com/api/chat.postMessage",
		"backslash":        "https://hooks.slack.com\\@evil.test/services/T0ABC123/B0DEF456/abcdEFGH1234",
		"space":            " " + goodHook,
		"newline":          goodHook + "\n",
		"non ascii":        "https://hooks.slack.com/services/T0ABC123/B0DEF456/abcdEFGH12é4",
		"too long":         goodHook + strings.Repeat("a", 300),
		"scheme-less":      "hooks.slack.com/services/T0ABC123/B0DEF456/abcdEFGH1234",
		"short secret":     "https://hooks.slack.com/services/T0ABC123/B0DEF456/abc",
		"opaque":           "https:hooks.slack.com/services/T0ABC123/B0DEF456/abcdEFGH1234",
		"decimal ip host":  "https://2130706433/services/T0ABC123/B0DEF456/abcdEFGH1234",
		"mapped ipv6 host": "https://[::ffff:127.0.0.1]/services/T0ABC123/B0DEF456/abcdEFGH1234",
	}
	for name, raw := range bad {
		t.Run(name, func(t *testing.T) {
			h, err := SlackHost(raw)
			if !errors.Is(err, ErrBadWebhookURL) || h != "" {
				t.Fatalf("SlackHost(%q) = %q, %v; want ErrBadWebhookURL", raw, h, err)
			}
			if raw != "" && strings.Contains(err.Error(), raw) {
				t.Errorf("the error repeats the URL: %v", err)
			}
		})
	}
}

func TestPublicAddr(t *testing.T) {
	for _, s := range []string{"8.8.8.8", "2606:4700:4700::1111", "52.1.2.3"} {
		if !publicAddr(netip.MustParseAddr(s)) {
			t.Errorf("%s should be public", s)
		}
	}
	for _, s := range []string{
		"127.0.0.1", "::1", "10.1.2.3", "172.16.0.1", "192.168.1.1", "169.254.169.254", "fe80::1", "fd00::1",
		"0.0.0.0", "::", "224.0.0.1", "ff02::1", "100.64.0.1", "::ffff:127.0.0.1", "::ffff:10.0.0.1", "255.255.255.255",
	} {
		if publicAddr(netip.MustParseAddr(s)) {
			t.Errorf("%s should not be public", s)
		}
	}
	for _, a := range []string{"127.0.0.1:443", "[::1]:443", "not an address", "10.0.0.1:80"} {
		if err := guardedControl("tcp", a, nil); !errors.Is(err, ErrBlockedAddress) {
			t.Errorf("guardedControl(%q) = %v", a, err)
		}
	}
	if err := guardedControl("tcp", "8.8.8.8:443", nil); err != nil {
		t.Errorf("guardedControl public: %v", err)
	}
}

func TestEscapeSlack(t *testing.T) {
	if got := EscapeSlack("<!channel> & <@U1>"); got != "&lt;!channel&gt; &amp; &lt;@U1&gt;" {
		t.Errorf("EscapeSlack = %q", got)
	}
}

// testSlack posts to srv, whose host the real validator would refuse.
func testSlack(srv *httptest.Server) *slackSender {
	return &slackSender{client: srv.Client(), validate: func(string) (string, error) { return "test", nil }}
}

func TestSlackPost(t *testing.T) {
	var got struct {
		method, ctype, body string
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got.method, got.ctype, got.body = r.Method, r.Header.Get("Content-Type"), string(b)
		_, _ = io.WriteString(w, "ok")
	}))
	defer srv.Close()
	if err := testSlack(srv).Post(context.Background(), srv.URL+"/services/secret-part", "hello"); err != nil {
		t.Fatal(err)
	}
	var body struct{ Text string }
	if err := json.Unmarshal([]byte(got.body), &body); err != nil || body.Text != "hello" {
		t.Errorf("body %q: %v", got.body, err)
	}
	if got.method != "POST" || got.ctype != "application/json" {
		t.Errorf("method %q, content type %q", got.method, got.ctype)
	}
}

func TestSlackPostFailuresDoNotLeakTheURL(t *testing.T) {
	status := http.StatusNotFound
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
	}))
	s := testSlack(srv)
	hook := srv.URL + "/services/secret-part"

	err := s.Post(context.Background(), hook, "x")
	var se *SlackStatusError
	if !errors.As(err, &se) || se.Status != 404 || !se.Rejected() {
		t.Fatalf("404: %v", err)
	}
	status = http.StatusInternalServerError
	err = s.Post(context.Background(), hook, "x")
	if !errors.As(err, &se) || se.Rejected() {
		t.Fatalf("500: %v", err)
	}
	// A redirect is not followed.
	status = http.StatusFound
	if err := s.Post(context.Background(), hook, "x"); err == nil {
		t.Error("302 accepted")
	}

	srv.Close()
	err = s.Post(context.Background(), hook, "x")
	if err == nil || strings.Contains(err.Error(), "secret-part") || strings.Contains(err.Error(), srv.URL) {
		t.Errorf("connection error %v leaks the URL", err)
	}
}

func TestSlackPostValidatesAndGuards(t *testing.T) {
	s := NewSlack()
	if err := s.Post(context.Background(), "https://127.0.0.1/services/T0ABC123/B0DEF456/abcdEFGH1234", "x"); !errors.Is(err, ErrBadWebhookURL) {
		t.Errorf("loopback URL: %v", err)
	}
	// An allowed name that resolves to a non-public address is refused at
	// connect time.
	g := NewSlack().(*slackSender)
	g.validate = func(string) (string, error) { return "x", nil }
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	if err := g.Post(context.Background(), srv.URL, "x"); !errors.Is(err, ErrBlockedAddress) {
		t.Errorf("loopback server: %v", err)
	}
}
