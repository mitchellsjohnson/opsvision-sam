package httpapi

import (
	"context"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"opsvision/internal/domain"
	"opsvision/internal/period"
	"opsvision/internal/records"
	"opsvision/internal/store"
)

const (
	fixtureTenant    = "budget-fixture"
	fixtureScorecard = "operations-review"
	fixtureCompany   = "harbor"
	fixtureAdmin     = "u-fixture-admin"
)

// fixtureNow is a fixed clock after the fixture's last month (2026-M10).
var fixtureNow = time.Date(2026, time.November, 15, 12, 0, 0, 0, time.UTC)

var fixtureSegments = []struct{ id, name string }{
	{"core", "Core"}, {"commerce", "Commerce"}, {"insight", "Insight"}, {"devices", "Devices"},
}

var fixtureProducts = []struct{ id, name, segment string }{
	{"accounts", "Accounts", "core"},
	{"messages", "Messages", "core"},
	{"storefront", "Storefront", "commerce"},
	{"invoicing", "Invoicing", "commerce"},
	{"dashboards", "Dashboards", "insight"},
	{"streams", "Streams", "insight"},
	{"tablet-app", "Tablet App", "devices"},
	{"watch-app", "Watch App", "devices"},
}

// newBudgetFixture is the API over a tenant built for the Overview budget,
// sized like the demo's Overview but independent of it: a company, 4
// segments and 8 products; 24 services and 21 deployments (7 never
// reporting); 16 metrics (11 at product, 2 at segment, 1 at company, 2 at
// an item kind; 1 quarterly, 1 twice yearly, 2 never reported) under 2
// versions; 22 months of data from a fixed random stream; and company exec
// summaries for 2026-M09, 2026-Q3 and 2026-M10, every fifth required one
// left missing in October and one gone stale. It returns the admin's
// request context.
func newBudgetFixture(t *testing.T) (*testEnv, context.Context) {
	t.Helper()
	e := newTestEnvDeps(t, nil, func(d *Deps) { d.Now = func() time.Time { return fixtureNow } })
	ctx := context.Background()
	created := time.Date(2024, time.December, 1, 0, 0, 0, 0, time.UTC)
	tenant := domain.Tenant{ID: fixtureTenant, Name: "Harbor Fixture Co", Auth0OrgID: "org_budget_fixture",
		FiscalYearStartMonth: time.January, StatusScale: domain.DefaultStatusScale(), DefaultRole: domain.RoleViewer, CreatedAt: created}
	admin := domain.Membership{UserID: fixtureAdmin, Email: "robin@example.test", Name: "Robin Reviewer", Role: domain.RoleAdmin,
		Scope: domain.Scope{OrgUnitIDs: []string{}, MetricKeys: []string{}}, CreatedAt: created}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(e.store.CreateTenant(ctx, tenant))
	must(e.store.PutMembership(ctx, fixtureTenant, admin))

	must(e.store.PutLevels(ctx, fixtureTenant, []domain.Level{
		{ID: "company", Name: "Company", Depth: 0}, {ID: "segment", Name: "Segment", Depth: 1}, {ID: "product", Name: "Product", Depth: 2},
	}))
	must(e.store.PutOrgUnit(ctx, fixtureTenant, domain.OrgUnit{ID: fixtureCompany, Name: tenant.Name, LevelID: "company"}))
	for _, s := range fixtureSegments {
		must(e.store.PutOrgUnit(ctx, fixtureTenant, domain.OrgUnit{ID: s.id, Name: s.name, LevelID: "segment", ParentID: fixtureCompany, SourceKeys: []string{s.name}}))
	}
	for _, p := range fixtureProducts {
		must(e.store.PutOrgUnit(ctx, fixtureTenant, domain.OrgUnit{ID: p.id, Name: p.name, LevelID: "product", ParentID: p.segment, SourceKeys: []string{p.name}}))
	}
	services, deployments := fixtureItems()
	for _, k := range []struct {
		kind  string
		items []fixtureItem
	}{{"services", services}, {"deployments", deployments}} {
		must(e.store.PutItemKind(ctx, fixtureTenant, domain.ItemKind{ID: k.kind, Name: k.kind}))
		for _, it := range k.items {
			must(e.store.PutTrackedItem(ctx, fixtureTenant, domain.TrackedItem{ID: it.id, KindID: k.kind, Name: it.name, OrgUnitID: it.segment, SourceKeys: []string{it.name}}))
		}
	}

	must(e.store.PutScorecard(ctx, fixtureTenant, domain.Scorecard{ID: fixtureScorecard, Name: "Operations Review"}))
	for _, fy := range []int{2025, 2026} {
		at := time.Date(fy-1, time.December, 10, 0, 0, 0, 0, time.UTC)
		v := domain.MethodologyVersion{ID: fmt.Sprintf("fx%d", fy), ScorecardID: fixtureScorecard, Name: fmt.Sprintf("%d", fy),
			Status: domain.VersionPublished, EffectiveFrom: fixtureMonth(fy, 1), PublishedAt: &at, Content: fixtureMethodology(fy)}
		must(e.store.PutVersion(ctx, fixtureTenant, v, store.MustNotExist))
	}

	cal := period.Calendar{FiscalYearStartMonth: time.January}
	_, err := e.store.PutDataPoints(ctx, fixtureTenant, fixtureScorecard, fixtureData(cal, services, deployments))
	must(err)

	must(e.store.PutRecordType(ctx, fixtureTenant, fixtureIncidentType(), 0))
	sn, revs := fixtureIncidents(services, deployments)
	must(e.store.ApplySnapshot(ctx, fixtureTenant, sn, revs))

	sep, oct := fixtureMonth(2026, 9), fixtureMonth(2026, 10)
	q3 := period.Period{Grain: period.Quarter, FY: 2026, Index: 3}
	texts := rand.New(rand.NewPCG(0xb0d9e7, 0x5e9))
	required, staled, explained := 0, false, 0
	for _, per := range []period.Period{sep, q3, oct} {
		for _, m := range fixtureMethodology(2026).Metrics {
			if g, _ := frequencyGrain(m.Frequency); g != per.Grain {
				continue
			}
			cell, err := e.api.summaryCellOf(ctx, tenant, fixtureScorecard, m.Key, per)
			must(err)
			if !cell.facts.req.Required {
				continue
			}
			required++
			if per == oct && required%5 == 0 {
				continue
			}
			basis := cell.basis
			if slices.ContainsFunc(basis.Evidence, func(k string) bool { return strings.HasPrefix(k, fixtureIncidentSource+":") }) {
				explained++
			}
			if per == oct && !staled {
				// Written when the company stood at another status.
				basis.Status, staled = map[bool]string{true: "Y", false: "R"}[basis.Status == "R"], true
			}
			r := domain.CellRCA{ScorecardID: fixtureScorecard, MetricKey: m.Key, SubjectID: cell.root, Period: per,
				Text: fixtureText(texts, m.Name), Links: []domain.RCALink{{Title: m.Name + " review", URL: "https://docs.example/reviews/" + m.Key}},
				AuthorID: fixtureAdmin, AuthorName: admin.Name, Channel: domain.RCAChannelWeb, CreatedAt: fixtureNow, UpdatedAt: fixtureNow, Basis: basis}
			_, err = e.store.PutRCA(ctx, fixtureTenant, r.Normalize(), 0)
			must(err)
		}
	}
	if explained == 0 {
		t.Fatal("no stored summary counts an incident")
	}
	return e, withMember(tenant, admin)
}

