package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-sdk-go-v2/service/kms"

	"opsvision/internal/assistant"
	"opsvision/internal/objects"
	"opsvision/internal/store/memstore"
	"opsvision/internal/webui"
)

func env(kv map[string]string) func(string) string {
	return func(k string) string { return kv[k] }
}

func validEnv() map[string]string {
	return map[string]string{
		"OPSVISION_AUTH_MODE": "auth0",
		"TABLE_NAME":          "opsvision-test",
		"UPLOADS_BUCKET":      "opsvision-uploads-test",
		"AUTH0_DOMAIN":        "example.us.auth0.com",
		"AUTH0_AUDIENCE":      "https://api.opsvision.test",
		"ALLOWED_ORIGIN":      "https://app.opsvision.test",
	}
}

func TestLoadConfigRefusesNonAuth0Mode(t *testing.T) {
	const want = "refusing to start: OPSVISION_AUTH_MODE must be auth0"
	for _, mode := range []string{"", "dev", "DEV", "Auth0", "auth0 ", "none", "off"} {
		e := validEnv()
		e["OPSVISION_AUTH_MODE"] = mode
		_, err := loadConfig(env(e))
		if err == nil || err.Error() != want {
			t.Errorf("mode %q: err = %v, want %q", mode, err, want)
		}
	}

	e := validEnv()
	delete(e, "OPSVISION_AUTH_MODE")
	if _, err := loadConfig(env(e)); err == nil || err.Error() != want {
		t.Errorf("unset mode: err = %v, want %q", err, want)
	}
}

func TestLoadConfig(t *testing.T) {
	cfg, err := loadConfig(env(validEnv()))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Table != "opsvision-test" || cfg.UploadsBucket != "opsvision-uploads-test" || cfg.Auth0Domain != "example.us.auth0.com" ||
		cfg.Auth0Audience != "https://api.opsvision.test" || cfg.AllowedOrigin != "https://app.opsvision.test" {
		t.Errorf("cfg = %+v", cfg)
	}
	if cfg.ClaimNamespace != "https://opsvision/" {
		t.Errorf("ClaimNamespace default = %q", cfg.ClaimNamespace)
	}

	e := validEnv()
	e["CLAIM_NAMESPACE"] = "https://example.test/claims/"
	cfg, err = loadConfig(env(e))
	if err != nil || cfg.ClaimNamespace != "https://example.test/claims/" {
		t.Errorf("custom namespace: %q, %v", cfg.ClaimNamespace, err)
	}

	for _, missing := range []string{"TABLE_NAME", "UPLOADS_BUCKET", "AUTH0_DOMAIN", "AUTH0_AUDIENCE"} {
		e := validEnv()
		delete(e, missing)
		if _, err := loadConfig(env(e)); err == nil || !strings.Contains(err.Error(), missing) {
			t.Errorf("without %s: err = %v, want it to name the variable", missing, err)
		}
	}
}

func TestEventSourceConfig(t *testing.T) {
	for _, tc := range []struct {
		value string
		set   bool
		want  string
	}{
		{set: false, want: "apigateway"},
		{value: "", set: true, want: "apigateway"},
		{value: "apigateway", set: true, want: "apigateway"},
		{value: "alb", set: true, want: "alb"},
		{value: "sqs", set: true, want: "sqs"},
	} {
		e := validEnv()
		if tc.set {
			e["OPSVISION_EVENT_SOURCE"] = tc.value
		}
		cfg, err := loadConfig(env(e))
		if err != nil || cfg.EventSource != tc.want {
			t.Errorf("event source %q (set=%v): got %q, %v; want %q", tc.value, tc.set, cfg.EventSource, err, tc.want)
		}
	}

	for _, bad := range []string{"foo", "ALB", "alb ", "apigw", "function-url", "SQS"} {
		e := validEnv()
		e["OPSVISION_EVENT_SOURCE"] = bad
		_, err := loadConfig(env(e))
		if err == nil || !strings.Contains(err.Error(), "OPSVISION_EVENT_SOURCE") {
			t.Errorf("event source %q: err = %v, want a refusal naming OPSVISION_EVENT_SOURCE", bad, err)
		}
	}

	// The auth-mode refusal still comes first.
	e := validEnv()
	e["OPSVISION_EVENT_SOURCE"] = "foo"
	e["OPSVISION_AUTH_MODE"] = "dev"
	if _, err := loadConfig(env(e)); err != errNotAuth0 {
		t.Errorf("err = %v, want errNotAuth0", err)
	}
}

