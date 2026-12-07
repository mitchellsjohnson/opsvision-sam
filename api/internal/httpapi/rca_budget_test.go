package httpapi

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"testing"
	"time"

	"opsvision/internal/demo"
	"opsvision/internal/domain"
	"opsvision/internal/period"
	"opsvision/internal/store"
)

const kb = 1024

// maxLinks are 25 links whose titles and URLs total exactly the 16,384-byte
// budget, each title 80 runes.
func maxLinks(t *testing.T, tag string) []domain.RCALink {
	t.Helper()
	out := make([]domain.RCALink, 0, domain.MaxRCALinks)
	left := domain.MaxRCALinkBytes
	for i := range domain.MaxRCALinks {
		title := fmt.Sprintf("%s link %02d ", tag, i+1)
		title += strings.Repeat("t", 80-len(title))
		share := left / (domain.MaxRCALinks - i)
		u := fmt.Sprintf("https://tracker.example/browse/%s-%02d?q=", tag, i+1)
		u += strings.Repeat("a", share-len(title)-len(u))
		out = append(out, domain.RCALink{Title: title, URL: u})
		left -= len(title) + len(u)
	}
	r := domain.CellRCA{Text: "x", Links: out}
	if errs := r.Validate(); len(errs) != 0 {
		t.Fatalf("maximum links do not validate: %v", errs)
	}
	return out
}

// maxText is 280 two-byte runes.
var maxText = strings.Repeat("é", domain.MaxRCATextRunes)

// putSummary stores a summary on the demo company directly.
func putSummary(t *testing.T, e *testEnv, metric string, p period.Period, text string, links []domain.RCALink) {
	t.Helper()
	ctx := context.Background()
	rev := 0
	if r, ok := storedSummary(t, e, metric, p); ok {
		rev = r.Revision
	}
	r := domain.CellRCA{ScorecardID: demo.ScorecardID, MetricKey: metric, SubjectID: "acme", Period: p, Text: text, Links: links,
		AuthorID: "dev|admin", AuthorName: "Avery Admin", Channel: domain.RCAChannelWeb, CreatedAt: demoNow, UpdatedAt: demoNow,
		Basis: domain.RCABasis{Display: "1%", Status: "R", Evidence: []string{}}}
	if _, err := e.store.PutRCA(ctx, demo.TenantID, r, rev); err != nil {
		t.Fatal(err)
	}
}

func gzipped(t *testing.T, b []byte) int {
	t.Helper()
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	if _, err := w.Write(b); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Len()
}

// cpuCost runs a and b alternately n times each and returns the process CPU
// time each took in total, and their last results. CPU time leaves out the
// time spent waiting for a core, which is what other load on the machine
// adds to wall time, and alternating puts whatever load still adds on both
// sides alike. The collector is off while each runs and runs between them,
// so neither pays for the other's garbage, and collection cost is not
// counted.
func cpuCost(t *testing.T, n int, a, b func() []byte) (costA, costB time.Duration, outA, outB []byte) {
	t.Helper()
	defer debug.SetGCPercent(debug.SetGCPercent(-1))
	run := func(f func() []byte) (time.Duration, []byte) {
		runtime.GC()
		start := cpuTime(t)
		out := f()
		return cpuTime(t) - start, out
	}
	for range n {
		var d time.Duration
		d, outA = run(a)
		costA += d
		d, outB = run(b)
		costB += d
	}
	return costA, costB, outA, outB
}

