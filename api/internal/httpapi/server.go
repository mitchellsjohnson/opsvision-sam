// Package httpapi is the OpsVision HTTP API. gen.go is generated from
// openapi/openapi.yaml; the rest implements the generated
// StrictServerInterface.
//
// Layout: server.go holds construction, routing and shared helpers; errors.go
// the error envelope; validate.go shared validators; mapping.go the
// domain-to-API conversions; one file per resource group holds its handlers
// (operator.go, members.go, org.go, imports.go, audit.go, rca.go, ...),
// summary_gate.go the publish gate's data, and rca_stubs_*.go the exec
// summary and attribution operations not built yet. Server implements every
// operation of the spec.
package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"

	"opsvision/internal/assistant"
	"opsvision/internal/auth"
	"opsvision/internal/domain"
	"opsvision/internal/notify"
	"opsvision/internal/objects"
	"opsvision/internal/period"
	"opsvision/internal/store"
)

// maxBodyBytes bounds a request body. Bulk data arrives through the import
// flow, not through JSON bodies.
const maxBodyBytes = 4 << 20

// channelUI is the audit channel of writes made through the web UI.
const channelUI = "ui"

// Deps are the server's collaborators. Only Store is required.
type Deps struct {
	Store store.Store
	// Objects holds uploaded workbooks and parsed change sets. The import
	// endpoints answer 500 without it.
	Objects objects.Store
	// Calendar returns the fiscal calendar of a tenant. The default is built
	// from Tenant.FiscalYearStartMonth.
	Calendar func(domain.Tenant) period.Calendar
	// Now returns the current time. The default is time.Now().UTC().
	Now func() time.Time
	// NewID returns a new server-generated identifier. The default is a ULID.
	NewID func() string
	// Sealer encrypts assistant credentials at rest. Without it (or
	// without Provider) saving a credential answers 503
	// assistant_unavailable: there is no plaintext fallback.
	Sealer assistant.Sealer
	// Provider is the model provider, used to check a credential before
	// it is saved and to run turns (see AssistantRunner).
	Provider assistant.Provider
	// Queue starts assistant turns off the request path. Without it (or
	// without Sealer or Provider) asking SAM answers 503
	// assistant_unavailable.
	Queue assistant.Queue
	// Email and Slack deliver product notifications (see RunReminders). Without
	// Slack, testing a saved webhook answers 503 notifications_unavailable;
	// without Email, RunReminders sends no email.
	Email notify.Email
	Slack notify.Slack
	// AppOrigin is the web app's origin (https://app.example), when known.
	// SAM's answers may link to its host; without it only paths in the app
	// stay links.
	AppOrigin string
}

// Server implements StrictServerInterface.
type Server struct {
	store     store.Store
	objects   objects.Store
	calendar  func(domain.Tenant) period.Calendar
	now       func() time.Time
	newID     func() string
	sealer    assistant.Sealer
	provider  assistant.Provider
	queue     assistant.Queue
	email     notify.Email
	slack     notify.Slack
	appOrigin string
	appHosts  []string
}

var _ StrictServerInterface = (*Server)(nil)

// NewServer builds a Server, filling in defaults for unset dependencies. It
// panics if d.Store is nil.
func NewServer(d Deps) *Server {
	if d.Store == nil {
		panic("httpapi: Deps.Store is required")
	}
	s := &Server{
		store:     d.Store,
		objects:   d.Objects,
		calendar:  d.Calendar,
		now:       d.Now,
		newID:     d.NewID,
		sealer:    d.Sealer,
		provider:  d.Provider,
		queue:     d.Queue,
		email:     d.Email,
		slack:     d.Slack,
		appOrigin: strings.TrimRight(d.AppOrigin, "/"),
		appHosts:  originHosts(d.AppOrigin),
	}
	if s.calendar == nil {
		s.calendar = func(t domain.Tenant) period.Calendar {
			return period.Calendar{FiscalYearStartMonth: t.FiscalYearStartMonth}
		}
	}
	if s.now == nil {
		s.now = func() time.Time { return time.Now().UTC() }
	}
	if s.newID == nil {
		s.newID = func() string { return ulid.Make().String() }
	}
	return s
}

// NewHandler mounts the generated strict handler under /v1 behind authMW, with
// gzip compression of large JSON responses outermost, and serves GET /healthz
// outside both. The MCP endpoint, /v1/mcp, sits behind the same two; its tool
// calls go straight to the router (see DispatchHandler), so they are neither
// authenticated again nor compressed. It
// panics if authMW is nil: an API without authentication must be a deliberate
// act, not a missing argument.
//
// It is NewHandler rather than Handler because the generated gen.go already
// declares Handler(ServerInterface).
func NewHandler(s *Server, authMW func(http.Handler) http.Handler) http.Handler {
	if authMW == nil {
		panic("httpapi: authentication middleware is required")
	}
	api := DispatchHandler(s)
	mcpHandler := s.mcpHandler(api)
	secured := gzipMiddleware(authMW(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == mcpPath {
			r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
			mcpHandler.ServeHTTP(w, r)
			return
		}
		api.ServeHTTP(w, r)
	})))
	// An exact-path check rather than a ServeMux: a mux would redirect
	// unclean paths, changing how every /v1 request is routed.
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			healthz(w, r)
			return
		}
		secured.ServeHTTP(w, r)
	})
}