func TestLambdaHandlerFollowsEventSource(t *testing.T) {
	h := http.NotFoundHandler()
	if _, ok := lambdaHandler("alb", h).(func(context.Context, events.ALBTargetGroupRequest) (events.ALBTargetGroupResponse, error)); !ok {
		t.Error("alb must serve load balancer events")
	}
	if _, ok := lambdaHandler("apigateway", h).(func(context.Context, events.APIGatewayProxyRequest) (events.APIGatewayProxyResponse, error)); !ok {
		t.Error("apigateway must serve API Gateway proxy events")
	}
}

func TestHealthzIsUnauthenticated(t *testing.T) {
	cfg, err := loadConfig(env(validEnv()))
	if err != nil {
		t.Fatal(err)
	}
	h, err := newHandler(cfg, memstore.New(), objects.NewMem("", nil), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"status":"ok"}` {
		t.Errorf("GET /healthz = %d %q", w.Code, w.Body.String())
	}
}

func serveWebEnv() map[string]string {
	e := validEnv()
	delete(e, "ALLOWED_ORIGIN")
	e["OPSVISION_EVENT_SOURCE"] = "alb"
	e["OPSVISION_SERVE_WEB"] = "1"
	e["OPSVISION_WEB_AUTH0_CLIENT_ID"] = "example-client-id"
	e["AWS_REGION"] = "us-east-1"
	return e
}

func TestServeWebConfig(t *testing.T) {
	cfg, err := loadConfig(env(validEnv()))
	if err != nil || cfg.ServeWeb {
		t.Errorf("default: ServeWeb = %v, %v; want off", cfg.ServeWeb, err)
	}

	cfg, err = loadConfig(env(serveWebEnv()))
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.ServeWeb || cfg.WebAuth0ClientID != "example-client-id" ||
		cfg.UploadsOrigin != "https://opsvision-uploads-test.s3.us-east-1.amazonaws.com" {
		t.Errorf("cfg = %+v", cfg)
	}

	e := serveWebEnv()
	e["OPSVISION_UPLOADS_ORIGIN"] = "https://uploads.ops.example.test"
	if cfg, err := loadConfig(env(e)); err != nil || cfg.UploadsOrigin != "https://uploads.ops.example.test" {
		t.Errorf("uploads origin override: %q, %v", cfg.UploadsOrigin, err)
	}

	e = serveWebEnv()
	delete(e, "OPSVISION_WEB_AUTH0_CLIENT_ID")
	if _, err := loadConfig(env(e)); err == nil || !strings.Contains(err.Error(), "OPSVISION_WEB_AUTH0_CLIENT_ID") {
		t.Errorf("without client ID: err = %v, want it to name OPSVISION_WEB_AUTH0_CLIENT_ID", err)
	}

	// The default uploads origin needs the region; an explicit origin does not.
	e = serveWebEnv()
	delete(e, "AWS_REGION")
	if _, err := loadConfig(env(e)); err == nil || !strings.Contains(err.Error(), "OPSVISION_UPLOADS_ORIGIN") {
		t.Errorf("without region: err = %v, want it to name OPSVISION_UPLOADS_ORIGIN", err)
	}
	e["OPSVISION_UPLOADS_ORIGIN"] = "https://uploads.ops.example.test"
	if _, err := loadConfig(env(e)); err != nil {
		t.Errorf("explicit uploads origin without region: %v", err)
	}

	// The client ID is only needed when the web app is served.
	e = validEnv()
	if _, err := loadConfig(env(e)); err != nil {
		t.Errorf("API only, no client ID: %v", err)
	}

	for _, bad := range []string{"true", "yes", "2", " 1", "on"} {
		e := serveWebEnv()
		e["OPSVISION_SERVE_WEB"] = bad
		if _, err := loadConfig(env(e)); err == nil || !strings.Contains(err.Error(), "OPSVISION_SERVE_WEB") {
			t.Errorf("OPSVISION_SERVE_WEB=%q: err = %v, want a refusal naming it", bad, err)
		}
	}
	// The web app's settings without the web app are configuration drift.
	for _, key := range []string{"OPSVISION_WEB_AUTH0_CLIENT_ID", "OPSVISION_UPLOADS_ORIGIN"} {
		for _, serveWeb := range []string{"", "0"} {
			e := validEnv()
			e[key] = "https://uploads.ops.example.test"
			if key == "OPSVISION_WEB_AUTH0_CLIENT_ID" {
				e[key] = "example-client-id"
			}
			if serveWeb != "" {
				e["OPSVISION_SERVE_WEB"] = serveWeb
			}
			if _, err := loadConfig(env(e)); err == nil || !strings.Contains(err.Error(), key) ||
				!strings.Contains(err.Error(), "OPSVISION_SERVE_WEB") {
				t.Errorf("%s with OPSVISION_SERVE_WEB=%q: err = %v, want a refusal naming both", key, serveWeb, err)
			}
		}
	}
}

func TestUploadsOriginMustBeHTTPSOrigin(t *testing.T) {
	for _, good := range []string{
		"https://uploads.ops.example.test",
		"https://opsvision.uploads.example.test.s3.us-east-1.amazonaws.com",
		"https://uploads.ops.example.test:8443",
	} {
		e := serveWebEnv()
		e["OPSVISION_UPLOADS_ORIGIN"] = good
		if cfg, err := loadConfig(env(e)); err != nil || cfg.UploadsOrigin != good {
			t.Errorf("OPSVISION_UPLOADS_ORIGIN=%q: %q, %v", good, cfg.UploadsOrigin, err)
		}
	}
	for _, bad := range []string{
		"http://uploads.ops.example.test",
		"uploads.ops.example.test",
		"https://",
		"https://uploads.ops.example.test/",
		"https://uploads.ops.example.test/bucket",
		"https://uploads.ops.example.test?x=1",
		"https://uploads.ops.example.test#x",
		"https://user@uploads.ops.example.test",
		" https://uploads.ops.example.test",
		"https://uploads.ops.example.test; script-src *",
		"HTTPS://uploads.ops.example.test",
	} {
		e := serveWebEnv()
		e["OPSVISION_UPLOADS_ORIGIN"] = bad
		if _, err := loadConfig(env(e)); err == nil || !strings.Contains(err.Error(), "OPSVISION_UPLOADS_ORIGIN") {
			t.Errorf("OPSVISION_UPLOADS_ORIGIN=%q: err = %v, want a refusal naming it", bad, err)
		}
	}
}

func TestServeWebRouting(t *testing.T) {
	cfg, err := loadConfig(env(serveWebEnv()))
	if err != nil {
		t.Fatal(err)
	}
	h, err := newHandler(cfg, memstore.New(), objects.NewMem("", nil), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	do := func(method, target string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, target, nil))
		return w
	}

	// /v1/ is the API: it wants a token and answers with problem JSON.
	w := do(http.MethodGet, "/v1/me")
	if w.Code != http.StatusUnauthorized || !strings.Contains(w.Header().Get("Content-Type"), "json") {
		t.Errorf("GET /v1/me = %d %q, want the API's 401", w.Code, w.Header().Get("Content-Type"))
	}
	if w.Header().Get("Content-Security-Policy") != "" {
		t.Error("API response carries the web app's CSP")
	}

	w = do(http.MethodGet, "/healthz")
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"status":"ok"}` {
		t.Errorf("GET /healthz = %d %q", w.Code, w.Body.String())
	}

	// Everything else is the web app.
	for _, target := range []string{"/", "/scorecards/01HX", "/v1x"} {
		w = do(http.MethodGet, target)
		if w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") ||
			w.Header().Get("Content-Security-Policy") == "" {
			t.Errorf("GET %s = %d %q, CSP %q; want the web app", target, w.Code, w.Header().Get("Content-Type"),
				w.Header().Get("Content-Security-Policy"))
		}
	}
	if csp := do(http.MethodGet, "/").Header().Get("Content-Security-Policy"); !strings.Contains(csp,
		"connect-src 'self' https://example.us.auth0.com https://opsvision-uploads-test.s3.us-east-1.amazonaws.com;") {
		t.Errorf("CSP = %q", csp)
	}

	w = do(http.MethodGet, "/config.json")
	const wantConfig = `{"authMode":"auth0","auth0Domain":"example.us.auth0.com","auth0ClientId":"example-client-id",` +
		`"auth0Audience":"https://api.opsvision.test","apiUrl":""}`
	if got := strings.TrimSpace(w.Body.String()); w.Code != http.StatusOK || got != wantConfig {
		t.Errorf("GET /config.json = %d %s", w.Code, got)
	}

	// Same origin: no CORS headers, even for a preflight-shaped request.
	r := httptest.NewRequest(http.MethodOptions, "/v1/scorecards", nil)
	r.Header.Set("Origin", "https://ops.example.test")
	r.Header.Set("Access-Control-Request-Method", "GET")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if got := w.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("Allow-Origin = %q, want none", got)
	}

	// The dev endpoints still do not exist: /dev/* is not the API.
	if w := do(http.MethodPost, "/dev/login"); w.Code == http.StatusOK {
		t.Error("POST /dev/login must not succeed on the Lambda entrypoint")
	}
}