// TestBudgetOverview: summary state grows an Overview sized like the
// demo's (newBudgetFixture) by at most 2% gzipped and 1% raw, keeps it under
// 1 MB as sent, and costs at most half again the CPU time of the view
// without it. The view without summary state is already over 512 KB raw
// (every subject, 18 columns and year to date), so that limit is the
// view's, not this state's. The fixture, not the demo, is measured, so a
// change to the demo seed cannot move the ratio.
func TestBudgetOverview(t *testing.T) {
	e, ctx := newBudgetFixture(t)
	var params GetScorecardViewParams
	months := []string{"2025-M11", "2025-M12", "2026-M01", "2026-M02", "2026-M03", "2026-M04", "2026-M05", "2026-M06",
		"2026-M07", "2026-M08", "2026-M09", "2026-M10", "2025-Q4", "2026-Q1", "2026-Q2", "2026-Q3", "2025-H2", "2026-H1"}
	ytd := []string{"2026-M10"}
	params.Periods, params.Ytd = &months, &ytd
	req := GetScorecardViewRequestObject{Sc: fixtureScorecard, Params: params}
	var last ScorecardView
	view := func(summaries bool) func() []byte {
		return func() []byte {
			v, err := e.api.scorecardView(ctx, req, summaries)
			if err != nil {
				t.Fatal(err)
			}
			b, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			last = v
			return b
		}
	}
	view(false)() // warm up
	view(true)()
	without, with, plain, annotated := cpuCost(t, 9, view(false), view(true))
	if !bytes.Contains(annotated, []byte(`"summary"`)) || bytes.Contains(plain, []byte(`"summary"`)) {
		t.Fatal("the annotated view should carry summary state and the plain one none")
	}
	cells, states := 0, map[SummaryState]int{}
	for _, r := range last.Rows {
		for _, c := range r.Cells {
			cells++
			if c.Summary != nil {
				states[c.Summary.State]++
			}
		}
	}
	gzPlain, gzAnnotated := gzipped(t, plain), gzipped(t, annotated)
	t.Logf("Overview: %d rows, %d cells, summary on %d missing, %d written, %d stale; raw %d → %d bytes, gzipped %d → %d (%.2f%%), CPU over 9 runs %v → %v (%.2f×)",
		len(last.Rows), cells, states[SummaryStateMissing], states[SummaryStateWritten], states[SummaryStateStale], len(plain), len(annotated), gzPlain, gzAnnotated,
		100*float64(gzAnnotated-gzPlain)/float64(gzPlain), without, with, float64(with)/float64(without))
	if states[SummaryStateMissing] == 0 || states[SummaryStateWritten] == 0 || states[SummaryStateStale] == 0 {
		t.Fatalf("the fixture should show missing, written and stale summaries, shows %v", states)
	}
	if float64(gzAnnotated) > 1.02*float64(gzPlain) {
		t.Errorf("gzipped Overview grows from %d to %d bytes, over 2%%", gzPlain, gzAnnotated)
	}
	if float64(len(annotated)) > 1.01*float64(len(plain)) {
		t.Errorf("raw Overview grows from %d to %d bytes, over 1%%", len(plain), len(annotated))
	}
	if gzAnnotated >= 1024*kb {
		t.Errorf("Overview is %d bytes as sent, want under 1 MB", gzAnnotated)
	}
	if float64(with) > 1.5*float64(without) {
		t.Errorf("Overview with summary state takes %v of CPU over 9 runs, over 1.5× the %v without", with, without)
	}
}

// TestBudgetMetricSummary: a summary at the maximum (280 runes, 25 links at
// the 16 KB cap, evidence) reads under 24 KB.
func TestBudgetMetricSummary(t *testing.T) {
	e := newDemoEnv(t)
	putSummary(t, e, "uptime", oct2026, maxText, maxLinks(t, "MAX"))
	status, raw := e.call(t, e.tokens["admin"], "GET", summaryPath("uptime", "2026-M10"), nil)
	var s MetricSummary
	if status != 200 || json.Unmarshal(raw, &s) != nil || len(s.Links) != 25 || s.Evidence == nil {
		t.Fatalf("status %d: %.300s", status, raw)
	}
	t.Logf("getMetricSummary at the maximum: %d bytes", len(raw))
	if len(raw) >= 24*kb {
		t.Errorf("getMetricSummary at the maximum is %d bytes, want under 24 KB", len(raw))
	}
}

// longestLinks are 3 links, the most a card's summary excerpt shows, each
// with 80 four-byte runes of title and a URL at the 2,048-byte limit.
func longestLinks(t *testing.T) []domain.RCALink {
	t.Helper()
	out := make([]domain.RCALink, 0, linksShown)
	for i := range linksShown {
		u := fmt.Sprintf("https://docs.example/%d?q=", i+1)
		out = append(out, domain.RCALink{Title: strings.Repeat("𝐓", domain.MaxRCATitleRunes), URL: u + strings.Repeat("a", domain.MaxRCAURLBytes-len(u))})
	}
	if errs := (domain.CellRCA{Text: "x", Links: out}).Validate(); len(errs) != 0 {
		t.Fatalf("longest links do not validate: %v", errs)
	}
	return out
}

