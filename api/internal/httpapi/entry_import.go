package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"sort"
	"strings"

	"opsvision/internal/auth"
	"opsvision/internal/changeset"
	"opsvision/internal/domain"
	"opsvision/internal/engine"
	"opsvision/internal/entryimport"
	"opsvision/internal/legacy"
	"opsvision/internal/objects"
	"opsvision/internal/period"
	"opsvision/internal/periodlock"
	"opsvision/internal/store"
	"opsvision/internal/xlsx"
)

const (
	maxEntryPreviewList = entryimport.MaxKept
	maxEntryImportYears = 10
)

// entryImportLimits are the reader limits for a workbook a contributor
// uploads on Enter data, where the reader's own admin-sized ones let a 6 MiB
// file reach a 680 MiB heap. The largest one-metric sheet the demo seed can
// produce has 24 value columns, 24 rows and 635 cells in 6 KB. A realistic
// legacy workbook has a sheet per fiscal year, at most maxEntryImportYears,
// of about 200 rows by 30 columns: 60,000 cells, 1.9 MiB unpacked and 6 MiB
// of heap (the test writer's markup; Excel's is about twice as large). The
// limits below are four to sixteen times that, and at them the reader holds
// about 37 MiB. No cell of a values workbook is more than a number, a few
// words or a label, so a cell may hold 16 KiB, half of what Excel allows.
var entryImportLimits = xlsx.Limits{
	MaxPart:      8 << 20,
	MaxTotal:     32 << 20,
	MaxSheets:    50,
	MaxCells:     100_000,
	MaxWbCells:   250_000,
	MaxCellBytes: 16 << 10,
}

const entryWorkbookTooLarge = "This file is larger than an import from Enter data takes. Remove sheets and rows the import does not read, or download the Excel sheet from Enter data and fill it in."

// entryReaderErrorRunes bounds a reader error, which can quote any amount of
// the file's own text.
const entryReaderErrorRunes = 200

// entryReadRefusal is what an Enter data upload the reader refuses gets: a
// message a contributor can act on for a limit, and the reader's otherwise.
func entryReadRefusal(err error) string {
	var ce *xlsx.CellTextError
	switch {
	case errors.As(err, &ce):
		return fmt.Sprintf("Cell %s!%s holds more text than an import from Enter data takes. Shorten it and choose the file again.", xlsx.Echo(ce.Sheet), ce.Cell)
	case errors.Is(err, xlsx.ErrLimit):
		return entryWorkbookTooLarge
	}
	return xlsx.Cut(err.Error(), entryReaderErrorRunes)
}

func entryPlanKey(tenantID, importID string) string {
	return "t/" + tenantID + "/imports/" + importID + ".entry-plan.json"
}

func (s *Server) ownEntryImport(ctx context.Context, p auth.Principal, id string) (store.Import, error) {
	im, err := s.getImport(ctx, p.Tenant.ID, id)
	if err != nil {
		return store.Import{}, err
	}
	if im.Profile != profileEnterData || im.CreatedBy != p.UserID {
		return store.Import{}, notFound("import not found")
	}
	return im, nil
}

func (s *Server) entryWriter(ctx context.Context, scorecard string) (auth.Principal, domain.Scorecard, error) {
	p, err := member(ctx)
	if err != nil {
		return p, domain.Scorecard{}, err
	}
	sc, err := s.scorecardOf(ctx, p.Tenant.ID, scorecard)
	if err != nil {
		return p, domain.Scorecard{}, err
	}
	return p, sc, dataWriter(p)
}