// Every embedded web file must fit through the load balancer for a browser,
// which always accepts gzip.
func TestEmbeddedWebFitsLoadBalancer(t *testing.T) {
	cfg, err := loadConfig(env(serveWebEnv()))
	if err != nil {
		t.Fatal(err)
	}
	h, err := newHandler(cfg, memstore.New(), objects.NewMem("", nil), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	serve := lambdaHandler(cfg.EventSource, h).(func(context.Context, events.ALBTargetGroupRequest) (events.ALBTargetGroupResponse, error))
	n := 0
	err = fs.WalkDir(webui.Files(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		n++
		resp, err := serve(context.Background(), events.ALBTargetGroupRequest{
			HTTPMethod: http.MethodGet,
			Path:       "/" + p,
			MultiValueHeaders: map[string][]string{
				"Accept-Encoding": {"gzip, deflate, br"},
			},
		})
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Errorf("GET /%s through the load balancer = %d %v %.200s", p, resp.StatusCode, err, resp.Body)
		}
		return nil
	})
	if err != nil || n == 0 {
		t.Fatalf("walked %d embedded files: %v", n, err)
	}
}

func singleOrgEnv() map[string]string {
	e := validEnv()
	e["AUTH0_DOMAIN"] = "example.us.auth0.com"
	e["OPSVISION_TENANT_ID"] = "t-corp"
	e["OPSVISION_TRUSTED_SUB_PREFIXES"] = "oidc|corp-employees|, samlp|corp-sso|"
	e["OPSVISION_BOOTSTRAP_ADMINS"] = "Boss@Example.test ,ops-lead@example.test"
	return e
}