// DispatchHandler is the generated router under /v1 with the request body
// limit, and nothing else: no authentication and no compression. Every
// request must already carry its caller in the context (auth.WithPrincipal);
// one without is 401, and one on the assistant channel that is not a GET is
// 403.
// It serves in-process calls such as MCP tool calls; NewHandler wraps it for
// the network.
func DispatchHandler(s *Server) http.Handler {
	si := NewStrictHandlerWithOptions(s, nil, StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  requestErrorHandler,
		ResponseErrorHandlerFunc: responseErrorHandler,
	})
	schemas, err := strictBodySchemas()
	if err != nil {
		panic("httpapi: load the strict body schemas: " + err.Error())
	}
	api := HandlerWithOptions(si, StdHTTPServerOptions{
		BaseURL:          apiBaseURL,
		Middlewares:      []MiddlewareFunc{strictBody(schemas)},
		ErrorHandlerFunc: requestErrorHandler,
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, ok := auth.FromContext(r.Context())
		if !ok {
			writeError(w, unauthorized("missing or invalid token"))
			return
		}
		// SAM only reads, whatever its dispatcher lets through.
		if p.Channel == auth.ChannelAssistant && r.Method != http.MethodGet {
			writeError(w, forbidden("the assistant can only read"))
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
		api.ServeHTTP(w, r)
	})
}

// healthz answers the load balancer's health check. It sits outside /v1 and
// outside authentication (the check carries no token) and reports only that
// the function is serving: it touches no data and returns no tenant
// information.
func healthz(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		writeError(w, &apiError{status: http.StatusMethodNotAllowed, code: codeInvalid, message: "method not allowed"})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(`{"status":"ok"}` + "\n"))
}

// principal returns the authenticated caller.
func principal(ctx context.Context) (auth.Principal, error) {
	p, ok := auth.FromContext(ctx)
	if !ok {
		return auth.Principal{}, unauthorized("missing or invalid token")
	}
	return p, nil
}

// member returns the caller if it is a member of its tenant. Tenant-scoped
// endpoints require it: a token without an organization, or an operator who
// has no membership in the organization, has no tenant access.
func member(ctx context.Context) (auth.Principal, error) {
	p, err := principal(ctx)
	if err != nil {
		return p, err
	}
	if p.Tenant == nil {
		return p, forbidden("this endpoint requires an organization")
	}
	if p.Membership == nil {
		return p, forbidden("not a member of this organization")
	}
	return p, nil
}

// tenantAdmin returns the caller if it may administer its tenant.
func tenantAdmin(ctx context.Context) (auth.Principal, error) {
	p, err := member(ctx)
	if err != nil {
		return p, err
	}
	if !auth.Can(p, auth.ActionTenantAdmin, auth.Resource{}, nil, period.Period{}) {
		return p, forbidden("tenant admin role required")
	}
	return p, nil
}

// inWebApp refuses p unless it is a person signed in to the web app: not an
// access token, not MCP, not the assistant. Changes that outlive the request
// that makes them (access tokens, role grants, tenants, assistant settings and
// keys) are made only there, so a leaked access token or an agent steered by
// text it read cannot make one.
func inWebApp(p auth.Principal, message string) error {
	if !p.Interactive || p.Channel != "" {
		return forbidden(message)
	}
	return nil
}

// operator returns the caller if it is a platform operator.
func operator(ctx context.Context) (auth.Principal, error) {
	p, err := principal(ctx)
	if err != nil {
		return p, err
	}
	if !p.IsOperator {
		return p, forbidden("operator access required")
	}
	return p, nil
}

// audit appends an audit entry for a write by p, on p's channel (channelUI
// when p has none). before is nil for a create. A failure is returned so the
// request reports it instead of silently losing the record of a change.
func (s *Server) audit(ctx context.Context, p auth.Principal, tenantID, action, targetType, targetID string, before, after any) error {
	channel := p.Channel
	if channel == "" {
		channel = channelUI
	}
	e := domain.AuditEntry{
		ID:         s.newID(),
		ActorID:    p.UserID,
		Channel:    channel,
		Action:     action,
		TargetType: targetType,
		TargetID:   targetID,
		At:         s.now(),
	}
	var err error
	if before != nil {
		if e.Before, err = json.Marshal(before); err != nil {
			return err
		}
	}
	if after != nil {
		if e.After, err = json.Marshal(after); err != nil {
			return err
		}
	}
	return s.store.AppendAudit(ctx, tenantID, e)
}