// GetEntryTemplate serves the one-metric sheet of a fiscal year: a row per
// subject the caller may edit the metric for in some month of the year, a
// column per measure and period, filled in with the saved values. Derived
// measures and locked months are left out for non-admins because they are
// not editable.
func (s *Server) GetEntryTemplate(ctx context.Context, req GetEntryTemplateRequestObject) (GetEntryTemplateResponseObject, error) {
	p, sc, err := s.entryWriter(ctx, req.Sc)
	if err != nil {
		return nil, err
	}
	var pr problems
	pr.key("metric", req.Params.Metric)
	fy := req.Params.FiscalYear
	if fy < minFiscalYear || fy > maxFiscalYear {
		pr.add("fiscalYear", "must be a fiscal year from %d to %d", minFiscalYear, maxFiscalYear)
	}
	if err := pr.err(); err != nil {
		return nil, err
	}

	in, err := s.loadInput(ctx, *p.Tenant, sc.ID, []int{fy})
	if err != nil {
		return nil, err
	}
	locks, err := periodlock.Load(ctx, s.store, p.Tenant.ID, sc.ID)
	if err != nil {
		return nil, err
	}
	l, reported := templateLayout(p, in, locks, sc.ID, req.Params.Metric, fy)
	if !reported {
		return nil, badRequest("request validation failed", detail{Path: "metric", Message: fmt.Sprintf("metric %q is not reported on this scorecard in FY%d", req.Params.Metric, fy)})
	}
	if len(l.Rows) == 0 {
		return nil, forbidden(fmt.Sprintf("you may not enter data for %s in FY%d", l.MetricName, fy))
	}
	if len(l.Columns) > entryimport.MaxColumns {
		return nil, badRequest("request validation failed", detail{Path: "metric", Message: fmt.Sprintf("metric %q has %d columns in FY%d; a sheet takes at most %d", l.MetricKey, len(l.Columns), fy, entryimport.MaxColumns)})
	}
	if n := entryimport.GridCells(l); n > entryImportLimits.MaxCells {
		return nil, badRequest("request validation failed", detail{Path: "metric", Message: fmt.Sprintf("the sheet for metric %q in FY%d would have %d cells when filled in, more than an import from Enter data takes (%d); enter these values on the page", l.MetricKey, fy, n, entryImportLimits.MaxCells)})
	}
	var buf bytes.Buffer
	if err := xlsx.Write(&buf, entryimport.BuildSheet(l)); err != nil {
		return nil, err
	}
	disposition := fmt.Sprintf("attachment; filename=%q", fmt.Sprintf("%s-%s-FY%d.xlsx", sc.ID, l.MetricKey, fy))
	noStore := "private, no-store"
	return GetEntryTemplate200ApplicationvndOpenxmlformatsOfficedocumentSpreadsheetmlSheetResponse{
		Body:          &buf,
		ContentLength: int64(buf.Len()),
		Headers:       GetEntryTemplate200ResponseHeaders{CacheControl: &noStore, ContentDisposition: &disposition},
	}, nil
}

func templateLayout(p auth.Principal, in *engine.Input, locks periodlock.Set, scorecardID, metric string, fy int) (entryimport.Layout, bool) {
	l := entryimport.Layout{ScorecardID: scorecardID, MetricKey: metric, FiscalYear: fy, Values: map[entryimport.Key]entryimport.Reading{}}
	type column struct {
		entryimport.Column
		measureIdx int
	}
	var cols []column
	haveCol := map[entryimport.Key]bool{}
	haveRow := map[string]bool{}
	reported := false
	for _, month := range in.Cal.Months(period.Period{Grain: period.Year, FY: fy}) {
		em := entryMonthOf(p, in, locks, month)
		if em.vi == nil {
			continue
		}
		for _, m := range em.vi.v.Content.Metrics {
			if m.Key == metric {
				reported, l.MetricName, l.VersionID = true, m.Name, em.vi.v.ID
			}
		}
		for _, sl := range em.slots {
			if sl.denial != entryimport.Allowed || !slices.Contains(sl.metrics, metric) {
				continue
			}
			colKey := entryimport.Key{Measure: sl.key.measure, Period: sl.key.p}
			if !haveCol[colKey] {
				haveCol[colKey] = true
				cols = append(cols, column{entryimport.Column{
					Measure:     sl.key.measure,
					MeasureName: em.vi.v.Content.Measures[sl.measureIdx].Name,
					Period:      sl.key.p,
					Label:       columnLabel(in.Cal, sl.key.p),
				}, sl.measureIdx})
			}
			if !haveRow[sl.subject.id] {
				haveRow[sl.subject.id] = true
				l.Rows = append(l.Rows, entryimport.RowSubject{ID: sl.subject.id, Name: sl.subject.name})
			}
			if sl.stored != nil {
				l.Values[sl.key.entryKey()] = entryimport.ReadingOf(*sl.stored)
			}
		}
	}
	sort.SliceStable(cols, func(i, j int) bool {
		if cols[i].measureIdx != cols[j].measureIdx {
			return cols[i].measureIdx < cols[j].measureIdx
		}
		return store.ComparePeriod(cols[i].Period, cols[j].Period) < 0
	})
	for _, c := range cols {
		l.Columns = append(l.Columns, c.Column)
	}
	return l, reported
}