func TestSingleOrgConfig(t *testing.T) {
	cfg, err := loadConfig(env(validEnv()))
	if err != nil || cfg.SingleTenantID != "" || cfg.TrustedSubPrefixes != nil || cfg.BootstrapAdmins != nil || cfg.UserInfoURL != "" {
		t.Errorf("default: %+v, %v; want multi-tenant", cfg, err)
	}

	cfg, err = loadConfig(env(singleOrgEnv()))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SingleTenantID != "t-corp" ||
		strings.Join(cfg.TrustedSubPrefixes, " ") != "oidc|corp-employees| samlp|corp-sso|" ||
		strings.Join(cfg.BootstrapAdmins, " ") != "boss@example.test ops-lead@example.test" ||
		cfg.UserInfoURL != "" {
		t.Errorf("cfg = %+v", cfg)
	}

	e := singleOrgEnv()
	e["OPSVISION_USERINFO_URL"] = "https://login.example.test/userinfo"
	if cfg, err := loadConfig(env(e)); err != nil || cfg.UserInfoURL != "https://login.example.test/userinfo" {
		t.Errorf("userinfo override: %q, %v", cfg.UserInfoURL, err)
	}
	e = singleOrgEnv()
	delete(e, "OPSVISION_BOOTSTRAP_ADMINS")
	if cfg, err := loadConfig(env(e)); err != nil || cfg.BootstrapAdmins != nil {
		t.Errorf("no bootstrap admins: %+v, %v", cfg.BootstrapAdmins, err)
	}

	refusals := map[string]struct {
		key, value string // "" value deletes the key
		name       string // the variable the error must name
	}{
		"no prefixes":          {"OPSVISION_TRUSTED_SUB_PREFIXES", "", "OPSVISION_TRUSTED_SUB_PREFIXES"},
		"blank prefixes":       {"OPSVISION_TRUSTED_SUB_PREFIXES", " , ", "OPSVISION_TRUSTED_SUB_PREFIXES"},
		"empty prefix item":    {"OPSVISION_TRUSTED_SUB_PREFIXES", "oidc|corp-employees|,", "OPSVISION_TRUSTED_SUB_PREFIXES"},
		"prefix without |":     {"OPSVISION_TRUSTED_SUB_PREFIXES", "oidc|corp-employees", "OPSVISION_TRUSTED_SUB_PREFIXES"},
		"empty admin item":     {"OPSVISION_BOOTSTRAP_ADMINS", "boss@example.test,,", "OPSVISION_BOOTSTRAP_ADMINS"},
		"admin not an email":   {"OPSVISION_BOOTSTRAP_ADMINS", "boss", "OPSVISION_BOOTSTRAP_ADMINS"},
		"padded tenant":        {"OPSVISION_TENANT_ID", " t-corp", "OPSVISION_TENANT_ID"},
		"http userinfo":        {"OPSVISION_USERINFO_URL", "http://login.example.test/userinfo", "OPSVISION_USERINFO_URL"},
		"relative userinfo":    {"OPSVISION_USERINFO_URL", "/userinfo", "OPSVISION_USERINFO_URL"},
		"userinfo with spaces": {"OPSVISION_USERINFO_URL", " https://login.example.test/userinfo", "OPSVISION_USERINFO_URL"},
	}
	for label, r := range refusals {
		e := singleOrgEnv()
		if r.value == "" {
			delete(e, r.key)
		} else {
			e[r.key] = r.value
		}
		if _, err := loadConfig(env(e)); err == nil || !strings.Contains(err.Error(), r.name) {
			t.Errorf("%s: err = %v, want a refusal naming %s", label, err, r.name)
		}
	}

	// Single-organization settings without the mode are configuration drift.
	for _, key := range []string{"OPSVISION_TRUSTED_SUB_PREFIXES", "OPSVISION_BOOTSTRAP_ADMINS", "OPSVISION_USERINFO_URL"} {
		e := validEnv()
		e[key] = singleOrgEnv()[key]
		if key == "OPSVISION_USERINFO_URL" {
			e[key] = "https://login.example.test/userinfo"
		}
		if _, err := loadConfig(env(e)); err == nil || !strings.Contains(err.Error(), "OPSVISION_TENANT_ID") {
			t.Errorf("%s without OPSVISION_TENANT_ID: err = %v, want a refusal naming OPSVISION_TENANT_ID", key, err)
		}
	}
}

