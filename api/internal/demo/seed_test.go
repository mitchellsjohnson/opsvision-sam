package demo_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"opsvision/internal/demo"
	"opsvision/internal/domain"
	"opsvision/internal/engine"
	"opsvision/internal/orgtree"
	"opsvision/internal/period"
	"opsvision/internal/rca"
	"opsvision/internal/recordimport"
	"opsvision/internal/records"
	"opsvision/internal/store"
	"opsvision/internal/store/memstore"
)

var cal = period.Calendar{FiscalYearStartMonth: 1}

// years are the fiscal years with data: the window runs 2024-M11 to 2026-M10.
var years = []int{2024, 2025, 2026}

func mustPeriod(t testing.TB, s string) period.Period {
	t.Helper()
	p, err := period.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func seeded(t testing.TB) (store.Store, string) {
	t.Helper()
	st := memstore.New()
	id, err := demo.Seed(context.Background(), st, cal)
	if err != nil {
		t.Fatalf("Seed: %v", err)
	}
	return st, id
}

// input loads what the engine needs, the way the API does.
func input(t testing.TB, st store.Store, tenantID string) *engine.Input {
	t.Helper()
	ctx := context.Background()
	units, err := st.ListOrgUnits(ctx, tenantID)
	if err != nil {
		t.Fatal(err)
	}
	moves, err := st.ListOrgMoves(ctx, tenantID)
	if err != nil {
		t.Fatal(err)
	}
	tree, err := orgtree.New(units, moves)
	if err != nil {
		t.Fatalf("org tree: %v", err)
	}
	items, err := st.ListTrackedItems(ctx, tenantID)
	if err != nil {
		t.Fatal(err)
	}
	versions, err := st.ListVersions(ctx, tenantID, demo.ScorecardID)
	if err != nil {
		t.Fatal(err)
	}
	data, overrides, err := st.ListData(ctx, tenantID, demo.ScorecardID, years)
	if err != nil {
		t.Fatal(err)
	}
	return &engine.Input{Cal: cal, Tree: tree, Items: items, Versions: versions, Data: data, Overrides: overrides}
}

func TestSeedReturnsTenantAndModel(t *testing.T) {
	st, id := seeded(t)
	if id != "acme-demo" {
		t.Fatalf("tenant ID = %q, want acme-demo", id)
	}
	ctx := context.Background()

	tn, err := st.GetTenant(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if tn.Name != "Acme Demo" || tn.Auth0OrgID != "org_acme_demo" || tn.FiscalYearStartMonth != 1 {
		t.Errorf("tenant = %+v", tn)
	}
	byOrg, err := st.TenantByAuth0Org(ctx, "org_acme_demo")
	if err != nil || byOrg.ID != id {
		t.Errorf("TenantByAuth0Org: %+v, %v", byOrg, err)
	}

	levels, _ := st.ListLevels(ctx, id)
	var lv []string
	for _, l := range levels {
		lv = append(lv, l.Name)
	}
	if want := []string{"Company", "Segment", "Product"}; !reflect.DeepEqual(lv, want) {
		t.Errorf("levels = %v, want %v", lv, want)
	}

	// Structure as of 2026-M06 and 2026-M07: Analytics moves Data -> Platform.
	in := input(t, st, id)
	nameOf := func(uid string) string {
		u, _ := in.Tree.Unit(uid)
		return u.Name
	}
	childrenOf := func(parent string, m string) []string {
		var out []string
		for _, c := range in.Tree.ChildrenAt(parent, mustPeriod(t, m)) {
			out = append(out, nameOf(c))
		}
		return out
	}
	segs := map[string][]string{}
	for _, root := range in.Tree.RootsAt(mustPeriod(t, "2026-M06")) {
		for _, s := range in.Tree.ChildrenAt(root, mustPeriod(t, "2026-M06")) {
			segs[nameOf(s)] = childrenOf(s, "2026-M06")
		}
	}
	if len(segs) != 4 {
		t.Fatalf("segments = %v, want Platform, Payments, Data, Mobile", segs)
	}
	for seg, want := range map[string][]string{
		"Platform": {"Identity", "Messaging"},
		"Payments": {"Billing", "Checkout"},
		"Data":     {"Analytics", "Pipelines"},
		"Mobile":   {"Android App", "iOS App"},
	} {
		if got := segs[seg]; !reflect.DeepEqual(got, want) {
			t.Errorf("2026-M06 %s children = %v, want %v", seg, got, want)
		}
	}
	var platform, data string
	for _, root := range in.Tree.RootsAt(mustPeriod(t, "2026-M07")) {
		for _, s := range in.Tree.ChildrenAt(root, mustPeriod(t, "2026-M07")) {
			switch nameOf(s) {
			case "Platform":
				platform = s
			case "Data":
				data = s
			}
		}
	}
	if got := childrenOf(platform, "2026-M07"); !reflect.DeepEqual(got, []string{"Analytics", "Identity", "Messaging"}) {
		t.Errorf("2026-M07 Platform children = %v", got)
	}
	if got := childrenOf(data, "2026-M07"); !reflect.DeepEqual(got, []string{"Pipelines"}) {
		t.Errorf("2026-M07 Data children = %v", got)
	}

	// Two item kinds: 24 services and 21 deployments, spread over the segments.
	kinds, _ := st.ListItemKinds(ctx, id)
	var kindNames []string
	for _, k := range kinds {
		kindNames = append(kindNames, k.Name)
	}
	slices.Sort(kindNames)
	if !reflect.DeepEqual(kindNames, []string{"Deployments", "Services"}) {
		t.Errorf("item kinds = %+v", kinds)
	}
	items, _ := st.ListTrackedItems(ctx, id)
	perSegment := map[string]map[string]int{"services": {}, "deployments": {}}
	for _, it := range items {
		perSegment[it.KindID][nameOf(it.OrgUnitID)]++
	}
	if len(items) != 45 {
		t.Errorf("items = %d, want 45", len(items))
	}
	if want := map[string]int{"Platform": 11, "Payments": 6, "Data": 4, "Mobile": 3}; !reflect.DeepEqual(perSegment["services"], want) {
		t.Errorf("services per segment = %v, want %v", perSegment["services"], want)
	}
	if want := map[string]int{"Platform": 6, "Payments": 5, "Data": 7, "Mobile": 3}; !reflect.DeepEqual(perSegment["deployments"], want) {
		t.Errorf("deployments per segment = %v, want %v", perSegment["deployments"], want)
	}
	if platform == "" {
		t.Fatal("no Platform segment in 2026-M07")
	}

	// Scorecard and four published versions: 2024, 2025, 2026, and 2026 v2,
	// which derives four measures from records.
	scs, _ := st.ListScorecards(ctx, id)
	if len(scs) != 1 || scs[0].ID != "service-fulfillment" || scs[0].Name != "Service Fulfillment" {
		t.Errorf("scorecards = %+v", scs)
	}
	vers, _ := st.ListVersions(ctx, id, demo.ScorecardID)
	if len(vers) != 4 {
		t.Fatalf("versions = %d, want 4", len(vers))
	}
	eff := map[string]string{}
	for _, v := range vers {
		if v.Status != domain.VersionPublished || v.PublishedAt == nil {
			t.Errorf("version %s status %q publishedAt %v, want published", v.ID, v.Status, v.PublishedAt)
		}
		eff[v.ID] = v.EffectiveFrom.String()
	}
	if eff["v2024"] != "2024-M01" || eff["v2025"] != "2025-M01" || eff["v2026"] != "2026-M01" || eff["v2026-2"] != "2026-M07" {
		t.Errorf("effective-from = %v", eff)
	}
}

func TestSeedMethodologyIsValidAndComplete(t *testing.T) {
	st, id := seeded(t)
	tn, _ := st.GetTenant(context.Background(), id)
	vers, _ := st.ListVersions(context.Background(), id, demo.ScorecardID)
	want := []string{
		"Epics delivered on time", "Concepts delivered on budget", "Spend vs plan",
		"Concepts delivered expected value", "Weighted defect score", "Weighted support backlog", "Uptime",
		"Deployment uptime", "Incident postmortems on time", "Security training completion", "Customer feedback SLO",
		"Customer satisfaction", "Roadmap items with customer evidence", "Design review coverage",
		"Accessibility compliance", "Open-source risk SLO",
	}
	types, err := st.ListRecordTypes(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range vers {
		if errs := v.Content.Validate(tn.StatusScale); len(errs) != 0 {
			t.Errorf("version %s invalid: %v", v.ID, errs)
		}
		if errs := domain.ValidateDerive(v.Content, types); len(errs) != 0 {
			t.Errorf("version %s derive rules invalid: %v", v.ID, errs)
		}
		var got []string
		for _, m := range v.Content.Metrics {
			got = append(got, m.Name)
			if m.Name == "Open-source risk SLO" {
				if m.Formula != "oss_within_slo / oss_due * 100" {
					t.Errorf("%s: SLO formula = %q", v.ID, m.Formula)
				}
				r := m.Rule
				if r.Type != domain.RuleBands || len(r.Bands) != 3 ||
					r.Bands[0] != (domain.Band{Status: "G", Op: ">=", Value: 90}) ||
					r.Bands[1] != (domain.Band{Status: "Y", Op: ">=", Value: 80}) ||
					r.Bands[2].Status != "R" || r.Bands[2].Op != "" {
					t.Errorf("%s: SLO rule = %+v", v.ID, r)
				}
				if len(m.ReportedAt) != 1 || m.ReportedAt[0] != (domain.Subject{Kind: domain.SubjectLevel, ID: "segment"}) {
					t.Errorf("%s: SLO reportedAt = %+v", v.ID, m.ReportedAt)
				}
			}
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("version %s metrics = %v, want %v", v.ID, got, want)
		}
	}
}

// viewOf computes the view the tests judge: month 2026-M10, the quarter and
// half that metrics at those grains report in, and YTD through 2026-M10.
func viewOf(t testing.TB, in *engine.Input, restate string, periods ...string) engine.View {
	t.Helper()
	req := engine.ViewRequest{Restate: restate}
	for _, s := range periods {
		req.Periods = append(req.Periods, mustPeriod(t, s))
	}
	v, err := engine.Compute(in, req)
	if err != nil {
		t.Fatalf("Compute: %v", err)
	}
	return v
}

func TestSeedComputes(t *testing.T) {
	st, id := seeded(t)
	in := input(t, st, id)

	// 2026-M10 for monthly metrics; 2026-Q3 and 2026-H1 are the latest
	// complete quarter and half (quarterly and biannual metrics hold data at
	// their own grain).
	v, err := engine.Compute(in, engine.ViewRequest{
		Periods: []period.Period{mustPeriod(t, "2026-M10"), mustPeriod(t, "2026-Q3"), mustPeriod(t, "2026-H1")},
		YTD:     []period.Period{mustPeriod(t, "2026-M10")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Rows) == 0 {
		t.Fatal("view has no rows")
	}

	freq := map[string]domain.Frequency{}
	vers, _ := st.ListVersions(context.Background(), id, demo.ScorecardID)
	for _, ver := range vers {
		if ver.ID == "v2026" {
			for _, m := range ver.Content.Metrics {
				freq[m.Key] = m.Frequency
			}
		}
	}
	col := map[domain.Frequency]int{domain.FrequencyMonthly: 0, domain.FrequencyQuarterly: 1, domain.FrequencyBiannual: 2}

	// Blank on purpose: metrics not reported, services and deployments not
	// reported this month, and the company row of the metric that has no
	// company total.
	unreportedServices := map[string]bool{"pricing-engine": true, "push-gateway": true, "reporting": true}
	reportingDeployments := map[string]bool{
		"dep-notify-multi": true, "dep-pay-eu": true, "dep-pay-us": true, "dep-portal-cloud": true, "dep-identity-east": true,
		"dep-identity-west": true, "dep-search-a1": true, "dep-search-a2": true, "dep-ledger": true,
	}
	blankByDesign := func(r engine.Row) bool {
		return slices.Contains(demo.NotReported, r.MetricKey) ||
			(r.MetricKey == "uptime" && unreportedServices[r.SubjectID]) ||
			(r.MetricKey == "deployment_uptime" && !reportingDeployments[r.SubjectID]) ||
			(r.MetricKey == demo.NoCompanyTotal && r.SubjectID == "acme")
	}
	status := map[string]bool{}
	for _, r := range v.Rows {
		if blankByDesign(r) {
			continue
		}
		c := r.Cells[col[freq[r.MetricKey]]]
		if c.Status == "" && c.NAReason == "" {
			t.Errorf("%s / %s (%s): blank cell for %s (value %v)", r.MetricName, r.SubjectName, freq[r.MetricKey], c.Period, c.Value)
		}
		// The mix must show in the 2026-M10 column itself.
		if s := r.Cells[0].Status; s != "" {
			status[s] = true
		}
		// YTD through M10 is judged for every row of every grain.
		if y := r.Cells[3]; y.Status == "" && y.NAReason == "" {
			t.Errorf("%s / %s: blank YTD cell", r.MetricName, r.SubjectName)
		}
	}
	for _, s := range []string{"G", "Y", "R"} {
		if !status[s] {
			t.Errorf("no %s status anywhere in the 2026-M10 view; got %v", s, status)
		}
	}
	// The explicit not-applicable data point carries its reason.
	na := demo.NotApplicable
	found := false
	for _, r := range v.Rows {
		if r.MetricKey == na.MetricKey && r.SubjectID == na.SubjectID {
			c := r.Cells[col[freq[r.MetricKey]]]
			found = c.NAReason == na.Reason && c.Status == "" && c.Value == nil
		}
	}
	if !found {
		t.Errorf("expected %s / %s to be not applicable with reason %q in %s", na.MetricKey, na.SubjectID, na.Reason, na.Period)
	}
}

// windowMonths are the 24 months with data, oldest first.
func windowMonths() []string {
	var out []string
	for fy := 2024; fy <= 2026; fy++ {
		for i := 1; i <= 12; i++ {
			if (fy == 2024 && i < 11) || (fy == 2026 && i > 10) {
				continue
			}
			out = append(out, period.Period{Grain: period.Month, FY: fy, Index: i}.String())
		}
	}
	return out
}

// TestSeedCoversEveryChartKind checks the cases the dashboard is designed
// against: every chart kind over 24 months, the services' mix in the latest
// month, a sparse metric, a metric with no company total, and metrics that
// are not reported.
func TestSeedCoversEveryChartKind(t *testing.T) {
	st, id := seeded(t)
	in := input(t, st, id)
	ms := windowMonths()
	if len(ms) != 24 {
		t.Fatalf("window = %d months, want 24", len(ms))
	}
	v := viewOf(t, in, "", ms...)
	last := len(ms) - 1

	kinds := map[string]bool{}
	for _, r := range v.Rows {
		kinds[r.ChartKind] = true
	}
	for _, k := range []string{"ratio", "line", "change", "days", "discrete", "money_plan", "uptime"} {
		if !kinds[k] {
			t.Errorf("no metric charts as %s; got %v", k, kinds)
		}
	}

	rows := func(metric string) []engine.Row {
		var out []engine.Row
		for _, r := range v.Rows {
			if r.MetricKey == metric {
				out = append(out, r)
			}
		}
		return out
	}
	company := func(metric string) engine.Row {
		for _, r := range rows(metric) {
			if r.SubjectID == "acme" {
				return r
			}
		}
		t.Fatalf("no company row for %s", metric)
		return engine.Row{}
	}

	// History covers the whole window.
	for i, c := range company("epics_on_time").Cells {
		if c.Value == nil {
			t.Errorf("company epics on time has no value in %s", ms[i])
		}
	}

	// Uptime: 24 services; in the latest month 18 green, 2
	// yellow, 1 red, 3 not reported; many with gaps or a mid-window start.
	// Four are pinned at 100.00%; services with little downtime may draw it too.
	uptime := rows("uptime")
	if len(uptime) != 24 {
		t.Fatalf("uptime rows = %d, want 24", len(uptime))
	}
	mix := map[string]int{}
	perfect, gappy := 0, 0
	for _, r := range uptime {
		c := r.Cells[last]
		switch {
		case c.Value == nil:
			mix["not reported"]++
		default:
			mix[c.Status]++
			if *c.Value == 100 {
				perfect++
			}
		}
		if slices.ContainsFunc(r.Cells, func(c engine.Cell) bool { return c.Value == nil }) {
			gappy++
		}
	}
	if want := map[string]int{"G": 18, "Y": 2, "R": 1, "not reported": 3}; !reflect.DeepEqual(mix, want) {
		t.Errorf("uptime latest-month mix = %v, want %v", mix, want)
	}
	if perfect < 4 {
		t.Errorf("services at 100.00%% = %d, want at least 4", perfect)
	}
	if gappy < 10 {
		t.Errorf("services with a missing month = %d, want at least 10", gappy)
	}

	// Sparse: not applicable more often than valued over the latest 12 months.
	na, valued := 0, 0
	for _, c := range company(demo.SparseMetric).Cells[last-11:] {
		switch {
		case c.NAReason != "":
			na++
		case c.Value != nil:
			valued++
		}
	}
	if na <= valued || valued == 0 {
		t.Errorf("%s over 12 months: %d n/a, %d valued; want mostly n/a", demo.SparseMetric, na, valued)
	}

	// No company total: the company row is blank, every segment has a value.
	for i, c := range company(demo.NoCompanyTotal).Cells {
		if c.Value != nil || c.Status != "" {
			t.Errorf("%s company %s = %v %q, want blank", demo.NoCompanyTotal, ms[i], c.Value, c.Status)
		}
	}
	segments := 0
	for _, r := range rows(demo.NoCompanyTotal) {
		if r.SubjectID != "acme" && r.Cells[last].Value != nil {
			segments++
		}
	}
	if segments != 4 {
		t.Errorf("%s segments with a latest value = %d, want 4", demo.NoCompanyTotal, segments)
	}

	// Not reported in the latest month; one has history.
	for _, m := range demo.NotReported {
		if c := company(m).Cells[last]; c.Value != nil || c.Status != "" {
			t.Errorf("%s latest = %v %q, want not reported", m, c.Value, c.Status)
		}
	}
	if company("roadmap_evidence").Cells[slices.Index(ms, "2026-M07")].Value == nil {
		t.Error("roadmap_evidence has no value in 2026-M07")
	}
}

// TestSeedDeploymentUptimeHasRealShape checks the item metric shaped like
// real tenants' uptime, which the item grid is designed against: 21 items
// with long names, in the latest month 8 Green, 1 Red and 12 not reported,
// eight of those with nothing in the last 12 months, and items onboarded
// within the window.
func TestSeedDeploymentUptimeHasRealShape(t *testing.T) {
	st, id := seeded(t)
	in := input(t, st, id)
	ms := windowMonths()
	v := viewOf(t, in, "", ms...)
	last := len(ms) - 1

	var rows []engine.Row
	for _, r := range v.Rows {
		if r.MetricKey == "deployment_uptime" {
			rows = append(rows, r)
		}
	}
	if len(rows) != 21 {
		t.Fatalf("deployment uptime rows = %d, want 21", len(rows))
	}
	if rows[0].ChartKind != "uptime" {
		t.Errorf("chart kind = %q, want uptime", rows[0].ChartKind)
	}
	mix := map[string]int{}
	long, silentYear, onboarded, redMonths := 0, 0, 0, 0
	for _, r := range rows {
		if n := len(r.SubjectName); n >= 30 && n <= 48 {
			long++
		} else if n > 48 {
			t.Errorf("%q is %d characters, want at most 48", r.SubjectName, n)
		}
		c := r.Cells[last]
		if c.Value == nil {
			mix["not reported"]++
		} else {
			mix[c.Status]++
		}
		if !slices.ContainsFunc(r.Cells[last-11:], func(c engine.Cell) bool { return c.Value != nil }) {
			silentYear++
		}
		first := slices.IndexFunc(r.Cells, func(c engine.Cell) bool { return c.Value != nil })
		if first > 0 && c.Value != nil {
			onboarded++
		}
		for _, c := range r.Cells[last-11:] {
			if c.Status == "R" {
				redMonths++
			}
		}
	}
	if want := map[string]int{"G": 8, "R": 1, "not reported": 12}; !reflect.DeepEqual(mix, want) {
		t.Errorf("latest-month mix = %v, want %v", mix, want)
	}
	if long < 17 {
		t.Errorf("names of 30-48 characters = %d, want at least 17", long)
	}
	if silentYear != 8 {
		t.Errorf("no reports in the last 12 months = %d, want 8", silentYear)
	}
	if onboarded < 5 {
		t.Errorf("reporting deployments onboarded inside the window = %d, want at least 5", onboarded)
	}
	if redMonths < 8 {
		t.Errorf("Red months in the last 12 = %d, want at least 8 (history, not only this month)", redMonths)
	}
}

func TestSeedZeroOverZeroMonthIsNotApplicable(t *testing.T) {
	st, id := seeded(t)
	in := input(t, st, id)
	z := demo.ZeroOverZero

	// The raw inputs really are 0 and 0.
	zeros := 0
	for _, dp := range in.Data {
		if dp.SubjectID == z.SubjectID && dp.Period == z.Period && z.Measures[dp.MeasureKey] {
			if dp.Value == nil || *dp.Value != 0 {
				t.Errorf("%s = %v, want 0", dp.MeasureKey, dp.Value)
			}
			zeros++
		}
	}
	if zeros != len(z.Measures) {
		t.Fatalf("found %d of %d zero inputs", zeros, len(z.Measures))
	}

	v, err := engine.Compute(in, engine.ViewRequest{Periods: []period.Period{z.Period}})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range v.Rows {
		if r.MetricKey == z.MetricKey && r.SubjectID == z.SubjectID {
			c := r.Cells[0]
			if c.Value != nil || c.Status != "" || c.NAReason == "" {
				t.Errorf("0/0 cell = value %v status %q reason %q, want not applicable", c.Value, c.Status, c.NAReason)
			}
			return
		}
	}
	t.Fatalf("no row for %s / %s", z.MetricKey, z.SubjectID)
}

func TestSeedRestatementChangesStatus(t *testing.T) {
	st, id := seeded(t)
	in := input(t, st, id)

	published := viewOf(t, in, "", "2025-M06")
	restated := viewOf(t, in, "v2026", "2025-M06")
	if len(published.Rows) != len(restated.Rows) {
		t.Fatalf("row counts differ: %d vs %d", len(published.Rows), len(restated.Rows))
	}
	for _, r := range published.Rows {
		if v := r.Cells[0].VersionID; v != "" && v != "v2025" {
			t.Fatalf("2025-M06 published under %q, want v2025", v)
		}
	}
	changed := 0
	for i, r := range published.Rows {
		rr := restated.Rows[i]
		if r.MetricKey != rr.MetricKey || r.SubjectID != rr.SubjectID {
			t.Fatalf("row %d identity differs", i)
		}
		if r.Cells[0].Status != rr.Cells[0].Status {
			changed++
		}
	}
	if changed == 0 {
		t.Error("restating 2025-M06 under v2026 changed no status; thresholds must differ visibly")
	}
}

func TestSeedIsDeterministic(t *testing.T) {
	a, ida := seeded(t)
	b, idb := seeded(t)
	da, _, _ := a.ListData(context.Background(), ida, demo.ScorecardID, years)
	db, _, _ := b.ListData(context.Background(), idb, demo.ScorecardID, years)
	if len(da) == 0 || len(da) != len(db) {
		t.Fatalf("data point counts: %d vs %d", len(da), len(db))
	}
	// Order and EnteredAt are the store's; compare the values.
	type k struct {
		m, s string
		p    period.Period
	}
	index := func(pts []domain.DataPoint) map[k]string {
		out := map[k]string{}
		for _, p := range pts {
			s := p.NAReason
			if p.Value != nil {
				s = strconv.FormatFloat(*p.Value, 'g', -1, 64)
			}
			out[k{p.MeasureKey, p.SubjectID, p.Period}] = s
		}
		return out
	}
	if !reflect.DeepEqual(index(da), index(db)) {
		t.Error("two seeds produced different data")
	}
}

func TestSeedTwiceIsSafe(t *testing.T) {
	st, id := seeded(t)
	ctx := context.Background()
	before, _, _ := st.ListData(ctx, id, demo.ScorecardID, years)

	id2, err := demo.Seed(ctx, st, cal)
	if err != nil {
		t.Fatalf("second Seed: %v", err)
	}
	if id2 != id {
		t.Errorf("second Seed returned %q, want %q", id2, id)
	}
	after, _, _ := st.ListData(ctx, id, demo.ScorecardID, years)
	if len(after) != len(before) {
		t.Errorf("data points %d -> %d after re-seed", len(before), len(after))
	}
	for _, p := range after {
		if p.Revision != 1 {
			t.Fatalf("%s/%s %s revision %d after re-seed, want 1", p.MeasureKey, p.SubjectID, p.Period, p.Revision)
		}
	}
}

func TestSeedDemoUsers(t *testing.T) {
	st, id := seeded(t)
	ctx := context.Background()
	want := []struct {
		userID, email, role string
		scoped              bool
	}{
		{"dev|admin", "admin@demo.test", "admin", false},
		{"dev|contributor", "contributor@demo.test", "contributor", true},
		{"dev|viewer", "viewer@demo.test", "viewer", false},
	}
	if len(demo.Users) != len(want) {
		t.Fatalf("demo.Users = %+v", demo.Users)
	}
	for i, w := range want {
		u := demo.Users[i]
		if u.UserID != w.userID || u.Email != w.email || string(u.Role) != w.role || u.Name == "" {
			t.Errorf("demo.Users[%d] = %+v", i, u)
		}
		m, err := st.GetMembership(ctx, id, w.userID)
		if err != nil {
			t.Fatalf("membership %s: %v", w.userID, err)
		}
		if m.Email != w.email || string(m.Role) != w.role {
			t.Errorf("membership %s = %+v", w.userID, m)
		}
		if w.scoped {
			if len(m.Scope.OrgUnitIDs) != 1 || m.Scope.OrgUnitIDs[0] != "payments" {
				t.Errorf("contributor scope = %+v, want Payments only", m.Scope)
			}
		} else if len(m.Scope.OrgUnitIDs) != 0 || len(m.Scope.MetricKeys) != 0 {
			t.Errorf("%s must be unscoped, got %+v", w.userID, m.Scope)
		}
	}
	if _, err := st.GetMembership(ctx, id, "nobody"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unexpected membership: %v", err)
	}
}

func TestSeedUsesFictionalNamesOnly(t *testing.T) {
	st, id := seeded(t)
	ctx := context.Background()
	tn, _ := st.GetTenant(ctx, id)
	if tn.Name != "Acme Demo" {
		t.Errorf("tenant name %q", tn.Name)
	}
	for _, u := range demo.Users {
		if !strings.HasSuffix(u.Email, "@demo.test") {
			t.Errorf("email %q must use the reserved demo.test domain", u.Email)
		}
	}
}

// --- records ---------------------------------------------------------------

var derivedMeasures = []string{"epics_committed", "epics_on_time", "defect_points_sum", "defect_days"}

func TestSeedRecordTypesAndSnapshots(t *testing.T) {
	st, id := seeded(t)
	ctx := context.Background()

	types, err := st.ListRecordTypes(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]domain.RecordType{}
	for _, rt := range types {
		byID[rt.ID] = rt
		if errs := rt.Validate(); len(errs) != 0 {
			t.Errorf("record type %s invalid: %v", rt.ID, errs)
		}
		if rt.ID == "incident" || rt.ID == "concept" {
			continue
		}
		if got := rt.TrackedFrom["tracker"]; got != mustPeriod(t, "2026-M07") {
			t.Errorf("%s tracked from %v, want 2026-M07", rt.ID, got)
		}
	}
	defect, ok := byID["defect"]
	if !ok || byID["epic"].ID == "" || byID["incident"].ID == "" || byID["concept"].ID == "" || len(byID) != 4 {
		t.Fatalf("record types = %+v, want defect, epic, incident and concept", byID)
	}
	if !reflect.DeepEqual(defect.Priorities, []string{"P1", "P2", "P3", "P4"}) {
		t.Errorf("defect priorities = %v", defect.Priorities)
	}
	if len(defect.Attributes) != 1 || defect.Attributes[0] != (domain.AttributeDef{Key: "customerTicket", Name: "Customer ticket", Type: domain.AttrBool}) {
		t.Errorf("defect attributes = %+v", defect.Attributes)
	}

	// One snapshot per month end, July through October, for each type, and
	// every product has records.
	wantDates := []string{"2026-10-31", "2026-09-30", "2026-08-31", "2026-07-31"}
	units, _ := st.ListOrgUnits(ctx, id)
	nameOf := map[string]string{}
	for _, u := range units {
		nameOf[u.ID] = u.Name
	}
	for _, typ := range []string{"epic", "defect"} {
		snaps, err := st.ListSnapshots(ctx, id, typ)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, s := range snaps {
			got = append(got, s.AsOf.String())
			if s.Source != "tracker" || s.RecordType != typ {
				t.Errorf("snapshot %+v", s)
			}
		}
		if !reflect.DeepEqual(got, wantDates) {
			t.Errorf("%s snapshot dates = %v, want %v", typ, got, wantDates)
		}
		recs, err := st.ListRecords(ctx, id, typ)
		if err != nil {
			t.Fatal(err)
		}
		products := map[string]bool{}
		for _, r := range recs {
			products[r.Revisions[0].Fields.SubjectKey] = true
			if r.Source != "tracker" || len(r.Revisions) == 0 {
				t.Errorf("record %+v", r)
			}
		}
		for _, p := range []string{"Identity", "Messaging", "Checkout", "Billing", "Analytics", "Pipelines", "iOS App", "Android App"} {
			if !products[p] {
				t.Errorf("no %s records for %s", typ, p)
			}
		}
	}
}

func TestSeedDerivedMonths(t *testing.T) {
	st, id := seeded(t)
	in := input(t, st, id)

	type slot struct {
		measure, subject string
		p                period.Period
	}
	pts := map[slot]domain.DataPoint{}
	for _, dp := range in.Data {
		pts[slot{dp.MeasureKey, dp.SubjectID, dp.Period}] = dp
	}
	products := []string{"identity", "messaging", "checkout", "billing", "analytics", "pipelines", "ios-app", "android-app"}
	for _, measure := range derivedMeasures {
		for idx := 1; idx <= 10; idx++ {
			p := month2026(idx)
			for _, sub := range products {
				dp, ok := pts[slot{measure, sub, p}]
				if !ok || dp.Value == nil {
					t.Errorf("%s / %s / %s: no value", measure, sub, p)
					continue
				}
				if idx >= 7 && dp.Source != domain.SourceRecords {
					t.Errorf("%s / %s / %s: source %q, want records", measure, sub, p, dp.Source)
				}
				if idx < 7 && dp.Source == domain.SourceRecords {
					t.Errorf("%s / %s / %s: earlier months stay entered, got records", measure, sub, p)
				}
			}
		}
	}
	// Nothing derived is written on parent units, and every point of these
	// measures from July on comes from records. Tracked items have source
	// keys, so they are subjects records can match.
	isProduct := map[string]bool{}
	for _, s := range products {
		isProduct[s] = true
	}
	items, err := st.ListTrackedItems(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		isProduct[it.ID] = true
	}
	for _, dp := range in.Data {
		if !slices.Contains(derivedMeasures, dp.MeasureKey) || dp.Source != domain.SourceRecords {
			continue
		}
		if dp.Period.Index < 7 || dp.Period.FY != 2026 {
			t.Errorf("records point %s/%s outside 2026-M07..M10: %s", dp.MeasureKey, dp.SubjectID, dp.Period)
		}
		if !isProduct[dp.SubjectID] {
			t.Errorf("derived point on parent unit %s: %s/%s", dp.SubjectID, dp.MeasureKey, dp.Period)
		}
	}
	for _, dp := range in.Data {
		if slices.Contains(derivedMeasures, dp.MeasureKey) && dp.Period.FY == 2026 && dp.Period.Grain == period.Month &&
			dp.Period.Index >= 7 && dp.Source != domain.SourceRecords {
			t.Errorf("entered value %s/%s/%s from 2026-M07", dp.MeasureKey, dp.SubjectID, dp.Period)
		}
	}

	// Days in the period are calendar days through the month end.
	for idx, days := range map[int]float64{7: 31, 8: 31, 9: 30, 10: 31} {
		if v := *pts[slot{"defect_days", "checkout", month2026(idx)}].Value; v != days {
			t.Errorf("defect_days 2026-M%02d = %v, want %v", idx, v, days)
		}
	}
	for _, sub := range products {
		for idx := 7; idx <= 10; idx++ {
			c, o := *pts[slot{"epics_committed", sub, month2026(idx)}].Value, *pts[slot{"epics_on_time", sub, month2026(idx)}].Value
			if c < 1 || o < 0 || o > c {
				t.Errorf("%s 2026-M%02d: %v on time of %v committed", sub, idx, o, c)
			}
		}
	}

	// The view under 2026 v2 shows derived metrics for each product in
	// M07..M10, and the version in force is v2.
	v := viewOf(t, in, "", "2026-M07", "2026-M10")
	seen := map[string]bool{}
	for _, r := range v.Rows {
		if r.MetricKey != "epics_on_time" && r.MetricKey != "weighted_defect_score" {
			continue
		}
		for _, c := range r.Cells {
			if c.VersionID != "v2026-2" {
				t.Errorf("%s / %s %s published under %q, want v2026-2", r.MetricName, r.SubjectName, c.Period, c.VersionID)
			}
		}
		if c := r.Cells[1]; c.Status == "" && c.NAReason == "" {
			t.Errorf("%s / %s: blank 2026-M10 cell", r.MetricName, r.SubjectName)
		}
		seen[r.MetricKey] = true
	}
	if len(seen) != 2 {
		t.Errorf("metrics in the view = %v", seen)
	}
}

func month2026(idx int) period.Period {
	return period.Period{Grain: period.Month, FY: 2026, Index: idx}
}

// --- November fixtures -----------------------------------------------------

// trackerTemplate maps a Jira-style export (Issue key, Summary, Issue Type,
// Priority, Status, Product, Created, Resolved, Due date, Linked tickets) to
// the demo's epic or defect record type.
func trackerTemplate(recordType string) records.Template {
	dates := []string{"2006-01-02"}
	t := records.Template{
		Name: "Tracker " + recordType + " export", RecordType: recordType, Source: "tracker",
		File: records.FileSpec{Format: "csv", HeaderRow: 1},
		Fields: map[string]records.FieldMap{
			"externalId":  {Column: "Issue key"},
			"title":       {Column: "Summary"},
			"subjectKey":  {Column: "Product"},
			"status":      {Column: "Status"},
			"state":       {Column: "Status", Map: map[string]string{"Done": "done", "Closed": "done", "Won't Do": "cancelled", "*": "open"}},
			"url":         {Template: "https://tracker.example.test/browse/{Issue key}"},
			"createdAt":   {Column: "Created", DateFormats: dates},
			"dueAt":       {Column: "Due date", DateFormats: dates},
			"completedAt": {Column: "Resolved", DateFormats: dates},
		},
	}
	if recordType == "defect" {
		delete(t.Fields, "dueAt")
		t.Fields["category"] = records.FieldMap{Column: "Issue Type", Map: map[string]string{"Bug": "bug", "Defect": "defect"}}
		t.Fields["priority"] = records.FieldMap{Column: "Priority", Map: map[string]string{"Highest": "P1", "High": "P2", "Medium": "P3", "Low": "P4"}}
		t.Attributes = map[string]records.FieldMap{"customerTicket": {Column: "Linked tickets", Transform: records.TransformNonEmpty}}
	}
	return t
}

func readFixture(t testing.TB, name string) records.Table {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	tbl, err := records.ReadCSV(f)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return tbl
}

func previewNovember(t testing.TB, st store.Store, tenantID, recordType, file string) recordimport.Plan {
	t.Helper()
	tn, err := st.GetTenant(context.Background(), tenantID)
	if err != nil {
		t.Fatal(err)
	}
	asOf, err := domain.ParseDate("2026-11-14")
	if err != nil {
		t.Fatal(err)
	}
	p, err := recordimport.Build(context.Background(), st, tn, demo.ScorecardID, trackerTemplate(recordType), readFixture(t, file), asOf, recordimport.Answers{}, nil)
	if err != nil {
		t.Fatalf("Build %s: %v", file, err)
	}
	if len(p.Problems) != 0 || p.Counts.Errors != 0 || p.Counts.Unmatched != 0 || len(p.Unmatched) != 0 || len(p.Parents) != 0 || len(p.NewValues) != 0 {
		t.Fatalf("%s: problems %+v unmatched %+v counts %+v new values %+v", file, p.Problems, p.Unmatched, p.Counts, p.NewValues)
	}
	if p.Snapshot.AsOf.String() != "2026-11-14" {
		t.Errorf("%s: as-of %s", file, p.Snapshot.AsOf)
	}
	return p
}

func storyLine(p recordimport.Plan, metric, subject, per string) (recordimport.StoryLine, bool) {
	for _, l := range p.Story.Lines {
		if l.MetricKey == metric && l.SubjectID == subject && l.Period.String() == per {
			return l, true
		}
	}
	return recordimport.StoryLine{}, false
}

func ids(cs []records.Contribution) []string {
	var out []string
	for _, c := range cs {
		out = append(out, c.ExternalID)
	}
	slices.Sort(out)
	return out
}

func TestNovemberFixturePreview(t *testing.T) {
	st, id := seeded(t)

	// Epics: three Checkout epics move their due date later, so they slip.
	ep := previewNovember(t, st, id, "epic", "acme_epics_nov.csv")
	if c := ep.Counts; c.New != 1 || c.Changed != 4 || c.Unchanged != 1 {
		t.Errorf("epic counts = %+v, want 1 new, 4 changed, 1 unchanged", c)
	}
	line, ok := storyLine(ep, "epics_on_time", "checkout", "2026-M11")
	if !ok {
		t.Fatalf("no 2026-M11 on-time story line for Checkout; lines %+v", ep.Story.Lines)
	}
	if got, want := ids(line.Reasons["slipped"]), []string{"CHK-241", "CHK-243", "CHK-247"}; !reflect.DeepEqual(got, want) {
		t.Errorf("slipped = %v, want %v", got, want)
	}
	if line.AfterStatus != "R" {
		t.Errorf("Checkout November on time = %q (%s), want red with every commitment slipped", line.AfterDisplay, line.AfterStatus)
	}
	if bl, ok := storyLine(ep, "epics_on_time", "billing", "2026-M11"); !ok || !slices.Contains(ids(bl.Reasons["met"]), "BIL-231") {
		t.Errorf("Billing line = %+v (%v), want BIL-231 met", bl, ok)
	}

	// Defects: derived through the as-of date, with one new P1.
	df := previewNovember(t, st, id, "defect", "acme_defects_nov.csv")
	if c := df.Counts; c.New != 3 || c.Changed != 2 || c.Unchanged != 1 {
		t.Errorf("defect counts = %+v, want 3 new, 2 changed, 1 unchanged", c)
	}
	nov := month2026(11)
	var days *float64
	for _, w := range df.Writes {
		if w.Point.MeasureKey == "defect_days" && w.Point.SubjectID == "checkout" && w.Point.Period == nov {
			days = w.Point.Value
		}
	}
	if days == nil || *days != 14 {
		t.Errorf("November defect days = %v, want 14 (through 2026-11-14)", days)
	}
	var p1 bool
	for _, r := range df.Revisions {
		if r.ExternalID == "PAY-912" {
			p1 = r.Rev.Fields.Priority == "P1" && r.Rev.Fields.State == domain.StateOpen
		}
	}
	if !p1 {
		t.Error("the new open P1 defect PAY-912 is not in the plan")
	}
	dl, ok := storyLine(df, "weighted_defect_score", "checkout", "2026-M11")
	if !ok || !slices.Equal(ids(dl.Reasons["newly_open"]), []string{"PAY-912"}) {
		t.Errorf("Checkout defect line = %+v (%v), want PAY-912 newly open", dl, ok)
	}

	// Previews store nothing.
	if recs, _ := st.ListRecords(context.Background(), id, "defect"); slices.ContainsFunc(recs, func(r domain.Record) bool { return r.ExternalID == "PAY-912" }) {
		t.Error("preview stored a record")
	}
}

// --- incidents and RCA notes ------------------------------------------------

var oct2026 = month2026(10)

func TestSeedIncidentTypeAndSnapshot(t *testing.T) {
	st, id := seeded(t)
	ctx := context.Background()

	types, _ := st.ListRecordTypes(ctx, id)
	i := slices.IndexFunc(types, func(rt domain.RecordType) bool { return rt.ID == "incident" })
	if i < 0 {
		t.Fatal("no incident record type")
	}
	rt := types[i]
	want := []domain.ExplainLink{
		{ScorecardID: demo.ScorecardID, MetricKey: "uptime", Mode: domain.ExplainDowntime, DownMeasure: "seconds_down", Where: "category != 'maintenance'"},
		{ScorecardID: demo.ScorecardID, MetricKey: "deployment_uptime", Mode: domain.ExplainDowntime, DownMeasure: "seconds_down", Where: "category != 'maintenance'"},
	}
	if !reflect.DeepEqual(rt.Explains, want) {
		t.Errorf("explains = %+v, want %+v", rt.Explains, want)
	}
	if errs := records.ValidateExplainWhere(rt); len(errs) != 0 {
		t.Errorf("explain conditions: %v", errs)
	}

	snaps, _ := st.ListSnapshots(ctx, id, "incident")
	if len(snaps) != 1 || snaps[0].AsOf.String() != "2026-11-01" || snaps[0].Source != "incident-tracker" {
		t.Fatalf("incident snapshots = %+v, want one as of 2026-11-01 from incident-tracker", snaps)
	}
	if c := snaps[0].Counts; c["errors"] != 0 || c["unmatched"] != 0 || c["new"] == 0 {
		t.Errorf("snapshot counts = %v", c)
	}

	recs, _ := st.ListRecords(ctx, id, "incident")
	var fanOut []string
	for _, r := range recs {
		f := records.Latest(r)
		if f.GroupKey == "INC-2049" {
			fanOut = append(fanOut, r.ExternalID)
		}
		if !strings.HasPrefix(f.URL, "https://tracker.example/browse/INC-") {
			t.Errorf("%s url = %q", r.ExternalID, f.URL)
		}
	}
	slices.Sort(fanOut)
	if !reflect.DeepEqual(fanOut, []string{"INC-2049@Search", "INC-2049@Webhooks"}) {
		t.Errorf("INC-2049 records = %v, want two fan-out records", fanOut)
	}

	// The template the snapshot was read with is saved, so the tracker
	// export is recognized on the next upload.
	tpls, _ := st.ListTemplates(ctx, id)
	if !slices.ContainsFunc(tpls, func(tp store.Template) bool {
		return tp.Profile == "records" && strings.Contains(string(tp.Body), `"recordType":"incident"`)
	}) {
		t.Errorf("no saved incident template in %+v", tpls)
	}
}

// demoIncidents returns the demo's incidents for a metric by subject, the
// way the API reads them: the link's filter, the subject resolved at the
// incident's start, and the source's cutoff.
func demoIncidents(t *testing.T, st store.Store, tenantID, metric string) map[string][]rca.Incident {
	t.Helper()
	ctx := context.Background()
	in := input(t, st, tenantID)
	types, _ := st.ListRecordTypes(ctx, tenantID)
	rt := types[slices.IndexFunc(types, func(rt domain.RecordType) bool { return rt.ID == "incident" })]
	var cond *records.Cond
	for _, l := range rt.Explains {
		if l.MetricKey == metric {
			c, err := records.CompileWhere(l.Where, rt)
			if err != nil {
				t.Fatal(err)
			}
			cond = c
		}
	}
	snaps, _ := st.ListSnapshots(ctx, tenantID, "incident")
	recs, _ := st.ListRecords(ctx, tenantID, "incident")
	res := records.NewResolver(records.DeriveInput{Cal: cal, Tree: in.Tree, Items: in.Items})
	out := map[string][]rca.Incident{}
	for _, r := range recs {
		f := records.Latest(r)
		if ok, err := cond.Match(f); err != nil || !ok {
			continue
		}
		inc, err := rca.FromRecord(r.Source, r.ExternalID, f, rca.Cutoff(snaps[0].AsOf))
		if err != nil {
			t.Fatal(err)
		}
		subject, problem := res.Resolve(f.SubjectKey, cal.MonthOf(*inc.Start))
		if problem != "" {
			t.Fatalf("%s: subject %q is %s", r.ExternalID, f.SubjectKey, problem)
		}
		inc.SubjectID = subject
		out[subject] = append(out[subject], inc)
	}
	return out
}

func downtimeOf(t *testing.T, st store.Store, tenantID, metric, subject string, p period.Period, reported float64) rca.Downtime {
	t.Helper()
	w := rca.PeriodWindow(cal, p, time.UTC)
	return rca.CountDowntime(w, w.Minutes(), reported, demoIncidents(t, st, tenantID, metric)[subject])
}

func keysOf(d rca.Downtime) []string {
	var out []string
	for _, c := range d.Items {
		out = append(out, fmt.Sprintf("%s %.1f", c.Incident.Key, c.Minutes))
	}
	return out
}

func TestSeedIncidentsExplainOctober(t *testing.T) {
	st, id := seeded(t)

	// Webhooks, 420 minutes: INC-2041 250, INC-2047 and INC-2049 overlapping
	// 25 minutes (split evenly), 40 not explained; the false alarm never counts.
	wh := downtimeOf(t, st, id, "uptime", "webhooks", oct2026, 420)
	if got, want := keysOf(wh), []string{"INC-2041 250.0", "INC-2047 112.5", "INC-2049 17.5"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Webhooks items = %v, want %v", got, want)
	}
	if wh.Explained != 380 || wh.Unexplained != 40 || wh.Items[1].Overlaps["INC-2049"] != 25 {
		t.Errorf("Webhooks = explained %v, unexplained %v, overlaps %v", wh.Explained, wh.Unexplained, wh.Items[1].Overlaps)
	}

	// Search, 60 minutes: INC-2049's fan-out record; the planned failover is
	// filtered out.
	se := downtimeOf(t, st, id, "uptime", "search", oct2026, 60)
	if got := keysOf(se); !reflect.DeepEqual(got, []string{"INC-2049 30.0"}) || se.Unexplained != 30 {
		t.Errorf("Search items = %v, unexplained %v", got, se.Unexplained)
	}

	// Analytics Ingest, 75 minutes: one 90-minute incident, 15 more than reported.
	ai := downtimeOf(t, st, id, "uptime", "analytics-ingest", oct2026, 75)
	if got := keysOf(ai); !reflect.DeepEqual(got, []string{"INC-2052 90.0"}) || ai.Excess != 15 {
		t.Errorf("Analytics Ingest items = %v, excess %v", got, ai.Excess)
	}

	// Notification Relay - Multi-Region Active, 165 minutes: an incident from
	// Sep 30 23:10 (its October part only) and one at 40% impact.
	nr := downtimeOf(t, st, id, "deployment_uptime", "dep-notify-multi", oct2026, 165)
	if got, want := keysOf(nr), []string{"INC-2044 72.0", "INC-2036 70.0"}; !reflect.DeepEqual(got, want) {
		t.Errorf("deployment items = %v, want %v", got, want)
	}
	if len(nr.Items) == 2 && (!nr.Items[1].StartedBefore || nr.Items[1].TotalMinutes != 120) {
		t.Errorf("INC-2036 = %+v, want it to start before October", nr.Items[1])
	}
	if nr.Unexplained != 23 {
		t.Errorf("deployment unexplained = %v, want 23", nr.Unexplained)
	}

	// September keeps incidents for history.
	if sep := downtimeOf(t, st, id, "uptime", "notifications", month2026(9), 28); len(sep.Items) == 0 {
		t.Error("no September incidents for history")
	}
}

func cellOf(t *testing.T, in *engine.Input, metric, subject string, p period.Period) engine.Cell {
	t.Helper()
	v, err := engine.Compute(in, engine.ViewRequest{Periods: []period.Period{p}, SubjectIDs: []string{subject}, MetricKeys: []string{metric}})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range v.Rows {
		if r.MetricKey == metric && r.SubjectID == subject {
			return r.Cells[0]
		}
	}
	t.Fatalf("no row for %s / %s", metric, subject)
	return engine.Cell{}
}

func summaryCells(p period.Period, keys ...string) []demo.SummaryCell {
	out := make([]demo.SummaryCell, len(keys))
	for i, k := range keys {
		out[i] = demo.SummaryCell{MetricKey: k, Period: p}
	}
	return out
}

// TestSeedExecSummaries: every stored summary is a company summary by the
// admin; October has the written, stale and missing sets of spec §14 pinned
// to the metrics the seed makes required, and September has one for every
// required metric. The gate's view of the same sets is checked in httpapi.
func TestSeedExecSummaries(t *testing.T) {
	st, id := seeded(t)
	ctx := context.Background()
	in := input(t, st, id)

	roots := in.Tree.RootsAt(oct2026)
	if len(roots) != 1 {
		t.Fatalf("roots in 2026-M10 = %v, want one company", roots)
	}
	root := roots[0]
	all, err := st.ListRCAsRange(ctx, id, demo.ScorecardID, month2026(1), month2026(12))
	if err != nil {
		t.Fatal(err)
	}
	stored := map[demo.SummaryCell]domain.CellRCA{}
	for _, r := range all {
		if r.SubjectID != root {
			t.Errorf("%s %s is on %q, want only company summaries (%s)", r.MetricKey, r.Period, r.SubjectID, root)
		}
		if r.AuthorID != demo.Users[0].UserID || r.AuthorName != demo.Users[0].Name {
			t.Errorf("%s %s by %s (%s), want only the admin", r.MetricKey, r.Period, r.AuthorID, r.AuthorName)
		}
		if r.Revision != 1 || r.Channel != domain.RCAChannelWeb || r.CreatedAt.IsZero() || r.Basis.Evidence == nil {
			t.Errorf("%s %s = %+v", r.MetricKey, r.Period, r)
		}
		if errs := r.Validate(); len(errs) != 0 {
			t.Errorf("%s %s invalid: %v", r.MetricKey, r.Period, errs)
		}
		stored[demo.SummaryCell{MetricKey: r.MetricKey, Period: r.Period}] = r
	}

	wantWritten := summaryCells(oct2026, "epics_on_time", "concepts_on_budget", "weighted_defect_score", "uptime",
		"postmortems_on_time", "customer_satisfaction", "open_source_risk_slo")
	wantStale := summaryCells(oct2026, "spend_vs_plan")
	wantMissing := summaryCells(oct2026, "support_backlog", "deployment_uptime", "security_training")
	if !reflect.DeepEqual(demo.SummaryWritten, wantWritten) {
		t.Errorf("SummaryWritten = %+v, want %+v", demo.SummaryWritten, wantWritten)
	}
	if !reflect.DeepEqual(demo.SummaryStale, wantStale) {
		t.Errorf("SummaryStale = %+v, want %+v", demo.SummaryStale, wantStale)
	}
	if !reflect.DeepEqual(demo.SummaryMissing, wantMissing) {
		t.Errorf("SummaryMissing = %+v, want %+v", demo.SummaryMissing, wantMissing)
	}
	var october []demo.SummaryCell
	for k := range stored {
		if k.Period == oct2026 {
			october = append(october, k)
		}
	}
	if want := len(wantWritten) + len(wantStale); len(october) != want {
		t.Errorf("October summaries = %+v, want %d", october, want)
	}
	for _, c := range slices.Concat(wantWritten, wantStale) {
		if _, ok := stored[c]; !ok {
			t.Errorf("no summary for %+v", c)
		}
	}
	for _, c := range wantMissing {
		if _, ok := stored[c]; ok {
			t.Errorf("%+v has a summary; it is meant to be missing", c)
		}
	}

	// Uptime: spec §14's text and four links, written against the company
	// standing (the worst service), with no company downtime.
	up := stored[demo.SummaryCell{MetricKey: "uptime", Period: oct2026}]
	const upText = "Webhooks lost 7h to a queue saturation after the 3 Oct deploy (INC-2041) and an overlapping crash loop " +
		"and DNS fault on 17 Oct; Analytics Ingest and Search had short incidents. 40m on Webhooks has no incident."
	if up.Text != upText || len(up.Links) != 4 {
		t.Errorf("uptime summary = %q with %d links", up.Text, len(up.Links))
	}
	if b := up.Basis; b.Display != "99.06%" || b.Status != "R" || b.ReportedMinutes != nil ||
		!slices.Contains(b.Evidence, "subject:webhooks") || !slices.Contains(b.Evidence, "incident-tracker:INC-2041@Webhooks") {
		t.Errorf("uptime basis = %+v", b)
	}
	if ep := stored[demo.SummaryCell{MetricKey: "epics_on_time", Period: oct2026}]; len(ep.Links) != 2 {
		t.Errorf("epics summary has %d links, want 2", len(ep.Links))
	}

	// Spend vs plan: written when the company cell read lower, so it reads stale.
	sp := stored[demo.SummaryCell{MetricKey: "spend_vs_plan", Period: oct2026}]
	if c := cellOf(t, in, "spend_vs_plan", root, oct2026); sp.Basis.Display == "" || sp.Basis.Display == c.Display || sp.Basis.Status != c.Status {
		t.Errorf("spend basis %s %s, company cell %s %s; want only the display to differ", sp.Basis.Display, sp.Basis.Status, c.Display, c.Status)
	}

	// September is publishable: a summary for every required metric, the
	// quarterly one at the quarter that September closes.
	q3 := period.Period{Grain: period.Quarter, FY: 2026, Index: 3}
	wantSep := append(summaryCells(month2026(9), "epics_on_time", "concepts_on_budget", "spend_vs_plan"),
		demo.SummaryCell{MetricKey: "concepts_expected_value", Period: q3})
	wantSep = append(wantSep, summaryCells(month2026(9), "weighted_defect_score", "support_backlog", "uptime",
		"deployment_uptime", "security_training", "customer_satisfaction", "open_source_risk_slo")...)
	if !reflect.DeepEqual(demo.SummarySeptember, wantSep) {
		t.Errorf("SummarySeptember = %+v, want %+v", demo.SummarySeptember, wantSep)
	}
	for _, c := range wantSep {
		if _, ok := stored[c]; !ok {
			t.Errorf("no summary for %+v", c)
		}
	}
	if want := len(wantWritten) + len(wantStale) + len(wantSep); len(all) != want {
		t.Errorf("fiscal 2026 summaries = %d, want %d", len(all), want)
	}

	// No per-cell note remains on any subject of any period.
	for _, u := range in.Tree.UnitIDs() {
		if u == root {
			continue
		}
		if _, err := st.GetRCA(ctx, id, demo.ScorecardID, "epics_on_time", u, oct2026); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("epics_on_time on %s has a note: %v", u, err)
		}
	}
	for _, s := range []string{"webhooks", "search"} {
		if _, err := st.GetRCA(ctx, id, demo.ScorecardID, "uptime", s, oct2026); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("uptime on %s has a note: %v", s, err)
		}
	}

	// Webhooks' October value stays as seeded.
	if c := cellOf(t, in, "uptime", "webhooks", oct2026); c.Display != "99.06%" || c.Status != "R" || c.Components["seconds_down"] != 420*60 {
		t.Errorf("Webhooks October = %s %s %v; no seeded value may move", c.Display, c.Status, c.Components)
	}
}

// TestSeedAttributionExamples: the four October cells whose attribution the
// demo shows, each short of its best.
func TestSeedAttributionExamples(t *testing.T) {
	st, id := seeded(t)
	in := input(t, st, id)
	want := []demo.AttributionCell{
		{MetricKey: "uptime", SubjectID: "webhooks", Period: oct2026},
		{MetricKey: "uptime", SubjectID: "search", Period: oct2026},
		{MetricKey: "uptime", SubjectID: "analytics-ingest", Period: oct2026},
		{MetricKey: "deployment_uptime", SubjectID: "dep-notify-multi", Period: oct2026},
	}
	if !reflect.DeepEqual(demo.AttributionExamples, want) {
		t.Errorf("AttributionExamples = %+v, want %+v", demo.AttributionExamples, want)
	}
	for _, a := range demo.AttributionExamples {
		if c := cellOf(t, in, a.MetricKey, a.SubjectID, a.Period); c.Status == "" || c.Status == "G" {
			t.Errorf("%+v = %s %q, want it short of its best", a, c.Display, c.Status)
		}
	}
}

// TestSeedIncidentsMoveNothing checks the incidents leave every derived
// value as it was: recalculating from the stored records writes nothing.
func TestSeedIncidentsMoveNothing(t *testing.T) {
	st, id := seeded(t)
	tn, _ := st.GetTenant(context.Background(), id)
	writes, err := recordimport.Recalculate(context.Background(), st, tn, demo.ScorecardID, func(period.Period) bool { return false }, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(writes) != 0 {
		t.Errorf("recalculating the seeded demo writes %d points, first %+v", len(writes), writes[0].Point)
	}
}

// withoutIncidents is a store that drops the incident snapshot, so seeding
// through it leaves the demo as it was before its incidents were imported.
type withoutIncidents struct{ store.Store }

func (s withoutIncidents) ApplySnapshot(ctx context.Context, tenantID string, sn domain.Snapshot, revs []store.RecordRevisionWrite) error {
	if sn.RecordType == "incident" {
		return nil
	}
	return s.Store.ApplySnapshot(ctx, tenantID, sn, revs)
}

func incidentTemplate(t *testing.T, st store.Store, tenantID string) records.Template {
	t.Helper()
	tpls, _ := st.ListTemplates(context.Background(), tenantID)
	for _, tp := range tpls {
		var body records.Template
		if tp.Profile == "records" && json.Unmarshal(tp.Body, &body) == nil && body.RecordType == "incident" {
			return body
		}
	}
	t.Fatal("no saved incident template")
	return records.Template{}
}

func TestSeedIncidentStory(t *testing.T) {
	ctx := context.Background()
	st := memstore.New()
	id, err := demo.Seed(ctx, withoutIncidents{st}, cal)
	if err != nil {
		t.Fatal(err)
	}
	if recs, _ := st.ListRecords(ctx, id, "incident"); len(recs) != 0 {
		t.Fatalf("%d incident records before the snapshot", len(recs))
	}
	tn, _ := st.GetTenant(ctx, id)
	tpl := incidentTemplate(t, st, id)
	f, err := os.Open(filepath.Join("..", "records", "testdata", "incidents_tracker.csv"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	tbl, err := records.ReadCSV(f)
	if err != nil {
		t.Fatal(err)
	}
	asOf := domain.Date{Time: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)}
	p, err := recordimport.Build(ctx, st, tn, demo.ScorecardID, tpl, tbl, asOf, recordimport.Answers{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, l := range p.Story.Incidents {
		texts = append(texts, l.Text)
	}
	want := []string{
		"Oct · Analytics Ingest · 1 incident explains 1h 30m of 1h 15m reported",
		"Oct · Search · 1 incident explains 30m of 1h 00m reported",
		"Oct · Webhooks · 3 incidents explain 6h 20m of 7h 00m reported",
	}
	if !reflect.DeepEqual(texts, want) {
		t.Errorf("incident lines = %q, want %q", texts, want)
	}
	if got := p.Rows.Text(); got != "6 rows → 7 records" {
		t.Errorf("rows = %q", got)
	}
	if len(p.Writes) != 0 || p.Counts.Errors != 0 || p.Counts.Unmatched != 0 {
		t.Errorf("writes %d, counts %+v", len(p.Writes), p.Counts)
	}

	if err := recordimport.Apply(ctx, st, tn, demo.ScorecardID, p, recordimport.Answers{}, demo.Users[0].UserID); err != nil {
		t.Fatal(err)
	}
	again, err := recordimport.Build(ctx, st, tn, demo.ScorecardID, tpl, tbl, asOf, recordimport.Answers{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !again.Story.NothingChanged || len(again.Story.Incidents) != 0 {
		t.Errorf("re-preview: nothing changed %v, incident lines %+v", again.Story.NothingChanged, again.Story.Incidents)
	}
}

func TestSeedCloseConfig(t *testing.T) {
	st, id := seeded(t)
	ctx := context.Background()
	cfg, err := st.GetCloseConfig(ctx, id, demo.ScorecardID)
	if err != nil {
		t.Fatalf("close config: %v", err)
	}
	if cfg.Revision != 1 || cfg.Due != (domain.DueRule{Kind: domain.DueBusinessDaysAfterMonthEnd, Days: 8}) {
		t.Errorf("revision %d, default rule %+v, want 1 and 8 business days", cfg.Revision, cfg.Due)
	}
	if ev := cfg.Metrics["concepts_expected_value"]; ev.Due.Days != 10 || ev.Owner != "dev|admin" {
		t.Errorf("concepts_expected_value = %+v", ev)
	}
	if _, ok := cfg.Metrics["roadmap_evidence"]; ok {
		t.Errorf("roadmap_evidence is assigned: %+v", cfg.Metrics["roadmap_evidence"])
	}
	owns := map[string]int{}
	for _, m := range cfg.Metrics {
		owns[m.Owner]++
	}
	for _, u := range demo.Users {
		if owns[u.UserID] == 0 {
			t.Errorf("%s owns no metric", u.UserID)
		}
	}
	uptime := cfg.Metrics["uptime"]
	if uptime.Owner != "dev|admin" || uptime.BySubject["checkout-api"] != "dev|contributor" || uptime.BySubject["public-api"] != "" {
		t.Errorf("uptime = %+v, want admin with the Payments services overridden", uptime)
	}
	items, err := st.ListTrackedItems(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]domain.TrackedItem{}
	for _, it := range items {
		byID[it.ID] = it
	}
	for sub := range uptime.BySubject {
		if it := byID[sub]; it.KindID != "services" || it.OrgUnitID != "payments" {
			t.Errorf("uptime override on %s (%+v), want a Payments service", sub, it)
		}
	}

	if _, err := demo.Seed(ctx, st, cal); err != nil {
		t.Fatal(err)
	}
	again, err := st.GetCloseConfig(ctx, id, demo.ScorecardID)
	if err != nil || again.Revision != 1 {
		t.Errorf("after a second seed: revision %d, %v", again.Revision, err)
	}
}
