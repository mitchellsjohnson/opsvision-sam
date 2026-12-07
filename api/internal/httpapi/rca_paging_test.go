package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"opsvision/internal/demo"
	"opsvision/internal/domain"
	"opsvision/internal/store"
)

func TestPageOf(t *testing.T) {
	item := strings.Repeat("a", 98) // 100 bytes as JSON, 101 with its comma
	items := []string{item, item, item, item}
	cases := []struct {
		name       string
		items      []string
		from, size int
		budget     int
		want, left int
		next       string
	}{
		{name: "fits", items: items, size: 10, budget: 1000, want: 4, left: 1000 - 4*101},
		{name: "size first", items: items, size: 2, budget: 1000, want: 2, left: 1000 - 2*101, next: "2"},
		{name: "bytes first", items: items, size: 10, budget: 303, want: 3, left: 0, next: "3"},
		{name: "a byte short", items: items, size: 10, budget: 302, want: 2, left: 100, next: "2"},
		{name: "one over the budget is kept", items: items, size: 10, budget: 50, want: 1, left: 50 - 101, next: "1"},
		{name: "from a cursor", items: items, from: 3, size: 10, budget: 50, want: 1, left: 50 - 101},
		{name: "past the end", items: items, from: 9, size: 10, budget: 50, want: 0, left: 50},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			page, next, left, err := pageOf(c.items, c.from, c.size, c.budget)
			if err != nil {
				t.Fatal(err)
			}
			got := ""
			if next != nil {
				got = *next
			}
			if len(page) != c.want || left != c.left || got != c.next {
				t.Errorf("pageOf = %d items, %d bytes left, next %q; want %d, %d, %q", len(page), left, got, c.want, c.left, c.next)
			}
		})
	}
}

// hostile is n runes that each take 6 bytes as JSON ("<").
func hostile(n int) string { return strings.Repeat("<", n) }

// addMissedEpics adds n open epics of one product, due in October 2026 and
// so missed, with titles, keys and URLs from the given functions.
func addMissedEpics(t *testing.T, e *testEnv, product string, n int, key func(i int) string, title func(i int) string, url func(i int) string) {
	t.Helper()
	asOf := domain.Date{Time: time.Date(2026, time.October, 31, 0, 0, 0, 0, time.UTC)}
	sn := domain.Snapshot{ID: "snap-epic-missed", RecordType: "epic", Source: "tracker", AsOf: asOf, FileName: "missed.csv",
		CreatedBy: "dev|admin", CreatedAt: demoNow, Counts: map[string]int{}}
	created := domain.Date{Time: time.Date(2026, time.July, 1, 0, 0, 0, 0, time.UTC)}
	due := domain.Date{Time: time.Date(2026, time.October, 10, 0, 0, 0, 0, time.UTC)}
	revs := make([]store.RecordRevisionWrite, 0, n)
	for i := range n {
		f := domain.RecordFields{SubjectKey: product, Title: title(i), Status: "In Progress", URL: url(i), Priority: hostile(1000),
			State: domain.StateOpen, CreatedAt: created, DueAt: &due}
		revs = append(revs, store.RecordRevisionWrite{Source: "tracker", ExternalID: key(i), Type: "epic",
			Rev: domain.RecordRevision{AsOf: asOf, SnapshotID: sn.ID, Fields: f}})
	}
	if err := e.store.ApplySnapshot(context.Background(), demo.TenantID, sn, revs); err != nil {
		t.Fatal(err)
	}
}

// TestBudgetAttributionRecords: 60 missed epics at the text limits, with
// titles that take 6 bytes a rune as JSON and 2 KB links, page by bytes:
// the first page and every recordsCursor page stay under 32 KB, and all 60
// are listed once.
func TestBudgetAttributionRecords(t *testing.T) {
	e := newDemoEnv(t)
	key := func(i int) string { return fmt.Sprintf("BIG-%03d", i+1) }
	addMissedEpics(t, e, "Billing", 60, key,
		func(i int) string { return hostile(200) },
		func(i int) string {
			u := "https://tracker.example/browse/" + key(i) + "?q="
			return u + strings.Repeat("a", domain.MaxRCAURLBytes-len(u))
		})
	admin := e.tokens["admin"]
	seen := map[string]int{}
	var cursor *string
	for pages := 0; ; pages++ {
		var extra []string
		if cursor != nil {
			extra = []string{"recordsCursor", *cursor}
		}
		status, raw := e.call(t, admin, "GET", attributionPath("epics_on_time", "billing", "2026-M10", extra...), nil)
		var page CellAttribution
		if status != 200 || json.Unmarshal(raw, &page) != nil || pages > 60 {
			t.Fatalf("page %d: status %d: %.300s", pages, status, raw)
		}
		t.Logf("page %d: %d records, %d bytes", pages, len(page.Records), len(raw))
		if len(raw) >= 32*kb {
			t.Errorf("page %d is %d bytes, want under 32 KB", pages, len(raw))
		}
		if len(page.Records) == 0 {
			t.Errorf("page %d lists no records", pages)
		}
		for _, r := range page.Records {
			seen[r.Contribution.ExternalId]++
		}
		if page.RecordsCursor == nil {
			break
		}
		cursor = page.RecordsCursor
	}
	for i := range 60 {
		if seen[key(i)] != 1 {
			t.Errorf("%s is listed %d times", key(i), seen[key(i)])
		}
	}
}