func TestSingleOrgHandler(t *testing.T) {
	cfg, err := loadConfig(env(singleOrgEnv()))
	if err != nil {
		t.Fatal(err)
	}
	h, err := newHandler(cfg, memstore.New(), objects.NewMem("", nil), nil, nil)
	if err != nil {
		t.Fatalf("newHandler in single-organization mode: %v", err)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1/me", nil))
	if w.Code != http.StatusUnauthorized {
		t.Errorf("GET /v1/me without a token = %d, want 401", w.Code)
	}
}

func TestServeWebSecurityHeadersOnAPI(t *testing.T) {
	cfg, err := loadConfig(env(serveWebEnv()))
	if err != nil {
		t.Fatal(err)
	}
	h, err := newHandler(cfg, memstore.New(), objects.NewMem("", nil), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	web := httptest.NewRecorder()
	h.ServeHTTP(web, httptest.NewRequest(http.MethodGet, "/", nil))
	for _, target := range []string{"/healthz", "/v1/me", "/v1"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, target, nil))
		hd := w.Header()
		if got := hd.Get("Strict-Transport-Security"); !strings.HasPrefix(got, "max-age=31536000") ||
			got != web.Header().Get("Strict-Transport-Security") {
			t.Errorf("GET %s: Strict-Transport-Security = %q, want the web app's max-age=31536000 policy", target, got)
		}
		if got := hd.Get("X-Content-Type-Options"); got != "nosniff" {
			t.Errorf("GET %s: X-Content-Type-Options = %q", target, got)
		}
		if got := hd.Get("Referrer-Policy"); got != "strict-origin-when-cross-origin" {
			t.Errorf("GET %s: Referrer-Policy = %q", target, got)
		}
		if hd.Get("Content-Security-Policy") != "" {
			t.Errorf("GET %s: API response carries the web app's CSP", target)
		}
	}
}

