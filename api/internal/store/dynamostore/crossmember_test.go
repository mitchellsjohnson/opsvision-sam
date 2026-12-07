package dynamostore

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"

	"opsvision/internal/auth"
	"opsvision/internal/domain"
	"opsvision/internal/httpapi"
	"opsvision/internal/store"
)

// A sub containing '#' would put a member's thread keys inside another
// member's key range in this table (ATHREAD#<user>#<thread>). These tests run
// the real middleware and handlers over the table layout to show that no
// member can reach another member's threads that way.

const crossMemberSecret = "cross-member-test-secret-0123456789"

const crossTenant = "tenant-cross"

var crossNow = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func crossMemberAPI(t *testing.T) (http.Handler, string) {
	h, org, _ := crossMemberStack(t)
	return h, org
}

func crossMemberStack(t *testing.T) (http.Handler, string, *Store) {
	t.Helper()
	st := New(newMemDynamo(), "test")
	org := "org_cross"
	tenant := domain.Tenant{
		ID: crossTenant, Name: "Cross", Auth0OrgID: org,
		FiscalYearStartMonth: time.January,
		StatusScale:          domain.DefaultStatusScale(),
		DefaultRole:          domain.RoleContributor,
		CreatedAt:            crossNow,
	}
	if err := st.CreateTenant(context.Background(), tenant); err != nil {
		t.Fatal(err)
	}
	mw, err := auth.Middleware(auth.Config{Mode: auth.ModeDev, DevSecret: crossMemberSecret}, st)
	if err != nil {
		t.Fatal(err)
	}
	return httpapi.NewHandler(httpapi.NewServer(httpapi.Deps{Store: st}), mw), org, st
}

func crossMemberCall(t *testing.T, h http.Handler, org, sub, method, path string) (int, []byte) {
	t.Helper()
	tok, err := auth.IssueDevToken(crossMemberSecret, sub, "", "", org, false)
	if err != nil {
		t.Fatal(err)
	}
	return bearerCall(h, tok, method, path, "")
}

func bearerCall(h http.Handler, bearer, method, path, body string) (int, []byte) {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+bearer)
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Code, w.Body.Bytes()
}