func columnLabel(cal period.Calendar, p period.Period) string {
	months := cal.Months(p)
	if len(months) == 0 {
		return p.String()
	}
	first, last := cal.Start(months[0]), cal.Start(months[len(months)-1])
	span := fmt.Sprintf("%s-%s %d", first.Format("Jan"), last.Format("Jan"), last.Year())
	switch p.Grain {
	case period.Month:
		return first.Format("Jan 2006")
	case period.Quarter:
		return fmt.Sprintf("Q%d (%s)", p.Index, span)
	case period.Half:
		return fmt.Sprintf("H%d (%s)", p.Index, span)
	}
	return fmt.Sprintf("FY%d", p.FY)
}

// CreateEntryImport starts an Enter data import and returns a URL to upload
// the workbook to.
func (s *Server) CreateEntryImport(ctx context.Context, req CreateEntryImportRequestObject) (CreateEntryImportResponseObject, error) {
	p, _, err := s.entryWriter(ctx, req.Sc)
	if err != nil {
		return nil, err
	}
	objs, err := s.objectStore()
	if err != nil {
		return nil, err
	}
	tenantID := p.Tenant.ID
	id := s.newID()
	key := uploadKey(tenantID, id, ".xlsx")
	url, err := objs.PresignPut(ctx, key, objects.ContentTypeXLSX, objects.MaxUploadBytes, objects.UploadTTL)
	if err != nil {
		return nil, err
	}
	im := store.Import{ID: id, Status: importUploaded, ObjectKey: key, Profile: profileEnterData, CreatedBy: p.UserID, CreatedAt: s.now()}
	if err := s.store.PutImport(ctx, tenantID, im); err != nil {
		return nil, err
	}
	if err := s.audit(ctx, p, tenantID, "import.create", "import", id, nil, im); err != nil {
		return nil, err
	}
	return CreateEntryImport201JSONResponse{ImportId: id, UploadUrl: url}, nil
}

// PreviewEntryImport recognizes the uploaded workbook, classifies its values
// against the month, keeps the plan, and returns its preview. Nothing is
// written to data. Each preview replaces the plan with a new one.
func (s *Server) PreviewEntryImport(ctx context.Context, req PreviewEntryImportRequestObject) (PreviewEntryImportResponseObject, error) {
	p, sc, err := s.entryWriter(ctx, req.Sc)
	if err != nil {
		return nil, err
	}
	objs, err := s.objectStore()
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, badRequest("request body is required")
	}
	var pr problems
	month, _ := pr.month("period", req.Body.Period)
	if err := pr.err(); err != nil {
		return nil, err
	}
	im, err := s.ownEntryImport(ctx, p, req.Id)
	if err != nil {
		return nil, err
	}
	if im.Status == importApplied {
		return nil, alreadyApplied("this import was already applied")
	}
	wb, err := readWorkbook(ctx, objs, im.ObjectKey, entryImportLimits, entryReadRefusal)
	if err != nil {
		return nil, err
	}
	offer, err := s.readOffer(ctx, p, sc.ID, wb)
	if err != nil {
		return nil, err
	}
	var years []int
	for _, c := range offer.Cells {
		if !slices.Contains(years, c.Key.Period.FY) {
			years = append(years, c.Key.Period.FY)
		}
	}
	if len(years) > maxEntryImportYears {
		return nil, badRequest(fmt.Sprintf("The file has values for %d fiscal years; an import from Enter data takes at most %d.", len(years), maxEntryImportYears))
	}
	em, err := s.loadEntryMonth(ctx, p, sc.ID, month, years)
	if err != nil {
		return nil, err
	}
	board := em.board()
	plan := entryimport.Classify(offer, board, s.newID())
	plan.ImportID, plan.ScorecardID = im.ID, sc.ID

	raw, err := json.Marshal(plan)
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > maxEntryPlanBytes {
		return nil, badRequest("The file changes more values than one import from Enter data takes. Import fewer rows or sheets at a time.")
	}
	if err := objs.Put(ctx, entryPlanKey(p.Tenant.ID, im.ID), "application/json", raw); err != nil {
		return nil, err
	}
	im.Status = importParsed
	if err := s.store.PutImport(ctx, p.Tenant.ID, im); err != nil {
		return nil, err
	}
	return PreviewEntryImport200JSONResponse(apiEntryPreview(plan, board)), nil
}