// TestBudgetAttribution: with 120 incidents and a summary at the maximum,
// every page of the attribution reads under 32 KB, and the pages together
// list every incident once. The longest case gives each incident a 1 KB
// title, which the card cuts to 200 runes, and a URL at the 2,048-byte link
// limit, under a summary whose excerpt shows the longest links.
func TestBudgetAttribution(t *testing.T) {
	cases := []struct {
		name  string
		links func(t *testing.T) []domain.RCALink
		title func(i int) string
		url   func(key string) string
	}{
		{"long titles", func(t *testing.T) []domain.RCALink { return maxLinks(t, "MAX") }, func(i int) string {
			return fmt.Sprintf("Incident %03d: ", i+1) + strings.Repeat("a long imported incident title ", 6)
		}, trackerURL},
		{"1 KB titles and 2 KB links", longestLinks, func(i int) string {
			return fmt.Sprintf("Incident %03d: ", i+1) + strings.Repeat("t", 1024-len("Incident 000: "))
		}, func(key string) string {
			u := trackerURL(key) + "?q="
			return u + strings.Repeat("a", domain.MaxRCAURLBytes-len(u))
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newDemoEnv(t)
			putSummary(t, e, "uptime", oct2026, maxText, c.links(t))
			addIncidents(t, e, "Billing Worker", "LONG", 120, c.title, c.url)
			admin := e.tokens["admin"]
			seen := map[string]int{}
			var cursor *string
			for pages := 0; ; pages++ {
				var extra []string
				if cursor != nil {
					extra = []string{"incidentsCursor", *cursor}
				}
				status, raw := e.call(t, admin, "GET", attributionPath("uptime", "billing-worker", "2026-M10", extra...), nil)
				var page CellAttribution
				if status != 200 || json.Unmarshal(raw, &page) != nil || pages > 120 {
					t.Fatalf("page %d: status %d: %.300s", pages, status, raw)
				}
				t.Logf("page %d: %d incidents, %d bytes", pages, len(page.Incidents), len(raw))
				if len(raw) >= 32*kb {
					t.Errorf("page %d is %d bytes, want under 32 KB", pages, len(raw))
				}
				if page.IncidentsTotal != 120 || len(page.Incidents) == 0 {
					t.Errorf("page %d: %d incidents of %d", pages, len(page.Incidents), page.IncidentsTotal)
				}
				if pages == 0 && (len(page.Incidents) > 5 || page.Summary == nil || len(page.Summary.Links) != 3) {
					t.Errorf("first page: %d incidents, summary %v", len(page.Incidents), page.Summary != nil)
				}
				for _, in := range page.Incidents {
					seen[in.Key]++
				}
				if page.IncidentsCursor == nil {
					break
				}
				cursor = page.IncidentsCursor
			}
			for i := range 120 {
				if key := fmt.Sprintf("LONG-%03d", i+1); seen[key] != 1 {
					t.Errorf("%s is listed %d times", key, seen[key])
				}
			}
			if len(seen) != 120 {
				t.Errorf("pages list %d incidents, want 120", len(seen))
			}
		})
	}
}

// addCopies publishes a version from 2026-M10 with the demo's metrics plus
// copies of security training (Green below 100%, so each is required) up to
// n metrics, and returns the keys of the copies.
func addCopies(t *testing.T, e *testEnv, n int) []string {
	t.Helper()
	ctx := context.Background()
	versions, err := e.store.ListVersions(ctx, demo.TenantID, demo.ScorecardID)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(versions, func(v domain.MethodologyVersion) bool { return v.ID == "v2026-2" })
	if i < 0 {
		t.Fatal("no version v2026-2")
	}
	v := versions[i]
	v.ID, v.Name, v.Revision = "v2026-3", "2026 v3", 0
	v.EffectiveFrom = oct2026
	at := time.Date(2026, time.October, 2, 0, 0, 0, 0, time.UTC)
	v.PublishedAt = &at
	j := slices.IndexFunc(v.Content.Metrics, func(m domain.Metric) bool { return m.Key == "security_training" })
	base := v.Content.Metrics[j]
	metrics := slices.Clone(v.Content.Metrics)
	var keys []string
	for k := len(metrics); k < n; k++ {
		m := base
		m.Key, m.Name = fmt.Sprintf("training_copy_%03d", k), fmt.Sprintf("Training completion copy %03d", k)
		metrics = append(metrics, m)
		keys = append(keys, m.Key)
	}
	v.Content.Metrics = metrics
	if err := e.store.PutVersion(ctx, demo.TenantID, v, store.MustNotExist); err != nil {
		t.Fatal(err)
	}
	return keys
}

