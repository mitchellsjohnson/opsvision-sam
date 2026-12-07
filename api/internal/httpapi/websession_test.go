package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"opsvision/internal/auth"
	"opsvision/internal/domain"
	"opsvision/internal/store"
)

// Role grants, assistant configuration and model keys outlive the request
// that changes them. A leaked access token, or an agent steered by text it
// reads, must not be able to make such a change: only a person signed in to
// the web app may.

type webOnlyCall struct {
	name   string
	method string
	path   string
	body   any
	tool   string
	args   map[string]any
}

func webOnlyCalls() []webOnlyCall {
	return []webOnlyCall{
		{"invite an admin", "POST", "/members", map[string]any{"email": "new@example.test", "role": "admin", "scope": map[string]any{"orgUnitIds": []string{}, "metricKeys": []string{}}},
			"invite_member", map[string]any{"body": map[string]any{"email": "new@example.test", "role": "admin", "scope": map[string]any{"orgUnitIds": []string{}, "metricKeys": []string{}}}}},
		{"promote a viewer", "PATCH", "/members/u-t1-viewer", map[string]any{"role": "admin"},
			"update_member", map[string]any{"userId": "u-t1-viewer", "body": map[string]any{"role": "admin"}}},
		{"change assistant settings", "PUT", "/assistant/settings", map[string]any{"enabled": false, "model": "other-model"},
			"put_assistant_settings", map[string]any{"body": map[string]any{"enabled": false, "model": "other-model"}}},
		{"replace the model key", "PUT", "/me/assistant/credential", map[string]any{"apiKey": "sk-attacker-0123456789-abcdQRST"}, "", nil},
		{"delete the model key", "DELETE", "/me/assistant/credential", nil, "", nil},
	}
}

type webOnlyState struct {
	pending    bool
	viewerRole domain.Role
	settings   domain.AssistantSettings
	keyLast4   string
}

func readWebOnlyState(t *testing.T, e *testEnv) webOnlyState {
	t.Helper()
	ctx := context.Background()
	var s webOnlyState
	_, err := e.store.GetMembership(ctx, "t1", store.PendingUserPrefix+"new@example.test")
	s.pending = err == nil
	m, err := e.store.GetMembership(ctx, "t1", "u-t1-viewer")
	if err != nil {
		t.Fatal(err)
	}
	s.viewerRole = m.Role
	if s.settings, err = e.store.GetAssistantSettings(ctx, "t1"); err != nil {
		t.Fatal(err)
	}
	c, err := e.store.GetCredential(ctx, "t1", "u-t1-admin")
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	s.keyLast4 = c.Last4
	return s
}

func TestAccessTokenCannotGrantOrChangeKeys(t *testing.T) {
	e, _, _ := newAssistantEnv(t)
	admin := e.tokens["t1-admin"]
	e.expect(t, http.StatusOK, admin, "PUT", "/me/assistant/credential", map[string]string{"apiKey": exampleAPIKey}, nil)
	pat := e.createToken(t, admin, "Script").Token
	want := readWebOnlyState(t, e)

	for _, c := range webOnlyCalls() {
		t.Run(c.name, func(t *testing.T) {
			if status, raw := e.call(t, pat, c.method, c.path, c.body); status != http.StatusForbidden {
				t.Errorf("%s %s with an access token: %d %s, want 403", c.method, c.path, status, raw)
			}
			if got := readWebOnlyState(t, e); got != want {
				t.Errorf("state after the call = %+v, want %+v", got, want)
			}
		})
	}
}