// bestLegacyTemplate picks the legacy workbook template that reads wb for
// the scorecard: of the templates that map to it and whose sheets wb all
// has, the one that maps the most sheets, ties going to the lower ID so the
// choice does not depend on store order.
func bestLegacyTemplate(tpls []store.Template, scs []domain.Scorecard, scorecardID string, wb *xlsx.Workbook) (store.Template, legacy.Template, bool) {
	var best store.Template
	var bestTpl legacy.Template
	found := false
	for _, t := range tpls {
		if t.Profile != profileLegacyWorkbook {
			continue
		}
		tb, ps := decodeTemplateBody(t.Body)
		if len(ps) > 0 {
			continue
		}
		target := tb.ScorecardID
		if target == "" && len(scs) == 1 {
			target = scs[0].ID
		}
		if target != scorecardID || !tb.Template.Covers(wb) {
			continue
		}
		if n := len(tb.Template.Sheets); !found || n > len(bestTpl.Sheets) || (n == len(bestTpl.Sheets) && t.ID < best.ID) {
			best, bestTpl, found = t, tb.Template, true
		}
	}
	return best, bestTpl, found
}

func (s *Server) readOffer(ctx context.Context, p auth.Principal, scorecardID string, wb *xlsx.Workbook) (entryimport.Offer, error) {
	if entryimport.IsMetricSheet(wb) {
		o, err := entryimport.ParseSheet(wb, scorecardID)
		switch {
		case errors.Is(err, entryimport.ErrOtherScorecard):
			return o, badRequest("This sheet is for another scorecard. Download the Excel sheet from Enter data for this scorecard.")
		case err != nil:
			return o, badRequest(err.Error())
		}
		return o, nil
	}

	tenantID := p.Tenant.ID
	tpls, err := s.store.ListTemplates(ctx, tenantID)
	if err != nil {
		return entryimport.Offer{}, err
	}
	scs, err := s.store.ListScorecards(ctx, tenantID)
	if err != nil {
		return entryimport.Offer{}, err
	}
	best, bestTpl, ok := bestLegacyTemplate(tpls, scs, scorecardID, wb)
	if !ok {
		return entryimport.Offer{}, badRequest("This file is not an import sheet for this scorecard. Download the Excel sheet from Enter data and fill it in.")
	}

	in, err := s.loadInput(ctx, *p.Tenant, scorecardID, nil)
	if err != nil {
		return entryimport.Offer{}, err
	}
	vals := legacy.ParseValues(wb, bestTpl, in)
	o := entryimport.Offer{
		Format: entryimport.FormatLegacyWorkbook, TemplateID: best.ID, TemplateName: best.Name,
		Cells: make([]entryimport.Cell, 0, len(vals.Cells)),
	}
	for _, c := range vals.Cells {
		dp := c.Write.Point
		o.Cells = append(o.Cells, entryimport.Cell{
			Key:     entryimport.Key{Measure: dp.MeasureKey, Subject: dp.SubjectID, Period: dp.Period},
			Reading: legacyReading(dp),
			Origin:  c.Origin,
		})
	}
	kept := make([]entryimport.Problem, 0, len(vals.Findings))
	for _, f := range vals.Findings {
		origin := findingPath(f)
		kept = append(kept, entryimport.Problem{Origin: origin, Message: strings.TrimPrefix(f.Message, origin+": ")})
	}
	o.Problems = entryimport.List[entryimport.Problem]{Kept: kept, Total: vals.FindingsTotal}
	return o, nil
}

// legacyReading is the reading a legacy workbook cell gave. A bare "N/A"
// keeps its text as the reason there, but means what a bare NA in a metric
// sheet means: not available, matching any stored reason.
func legacyReading(dp domain.DataPoint) entryimport.Reading {
	r := entryimport.ReadingOf(dp)
	if reason := r.Reason(); r.IsNA() && (strings.EqualFold(reason, "NA") || strings.EqualFold(reason, "N/A")) {
		return entryimport.NA("")
	}
	return r
}

