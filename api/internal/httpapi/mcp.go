package httpapi

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"sync"

	"opsvision/internal/auth"
	"opsvision/internal/mcp"
	"opsvision/internal/objects"
)

// mcpPath is the MCP endpoint (see package mcp).
const mcpPath = "/v1/mcp"

// mcpExcluded are the operations MCP does not offer as tools, by tool name
// (the embedded spec's operationIds are capitalized by the generator).
// Access tokens and assistant keys stay in the web app: a secret handled by
// a tool would land in the model's context. Role grants, new tenants and the
// assistant settings outlive the call that makes them, and their handlers
// refuse every channel but the web app (inWebApp). Deleting an exec summary
// is a hard, destructive write that reopens the publish gate, and an injected
// incident title could steer an agent towards it. Unlocking a month reopens
// it to edits, the same kind of gate-reopening write, and an injected title
// could steer an agent to it too. An MCP client is already a model, so it
// needs no summary drafts run on the user's key.
var mcpExcluded = map[string]bool{
	"list_my_tokens":                 true,
	"create_my_token":                true,
	"delete_my_token":                true,
	"get_my_assistant_credential":    true,
	"put_my_assistant_credential":    true,
	"delete_my_assistant_credential": true,
	"invite_member":                  true,
	"update_member":                  true,
	"create_operator_tenant":         true,
	"put_assistant_settings":         true,
	// The Slack webhook URL is a secret, kept out of the model's context, and
	// saving it outlives the call.
	"get_slack_webhook":    true,
	"put_slack_webhook":    true,
	"delete_slack_webhook": true,
	// A comment can email people and post to Slack, so only a person in the
	// web app writes one; the assistant may read threads.
	"create_comment_thread":    true,
	"add_comment":              true,
	"update_comment_thread":    true,
	"test_slack_webhook":       true,
	"delete_metric_summary":    true,
	"draft_metric_summary":     true,
	"get_metric_summary_draft": true,
	// Close config writes are admin actions, and the assistant gets read
	// tools only.
	"put_close_config":    true,
	"assign_close_owners": true,
	"unlock_period":       true,
}

var mcpCatalog = sync.OnceValues(func() ([]mcp.Tool, error) {
	spec, err := GetSpec()
	if err != nil {
		return nil, err
	}
	return mcp.BuildCatalog(spec, func(op string) bool { return mcpExcluded[mcp.SnakeCase(op)] })
})

// Tools returns the MCP tool catalog of the API: one tool per operation of
// the embedded spec except the excluded ones. The tools share their schemas;
// treat them as read-only.
func Tools() ([]mcp.Tool, error) {
	tools, err := mcpCatalog()
	return slices.Clone(tools), err
}

// mcpHandler is the MCP endpoint: the catalog dispatched through api on the
// MCP channel, plus import_records_csv.
func (s *Server) mcpHandler(api http.Handler) http.Handler {
	tools, err := mcpCatalog()
	if err != nil {
		panic("httpapi: build the MCP catalog: " + err.Error())
	}
	d := mcp.NewHTTPDispatcher(api, auth.ChannelMCP)
	imp, err := mcp.ImportRecordsCSV(tools, d, s.putImportCSV, s.now)
	if err != nil {
		panic("httpapi: " + err.Error())
	}
	return mcp.NewHandler(tools, d, []mcp.ExtraTool{imp})
}

// putImportCSV stores csv as the file of a CSV import the caller started and
// has not uploaded to yet, as the browser's PUT to the upload URL would.
func (s *Server) putImportCSV(ctx context.Context, importID string, csv []byte) error {
	p, err := tenantAdmin(ctx)
	if err != nil {
		return err
	}
	objs, err := s.objectStore()
	if err != nil {
		return err
	}
	im, err := s.loadImport(ctx, p.Tenant.ID, importID)
	if err != nil {
		return err
	}
	if im.Status != importUploaded || im.CreatedBy != p.UserID || !isCSVUpload(im.ObjectKey) {
		return errors.New("httpapi: the import is not a new CSV import of the caller")
	}
	return objs.Put(ctx, im.ObjectKey, objects.ContentTypeCSV, csv)
}
