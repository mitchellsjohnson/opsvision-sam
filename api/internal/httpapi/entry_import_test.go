package httpapi

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"testing"
	"time"

	"opsvision/internal/auth"
	"opsvision/internal/changeset"
	"opsvision/internal/domain"
	"opsvision/internal/entryimport"
	"opsvision/internal/objects"
	"opsvision/internal/period"
	"opsvision/internal/xlsx"
	"opsvision/internal/xlsx/xlsxtest"
)

// ---- fixture -------------------------------------------------------------------

// seedEntry gives tenant t1 the org acme > seg-a > prod-1, prod-2 and
// seg-b > prod-3, and scorecard "ops" with one version in force from
// 2025-M01: monthly on-time delivery (on_time / committed), quarterly
// reviews, and a monthly quality metric whose defects measure is derived
// from records. Its contributor may write seg-a only. Tenant t2 has a
// scorecard "ops" too, so its admin reaches t1's import IDs by ID alone.
func seedEntry(t *testing.T, e *testEnv) {
	t.Helper()
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(e.store.PutLevels(ctx, "t1", []domain.Level{
		{ID: "company", Name: "Company", Depth: 0}, {ID: "segment", Name: "Segment", Depth: 1}, {ID: "product", Name: "Product", Depth: 2},
	}))
	for _, u := range []domain.OrgUnit{
		{ID: "acme", Name: "Acme", LevelID: "company"},
		{ID: "seg-a", Name: "Segment A", LevelID: "segment", ParentID: "acme"},
		{ID: "seg-b", Name: "Segment B", LevelID: "segment", ParentID: "acme"},
		{ID: "prod-1", Name: "Product One", LevelID: "product", ParentID: "seg-a"},
		{ID: "prod-2", Name: "Product Two", LevelID: "product", ParentID: "seg-a"},
		{ID: "prod-3", Name: "Product Three", LevelID: "product", ParentID: "seg-b"},
	} {
		u.SourceKeys = []string{}
		must(e.store.PutOrgUnit(ctx, "t1", u))
	}
	for _, tenant := range []string{"t1", "t2"} {
		must(e.store.PutScorecard(ctx, tenant, domain.Scorecard{ID: "ops", Name: "Operations"}))
	}

	sum := func(key, name string) domain.Measure {
		return domain.Measure{Key: key, Name: name, Unit: "count", OrgAgg: domain.AggSum, TimeAgg: domain.AggSum}
	}
	defects := sum("defects", "Defects")
	defects.Source, defects.Derive = domain.MeasureDerived, &domain.DeriveRule{RecordType: "defect", Op: domain.OpCount}
	metric := func(key, name, formula string, f domain.Frequency) domain.Metric {
		return domain.Metric{
			Key: key, Name: name, Formula: formula, Format: domain.FormatNumber1,
			Direction: domain.DirectionHigherBetter, Frequency: f,
			ReportedAt: []domain.Subject{{Kind: domain.SubjectLevel, ID: "product"}},
			Rule:       domain.StatusRule{Type: domain.RuleBands, Bands: []domain.Band{{Status: "G", Op: ">=", Value: 1}, {Status: "R"}}},
			Targets:    []domain.Target{},
		}
	}
	pub := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	must(e.store.PutVersion(ctx, "t1", domain.MethodologyVersion{
		ID: "v1", ScorecardID: "ops", Name: "v1", Status: domain.VersionPublished, PublishedAt: &pub,
		EffectiveFrom: period.Period{Grain: period.Month, FY: 2025, Index: 1},
		Content: domain.Methodology{
			Measures: []domain.Measure{sum("on_time", "On time"), sum("committed", "Committed"), sum("reviews", "Reviews"), sum("shipped", "Shipped"), defects},
			Metrics: []domain.Metric{
				metric("on_time_pct", "On-time delivery", "100 * on_time / committed", domain.FrequencyMonthly),
				metric("reviews_held", "Reviews held", "reviews", domain.FrequencyQuarterly),
				metric("quality", "Quality", "defects / shipped", domain.FrequencyMonthly),
			},
		},
	}, 0))
	setScope(t, e, domain.RoleContributor, domain.Scope{OrgUnitIDs: []string{"seg-a"}})
}