func apiEntryPreview(plan entryimport.Plan, b entryimport.Board) EntryImportPreview {
	pv := EntryImportPreview{
		ImportId:    plan.ImportID,
		PlanId:      plan.ID,
		Period:      plan.Month.String(),
		Format:      EntryImportPreviewFormat(plan.Format),
		Changes:     []EntryImportChange{},
		Skipped:     []EntryImportSkip{},
		OtherMonths: []EntryImportChange{},
		Problems:    []EntryImportProblem{},
	}
	pv.Counts.Changes = len(plan.Changes)
	pv.Counts.Unchanged = plan.Unchanged
	pv.Counts.Skipped = plan.Skipped.Total
	pv.Counts.OtherMonths = plan.OtherMonths.Total
	pv.Counts.Problems = plan.Problems.Total
	if plan.TemplateID != "" {
		pv.Template = &struct {
			Id   string `json:"id"`
			Name string `json:"name"`
		}{plan.TemplateID, plan.TemplateName}
	}
	change := func(k entryimport.Key, origin string, from *entryimport.Reading, to entryimport.Reading) EntryImportChange {
		out := EntryImportChange{
			MeasureKey: k.Measure, MeasureName: b.Measures[k.Measure],
			SubjectId: k.Subject, SubjectName: b.Subjects[k.Subject],
			Period: k.Period.String(), Origin: optional(origin), To: apiReading(to),
		}
		if from != nil {
			v := apiReading(*from)
			out.From = &v
		}
		return out
	}
	for _, c := range plan.Changes[:min(len(plan.Changes), maxEntryPreviewList)] {
		pv.Changes = append(pv.Changes, change(c.Key, c.Origin, c.From.Reading, c.To))
	}
	for _, c := range plan.OtherMonths.Kept {
		pv.OtherMonths = append(pv.OtherMonths, change(c.Key, c.Origin, c.From, c.To))
	}
	for _, c := range plan.Skipped.Kept {
		reason := skipReasons[c.Reason]
		pv.Skipped = append(pv.Skipped, EntryImportSkip{
			MeasureKey: c.Key.Measure, MeasureName: b.Measures[c.Key.Measure],
			SubjectId: c.Key.Subject, SubjectName: b.Subjects[c.Key.Subject],
			Period: c.Key.Period.String(), Origin: optional(c.Origin), To: apiReading(c.To), Reason: reason,
		})
	}
	for _, c := range plan.Problems.Kept {
		pv.Problems = append(pv.Problems, EntryImportProblem{Origin: optional(c.Origin), Message: c.Message})
	}
	return pv
}

// skipReasons is the wire reason of every denial.
var skipReasons = map[entryimport.Denial]EntryImportSkipReason{
	entryimport.DeniedScope:   EntryImportSkipReasonOutsideScope,
	entryimport.DeniedDerived: EntryImportSkipReasonDerived,
	entryimport.DeniedLocked:  EntryImportSkipReasonLocked,
}

func apiReading(r entryimport.Reading) EntryImportValue {
	if v, ok := r.Value(); ok {
		return EntryImportValue{Value: &v}
	}
	reason := r.Reason()
	if reason == "" {
		reason = entryimport.DefaultNAReason
	}
	return EntryImportValue{NaReason: &reason}
}

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// ApplyEntryImport writes the changes of the plan the latest preview made.
func (s *Server) ApplyEntryImport(ctx context.Context, req ApplyEntryImportRequestObject) (ApplyEntryImportResponseObject, error) {
	p, sc, err := s.entryWriter(ctx, req.Sc)
	if err != nil {
		return nil, err
	}
	objs, err := s.objectStore()
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, badRequest("request body is required")
	}
	im, err := s.ownEntryImport(ctx, p, req.Id)
	if err != nil {
		return nil, err
	}
	if im.Status == importApplied {
		return nil, alreadyApplied("this import was already applied")
	}
	plan, ok, err := loadEntryPlan(ctx, objs, p.Tenant.ID, im.ID)
	if err != nil {
		return nil, err
	}
	if !ok || plan.ID != req.Body.PlanId || plan.ImportID != im.ID || plan.ScorecardID != sc.ID {
		return nil, previewOutOfDate(staleEntryPreview)
	}

	res, err := s.applyEntryImport(ctx, p, sc.ID, plan)
	var ce *store.ConflictError
	if errors.As(err, &ce) {
		if now, gerr := s.getImport(ctx, p.Tenant.ID, im.ID); gerr == nil && now.Status == importApplied {
			return nil, alreadyApplied("this import was already applied")
		}
		return nil, previewOutOfDate("a value changed since the preview; preview the import again")
	}
	if err != nil {
		return nil, err
	}
	im.Status = importApplied
	if err := s.store.PutImport(ctx, p.Tenant.ID, im); err != nil {
		return nil, err
	}
	return ApplyEntryImport200JSONResponse{ImportId: im.ID, Period: plan.Month.String(), Written: res.DataPoints}, nil
}