func TestHandlerCORSAndAuth(t *testing.T) {
	cfg, err := loadConfig(env(validEnv()))
	if err != nil {
		t.Fatal(err)
	}
	h, err := newHandler(cfg, memstore.New(), objects.NewMem("", nil), nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	// Preflight is answered before authentication.
	r := httptest.NewRequest(http.MethodOptions, "/v1/scorecards", nil)
	r.Header.Set("Origin", "https://app.opsvision.test")
	r.Header.Set("Access-Control-Request-Method", "GET")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusNoContent || w.Header().Get("Access-Control-Allow-Origin") != "https://app.opsvision.test" {
		t.Errorf("preflight = %d, Allow-Origin %q", w.Code, w.Header().Get("Access-Control-Allow-Origin"))
	}

	// Other origins get no CORS headers.
	r = httptest.NewRequest(http.MethodOptions, "/v1/scorecards", nil)
	r.Header.Set("Origin", "https://evil.test")
	r.Header.Set("Access-Control-Request-Method", "GET")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if got := w.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("foreign origin got Allow-Origin %q", got)
	}

	// Real requests require a token, and the 401 stays readable cross-origin.
	r = httptest.NewRequest(http.MethodGet, "/v1/scorecards", nil)
	r.Header.Set("Origin", "https://app.opsvision.test")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Errorf("unauthenticated GET = %d, want 401", w.Code)
	}
	if w.Header().Get("Access-Control-Allow-Origin") != "https://app.opsvision.test" {
		t.Error("401 response lacks Allow-Origin")
	}

	// The dev endpoints do not exist on this entrypoint.
	r = httptest.NewRequest(http.MethodGet, "/dev/users", nil)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code == http.StatusOK {
		t.Error("/dev/users must not exist on the Lambda entrypoint")
	}
}