const fixtureIncidentSource = "pager"

// fixtureIncidentType is the incident preset, explaining both availability
// metrics' downtime.
func fixtureIncidentType() domain.RecordType {
	rt := records.IncidentPreset()
	rt.TrackedFrom = map[string]period.Period{fixtureIncidentSource: fixtureMonth(2026, 9)}
	for _, metric := range []string{"service_availability", "region_availability"} {
		rt.Explains = append(rt.Explains, domain.ExplainLink{ScorecardID: fixtureScorecard, MetricKey: metric,
			Mode: domain.ExplainDowntime, DownMeasure: "seconds_down"})
	}
	return rt
}

// fixtureIncidents are 60 incidents in September and October 2026 on the
// services and deployments that report then, every third overlapping the
// one before it.
func fixtureIncidents(services, deployments []fixtureItem) (domain.Snapshot, []store.RecordRevisionWrite) {
	asOf := domain.Date{Time: time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC)}
	sn := domain.Snapshot{ID: "snap-fixture-incidents", RecordType: records.IncidentTypeID, Source: fixtureIncidentSource, AsOf: asOf,
		FileName: "incidents.csv", CreatedBy: fixtureAdmin, CreatedAt: fixtureNow, Counts: map[string]int{}}
	var items []fixtureItem
	for _, it := range slices.Concat(services, deployments) {
		if it.reports(fixtureMonth(2026, 9)) && it.reports(fixtureMonth(2026, 10)) {
			items = append(items, it)
		}
	}
	var revs []store.RecordRevisionWrite
	start := time.Date(2026, time.September, 1, 3, 0, 0, 0, time.UTC)
	for i := range 60 {
		it := items[i*7%len(items)]
		if i%3 != 2 {
			start = start.Add(time.Duration(23+i%5) * time.Hour)
		}
		end := start.Add(time.Duration(6+i*11%50) * time.Minute)
		key := fmt.Sprintf("PG-%03d", i+1)
		day := domain.Date{Time: start.Truncate(24 * time.Hour)}
		f := domain.RecordFields{SubjectKey: it.name, Title: "Degraded " + it.name, Category: "incident", Priority: fmt.Sprintf("SEV%d", 1+i%4),
			Status: "Resolved", URL: "https://pager.example/incidents/" + key, State: domain.StateDone, CreatedAt: day, CompletedAt: &day,
			Attributes: map[string]any{records.AttrStartedAt: start.Format(time.RFC3339), records.AttrEndedAt: end.Format(time.RFC3339), records.AttrImpactPct: 100.0}}
		revs = append(revs, store.RecordRevisionWrite{Source: fixtureIncidentSource, ExternalID: key, Type: records.IncidentTypeID,
			Rev: domain.RecordRevision{AsOf: asOf, SnapshotID: sn.ID, Fields: f}})
	}
	return sn, revs
}