const staleEntryPreview = "this is not the latest preview of the import; preview it again"

var maxEntryPlanBytes int64 = objects.MaxUploadBytes * 4

func loadEntryPlan(ctx context.Context, objs objects.Store, tenantID, importID string) (entryimport.Plan, bool, error) {
	rc, _, err := objs.Get(ctx, entryPlanKey(tenantID, importID))
	if errors.Is(err, objects.ErrNotFound) {
		return entryimport.Plan{}, false, nil
	}
	if err != nil {
		return entryimport.Plan{}, false, err
	}
	defer rc.Close()
	raw, err := io.ReadAll(io.LimitReader(rc, maxEntryPlanBytes+1))
	if err != nil {
		return entryimport.Plan{}, false, fmt.Errorf("httpapi: read the plan of import %s: %w", importID, err)
	}
	// A plan over the limit, or one stored by a build with another plan
	// shape, cannot be applied, but previewing again replaces it.
	if int64(len(raw)) > maxEntryPlanBytes {
		slog.Warn("httpapi: entry import plan is over the read limit", "tenant", tenantID, "import", importID, "limit", maxEntryPlanBytes)
		return entryimport.Plan{}, false, nil
	}
	var plan entryimport.Plan
	if err := json.Unmarshal(raw, &plan); err != nil {
		slog.Warn("httpapi: entry import plan does not decode", "tenant", tenantID, "import", importID, "bytes", len(raw), "err", err)
		return entryimport.Plan{}, false, nil
	}
	return plan, true, nil
}

// applyEntryImport is the only code that writes data imported from Excel on
// Enter data, so a check that must hold for every import write runs here.
// Whether the caller may write a slot is decided by writeDenial, as on every
// Enter data path.
// A lock is refused before the preview is called out of date, because
// previewing again cannot help; the import applies once the month is unlocked.
func (s *Server) applyEntryImport(ctx context.Context, p auth.Principal, scorecardID string, plan entryimport.Plan) (changeset.ApplyResult, error) {
	if err := dataWriter(p); err != nil {
		return changeset.ApplyResult{}, err
	}
	em, err := s.loadEntryMonth(ctx, p, scorecardID, plan.Month, nil)
	if err != nil {
		return changeset.ApplyResult{}, err
	}
	admin := p.Membership.Role == domain.RoleAdmin
	if err := em.acc.locks.Refuse(admin, plan.Month); err != nil {
		return changeset.ApplyResult{}, err
	}
	allowed := make(map[entryimport.Key]bool, len(em.slots))
	for _, sl := range em.slots {
		allowed[sl.key.entryKey()] = sl.denial == entryimport.Allowed
	}
	// A store that splits a batch into transactions may not see a key
	// written twice as a conflict.
	listed := make(map[entryimport.Key]bool, len(plan.Changes))
	for _, c := range plan.Changes {
		if listed[c.Key] {
			return changeset.ApplyResult{}, previewOutOfDate(staleEntryPreview)
		}
		listed[c.Key] = true
		if !allowed[c.Key] {
			return changeset.ApplyResult{}, previewOutOfDate("your access or the methodology changed since the preview; preview the import again")
		}
	}
	if len(plan.Changes) == 0 {
		return changeset.ApplyResult{Status: changeset.StatusApplied, Findings: []changeset.Finding{}}, nil
	}
	now := s.now()
	cs := changeset.ChangeSet{
		ID:        plan.ImportID,
		Source:    changeset.SourceEnterData,
		CreatedBy: p.UserID,
		Status:    changeset.StatusParsed,
		CreatedAt: now,
		Data:      plan.Writes(p.UserID, now),
	}
	res, err := changeset.ApplyVia(ctx, s.store, p.Tenant.ID, scorecardID, cs, p.UserID, p.Channel)
	if err != nil || !admin {
		return res, err
	}
	revised := em.acc.locks.Months(plan.Month)
	keys := make([]string, 0, len(cs.Data))
	for _, w := range cs.Data {
		keys = append(keys, writeKey(w.Point))
	}
	return res, s.auditRevision(ctx, p, scorecardID, revisionImportApply, plan.ImportID, revised, keys)
}