func TestLoadConfigAssistant(t *testing.T) {
	cfg, err := loadConfig(env(validEnv()))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.CredentialKey != nil || cfg.CredentialKMSKeyID != "" || cfg.AssistantBaseURL != "" || cfg.AssistantQueueURL != "" {
		t.Errorf("default assistant config = %+v", cfg)
	}

	key := bytes.Repeat([]byte{5}, 32)
	e := validEnv()
	e["OPSVISION_CREDENTIAL_KEY"] = base64.StdEncoding.EncodeToString(key)
	e["OPSVISION_ASSISTANT_BASE_URL"] = "https://assistant.example.test/proxy/"
	e["OPSVISION_ASSISTANT_QUEUE_URL"] = "https://sqs.us-east-1.amazonaws.com/000000000000/example-turns"
	cfg, err = loadConfig(env(e))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AssistantQueueURL != "https://sqs.us-east-1.amazonaws.com/000000000000/example-turns" {
		t.Errorf("AssistantQueueURL = %q", cfg.AssistantQueueURL)
	}
	if !bytes.Equal(cfg.CredentialKey, key) || cfg.CredentialKMSKeyID != "" {
		t.Errorf("AES config = %+v", cfg)
	}
	if cfg.AssistantBaseURL != "https://assistant.example.test/proxy" {
		t.Errorf("AssistantBaseURL = %q", cfg.AssistantBaseURL)
	}

	// The KMS key takes precedence; the local key is not read.
	e["OPSVISION_CREDENTIAL_KMS_KEY_ID"] = "alias/example-credentials"
	e["OPSVISION_CREDENTIAL_KEY"] = "not base64!"
	cfg, err = loadConfig(env(e))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.CredentialKMSKeyID != "alias/example-credentials" || cfg.CredentialKey != nil {
		t.Errorf("KMS config = %+v", cfg)
	}

	for name, c := range map[string]struct{ key, value string }{
		"key not base64":       {"OPSVISION_CREDENTIAL_KEY", "not base64!"},
		"key 16 bytes":         {"OPSVISION_CREDENTIAL_KEY", base64.StdEncoding.EncodeToString(make([]byte, 16))},
		"key 33 bytes":         {"OPSVISION_CREDENTIAL_KEY", base64.StdEncoding.EncodeToString(make([]byte, 33))},
		"kms id spaces":        {"OPSVISION_CREDENTIAL_KMS_KEY_ID", " alias/x"},
		"base URL http":        {"OPSVISION_ASSISTANT_BASE_URL", "http://assistant.example.test"},
		"base URL no host":     {"OPSVISION_ASSISTANT_BASE_URL", "https://"},
		"base URL query":       {"OPSVISION_ASSISTANT_BASE_URL", "https://assistant.example.test/?x=1"},
		"base URL fragment":    {"OPSVISION_ASSISTANT_BASE_URL", "https://assistant.example.test/#x"},
		"base URL user info":   {"OPSVISION_ASSISTANT_BASE_URL", "https://u:p@assistant.example.test"},
		"base URL not a URL":   {"OPSVISION_ASSISTANT_BASE_URL", "assistant.example.test"},
		"base URL with spaces": {"OPSVISION_ASSISTANT_BASE_URL", " https://assistant.example.test"},
		"queue URL http":       {"OPSVISION_ASSISTANT_QUEUE_URL", "http://sqs.example.test/1/q"},
		"queue URL not a URL":  {"OPSVISION_ASSISTANT_QUEUE_URL", "example-turns"},
		"queue URL query":      {"OPSVISION_ASSISTANT_QUEUE_URL", "https://sqs.example.test/1/q?x=1"},
		"queue URL spaces":     {"OPSVISION_ASSISTANT_QUEUE_URL", "https://sqs.example.test/1/q "},
	} {
		e := validEnv()
		e[c.key] = c.value
		if _, err := loadConfig(env(e)); err == nil || !strings.Contains(err.Error(), c.key) {
			t.Errorf("%s: err = %v, want a refusal naming %s", name, err, c.key)
		}
	}
	e = validEnv()
	e["OPSVISION_CREDENTIAL_KEY"] = base64.StdEncoding.EncodeToString(key)
	if _, err := loadConfig(env(e)); err != nil {
		t.Errorf("valid key: %v", err)
	}
}

type recordingKMS struct{ encrypted bool }

func (k *recordingKMS) Encrypt(_ context.Context, in *kms.EncryptInput, _ ...func(*kms.Options)) (*kms.EncryptOutput, error) {
	k.encrypted = true
	return &kms.EncryptOutput{CiphertextBlob: []byte("blob")}, nil
}

func (k *recordingKMS) Decrypt(_ context.Context, in *kms.DecryptInput, _ ...func(*kms.Options)) (*kms.DecryptOutput, error) {
	return &kms.DecryptOutput{Plaintext: []byte("secret")}, nil
}

func TestNewSealer(t *testing.T) {
	ctx := context.Background()
	noKMS := func() assistant.KMSAPI { t.Fatal("KMS client built without a KMS key"); return nil }

	s, err := newSealer(appConfig{}, noKMS)
	if err != nil || s != nil {
		t.Fatalf("unconfigured: sealer %v, err %v; want none", s, err)
	}

	s, err = newSealer(appConfig{CredentialKey: bytes.Repeat([]byte{5}, 32)}, noKMS)
	if err != nil || s == nil {
		t.Fatalf("AES: sealer %v, err %v", s, err)
	}
	ec := assistant.CredentialContext("t1", "u1")
	sealed, err := s.Seal(ctx, []byte("secret"), ec)
	if err != nil {
		t.Fatal(err)
	}
	if plain, err := s.Open(ctx, sealed, ec); err != nil || string(plain) != "secret" {
		t.Fatalf("AES round trip = %q, %v", plain, err)
	}

	k := &recordingKMS{}
	s, err = newSealer(appConfig{CredentialKMSKeyID: "alias/example", CredentialKey: bytes.Repeat([]byte{5}, 32)},
		func() assistant.KMSAPI { return k })
	if err != nil || s == nil {
		t.Fatalf("KMS: sealer %v, err %v", s, err)
	}
	if _, err := s.Seal(ctx, []byte("secret"), ec); err != nil || !k.encrypted {
		t.Fatalf("KMS sealer did not call KMS: %v", err)
	}
}