func threadIDs(t *testing.T, body []byte) []string {
	t.Helper()
	var out struct {
		Threads []struct {
			ID string `json:"id"`
		} `json:"threads"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode thread list %s: %v", body, err)
	}
	ids := make([]string, 0, len(out.Threads))
	for _, th := range out.Threads {
		ids = append(ids, th.ID)
	}
	return ids
}

func createThread(t *testing.T, h http.Handler, org, sub string) (int, string) {
	t.Helper()
	code, body := crossMemberCall(t, h, org, sub, http.MethodPost, "/v1/assistant/threads")
	var th struct {
		ID string `json:"id"`
	}
	if code == http.StatusCreated {
		if err := json.Unmarshal(body, &th); err != nil {
			t.Fatal(err)
		}
	}
	return code, th.ID
}

// TestCraftedSubCannotReachAnotherMembersThreads: a member whose sub is
// "<victim>#<suffix>" must not be able to read, delete or write the victim's
// threads, and the victim must not see theirs.
func TestCraftedSubCannotReachAnotherMembersThreads(t *testing.T) {
	h, org := crossMemberAPI(t)
	const victim = "dev|victim"

	code, victimThread := createThread(t, h, org, victim)
	if code != http.StatusCreated {
		t.Fatalf("victim create thread: %d", code)
	}

	// Write: a thread created under "<victim>#<victim's thread>" would sit in
	// the victim's key range.
	crafted := victim + "#" + victimThread
	if code, _ := createThread(t, h, org, crafted); code != http.StatusUnauthorized {
		t.Errorf("crafted sub %q create thread: got %d, want 401", crafted, code)
	}
	code, body := crossMemberCall(t, h, org, victim, http.MethodGet, "/v1/assistant/threads")
	if code != http.StatusOK {
		t.Fatalf("victim list: %d %s", code, body)
	}
	if ids := threadIDs(t, body); len(ids) != 1 || ids[0] != victimThread {
		t.Errorf("victim's thread list = %v, want only %s", ids, victimThread)
	}

	// Read and delete: every request from a crafted sub is refused.
	for _, m := range []string{http.MethodGet, http.MethodDelete} {
		path := "/v1/assistant/threads/" + url.PathEscape(victimThread)
		if code, _ := crossMemberCall(t, h, org, crafted, m, path); code != http.StatusUnauthorized {
			t.Errorf("crafted sub %s %s: got %d, want 401", m, path, code)
		}
	}
	if code, _ := crossMemberCall(t, h, org, victim, http.MethodGet, "/v1/assistant/threads/"+victimThread); code != http.StatusOK {
		t.Errorf("victim's thread after the crafted calls: got %d, want 200", code)
	}
}

// putMember stores a contributor membership for userID, bypassing the API's
// checks, the way a row written before the sub check would look.
func putMember(t *testing.T, st *Store, userID string) {
	t.Helper()
	m := domain.Membership{UserID: userID, Email: "", Role: domain.RoleContributor,
		Scope: domain.Scope{OrgUnitIDs: []string{}, MetricKeys: []string{}}, CreatedAt: crossNow}
	if err := st.PutMembership(context.Background(), crossTenant, m); err != nil {
		t.Fatal(err)
	}
}

func putThread(t *testing.T, st *Store, userID, id, text string) {
	t.Helper()
	th := domain.AssistantThread{ID: id, UserID: userID, Title: text, CreatedAt: crossNow, UpdatedAt: crossNow}
	msg := domain.AssistantMessage{ID: "m-" + id, Role: domain.AssistantRoleUser, Text: text, Status: domain.AssistantStatusDone, CreatedAt: crossNow}
	if err := st.PutThread(context.Background(), crossTenant, th, []domain.AssistantMessage{msg}, 0); err != nil {
		t.Fatal(err)
	}
}

// TestLegacyHashRowsStayWithTheirOwner: rows a sub containing '#' wrote
// before the sub check (ATHREAD#dev|short#x#t1, AMSG#dev|short#x#t1#..., and
// the same for drafts) sit inside the key range of the member whose id is the
// prefix. That member must not list, read, delete or inherit them.
func TestLegacyHashRowsStayWithTheirOwner(t *testing.T) {
	h, org, st := crossMemberStack(t)
	ctx := context.Background()
	const short = "dev|short"
	long := short + "#x"
	putMember(t, st, long)
	putThread(t, st, long, "t1", "long's question")
	draft := domain.AssistantDraft{ID: "d1", UserID: long, ScorecardID: "sc", Period: "2026-M01", Status: "done", Text: "long's draft", CreatedAt: crossNow, UpdatedAt: crossNow}
	if err := st.PutDraft(ctx, crossTenant, draft, 0); err != nil {
		t.Fatal(err)
	}
	// The short member's own thread "x" shares the message prefix
	// AMSG#dev|short#x# with every message of the long member.
	putMember(t, st, short)
	putThread(t, st, short, "x", "short's question")

	code, body := crossMemberCall(t, h, org, short, http.MethodGet, "/v1/assistant/threads")
	if code != http.StatusOK {
		t.Fatalf("short list: %d %s", code, body)
	}
	if ids := threadIDs(t, body); len(ids) != 1 || ids[0] != "x" {
		t.Errorf("short sub's thread list = %v, want only x", ids)
	}
	path := "/v1/assistant/threads/" + url.PathEscape("x#t1")
	if code, body := crossMemberCall(t, h, org, short, http.MethodGet, path); code != http.StatusNotFound {
		t.Errorf("short sub reads the long sub's thread: got %d %s, want 404", code, body)
	}
	if code, _ := crossMemberCall(t, h, org, short, http.MethodDelete, path); code != http.StatusNotFound {
		t.Errorf("short sub deletes the long sub's thread: got %d, want 404", code)
	}
	code, body = crossMemberCall(t, h, org, short, http.MethodGet, "/v1/assistant/threads/x")
	if code != http.StatusOK {
		t.Fatalf("short reads its own thread: %d %s", code, body)
	}
	if strings.Contains(string(body), "long's question") {
		t.Errorf("short sub's thread x carries the long sub's messages: %s", body)
	}
	if got, err := st.GetThread(ctx, crossTenant, long, "t1"); err != nil || len(got.Messages) != 1 {
		t.Errorf("long sub's thread after the short sub's calls = %+v, %v; want it intact", got, err)
	}

	if ds, err := st.ListDrafts(ctx, crossTenant, short); err != nil || len(ds) != 0 {
		t.Errorf("short sub's drafts = %+v, %v; want none", ds, err)
	}
	if _, err := st.GetDraft(ctx, crossTenant, short, "x#d1"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("short sub reads the long sub's draft: err = %v, want not found", err)
	}
	if err := st.DeleteDraft(ctx, crossTenant, short, "x#d1"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("short sub deletes the long sub's draft: err = %v, want not found", err)
	}
	if _, err := st.GetDraft(ctx, crossTenant, long, "d1"); err != nil {
		t.Errorf("long sub's draft after the short sub's calls: %v", err)
	}
}

// staleRead hands every item GetItem finds to the store as if userID owned
// it under id: what a delete that trusts an earlier read would see if the
// row changed owner between the read and the delete.
type staleRead struct {
	*memDynamo
	userID, id string
}

func (s staleRead) GetItem(ctx context.Context, in *dynamodb.GetItemInput, opts ...func(*dynamodb.Options)) (*dynamodb.GetItemOutput, error) {
	out, err := s.memDynamo.GetItem(ctx, in, opts...)
	if err != nil || out.Item == nil {
		return out, err
	}
	item := maps.Clone(out.Item)
	item["UserID"] = str(s.userID)
	for _, k := range []string{"ThreadID", "DraftID"} {
		if _, ok := item[k]; ok {
			item[k] = str(s.id)
		}
	}
	return &dynamodb.GetItemOutput{Item: item}, nil
}

// TestOwnerDeletesAreConditional: DeleteThread and DeleteDraft must check the
// stored owner in the delete itself, so a row whose owner is not the caller
// stays in place whatever an earlier read returned.
func TestOwnerDeletesAreConditional(t *testing.T) {
	ctx := context.Background()
	mem := newMemDynamo()
	st := New(mem, "test")
	const short = "dev|short"
	long := short + "#x"
	putThread(t, st, long, "t1", "long's question")
	draft := domain.AssistantDraft{ID: "d1", UserID: long, ScorecardID: "sc", Period: "2026-M01", Status: "done", Text: "long's draft", CreatedAt: crossNow, UpdatedAt: crossNow}
	if err := st.PutDraft(ctx, crossTenant, draft, 0); err != nil {
		t.Fatal(err)
	}

	threads := New(staleRead{memDynamo: mem, userID: short, id: "x#t1"}, "test")
	if err := threads.DeleteThread(ctx, crossTenant, short, "x#t1"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("short sub deletes the long sub's thread: err = %v, want not found", err)
	}
	if got, err := st.GetThread(ctx, crossTenant, long, "t1"); err != nil || len(got.Messages) != 1 {
		t.Errorf("long sub's thread after the delete = %+v, %v; want it intact", got, err)
	}

	drafts := New(staleRead{memDynamo: mem, userID: short, id: "x#d1"}, "test")
	if err := drafts.DeleteDraft(ctx, crossTenant, short, "x#d1"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("short sub deletes the long sub's draft: err = %v, want not found", err)
	}
	if _, err := st.GetDraft(ctx, crossTenant, long, "d1"); err != nil {
		t.Errorf("long sub's draft after the delete: %v", err)
	}

	// The caller's own rows still delete.
	putThread(t, st, short, "t2", "short's question")
	if err := st.DeleteThread(ctx, crossTenant, short, "t2"); err != nil {
		t.Errorf("short sub deletes its own thread: %v", err)
	}
	if _, err := st.GetThread(ctx, crossTenant, short, "t2"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("short sub's own thread after delete: err = %v, want not found", err)
	}
	if err := st.DeleteDraft(ctx, crossTenant, long, "d1"); err != nil {
		t.Errorf("long sub deletes its own draft: %v", err)
	}
}

// TestDeletingAThreadKeepsAnotherOwnersMessages: the short member's thread
// "x" has the message prefix AMSG#dev|short#x#, which also matches every
// message of the long member's thread t1. Deleting x must delete only x.
func TestDeletingAThreadKeepsAnotherOwnersMessages(t *testing.T) {
	ctx := context.Background()
	st := New(newMemDynamo(), "test")
	const short = "dev|short"
	long := short + "#x"
	th := domain.AssistantThread{ID: "t1", UserID: long, Title: "long's thread", CreatedAt: crossNow, UpdatedAt: crossNow}
	var msgs []domain.AssistantMessage
	for _, id := range []string{"m1", "m2", "m3"} {
		msgs = append(msgs, domain.AssistantMessage{ID: id, Role: domain.AssistantRoleUser, Text: "long's " + id, Status: domain.AssistantStatusDone, CreatedAt: crossNow})
	}
	if err := st.PutThread(ctx, crossTenant, th, msgs, 0); err != nil {
		t.Fatal(err)
	}
	putThread(t, st, short, "x", "short's question")

	if err := st.DeleteThread(ctx, crossTenant, short, "x"); err != nil {
		t.Fatalf("short sub deletes its own thread x: %v", err)
	}
	if _, err := st.GetThread(ctx, crossTenant, short, "x"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("short sub's thread x after delete: err = %v, want not found", err)
	}
	got, err := st.GetThread(ctx, crossTenant, long, "t1")
	if err != nil {
		t.Fatalf("long sub's thread after the short sub's delete: %v", err)
	}
	if len(got.Messages) != len(msgs) {
		t.Errorf("long sub's thread has %d messages after the short sub deleted x, want %d", len(got.Messages), len(msgs))
	}
}

// TestLegacyHashLayoutStaysWithItsOwner: a layout row written for an owner
// whose id contains '#' (LAYOUT#dev|short#x#sc) is inside the key range of the
// member whose id is the prefix. That member must not read or overwrite it.
func TestLegacyHashLayoutStaysWithItsOwner(t *testing.T) {
	ctx := context.Background()
	st := New(newMemDynamo(), "test")
	const short = "dev|short"
	long := short + "#x"
	if _, err := st.PutLayout(ctx, crossTenant, long, "sc", []domain.LayoutItem{}, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetLayout(ctx, crossTenant, short, "x#sc"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("short sub reads the long sub's layout: err = %v, want not found", err)
	}
	if _, err := st.PutLayout(ctx, crossTenant, short, "x#sc", []domain.LayoutItem{}, 1); !errors.Is(err, store.ErrConflict) {
		t.Errorf("short sub overwrites the long sub's layout: err = %v, want conflict", err)
	}
	if got, err := st.GetLayout(ctx, crossTenant, long, "sc"); err != nil || got.Revision != 1 {
		t.Errorf("long sub's layout = %+v, %v; want revision 1", got, err)
	}
	if got, err := st.PutLayout(ctx, crossTenant, long, "sc", []domain.LayoutItem{}, 1); err != nil || got.Revision != 2 {
		t.Errorf("long sub updates its own layout = %+v, %v; want revision 2", got, err)
	}
}

// TestAccessTokenOwnerWithHashIsRefused: an access token issued before the
// sub check to an owner whose id contains '#' must not authenticate, over
// REST or MCP.
func TestAccessTokenOwnerWithHashIsRefused(t *testing.T) {
	h, _, st := crossMemberStack(t)
	long := "dev|short#x"
	putMember(t, st, long)
	secret, hash, prefix, err := auth.NewToken()
	if err != nil {
		t.Fatal(err)
	}
	tok := domain.AccessToken{ID: "tok-1", TenantID: crossTenant, UserID: long, Name: "Script", Prefix: prefix, Hash: hash,
		CreatedAt: time.Now().Add(-time.Hour), ExpiresAt: time.Now().Add(24 * time.Hour)}
	if err := st.PutToken(context.Background(), tok); err != nil {
		t.Fatal(err)
	}

	if code, body := bearerCall(h, secret, http.MethodPost, "/v1/assistant/threads", ""); code != http.StatusUnauthorized {
		t.Errorf("REST with the token: got %d %s, want 401", code, body)
	}
	mcpCall := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"create_assistant_thread","arguments":{}}}`
	if code, body := bearerCall(h, secret, http.MethodPost, "/v1/mcp", mcpCall); code != http.StatusUnauthorized {
		t.Errorf("MCP with the token: got %d %s, want 401", code, body)
	}
	if ths, err := st.ListThreads(context.Background(), crossTenant, long); err != nil || len(ths) != 0 {
		t.Errorf("threads under the token's owner = %+v, %v; want none", ths, err)
	}
}
