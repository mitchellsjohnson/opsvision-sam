package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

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

// TestAttributionImportedTextClipped: a 100 KB title, key or external ID
// reaches the card cut to its limit, and a record's URL is checked like an
// incident's, so one imported row cannot fill a page.
func TestAttributionImportedTextClipped(t *testing.T) {
	huge := strings.Repeat("x", 100<<10)
	e := newDemoEnv(t)
	setDowntime(t, e, "checkout-api", 600)
	addIncidentRecords(t, e, "incident-tracker",
		incidentFixture{key: "HUGE-" + huge, service: "Checkout API", start: oct(7, 9, 0, 0), length: 5 * time.Minute, severity: huge},
		incidentFixture{key: "NEXT-" + huge, service: "Checkout API", start: oct(7, 9, 2, 0), length: 5 * time.Minute})
	addIncidentRecords(t, e, "status-monitor",
		incidentFixture{key: "SAME-" + huge, service: "Checkout API", start: oct(7, 9, 0, 0), length: 5 * time.Minute})
	status, raw := e.call(t, e.tokens["admin"], "GET", attributionPath("uptime", "checkout-api", "2026-M10"), nil)
	var a CellAttribution
	if status != 200 || json.Unmarshal(raw, &a) != nil || len(a.Incidents) != 3 {
		t.Fatalf("status %d: %.300s", status, raw)
	}
	if len(raw) >= 16*kb {
		t.Errorf("page is %d bytes, want under 16 KB", len(raw))
	}
	t.Logf("incidents page: %d bytes", len(raw))
	i := slices.IndexFunc(a.Incidents, func(in RcaIncident) bool { return strings.HasPrefix(in.Key, "HUGE-") })
	if i < 0 {
		t.Fatalf("no HUGE- incident among %d", len(a.Incidents))
	}
	in := a.Incidents[i]
	for name, c := range map[string]struct {
		s string
		n int
	}{"key": {in.Key, 128}, "title": {in.Title, 200}, "severity": {in.Severity, 64}} {
		if utf8.RuneCountInString(c.s) != c.n || !strings.HasSuffix(c.s, "…") {
			t.Errorf("%s is %d runes (%.20q…), want %d ending in an ellipsis", name, utf8.RuneCountInString(c.s), c.s, c.n)
		}
	}
	var overlaps, same bool
	for _, note := range in.Notes {
		overlaps = overlaps || strings.HasPrefix(note, "Overlaps NEXT-")
		same = same || strings.HasPrefix(note, "Same window as SAME-")
		if len(note) > 2*128 {
			t.Errorf("note is %d bytes: %.60q", len(note), note)
		}
	}
	if !overlaps || !same {
		t.Errorf("notes = %.200q, want an overlap and a same-window note", in.Notes)
	}

	addMissedEpics(t, e, "Billing", 1,
		func(int) string { return "EPIC-" + huge },
		func(int) string { return huge },
		func(int) string { return "https://user:pw@tracker.example/browse/EPIC-1" })
	status, raw = e.call(t, e.tokens["admin"], "GET", attributionPath("epics_on_time", "billing", "2026-M10"), nil)
	if status != 200 || json.Unmarshal(raw, &a) != nil {
		t.Fatalf("status %d: %.300s", status, raw)
	}
	if len(raw) >= 16*kb {
		t.Errorf("records page is %d bytes, want under 16 KB", len(raw))
	}
	t.Logf("records page: %d bytes", len(raw))
	found := false
	for _, r := range a.Records {
		c := r.Contribution
		if !strings.HasPrefix(c.ExternalId, "EPIC-") {
			continue
		}
		found = true
		// The priority is 1,000 "<": 6 bytes each as JSON, so its 192 bytes
		// cut it first, to 31 of them and an ellipsis.
		if utf8.RuneCountInString(c.ExternalId) != 128 || utf8.RuneCountInString(c.Title) != 200 ||
			c.Priority != strings.Repeat("<", 31)+"…" || c.Url != "" {
			t.Errorf("record = %d-rune ID, %d-rune title, priority %.40q, URL %q", utf8.RuneCountInString(c.ExternalId),
				utf8.RuneCountInString(c.Title), c.Priority, c.Url)
		}
	}
	if !found {
		t.Errorf("the missed epic is not among %d records", len(a.Records))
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
		func(i int) string { return hostile(importedTitleRunes) },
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

// TestBudgetAttributionManyOverlaps: 300 incidents with 128-rune keys in one
// 20-minute window, half from each of two sources, so each overlaps 299 and
// shares its window with 150. Each row names at most 5 overlaps and 5
// same-window incidents, then counts the rest, so the first page and
// every incidentsCursor page stay under 32 KB.
func TestBudgetAttributionManyOverlaps(t *testing.T) {
	e := newDemoEnv(t)
	setDowntime(t, e, "checkout-api", 1200)
	for _, source := range []string{"incident-tracker", "status-monitor"} {
		incs := make([]incidentFixture, 150)
		for i := range incs {
			k := fmt.Sprintf("%s-%03d-", source[:3], i)
			incs[i] = incidentFixture{key: k + strings.Repeat("k", importedKeyRunes-len(k)), service: "Checkout API", start: oct(7, 9, 0, 0), length: 20 * time.Minute}
		}
		addIncidentRecords(t, e, source, incs...)
	}
	admin := e.tokens["admin"]
	seen := 0
	var cursor *string
	for pages := 0; ; pages++ {
		var extra []string
		if cursor != nil {
			extra = []string{"incidentsCursor", *cursor}
		}
		status, raw := e.call(t, admin, "GET", attributionPath("uptime", "checkout-api", "2026-M10", extra...), nil)
		var page CellAttribution
		if status != 200 || json.Unmarshal(raw, &page) != nil || pages > 300 {
			t.Fatalf("page %d: status %d: %.300s", pages, status, raw)
		}
		t.Logf("page %d: %d incidents, %d bytes", pages, len(page.Incidents), len(raw))
		if len(raw) >= 32*kb {
			t.Errorf("page %d is %d bytes, want under 32 KB", pages, len(raw))
		}
		for _, in := range page.Incidents {
			seen++
			var overlaps, same int
			for _, n := range in.Notes {
				switch {
				case strings.HasPrefix(n, "Overlaps "):
					overlaps++
				case strings.HasPrefix(n, "Same window as "):
					same++
				}
			}
			if overlaps != 6 || same != 6 {
				t.Fatalf("%.12s… has %d overlap and %d same-window notes, want 6 each: %q", in.Key, overlaps, same, in.Notes[len(in.Notes)-2:])
			}
		}
		if page.IncidentsCursor == nil {
			break
		}
		cursor = page.IncidentsCursor
	}
	if seen != 300 {
		t.Errorf("listed %d incidents, want 300", seen)
	}
}

// TestAttributionLongIDsStayDistinct: external IDs past the key limit that
// share their first runes still differ on the card, since the web keys rows
// by source and external ID, and each is cut to 128 runes.
func TestAttributionLongIDsStayDistinct(t *testing.T) {
	long := "LONG-" + strings.Repeat("x", 300)
	e := newDemoEnv(t)
	setDowntime(t, e, "checkout-api", 600)
	addIncidentRecords(t, e, "incident-tracker",
		incidentFixture{key: long + "a", service: "Checkout API", start: oct(7, 9, 0, 0), length: 5 * time.Minute},
		incidentFixture{key: long + "b", service: "Checkout API", start: oct(8, 9, 0, 0), length: 5 * time.Minute})
	a := getAttribution(t, e, e.tokens["admin"], "uptime", "checkout-api", "2026-M10")
	ids := []string{}
	for _, in := range a.Incidents {
		ids = append(ids, in.ExternalId)
	}
	addMissedEpics(t, e, "Billing", 2, func(i int) string { return long + string(rune('a'+i)) },
		func(int) string { return "Missed" }, func(int) string { return "" })
	r := getAttribution(t, e, e.tokens["admin"], "epics_on_time", "billing", "2026-M10")
	for _, rec := range r.Records {
		if strings.HasPrefix(rec.Contribution.ExternalId, "LONG-") {
			ids = append(ids, rec.Contribution.ExternalId)
		}
	}
	if len(ids) != 4 || ids[0] == ids[1] || ids[2] == ids[3] {
		t.Fatalf("external IDs = %q, want two distinct incidents and two distinct records", ids)
	}
	for _, id := range ids {
		if n := utf8.RuneCountInString(id); n != 128 {
			t.Errorf("external ID %.20q… is %d runes, want 128", id, n)
		}
	}
}

// TestBudgetAttributionHostile: valid input built to be as large as JSON
// allows. 300 incidents in one outage, with keys, titles and severities of
// "<", ">" and "&" (6 bytes each as JSON); half from one source with plain
// 2,048-byte links, half from a source named with "&" with 2,048-byte links
// of "&", which are dropped. Over them is a stale company summary of "<"
// with 3 links at the title and URL limits, 2 plain and 1 of "&". Every page
// of the service's and the company's cards, first and by cursor, is at most
// 28 KB, a 4 KB margin under the 32 KB the spec allows, and at most the 24 KB
// target unless it holds a single incident.
func TestBudgetAttributionHostile(t *testing.T) {
	e := newDemoEnv(t)
	setDowntime(t, e, "checkout-api", 1200)
	longURL := func(prefix, fill string) string {
		u := "https://tracker.example/browse?" + prefix
		return u + strings.Repeat(fill, domain.MaxRCAURLBytes-len(u))
	}
	for _, source := range []string{"incident-tracker", "status&" + strings.Repeat("&", 200)} {
		fill := map[bool]string{true: "&", false: "a"}[strings.Contains(source, "&")]
		incs := make([]incidentFixture, 150)
		for i := range incs {
			k := fmt.Sprintf("%s%03d", source[:3], i)
			incs[i] = incidentFixture{key: k + strings.Repeat("<>&", 300), service: "Checkout API", start: oct(7, 9, 0, 0), length: 20 * time.Minute,
				severity: strings.Repeat("&", 300), url: longURL(k, fill)}
		}
		addIncidentRecords(t, e, source, incs...)
	}
	links := make([]domain.RCALink, 3)
	for i := range links {
		links[i] = domain.RCALink{Title: strings.Repeat("<", domain.MaxRCATitleRunes), URL: longURL(fmt.Sprint(i), map[bool]string{true: "&", false: "a"}[i == 1])}
	}
	putSummary(t, e, "uptime", oct2026, strings.Repeat("<", domain.MaxRCATextRunes), links)
	admin := e.tokens["admin"]
	for _, subject := range []string{"checkout-api", "acme"} {
		seen, largest, item := 0, 0, 0
		var cursor *string
		for pages := 0; ; pages++ {
			var extra []string
			if cursor != nil {
				extra = []string{"incidentsCursor", *cursor}
			}
			status, raw := e.call(t, admin, "GET", attributionPath("uptime", subject, "2026-M10", extra...), nil)
			largest = max(largest, len(raw))
			var page CellAttribution
			if status != 200 || json.Unmarshal(raw, &page) != nil || pages > 300 {
				t.Fatalf("%s page %d: status %d: %.300s", subject, pages, status, raw)
			}
			if pages == 0 {
				t.Logf("%s first page: %d incidents, %d children, summary %t, %d bytes", subject, len(page.Incidents), len(page.Children), page.Summary != nil, len(raw))
			}
			if len(raw) > 28*kb {
				t.Errorf("%s page %d is %d bytes, want at most 28 KB", subject, pages, len(raw))
			}
			// Only a page of one item, kept so paging moves on, may pass the
			// 24 KB target.
			if len(page.Incidents) > 1 && len(raw) > 24*kb {
				t.Errorf("%s page %d is %d bytes for %d incidents, want at most 24 KB", subject, pages, len(raw), len(page.Incidents))
			}
			if len(page.Incidents) == 0 {
				t.Fatalf("%s page %d lists no incidents", subject, pages)
			}
			for _, in := range page.Incidents {
				b, _ := json.Marshal(in)
				item = max(item, len(b))
			}
			for _, in := range page.Incidents {
				if strings.Contains(in.Key, "<>&") {
					seen++
					if amp := strings.Contains(in.Source, "&"); amp != (in.Url == "") {
						t.Fatalf("%.12s… from %.8q… has link %.40q", in.Key, in.Source, in.Url)
					}
				}
			}
			if s := page.Summary; pages == 0 && (s == nil || len(s.Links) != 2 || s.LinksTotal != 3) {
				t.Fatalf("%s summary = %+v, want the 2 plain links of 3", subject, s)
			}
			if page.IncidentsCursor == nil {
				break
			}
			cursor = page.IncidentsCursor
		}
		t.Logf("%s: largest page %d bytes, largest incident %d bytes", subject, largest, item)
		if seen != 300 {
			t.Errorf("%s lists %d incidents, want 300", subject, seen)
		}
	}
}

// TestCardLimits pins the card's limits to the values spec §6.6 states.
func TestCardLimits(t *testing.T) {
	got := []int{importedTitleRunes, importedTitleBytes, importedKeyRunes, importedKeyBytes, importedTagRunes, importedTagBytes, importedURLBytes, noteKeys,
		attributionPageBytes, cursorBytes, firstIncidents, firstRecords, attributionPage}
	want := []int{200, 600, 128, 384, 64, 192, 2048, 5, 24576, 64, 5, 10, 50}
	if !slices.Equal(got, want) {
		t.Errorf("limits = %v, want %v", got, want)
	}
}