func fixtureMonth(fy, idx int) period.Period {
	return period.Period{Grain: period.Month, FY: fy, Index: idx}
}

var fixtureCauses = []string{
	"A late vendor contract held back two releases",
	"Holiday staffing left the queue short for a week",
	"A schema change in the shared store forced a rollback",
	"Two senior engineers moved to the migration team",
	"Quarter-end freezes pushed work into the next month",
	"An upstream library release slipped by three weeks",
	"New joiners started before their onboarding plan was ready",
	"A pricing change raised ticket volume sharply",
}

var fixtureFollowUps = []string{
	"the owners re-planned the work for next month",
	"a weekly check now tracks the recovery",
	"the gap should close once the backlog clears",
	"the team added a second reviewer to the rota",
	"budget for the fix is approved",
	"the next review will confirm the trend",
}

func fixtureText(r *rand.Rand, metric string) string {
	a, b := fixtureProducts[r.IntN(len(fixtureProducts))], fixtureProducts[r.IntN(len(fixtureProducts))]
	return fmt.Sprintf("%s, so %s fell short in %s and %s; %s.", fixtureCauses[r.IntN(len(fixtureCauses))], metric, a.name, b.name,
		fixtureFollowUps[r.IntN(len(fixtureFollowUps))])
}

// fixtureItem is a tracked item that reports from `from` through `until`
// (zero for the whole window) except in months whose index is a multiple of
// gapEvery; silent ones never report.
type fixtureItem struct {
	id, name, segment string
	minutes           float64
	from, until       period.Period
	gapEvery          int
	silent            bool
}