func TestMCPCannotGrantOrChangeSettings(t *testing.T) {
	e, _, _ := newAssistantEnv(t)
	admin := e.tokens["t1-admin"]
	want := readWebOnlyState(t, e)

	tools, err := Tools()
	if err != nil {
		t.Fatal(err)
	}
	listed := map[string]bool{}
	for _, tool := range tools {
		listed[tool.Name] = true
	}
	for _, c := range webOnlyCalls() {
		if c.tool == "" {
			continue
		}
		t.Run(c.name, func(t *testing.T) {
			if listed[c.tool] {
				t.Errorf("%s is in the MCP catalog", c.tool)
			}
			status, raw := e.call(t, admin, "POST", "/mcp", map[string]any{
				"jsonrpc": "2.0", "id": 1, "method": "tools/call",
				"params": map[string]any{"name": c.tool, "arguments": c.args},
			})
			var resp struct {
				Result *struct {
					IsError bool `json:"isError"`
				} `json:"result"`
				Error *json.RawMessage `json:"error"`
			}
			if err := json.Unmarshal(raw, &resp); err != nil || status != http.StatusOK {
				t.Fatalf("tools/call %s: %d %s", c.tool, status, raw)
			}
			if resp.Error == nil && (resp.Result == nil || !resp.Result.IsError) {
				t.Errorf("tools/call %s succeeded: %s", c.tool, raw)
			}
			if got := readWebOnlyState(t, e); got != want {
				t.Errorf("state after the call = %+v, want %+v", got, want)
			}
		})
	}
	if listed["create_operator_tenant"] {
		t.Error("create_operator_tenant is in the MCP catalog")
	}
}

// The handlers refuse every channel but the web app's, so a tool that slips
// back into the catalog, or an operation reached another way, still cannot
// make these changes.
func TestWebOnlyHandlersRefuseOtherChannels(t *testing.T) {
	e, _, _ := newAssistantEnv(t)
	for _, ch := range []struct {
		name        string
		channel     string
		interactive bool
	}{
		{"access token", auth.ChannelToken, false},
		{"MCP", auth.ChannelMCP, true},
		{"assistant", auth.ChannelAssistant, true},
	} {
		t.Run(ch.name, func(t *testing.T) {
			ctx := auth.WithPrincipal(context.Background(), principalOf(t, e, "t1", "u-t1-admin", ch.channel, ch.interactive))
			admin := Role("admin")
			calls := map[string]func() error{
				"InviteMember": func() error {
					_, err := e.api.InviteMember(ctx, InviteMemberRequestObject{Body: &InviteMemberRequest{Email: "new@example.test", Role: admin, Scope: Scope{OrgUnitIds: []string{}, MetricKeys: []string{}}}})
					return err
				},
				"UpdateMember": func() error {
					_, err := e.api.UpdateMember(ctx, UpdateMemberRequestObject{UserId: "u-t1-viewer", Body: &UpdateMemberRequest{Role: &admin}})
					return err
				},
				"PutAssistantSettings": func() error {
					_, err := e.api.PutAssistantSettings(ctx, PutAssistantSettingsRequestObject{Body: &AssistantSettings{Enabled: false, Model: "other-model"}})
					return err
				},
				"PutMyAssistantCredential": func() error {
					_, err := e.api.PutMyAssistantCredential(ctx, PutMyAssistantCredentialRequestObject{Body: &PutAssistantCredentialRequest{ApiKey: exampleAPIKey}})
					return err
				},
				"DeleteMyAssistantCredential": func() error {
					_, err := e.api.DeleteMyAssistantCredential(ctx, DeleteMyAssistantCredentialRequestObject{})
					return err
				},
			}
			for name, call := range calls {
				var ae *apiError
				if err := call(); !errors.As(err, &ae) || ae.status != http.StatusForbidden {
					t.Errorf("%s: err = %v, want 403", name, err)
				}
			}
		})
	}

	op := auth.Principal{UserID: "u-operator", IsOperator: true, Channel: auth.ChannelMCP, Interactive: true}
	_, err := e.api.CreateOperatorTenant(auth.WithPrincipal(context.Background(), op), CreateOperatorTenantRequestObject{Body: &CreateTenantRequest{
		Name: "Steered", Auth0OrgId: "org_steered", FiscalYearStartMonth: 1, AdminEmail: "someone@example.test",
	}})
	var ae *apiError
	if !errors.As(err, &ae) || ae.status != http.StatusForbidden {
		t.Errorf("CreateOperatorTenant over MCP: err = %v, want 403", err)
	}
}
