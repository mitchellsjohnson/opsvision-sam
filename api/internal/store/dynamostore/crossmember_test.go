package dynamostore

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"opsvision/internal/auth"
	"opsvision/internal/domain"
	"opsvision/internal/httpapi"
)

// A sub containing '#' would put a member's thread keys inside another
// member's key range in this table (ATHREAD#<user>#<thread>). These tests run
// the real middleware and handlers over the table layout to show that no
// member can reach another member's threads that way.

const crossMemberSecret = "cross-member-test-secret-0123456789"

func crossMemberAPI(t *testing.T) (http.Handler, string) {
	t.Helper()
	st := New(newMemDynamo(), "test")
	org := "org_cross"
	tenant := domain.Tenant{
		ID: "tenant-cross", Name: "Cross", Auth0OrgID: org,
		FiscalYearStartMonth: time.January,
		StatusScale:          domain.DefaultStatusScale(),
		DefaultRole:          domain.RoleContributor,
		CreatedAt:            time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	}
	if err := st.CreateTenant(context.Background(), tenant); err != nil {
		t.Fatal(err)
	}
	mw, err := auth.Middleware(auth.Config{Mode: auth.ModeDev, DevSecret: crossMemberSecret}, st)
	if err != nil {
		t.Fatal(err)
	}
	return httpapi.NewHandler(httpapi.NewServer(httpapi.Deps{Store: st}), mw), org
}

func crossMemberCall(t *testing.T, h http.Handler, org, sub, method, path string) (int, []byte) {
	t.Helper()
	tok, err := auth.IssueDevToken(crossMemberSecret, sub, "", "", org, false)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(method, path, nil)
	r.Header.Set("Authorization", "Bearer "+tok)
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

// TestNoMemberReachesAThreadThroughAHashInItsID: a member whose sub is a
// prefix of another member's sub cannot address that member's thread as
// "<suffix>#<thread>".
func TestNoMemberReachesAThreadThroughAHashInItsID(t *testing.T) {
	h, org := crossMemberAPI(t)
	const short = "dev|short"
	long := short + "#x"

	code, longThread := createThread(t, h, org, long)
	if code != http.StatusUnauthorized {
		t.Errorf("long sub %q create thread: got %d, want 401", long, code)
	}
	if code == http.StatusCreated {
		// The table holds ATHREAD#dev|short#x#<id>, which the short sub
		// would address as thread "x#<id>".
		path := "/v1/assistant/threads/" + url.PathEscape("x#"+longThread)
		if code, body := crossMemberCall(t, h, org, short, http.MethodGet, path); code != http.StatusNotFound {
			t.Errorf("short sub reads the long sub's thread: got %d %s, want 404", code, body)
		}
		code, body := crossMemberCall(t, h, org, short, http.MethodGet, "/v1/assistant/threads")
		if code != http.StatusOK {
			t.Fatalf("short list: %d %s", code, body)
		}
		if ids := threadIDs(t, body); len(ids) != 0 {
			t.Errorf("short sub's thread list = %v, want none", ids)
		}
		if code, _ := crossMemberCall(t, h, org, short, http.MethodDelete, path); code != http.StatusNotFound {
			t.Errorf("short sub deletes the long sub's thread: got %d, want 404", code)
		}
	}
}