func fixtureItems() (services, deployments []fixtureItem) {
	words := []string{"Gateway", "Ledger", "Search", "Relay", "Scheduler", "Catalog", "Profiles", "Exports", "Alerts", "Media", "Sessions", "Quotas"}
	for i := range 24 {
		it := fixtureItem{id: fmt.Sprintf("svc-%02d", i+1), name: fixtureSegments[i%4].name + " " + words[i/2],
			segment: fixtureSegments[i%4].id, minutes: 4 + float64(i*7%45)}
		switch {
		case i%8 == 7:
			it.from = fixtureMonth(2026, 2+i%5)
		case i%11 == 10:
			it.until = fixtureMonth(2026, 8)
		case i%9 == 4:
			it.gapEvery = 5
		}
		services = append(services, it)
	}
	functions := []string{"Notification Relay", "Payment Router", "Customer Portal", "Identity Broker", "Search Indexer", "Report Renderer", "Batch Loader"}
	regions := []string{"North Region Primary", "South Region Secondary", "Shared Worker Pool"}
	for i := range 21 {
		it := fixtureItem{id: fmt.Sprintf("dep-%02d", i+1), name: functions[i%len(functions)] + " - " + regions[i/len(functions)],
			segment: fixtureSegments[i%4].id, minutes: 3 + float64(i*5%30), silent: i >= 14}
		switch i % 4 {
		case 1:
			it.from = fixtureMonth(2026, 1+i%9)
		case 2:
			it.until = fixtureMonth(2025, 6+i%7)
		}
		deployments = append(deployments, it)
	}
	return services, deployments
}

func (it fixtureItem) reports(m period.Period) bool {
	switch {
	case it.silent:
		return false
	case it.from != (period.Period{}) && (m.FY < it.from.FY || m.FY == it.from.FY && m.Index < it.from.Index):
		return false
	case it.until != (period.Period{}) && (m.FY > it.until.FY || m.FY == it.until.FY && m.Index > it.until.Index):
		return false
	}
	return it.gapEvery == 0 || m.Index%it.gapEvery != 0
}

func fixtureBands(g, y float64) []domain.Band {
	return []domain.Band{{Status: "G", Op: ">=", Value: g}, {Status: "Y", Op: ">=", Value: y}, {Status: "R"}}
}

func fixtureLowerBands(g, y float64) []domain.Band {
	return []domain.Band{{Status: "G", Op: "<=", Value: g}, {Status: "Y", Op: "<=", Value: y}, {Status: "R"}}
}

func fixtureMeasure(key, name string, org, time domain.Agg) domain.Measure {
	return domain.Measure{Key: key, Name: name, Unit: "count", OrgAgg: org, TimeAgg: time}
}