// SAM's answers may link to the web app's host: ALLOWED_ORIGIN's.
func TestServerAppHostsFromAllowedOrigin(t *testing.T) {
	for origin, want := range map[string]string{"https://App.OpsVision.test": "app.opsvision.test", "": ""} {
		r, err := newServer(appConfig{AllowedOrigin: origin}, memstore.New(), nil, nil, nil).AssistantRunner()
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(r.AppHosts, ","); got != want {
			t.Errorf("ALLOWED_ORIGIN %q: app hosts %q, want %q", origin, got, want)
		}
	}
}

func schedulerEnv() map[string]string {
	e := validEnv()
	e["OPSVISION_EVENT_SOURCE"] = "scheduler"
	e["OPSVISION_SMTP_ADDR"] = "smtp.example.test:587"
	e["OPSVISION_SMTP_FROM"] = "close@example.test"
	return e
}

func TestLoadConfigScheduler(t *testing.T) {
	e := schedulerEnv()
	e["OPSVISION_SMTP_USERNAME"] = "mailer"
	e["OPSVISION_SMTP_PASSWORD"] = "not-a-real-password"
	cfg, err := loadConfig(env(e))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.EventSource != "scheduler" || cfg.SMTP.Addr != "smtp.example.test:587" || cfg.SMTP.From != "close@example.test" || cfg.SMTP.Username != "mailer" {
		t.Errorf("cfg = %+v", cfg.SMTP)
	}
	if newEmail(cfg) == nil {
		t.Error("no email sender for the scheduler")
	}

	for name, tc := range map[string]struct{ key, value string }{
		"no address":  {"OPSVISION_SMTP_ADDR", ""},
		"no sender":   {"OPSVISION_SMTP_FROM", ""},
		"bad address": {"OPSVISION_SMTP_ADDR", "smtp.example.test"},
		"bad sender":  {"OPSVISION_SMTP_FROM", "Ops <close@example.test>"},
		"half login":  {"OPSVISION_SMTP_PASSWORD", "x"},
	} {
		e := schedulerEnv()
		e[tc.key] = tc.value
		if tc.value == "" {
			delete(e, tc.key)
		}
		_, err := loadConfig(env(e))
		if err == nil || !strings.Contains(err.Error(), "refusing to start") {
			t.Errorf("%s: err = %v", name, err)
		}
		if err != nil && strings.Contains(err.Error(), "not-a-real-password") {
			t.Errorf("%s: the error has the password", name)
		}
	}

	// The SMTP settings outside the scheduler are drift.
	for _, src := range []string{"", "alb", "sqs"} {
		e := schedulerEnv()
		if src == "" {
			delete(e, "OPSVISION_EVENT_SOURCE")
		} else {
			e["OPSVISION_EVENT_SOURCE"] = src
		}
		if _, err := loadConfig(env(e)); err == nil || !strings.Contains(err.Error(), "OPSVISION_SMTP") {
			t.Errorf("source %q with SMTP settings: err = %v", src, err)
		}
	}
	if cfg, err := loadConfig(env(validEnv())); err != nil || newEmail(cfg) != nil {
		t.Errorf("no SMTP settings: %v", err)
	}
}

func TestSchedulerRunsReminders(t *testing.T) {
	cfg, err := loadConfig(env(schedulerEnv()))
	if err != nil {
		t.Fatal(err)
	}
	run := newScheduler(cfg, memstore.New(), nil)
	if err := run(context.Background(), []byte(`{"source":"aws.events"}`)); err != nil {
		t.Errorf("a run over no tenants: %v", err)
	}
}