// TestBudgetList: 200 metrics list under 384 KB and 2 s; at the maximum the
// list pages to stay under 384 KB; a full page of 16 maximum summaries reads
// under 480 KB.
func TestBudgetList(t *testing.T) {
	e := newDemoEnv(t)
	copies := addCopies(t, e, 200)
	typical := []domain.RCALink{
		{Title: "Training completion report", URL: "https://docs.example/training/report-2026-10"},
		{Title: "Reminder plan", URL: "https://docs.example/training/reminders"},
		{Title: "Exceptions", URL: "https://tracker.example/browse/SEC-912"},
		{Title: "Owner list", URL: "https://docs.example/training/owners"},
	}
	text := strings.Repeat("Training lagged in two products after the October joiners started; reminders go out weekly. ", 4)[:280]
	for _, key := range copies {
		putSummary(t, e, key, oct2026, text, typical)
	}
	admin := e.tokens["admin"]

	start := time.Now()
	status, raw := e.call(t, admin, "GET", demoSummaries+"?period=2026-M10&state=all", nil)
	took := time.Since(start)
	var l MetricSummaryList
	if status != 200 || json.Unmarshal(raw, &l) != nil {
		t.Fatalf("status %d: %.300s", status, raw)
	}
	t.Logf("listMetricSummaries, %d metrics: %d bytes in %v", len(l.Items), len(raw), took)
	if len(l.Items) != 200 || l.NextCursor != nil {
		t.Errorf("list has %d items, cursor %v; want 200 in one page", len(l.Items), l.NextCursor)
	}
	if len(raw) >= 384*kb || took >= 2*time.Second {
		t.Errorf("list of 200 is %d bytes in %v, want under 384 KB and 2 s", len(raw), took)
	}

	// At the maximum, the list pages rather than grow past its budget.
	links := maxLinks(t, "MAX")
	for _, key := range append(copies, "spend_vs_plan") {
		putSummary(t, e, key, oct2026, maxText, links)
	}
	seen := map[string]bool{}
	cursor := ""
	for pages := 0; ; pages++ {
		q := demoSummaries + "?period=2026-M10&state=all"
		if cursor != "" {
			q += "&cursor=" + cursor
		}
		status, raw := e.call(t, admin, "GET", q, nil)
		var page MetricSummaryList
		if status != 200 || json.Unmarshal(raw, &page) != nil || pages > 10 {
			t.Fatalf("page %d: status %d: %.300s", pages, status, raw)
		}
		t.Logf("maximum list page %d: %d items, %d bytes", pages, len(page.Items), len(raw))
		if len(raw) >= 384*kb {
			t.Errorf("page %d is %d bytes, want under 384 KB", pages, len(raw))
		}
		for _, it := range page.Items {
			seen[it.MetricKey] = true
		}
		if page.NextCursor == nil {
			break
		}
		cursor = *page.NextCursor
	}
	if len(seen) != 200 {
		t.Errorf("pages list %d metrics, want 200", len(seen))
	}

	// The stale ones are the copies and spend vs plan, all at the maximum.
	status, raw = e.call(t, admin, "GET", demoSummaries+"?period=2026-M10&state=stale&full=true", nil)
	var full MetricSummaryList
	if status != 200 || json.Unmarshal(raw, &full) != nil {
		t.Fatalf("full: status %d: %.300s", status, raw)
	}
	t.Logf("full page: %d items, %d bytes", len(full.Items), len(raw))
	if len(full.Items) != 16 || full.NextCursor == nil || len(full.Items[0].Links) == 0 {
		t.Errorf("full page has %d items, cursor %v", len(full.Items), full.NextCursor)
	}
	maxRows := 0
	for _, it := range full.Items {
		if it.LinksTotal == 25 && len(it.Links) == 25 {
			maxRows++
		}
	}
	if maxRows != 16 {
		t.Errorf("%d of the page's rows are at the maximum, want 16", maxRows)
	}
	if len(raw) >= 480*kb {
		t.Errorf("a full page of 16 maximum summaries is %d bytes, want under 480 KB", len(raw))
	}
}