// fixtureMethodology differs between years only in the on-time green line.
func fixtureMethodology(fy int) domain.Methodology {
	product := []domain.Subject{{Kind: domain.SubjectLevel, ID: "product"}}
	segment := []domain.Subject{{Kind: domain.SubjectLevel, ID: "segment"}}
	company := []domain.Subject{{Kind: domain.SubjectLevel, ID: "company"}}
	onTime := 85.0 + 5*float64(fy-2025)
	year := period.Period{Grain: period.Year, FY: fy}
	sum, none, latest, avg, maxAgg := domain.AggSum, domain.AggNone, domain.AggLatest, domain.AggAverage, domain.AggMax
	ratio := func(key, name, cat, num, den string, freq domain.Frequency, at []domain.Subject, b []domain.Band, def string) domain.Metric {
		return domain.Metric{Key: key, Name: name, CategoryID: cat, Formula: num + " / " + den + " * 100", Format: domain.FormatPercent0,
			Direction: domain.DirectionHigherBetter, Frequency: freq, ReportedAt: at, Rule: domain.StatusRule{Type: domain.RuleBands, Bands: b}, Definition: def}
	}
	uptime := func(key, name, kind, def string) domain.Metric {
		return domain.Metric{Key: key, Name: name, CategoryID: "reliability", Formula: "(1 - seconds_down / seconds_in_period) * 100",
			Format: domain.FormatPercent2, Direction: domain.DirectionHigherBetter, Frequency: domain.FrequencyMonthly,
			ReportedAt: []domain.Subject{{Kind: domain.SubjectItemKind, ID: kind}},
			Rule:       domain.StatusRule{Type: domain.RuleBands, Bands: []domain.Band{{Status: "G", Op: ">=", Value: 99.9}, {Status: "Y", Op: ">", Value: 99.8}, {Status: "R"}}},
			Definition: def}
	}
	deliveredOnTime := ratio("delivered_on_time", "Work delivered on time", "delivery", "work_on_time", "work_committed", domain.FrequencyMonthly, product,
		fixtureBands(onTime, 80), "Share of committed work items that shipped by the date agreed at planning.")
	deliveredOnTime.Targets = []domain.Target{{Label: "Annual goal", From: year, To: year, Value: onTime}}
	withinBudget := ratio("changes_within_budget", "Changes within budget", "delivery", "changes_within", "changes_measured", domain.FrequencyMonthly, product,
		fixtureBands(90, 80), "Share of approved changes that closed within the budget set at approval.")
	withinBudget.Targets = []domain.Target{{Label: "Goal", Value: 80}}
	audit := ratio("audit_score", "Audit score", "design", "audit_points", "audit_max", domain.FrequencyBiannual, product,
		[]domain.Band{{Status: "G", Op: ">=", Value: 80}, {Status: "Y", Op: ">", Value: 60}, {Status: "R"}},
		"Audit points as a share of the maximum. Audited twice a year at every unit; does not roll up.")
	return domain.Methodology{
		Categories: []domain.Category{
			{ID: "delivery", Name: "Delivery", Order: 1}, {ID: "quality", Name: "Quality", Order: 2}, {ID: "reliability", Name: "Reliability", Order: 3},
			{ID: "compliance", Name: "Compliance", Order: 4}, {ID: "design", Name: "Design", Order: 5}, {ID: "customers", Name: "Customers", Order: 6},
		},
		Measures: []domain.Measure{
			fixtureMeasure("work_committed", "Work committed", sum, sum), fixtureMeasure("work_on_time", "Work on time", sum, sum),
			fixtureMeasure("changes_measured", "Changes measured", sum, sum), fixtureMeasure("changes_within", "Changes within budget", sum, sum),
			fixtureMeasure("planned_k", "Planned cost", sum, sum), fixtureMeasure("actual_k", "Actual cost", sum, sum),
			fixtureMeasure("bets_assessed", "Bets assessed", sum, sum), fixtureMeasure("bets_paid", "Bets that paid off", sum, sum),
			fixtureMeasure("defect_points", "Defect points", sum, sum), fixtureMeasure("defect_days", "Days in period", maxAgg, sum),
			fixtureMeasure("seconds_down", "Seconds down", none, sum), fixtureMeasure("seconds_in_period", "Seconds in period", none, sum),
			fixtureMeasure("trained", "People trained", sum, latest), fixtureMeasure("staff", "Staff", sum, latest),
			fixtureMeasure("request_age_sum", "Request age (sum of days)", sum, sum), fixtureMeasure("requests", "Requests", sum, sum),
			fixtureMeasure("audit_points", "Audit points", none, latest), fixtureMeasure("audit_max", "Audit maximum", none, latest),
			fixtureMeasure("patches_in_slo", "Patches within SLO", sum, sum), fixtureMeasure("patches_due", "Patches due", sum, sum),
			fixtureMeasure("ticket_points", "Weighted tickets", avg, latest),
			fixtureMeasure("survey_positive", "Positive responses", none, sum), fixtureMeasure("survey_responses", "Responses", none, sum),
			fixtureMeasure("reviews_on_time", "Reviews on time", none, sum), fixtureMeasure("reviews_due", "Reviews due", none, sum),
			fixtureMeasure("reviewed", "Features reviewed", sum, sum), fixtureMeasure("shipped", "Features shipped", sum, sum),
			fixtureMeasure("evidenced", "Items with evidence", sum, sum), fixtureMeasure("items", "Planned items", sum, sum),
		},
		Metrics: []domain.Metric{
			deliveredOnTime,
			withinBudget,
			{Key: "cost_vs_plan", Name: "Cost vs plan", CategoryID: "delivery", Formula: "actual_k / planned_k * 100", Format: domain.FormatPercent0,
				Direction: domain.DirectionLowerBetter, Frequency: domain.FrequencyMonthly, ReportedAt: product,
				Rule: domain.StatusRule{Type: domain.RuleBands, Bands: fixtureLowerBands(110, 120)}, ChartKind: "money_plan",
				Definition: "Actual cost as a percentage of planned cost. Lower is better."},
			ratio("bets_paid_off", "Bets that paid off", "customers", "bets_paid", "bets_assessed", domain.FrequencyQuarterly, product,
				fixtureBands(90, 80), "Share of assessed bets whose outcome met the case made for them. Reported quarterly."),
			{Key: "defect_load", Name: "Defect load", CategoryID: "quality", Formula: "defect_points / defect_days", Format: domain.FormatNumber2,
				Direction: domain.DirectionLowerBetter, Frequency: domain.FrequencyMonthly, ReportedAt: product,
				Rule: domain.StatusRule{Type: domain.RuleChange, Compare: domain.ComparePriorPeriod,
					Bands: []domain.Band{{Status: "G", Op: ">=", Value: 0}, {Status: "Y", Op: ">=", Value: -5}, {Status: "R"}}},
				Definition: "Severity-weighted open defects per day, judged on change against the prior period. Lower is better."},
			{Key: "ticket_backlog", Name: "Weighted ticket backlog", CategoryID: "quality", Formula: "ticket_points", Format: domain.FormatNumber0,
				Direction: domain.DirectionLowerBetter, Frequency: domain.FrequencyMonthly, ReportedAt: product,
				Rule:       domain.StatusRule{Type: domain.RuleBands, Bands: fixtureLowerBands(450, 600)},
				Definition: "Open tickets at month end, weighted by severity and age. Lower is better."},
			uptime("service_availability", "Service availability", "services", "Share of the period a service was available."),
			uptime("region_availability", "Region availability", "deployments", "Share of the month each regional deployment was available, from synthetic checks."),
			ratio("reviews_on_time", "Incident reviews on time", "reliability", "reviews_on_time", "reviews_due", domain.FrequencyMonthly, company,
				fixtureBands(90, 75), "Share of major incidents whose review was published within five working days."),
			ratio("compliance_training", "Compliance training", "compliance", "trained", "staff", domain.FrequencyMonthly, product,
				fixtureBands(90, 70), "People who completed the current compliance course, as a share of staff at period end."),
			{Key: "request_age", Name: "Request age", CategoryID: "customers", Formula: "request_age_sum / requests", Format: domain.FormatDays0,
				Direction: domain.DirectionLowerBetter, Frequency: domain.FrequencyMonthly, ReportedAt: product,
				Rule:       domain.StatusRule{Type: domain.RuleBands, Bands: fixtureLowerBands(14, 17)},
				Definition: "Average age, in days, of customer requests awaiting a response."},
			ratio("survey_score", "Survey score", "customers", "survey_positive", "survey_responses", domain.FrequencyMonthly, segment,
				fixtureBands(85, 75), "Share of survey responses rating the product 4 or 5 out of 5. Each segment surveys on its own."),
			ratio("evidence_coverage", "Planned items with evidence", "customers", "evidenced", "items", domain.FrequencyMonthly, product,
				fixtureBands(75, 60), "Share of planned items backed by at least one linked customer request."),
			ratio("review_coverage", "Design review coverage", "design", "reviewed", "shipped", domain.FrequencyMonthly, product,
				fixtureBands(90, 75), "Share of shipped features that had a design review before build."),
			audit,
			ratio("patch_slo", "Patch SLO", "compliance", "patches_in_slo", "patches_due", domain.FrequencyMonthly, segment,
				fixtureBands(90, 80), "Share of patches due this period that were applied within the policy SLO."),
		},
	}
}