// secondContributor adds another contributor to tenant t1 with the same
// scope and returns its token.
func secondContributor(t *testing.T, e *testEnv) string {
	t.Helper()
	m := domain.Membership{UserID: "u-t1-contributor-2", Email: "c2@example.test", Name: "Second contributor",
		Role: domain.RoleContributor, Scope: domain.Scope{OrgUnitIDs: []string{"seg-a"}, MetricKeys: []string{}}, CreatedAt: testNow}
	if err := e.store.PutMembership(context.Background(), "t1", m); err != nil {
		t.Fatal(err)
	}
	tok, err := auth.IssueDevToken(testSecret, m.UserID, m.Email, m.Name, "org_t1", false)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func (e *testEnv) save(t *testing.T, writes ...map[string]any) {
	t.Helper()
	e.expect(t, 200, e.tokens["t1-admin"], "POST", "/scorecards/ops/data:batch", batchBody(writes...), nil)
}

// stored returns tenant t1's current point of scorecard ops.
func (e *testEnv) stored(t *testing.T, measure, subject, per string) (domain.DataPoint, bool) {
	t.Helper()
	p, err := period.Parse(per)
	if err != nil {
		t.Fatal(err)
	}
	pts, _, err := e.store.ListData(context.Background(), "t1", "ops", []int{p.FY})
	if err != nil {
		t.Fatal(err)
	}
	for _, dp := range pts {
		if dp.MeasureKey == measure && dp.SubjectID == subject && dp.Period == p {
			return dp, true
		}
	}
	return domain.DataPoint{}, false
}

func (e *testEnv) wantStored(t *testing.T, measure, subject, per string, value float64, source string) {
	t.Helper()
	dp, ok := e.stored(t, measure, subject, per)
	if !ok || dp.Value == nil || *dp.Value != value || dp.Source != source {
		t.Errorf("%s/%s/%s = %+v (found %v), want %v from %s", measure, subject, per, dp, ok, value, source)
	}
}

func (e *testEnv) wantNotStored(t *testing.T, measure, subject, per string) {
	t.Helper()
	if dp, ok := e.stored(t, measure, subject, per); ok {
		t.Errorf("%s/%s/%s = %+v, want nothing stored", measure, subject, per, dp)
	}
}

// ---- wire types ------------------------------------------------------------------

type entryValueJSON struct {
	Value    *float64 `json:"value"`
	NAReason *string  `json:"naReason"`
}

type entryChangeJSON struct {
	MeasureKey  string          `json:"measureKey"`
	MeasureName string          `json:"measureName"`
	SubjectID   string          `json:"subjectId"`
	SubjectName string          `json:"subjectName"`
	Period      string          `json:"period"`
	Origin      string          `json:"origin"`
	From        *entryValueJSON `json:"from"`
	To          entryValueJSON  `json:"to"`
	Reason      string          `json:"reason"`
}

type entryPreviewJSON struct {
	ImportID string `json:"importId"`
	PlanID   string `json:"planId"`
	Period   string `json:"period"`
	Format   string `json:"format"`
	Template *struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"template"`
	Counts struct {
		Changes     int `json:"changes"`
		Unchanged   int `json:"unchanged"`
		Skipped     int `json:"skipped"`
		OtherMonths int `json:"otherMonths"`
		Problems    int `json:"problems"`
	} `json:"counts"`
	Changes     []entryChangeJSON `json:"changes"`
	Skipped     []entryChangeJSON `json:"skipped"`
	OtherMonths []entryChangeJSON `json:"otherMonths"`
	Problems    []struct {
		Origin  string `json:"origin"`
		Message string `json:"message"`
	} `json:"problems"`
}

// counts is "changes/unchanged/skipped/otherMonths/problems".
func (pv entryPreviewJSON) counts() string {
	c := pv.Counts
	return fmt.Sprintf("%d/%d/%d/%d/%d", c.Changes, c.Unchanged, c.Skipped, c.OtherMonths, c.Problems)
}

// entries renders preview entries as "measure/subject/period from->to"
// (from is "-" when nothing is stored, a reason for a skip), sorted.
func entries(list []entryChangeJSON) []string {
	val := func(v *entryValueJSON) string {
		switch {
		case v == nil:
			return "-"
		case v.Value != nil:
			return strconv.FormatFloat(*v.Value, 'g', -1, 64)
		case v.NAReason != nil:
			return "NA(" + *v.NAReason + ")"
		}
		return "?"
	}
	out := make([]string, 0, len(list))
	for _, c := range list {
		from := val(c.From)
		if c.Reason != "" {
			from = c.Reason
		}
		out = append(out, fmt.Sprintf("%s/%s/%s %s->%s", c.MeasureKey, c.SubjectID, c.Period, from, val(&c.To)))
	}
	sort.Strings(out)
	return out
}

func wantEntries(t *testing.T, what string, got []entryChangeJSON, want ...string) {
	t.Helper()
	g := entries(got)
	sort.Strings(want)
	if fmt.Sprint(g) != fmt.Sprint(want) {
		t.Errorf("%s = %q\nwant %q", what, g, want)
	}
}

// ---- flow helpers ------------------------------------------------------------------

// upload starts an Enter data import on scorecard ops and stores data as
// its file.
func (e *testEnv) upload(t *testing.T, token string, data []byte) string {
	t.Helper()
	var up uploadJSON
	e.expect(t, 201, token, "POST", "/scorecards/ops/entry/imports", map[string]string{"filename": "values.xlsx"}, &up)
	if err := e.objs.Put(context.Background(), uploadKeyOf("t1", up.ImportID), objects.ContentTypeXLSX, data); err != nil {
		t.Fatal(err)
	}
	return up.ImportID
}

func (e *testEnv) preview(t *testing.T, token, id, month string) entryPreviewJSON {
	t.Helper()
	var pv entryPreviewJSON
	e.expect(t, 200, token, "POST", "/scorecards/ops/entry/imports/"+id+"/preview", map[string]string{"period": month}, &pv)
	return pv
}

func (e *testEnv) apply(t *testing.T, token string, pv entryPreviewJSON) int {
	t.Helper()
	var out struct {
		ImportID string `json:"importId"`
		Period   string `json:"period"`
		Written  int    `json:"written"`
	}
	e.expect(t, 200, token, "POST", "/scorecards/ops/entry/imports/"+pv.ImportID+"/apply", map[string]string{"planId": pv.PlanID}, &out)
	if out.ImportID != pv.ImportID || out.Period != pv.Period {
		t.Errorf("applied = %+v, want import %s for %s", out, pv.ImportID, pv.Period)
	}
	return out.Written
}

// template downloads the one-metric sheet and opens it.
func (e *testEnv) template(t *testing.T, token, metric string, fy int) (*xlsx.Workbook, []byte, http.Header) {
	t.Helper()
	req, err := http.NewRequest("GET", fmt.Sprintf("%s/v1/scorecards/ops/entry/template?metric=%s&fiscalYear=%d", e.srv.URL, metric, fy), nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 {
		t.Fatalf("template: status %d: %s", resp.StatusCode, raw)
	}
	wb, err := xlsx.Open(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatalf("the template does not open: %v", err)
	}
	return wb, raw, resp.Header
}

// importApplyAudits lists tenant t1's import.apply audit entries.
func importApplyAudits(t *testing.T, e *testEnv) []domain.AuditEntry {
	t.Helper()
	all, err := e.store.ListAudit(context.Background(), "t1", time.Time{}, time.Now().Add(24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	var out []domain.AuditEntry
	for _, a := range all {
		if a.Action == changeset.AuditAction {
			out = append(out, a)
		}
	}
	return out
}

func auditCount(t *testing.T, e *testEnv) int {
	t.Helper()
	all, err := e.store.ListAudit(context.Background(), "t1", time.Time{}, time.Now().Add(24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	return len(all)
}

// ---- editing a downloaded workbook -------------------------------------------------

func refOf(ref string) (col, row int) {
	i := 0
	for i < len(ref) && ref[i] >= 'A' && ref[i] <= 'Z' {
		col = col*26 + int(ref[i]-'A') + 1
		i++
	}
	row, _ = strconv.Atoi(ref[i:])
	return col, row
}

// columnLetters is the letters of a 1-based column.
func columnLetters(n int) string {
	s := ""
	for ; n > 0; n = (n - 1) / 26 {
		s = string(rune('A'+(n-1)%26)) + s
	}
	return s
}

// findCell returns the reference of the data sheet cell of subject (by the
// ID column) under the measure group and period label, as a person reads
// the sheet.
func findCell(t *testing.T, wb *xlsx.Workbook, measureName, label, subject string) string {
	t.Helper()
	sh := wb.Sheets[0]
	group, col := "", 0
	for c := 3; c < 200 && col == 0; c++ {
		if g := sh.Cells[columnLetters(c)+"2"].Text; g != "" {
			group = g
		}
		if group == measureName && sh.Cells[columnLetters(c)+"3"].Text == label {
			col = c
		}
	}
	for r := 4; r < 200; r++ {
		if col != 0 && sh.Cells["B"+strconv.Itoa(r)].Text == subject {
			return columnLetters(col) + strconv.Itoa(r)
		}
	}
	t.Fatalf("no cell for %s %s %s", measureName, label, subject)
	return ""
}

// edit rewrites a workbook with cells of its first sheet replaced (nil
// clears a cell), the way a person saves an edited download.
func edit(t *testing.T, wb *xlsx.Workbook, cells map[string]any) []byte {
	t.Helper()
	var out []xlsx.OutSheet
	for i, sh := range wb.Sheets {
		values := map[string]any{}
		for ref, c := range sh.Cells {
			if c.Number != nil {
				values[ref] = *c.Number
			} else {
				values[ref] = c.Text
			}
		}
		if i == 0 {
			for ref, v := range cells {
				values[ref] = v
			}
		}
		var rows [][]any
		for ref, v := range values {
			col, row := refOf(ref)
			for len(rows) < row {
				rows = append(rows, nil)
			}
			for len(rows[row-1]) < col {
				rows[row-1] = append(rows[row-1], nil)
			}
			rows[row-1][col-1] = v
		}
		out = append(out, xlsx.OutSheet{Name: sh.Name, Hidden: sh.Hidden, Rows: rows})
	}
	var buf bytes.Buffer
	if err := xlsx.Write(&buf, out); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// ---- one-metric sheet ----------------------------------------------------------------

func TestEntryImportMetricSheetRoundTrip(t *testing.T) {
	e := newTestEnv(t)
	seedEntry(t, e)
	contributor := e.tokens["t1-contributor"]
	e.save(t, wr("on_time", "prod-1", "2026-M09", 4, 0), wr("committed", "prod-1", "2026-M10", 10, 0), wr("on_time", "prod-3", "2026-M10", 9, 0))

	wb, _, h := e.template(t, contributor, "on_time_pct", 2026)
	if got := h.Get("Content-Disposition"); got != `attachment; filename="ops-on_time_pct-FY2026.xlsx"` {
		t.Errorf("Content-Disposition = %q", got)
	}
	if len(wb.Sheets) != 2 || wb.Sheets[0].Hidden || wb.Sheets[1].Name != "_opsvision_meta" || !wb.Sheets[1].Hidden {
		t.Fatalf("sheets = %+v", wb.Sheets)
	}
	sh := wb.Sheets[0]
	var subjects []string
	for r := 4; sh.Cells["B"+strconv.Itoa(r)].Text != ""; r++ {
		subjects = append(subjects, sh.Cells["B"+strconv.Itoa(r)].Text)
	}
	if fmt.Sprint(subjects) != "[prod-1 prod-2]" {
		t.Errorf("rows = %v, want the contributor's editable products only", subjects)
	}
	if c := sh.Cells[findCell(t, wb, "Committed", "Oct 2026", "prod-1")]; c.Number == nil || *c.Number != 10 {
		t.Errorf("Committed Oct 2026 for prod-1 = %+v, want the saved 10", c)
	}
	if c := sh.Cells[findCell(t, wb, "On time", "Sep 2026", "prod-1")]; c.Number == nil || *c.Number != 4 {
		t.Errorf("On time Sep 2026 for prod-1 = %+v, want the saved 4", c)
	}
	if got := sh.Cells["C3"].Text + " ... " + sh.Cells["N3"].Text; got != "Jan 2026 ... Dec 2026" {
		t.Errorf("month headers = %q", got)
	}

	unchanged := e.preview(t, contributor, e.upload(t, contributor, edit(t, wb, nil)), "2026-M10")
	if unchanged.counts() != "0/1/0/0/0" || unchanged.Format != "metric_sheet" || unchanged.Template != nil {
		t.Errorf("unchanged upload previews %s (%+v), want nothing changed and the one saved October value unchanged", unchanged.counts(), unchanged)
	}

	edited := edit(t, wb, map[string]any{
		findCell(t, wb, "On time", "Oct 2026", "prod-1"):   8.0,
		findCell(t, wb, "Committed", "Oct 2026", "prod-2"): "123,456,789.5",
		findCell(t, wb, "On time", "Oct 2026", "prod-2"):   "NA: Product paused",
		findCell(t, wb, "On time", "Sep 2026", "prod-1"):   5.0,
		findCell(t, wb, "On time", "Nov 2026", "prod-2"):   "soon",
	})
	id := e.upload(t, contributor, edited)
	pv := e.preview(t, contributor, id, "2026-M10")
	if pv.counts() != "3/1/0/1/1" {
		t.Fatalf("preview counts = %s, want 3 changes, 1 unchanged, 1 other month, 1 problem", pv.counts())
	}
	wantEntries(t, "changes", pv.Changes,
		"on_time/prod-1/2026-M10 -->8", "committed/prod-2/2026-M10 -->1.234567895e+08", "on_time/prod-2/2026-M10 -->NA(Product paused)")
	wantEntries(t, "other months", pv.OtherMonths, "on_time/prod-1/2026-M09 4->5")
	if p := pv.Problems[0]; p.Origin != sh.Name+"!"+findCell(t, wb, "On time", "Nov 2026", "prod-2") {
		t.Errorf("problem = %+v, want it at the cell that says soon", p)
	}
	for _, c := range pv.Changes {
		if c.MeasureKey == "on_time" && c.SubjectID == "prod-1" && (c.MeasureName != "On time" || c.SubjectName != "Product One" || c.Origin != sh.Name+"!"+findCell(t, wb, "On time", "Oct 2026", "prod-1")) {
			t.Errorf("change = %+v, want names and the cell", c)
		}
	}

	if n := e.apply(t, contributor, pv); n != 3 {
		t.Errorf("written = %d, want 3", n)
	}
	e.wantStored(t, "on_time", "prod-1", "2026-M10", 8, domain.SourceImport)
	e.wantStored(t, "committed", "prod-2", "2026-M10", 123456789.5, domain.SourceImport)
	if dp, _ := e.stored(t, "on_time", "prod-2", "2026-M10"); dp.Value != nil || dp.NAReason != "Product paused" || dp.Source != domain.SourceImport || dp.EnteredBy != "u-t1-contributor" {
		t.Errorf("NA point = %+v", dp)
	}
	e.wantStored(t, "on_time", "prod-1", "2026-M09", 4, domain.SourceGrid)
	e.wantStored(t, "committed", "prod-1", "2026-M10", 10, domain.SourceGrid)

	audits := importApplyAudits(t, e)
	if len(audits) != 1 {
		t.Fatalf("import.apply audits = %+v, want one", audits)
	}
	if a := audits[0]; a.TargetType != "change_set" || a.TargetID != id || a.Channel != "import" || a.ActorID != "u-t1-contributor" {
		t.Errorf("audit = %+v, want change_set %s on channel import by the contributor", a, id)
	}
}

func TestEntryTemplateLeavesOutWhatTheCallerCannotEdit(t *testing.T) {
	e := newTestEnv(t)
	seedEntry(t, e)
	measures := func(wb *xlsx.Workbook) []string {
		var out []string
		for _, c := range wb.Sheets[0].Cells {
			if _, row := refOf(c.Ref); row == 2 && c.Text != "" {
				out = append(out, c.Text)
			}
		}
		sort.Strings(out)
		return out
	}
	admin, _, _ := e.template(t, e.tokens["t1-admin"], "quality", 2026)
	if got := fmt.Sprint(measures(admin)); got != "[Defects Shipped]" {
		t.Errorf("admin measures = %s", got)
	}
	contributor, _, _ := e.template(t, e.tokens["t1-contributor"], "quality", 2026)
	if got := fmt.Sprint(measures(contributor)); got != "[Shipped]" {
		t.Errorf("contributor measures = %s, want the derived measure left out", got)
	}

	quarterly, _, _ := e.template(t, e.tokens["t1-contributor"], "reviews_held", 2026)
	if got := quarterly.Sheets[0].Cells["C3"].Text + " | " + quarterly.Sheets[0].Cells["F3"].Text; got != "Q1 (Jan-Mar 2026) | Q4 (Oct-Dec 2026)" {
		t.Errorf("quarter headers = %q", got)
	}

	e.expectError(t, 400, "invalid", e.tokens["t1-contributor"], "GET", "/scorecards/ops/entry/template?metric=nope&fiscalYear=2026", nil)
	e.expectError(t, 400, "invalid", e.tokens["t1-contributor"], "GET", "/scorecards/ops/entry/template?metric=quality&fiscalYear=1900", nil)
	setScope(t, e, domain.RoleContributor, domain.Scope{OrgUnitIDs: []string{"seg-a"}, MetricKeys: []string{"reviews_held"}})
	e.expectError(t, 403, "forbidden", e.tokens["t1-contributor"], "GET", "/scorecards/ops/entry/template?metric=on_time_pct&fiscalYear=2026", nil)
}

// ---- legacy workbook ----------------------------------------------------------------

// legacyEntryTemplate maps two fiscal-year sheets: October 2025, and
// September and October 2026.
const legacyEntryTemplate = `{
  "scorecardId": "ops",
  "sheets": [
    {"sheet": "FY2025", "fiscalYear": 2025, "labelColumn": "A", "monthColumns": {"B": 10}},
    {"sheet": "FY2026", "fiscalYear": 2026, "labelColumn": "A", "monthColumns": {"B": 9, "C": 10}}
  ],
  "rows": [
    {"sheet": "FY2025", "label": "Product One", "metric": "on_time_pct", "subject": "prod-1", "convert": "ratio", "measures": {"num": "on_time", "den": "committed"}},
    {"sheet": "FY2026", "label": "Product One", "metric": "on_time_pct", "subject": "prod-1", "convert": "ratio", "measures": {"num": "on_time", "den": "committed"}},
    {"sheet": "FY2026", "label": "Product Two", "metric": "on_time_pct", "subject": "prod-2", "convert": "ratio", "measures": {"num": "on_time", "den": "committed"}},
    {"sheet": "FY2026", "label": "Product Three", "metric": "on_time_pct", "subject": "prod-3", "convert": "ratio", "measures": {"num": "on_time", "den": "committed"}},
    {"sheet": "FY2026", "label": "Product One defects", "metric": "quality", "subject": "prod-1", "convert": "value", "measures": {"value": "defects"}}
  ],
  "methodology": []
}`

func legacyEntryWorkbook(t *testing.T) []byte {
	return xlsxtest.Build(t, []xlsxtest.Sheet{
		{Name: "FY2025", Rows: [][]any{
			{"Metric", "Oct"},
			{"Product One", "3|4"},
		}},
		{Name: "FY2026", Rows: [][]any{
			{"Metric", "Sep", "Oct"},
			{"Product One", "5|6", "8|10"},
			{"Product Three", nil, "1|2"},
			{"Product One defects", nil, "7"},
			{"Product Two", nil, "about 12"},
		}},
	})
}

func TestEntryImportLegacyWorkbook(t *testing.T) {
	e := newTestEnv(t)
	seedEntry(t, e)
	e.putTemplate(t, e.tokens["t1-admin"], templateJSON{ID: "ops-workbook", Name: "Operations workbook", Profile: "legacy_workbook", Body: tplBody(t, legacyEntryTemplate)})
	e.save(t, wr("on_time", "prod-1", "2026-M09", 4, 0), wr("committed", "prod-1", "2026-M09", 6, 0))
	contributor := e.tokens["t1-contributor"]

	id := e.upload(t, contributor, legacyEntryWorkbook(t))
	pv := e.preview(t, contributor, id, "2026-M10")
	if pv.Format != "legacy_workbook" || pv.Template == nil || pv.Template.ID != "ops-workbook" || pv.Template.Name != "Operations workbook" || pv.Period != "2026-M10" {
		t.Errorf("preview header = %+v", pv)
	}
	if pv.counts() != "2/0/3/3/1" {
		t.Fatalf("counts = %s, want 2 changes, 3 skipped, 3 other months, 1 problem", pv.counts())
	}
	wantEntries(t, "changes", pv.Changes, "on_time/prod-1/2026-M10 -->8", "committed/prod-1/2026-M10 -->10")
	wantEntries(t, "skipped", pv.Skipped,
		"on_time/prod-3/2026-M10 outside_scope->1", "committed/prod-3/2026-M10 outside_scope->2", "defects/prod-1/2026-M10 derived->7")
	wantEntries(t, "other months", pv.OtherMonths,
		"on_time/prod-1/2026-M09 4->5", "on_time/prod-1/2025-M10 -->3", "committed/prod-1/2025-M10 -->4")
	if p := pv.Problems[0]; p.Origin != "FY2026!C5" {
		t.Errorf("problem = %+v, want it at FY2026!C5", p)
	}
	if c := pv.Changes[0]; c.Origin != "FY2026!C2" {
		t.Errorf("change origin = %q, want FY2026!C2", c.Origin)
	}

	if n := e.apply(t, contributor, pv); n != 2 {
		t.Errorf("written = %d, want 2", n)
	}
	e.wantStored(t, "on_time", "prod-1", "2026-M10", 8, domain.SourceImport)
	e.wantStored(t, "committed", "prod-1", "2026-M10", 10, domain.SourceImport)
	e.wantStored(t, "on_time", "prod-1", "2026-M09", 4, domain.SourceGrid)
	e.wantNotStored(t, "on_time", "prod-1", "2025-M10")
	e.wantNotStored(t, "on_time", "prod-3", "2026-M10")
	e.wantNotStored(t, "defects", "prod-1", "2026-M10")
	if len(importApplyAudits(t, e)) != 1 {
		t.Errorf("import.apply audits = %d, want 1", len(importApplyAudits(t, e)))
	}

	t.Run("uploading the same file again changes nothing", func(t *testing.T) {
		before, _ := e.stored(t, "on_time", "prod-1", "2026-M10")
		again := e.preview(t, contributor, e.upload(t, contributor, legacyEntryWorkbook(t)), "2026-M10")
		if again.counts() != "0/2/3/3/1" || len(again.Changes) != 0 {
			t.Errorf("re-upload counts = %s, want no changes and the two values unchanged", again.counts())
		}
		audits := auditCount(t, e)
		if n := e.apply(t, contributor, again); n != 0 {
			t.Errorf("re-upload wrote %d", n)
		}
		if got := auditCount(t, e); got != audits {
			t.Errorf("applying no changes added %d audit entries", got-audits)
		}
		if after, _ := e.stored(t, "on_time", "prod-1", "2026-M10"); after.Revision != before.Revision {
			t.Errorf("revision went from %d to %d", before.Revision, after.Revision)
		}
		e.expectError(t, 409, "already_applied", contributor, "POST", "/scorecards/ops/entry/imports/"+again.ImportID+"/apply", map[string]string{"planId": again.PlanID})
	})

	t.Run("an admin is not skipped for a derived measure", func(t *testing.T) {
		admin := e.tokens["t1-admin"]
		got := e.preview(t, admin, e.upload(t, admin, legacyEntryWorkbook(t)), "2026-M10")
		wantEntries(t, "admin changes", got.Changes,
			"on_time/prod-3/2026-M10 -->1", "committed/prod-3/2026-M10 -->2", "defects/prod-1/2026-M10 -->7")
	})
}

func TestEntryImportUnrecognizedFiles(t *testing.T) {
	e := newTestEnv(t)
	seedEntry(t, e)
	contributor := e.tokens["t1-contributor"]
	preview := func(data []byte) apiErrorBody {
		id := e.upload(t, contributor, data)
		return e.expectError(t, 400, "invalid", contributor, "POST", "/scorecards/ops/entry/imports/"+id+"/preview", map[string]string{"period": "2026-M10"})
	}

	// The workbook matches no legacy template of the scorecard.
	preview(legacyEntryWorkbook(t))

	// A one-metric sheet downloaded from another scorecard.
	e.expect(t, 201, e.tokens["t1-admin"], "POST", "/scorecards", map[string]any{"id": "other", "name": "Other"}, nil)
	wb, _, _ := e.template(t, contributor, "on_time_pct", 2026)
	sheets := []xlsx.OutSheet{}
	for _, sh := range wb.Sheets {
		rows := [][]any{}
		for r := 1; r <= 40; r++ {
			row := []any{}
			for c := 1; c <= 4; c++ {
				row = append(row, sh.Cells[columnLetters(c)+strconv.Itoa(r)].Text)
			}
			rows = append(rows, row)
		}
		if sh.Hidden {
			rows[1][1] = "other"
		}
		sheets = append(sheets, xlsx.OutSheet{Name: sh.Name, Hidden: sh.Hidden, Rows: rows})
	}
	var buf bytes.Buffer
	if err := xlsx.Write(&buf, sheets); err != nil {
		t.Fatal(err)
	}
	if got := preview(buf.Bytes()); got.Error.Message != "This sheet is for another scorecard. Download the Excel sheet from Enter data for this scorecard." {
		t.Errorf("message = %q", got.Error.Message)
	}

	tooManyYears := []xlsx.OutSheet{{Name: "Data", Rows: [][]any{{"Subject", "ID (do not edit)"}, {}, {}, {"Product One", "prod-1"}}}}
	meta := [][]any{{"format", "1"}, {"scorecardId", "ops"}, {"dataSheet", "Data"}, {"subjectIdColumn", "B"}, {"firstDataRow", "4"}}
	for i := 0; i <= maxEntryImportYears; i++ {
		col := columnLetters(3 + i)
		meta = append(meta, []any{"column", col, "on_time", fmt.Sprintf("%d-M01", 2000+i)})
		tooManyYears[0].Rows[3] = append(tooManyYears[0].Rows[3], 1.0)
	}
	tooManyYears = append(tooManyYears, xlsx.OutSheet{Name: "_opsvision_meta", Hidden: true, Rows: meta})
	buf.Reset()
	if err := xlsx.Write(&buf, tooManyYears); err != nil {
		t.Fatal(err)
	}
	preview(buf.Bytes())

	id := e.upload(t, contributor, []byte("not a workbook"))
	e.expectError(t, 400, "invalid", contributor, "POST", "/scorecards/ops/entry/imports/"+id+"/preview", map[string]string{"period": "2026-M10"})
	e.expectError(t, 400, "invalid", contributor, "POST", "/scorecards/ops/entry/imports/"+id+"/preview", map[string]string{"period": "2026-Q4"})
}

// ---- access ---------------------------------------------------------------------------

func TestEntryImportAccess(t *testing.T) {
	e := newTestEnv(t)
	seedEntry(t, e)
	contributor := e.tokens["t1-contributor"]
	wb, _, _ := e.template(t, contributor, "on_time_pct", 2026)
	id := e.upload(t, contributor, edit(t, wb, map[string]any{findCell(t, wb, "On time", "Oct 2026", "prod-1"): 8.0}))
	pv := e.preview(t, contributor, id, "2026-M10")
	previewPath := "/scorecards/ops/entry/imports/" + id + "/preview"
	applyPath := "/scorecards/ops/entry/imports/" + id + "/apply"
	previewBody := map[string]string{"period": "2026-M10"}
	applyBody := map[string]string{"planId": pv.PlanID}

	viewer := e.tokens["t1-viewer"]
	e.expectError(t, 403, "forbidden", viewer, "GET", "/scorecards/ops/entry/template?metric=on_time_pct&fiscalYear=2026", nil)
	e.expectError(t, 403, "forbidden", viewer, "POST", "/scorecards/ops/entry/imports", nil)
	e.expectError(t, 403, "forbidden", viewer, "POST", previewPath, previewBody)
	e.expectError(t, 403, "forbidden", viewer, "POST", applyPath, applyBody)

	for name, token := range map[string]string{
		"another tenant":      e.tokens["t2-admin"],
		"another contributor": secondContributor(t, e),
		"an admin":            e.tokens["t1-admin"],
	} {
		t.Run(name, func(t *testing.T) {
			e.expectError(t, 404, "not_found", token, "POST", previewPath, previewBody)
			e.expectError(t, 404, "not_found", token, "POST", applyPath, applyBody)
		})
	}
	admin := e.tokens["t1-admin"]
	e.expectError(t, 404, "not_found", admin, "POST", "/imports/"+id+"/parse", map[string]string{"profile": "legacy_workbook", "templateId": "x"})
	e.expectError(t, 404, "not_found", admin, "POST", "/imports/"+id+"/apply", nil)
	e.expectError(t, 404, "not_found", e.tokens["t2-admin"], "GET", "/scorecards/nope/entry/template?metric=on_time_pct&fiscalYear=2026", nil)
	e.expectError(t, 401, "unauthorized", "", "POST", applyPath, applyBody)

	e.wantNotStored(t, "on_time", "prod-1", "2026-M10")
	if n := e.apply(t, contributor, pv); n != 1 {
		t.Errorf("the owner's apply wrote %d, want 1", n)
	}
}

// ---- stale previews ---------------------------------------------------------------------

func TestEntryImportStalePreview(t *testing.T) {
	e := newTestEnv(t)
	seedEntry(t, e)
	contributor := e.tokens["t1-contributor"]
	wb, _, _ := e.template(t, contributor, "on_time_pct", 2026)
	file := edit(t, wb, map[string]any{
		findCell(t, wb, "On time", "Oct 2026", "prod-1"):   8.0,
		findCell(t, wb, "Committed", "Oct 2026", "prod-1"): 10.0,
	})
	applyErr := func(pv entryPreviewJSON, planID, code string) {
		t.Helper()
		e.expectError(t, 409, code, contributor, "POST", "/scorecards/ops/entry/imports/"+pv.ImportID+"/apply", map[string]string{"planId": planID})
	}

	t.Run("a value saved since the preview", func(t *testing.T) {
		pv := e.preview(t, contributor, e.upload(t, contributor, file), "2026-M10")
		e.save(t, wr("committed", "prod-1", "2026-M10", 12, 0))
		applyErr(pv, pv.PlanID, "preview_out_of_date")
		e.wantNotStored(t, "on_time", "prod-1", "2026-M10")
		e.wantStored(t, "committed", "prod-1", "2026-M10", 12, domain.SourceGrid)

		again := e.preview(t, contributor, pv.ImportID, "2026-M10")
		applyErr(again, pv.PlanID, "preview_out_of_date")
		if n := e.apply(t, contributor, again); n != 2 {
			t.Errorf("written = %d, want 2", n)
		}
		applyErr(again, again.PlanID, "already_applied")
		e.expectError(t, 409, "already_applied", contributor, "POST", "/scorecards/ops/entry/imports/"+pv.ImportID+"/preview", map[string]string{"period": "2026-M10"})
		if n := len(importApplyAudits(t, e)); n != 1 {
			t.Errorf("import.apply audits = %d, want 1", n)
		}
	})

	t.Run("access lost since the preview", func(t *testing.T) {
		nov := edit(t, wb, map[string]any{findCell(t, wb, "On time", "Nov 2026", "prod-1"): 3.0})
		pv := e.preview(t, contributor, e.upload(t, contributor, nov), "2026-M11")
		if pv.Counts.Changes != 1 {
			t.Fatalf("November preview counts = %s, want one change", pv.counts())
		}
		setScope(t, e, domain.RoleContributor, domain.Scope{OrgUnitIDs: []string{"seg-b"}})
		defer setScope(t, e, domain.RoleContributor, domain.Scope{OrgUnitIDs: []string{"seg-a"}})
		applyErr(pv, pv.PlanID, "preview_out_of_date")
		e.wantNotStored(t, "on_time", "prod-1", "2026-M11")
	})

	t.Run("a preview for another scorecard", func(t *testing.T) {
		e.expect(t, 201, e.tokens["t1-admin"], "POST", "/scorecards", map[string]any{"id": "other", "name": "Other"}, nil)
		pv := e.preview(t, contributor, e.upload(t, contributor, edit(t, wb, map[string]any{findCell(t, wb, "On time", "Nov 2026", "prod-2"): 3.0})), "2026-M11")
		e.expectError(t, 409, "preview_out_of_date", contributor, "POST", "/scorecards/other/entry/imports/"+pv.ImportID+"/apply", map[string]string{"planId": pv.PlanID})
		e.wantNotStored(t, "on_time", "prod-2", "2026-M11")
	})
}

func TestEntryPreviewListsAreCappedAndCountsExact(t *testing.T) {
	plan := entryimport.Plan{ID: "plan", ImportID: "imp", Month: period.Period{Grain: period.Month, FY: 2026, Index: 10}, Format: entryimport.FormatMetricSheet}
	for i := 0; i <= maxEntryPreviewList; i++ {
		k := entryimport.Key{Measure: "on_time", Subject: fmt.Sprintf("s-%d", i), Period: plan.Month}
		plan.Changes = append(plan.Changes, entryimport.Change{Key: k, To: entryimport.Number(1)})
		plan.Problems = append(plan.Problems, entryimport.Problem{Message: "x"})
	}
	pv := apiEntryPreview(plan, entryimport.Board{})
	if len(pv.Changes) != maxEntryPreviewList || pv.Counts.Changes != maxEntryPreviewList+1 {
		t.Errorf("changes: %d listed of %d counted, want %d of %d", len(pv.Changes), pv.Counts.Changes, maxEntryPreviewList, maxEntryPreviewList+1)
	}
	if len(pv.Problems) != maxEntryPreviewList || pv.Counts.Problems != maxEntryPreviewList+1 {
		t.Errorf("problems: %d listed of %d counted", len(pv.Problems), pv.Counts.Problems)
	}
}