// fixtureData is 2025-M01 through 2026-M10 drawn from one fixed stream.
func fixtureData(cal period.Calendar, services, deployments []fixtureItem) []store.DataWrite {
	r := rand.New(rand.NewPCG(0xf1c5, 0x2026))
	var out []store.DataWrite
	put := func(measure, subject string, p period.Period, v *float64, reason string) {
		ms := cal.Months(p)
		out = append(out, store.DataWrite{Point: domain.DataPoint{MeasureKey: measure, SubjectID: subject, Period: p, Value: v, NAReason: reason,
			Source: domain.SourceImport, EnteredBy: fixtureAdmin, EnteredAt: cal.Start(ms[len(ms)-1]).AddDate(0, 0, 27)}, ExpectedRevision: store.MustNotExist})
	}
	val := func(measure, subject string, p period.Period, v float64) { put(measure, subject, p, &v, "") }
	between := func(lo, hi float64) float64 { return lo + r.Float64()*(hi-lo) }
	count := func(lo, hi int) int { return lo + r.IntN(hi-lo+1) }
	share := func(n int, rate float64) float64 {
		return math.Round(float64(n) * math.Max(0, math.Min(1, rate+between(-0.12, 0.12))))
	}
	var months []period.Period
	for fy := 2025; fy <= 2026; fy++ {
		for i := 1; i <= 12 && (fy < 2026 || i <= 10); i++ {
			months = append(months, fixtureMonth(fy, i))
		}
	}
	for idx, m := range months {
		days := float64(cal.Seconds(m) / 86400)
		for pi, p := range fixtureProducts {
			skill := float64(pi) / float64(len(fixtureProducts))
			n := count(4, 10)
			val("work_committed", p.id, m, float64(n))
			val("work_on_time", p.id, m, share(n, 0.75+0.2*skill))
			if pi == 3 && idx == 7 {
				put("changes_measured", p.id, m, nil, "No change closed this month")
				put("changes_within", p.id, m, nil, "No change closed this month")
			} else {
				n = count(3, 9)
				val("changes_measured", p.id, m, float64(n))
				val("changes_within", p.id, m, share(n, 0.7+0.25*skill))
			}
			planned := math.Round(between(700, 2400))
			val("planned_k", p.id, m, planned)
			val("actual_k", p.id, m, math.Round(planned*between(0.88, 1.18)))
			val("defect_points", p.id, m, math.Round(days*(6+20*skill)*between(0.8, 1.2)*10)/10)
			val("defect_days", p.id, m, days)
			staff := 30 + 9*pi + idx/3
			val("staff", p.id, m, float64(staff))
			val("trained", p.id, m, math.Round(float64(staff)*math.Min(1, 0.78+0.004*float64(idx)+between(-0.03, 0.06))))
			n = count(3, 10)
			val("requests", p.id, m, float64(n))
			val("request_age_sum", p.id, m, math.Round(float64(n)*(12+8*skill)*between(0.85, 1.15)))
			val("ticket_points", p.id, m, math.Round(between(300, 800)))
		}
		for si, s := range fixtureSegments {
			n := count(4, 14)
			val("patches_due", s.id, m, float64(n))
			val("patches_in_slo", s.id, m, share(n, 0.95-0.08*float64(si)))
			n = count(80, 240)
			val("survey_responses", s.id, m, float64(n))
			val("survey_positive", s.id, m, share(n, 0.9-0.05*float64(si)))
		}
		if r.Float64() < 0.4 {
			put("reviews_due", fixtureCompany, m, nil, "No major incident needed a review this month")
			put("reviews_on_time", fixtureCompany, m, nil, "No major incident needed a review this month")
		} else {
			n := count(1, 6)
			val("reviews_due", fixtureCompany, m, float64(n))
			val("reviews_on_time", fixtureCompany, m, share(n, 0.8))
		}
		secs := float64(cal.Seconds(m))
		for _, it := range slices.Concat(services, deployments) {
			if !it.reports(m) {
				continue
			}
			down := it.minutes * between(0.1, 2.4)
			if r.Float64() < 0.04 {
				down *= 8
			}
			val("seconds_down", it.id, m, math.Round(down*60))
			val("seconds_in_period", it.id, m, secs)
		}
	}
	for fy := 2025; fy <= 2026; fy++ {
		for q := 1; q <= 4 && (fy < 2026 || q <= 3); q++ {
			p := period.Period{Grain: period.Quarter, FY: fy, Index: q}
			for pi, pr := range fixtureProducts {
				n := count(6, 15)
				val("bets_assessed", pr.id, p, float64(n))
				val("bets_paid", pr.id, p, share(n, 0.72+0.03*float64(pi)))
			}
		}
	}
	units := []string{fixtureCompany}
	for _, s := range fixtureSegments {
		units = append(units, s.id)
	}
	for _, p := range fixtureProducts {
		units = append(units, p.id)
	}
	for _, h := range []period.Period{{Grain: period.Half, FY: 2025, Index: 1}, {Grain: period.Half, FY: 2025, Index: 2}, {Grain: period.Half, FY: 2026, Index: 1}} {
		for _, u := range units {
			val("audit_points", u, h, math.Round(between(55, 95)))
			val("audit_max", u, h, 100)
		}
	}
	return out
}
