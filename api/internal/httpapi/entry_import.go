package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	"opsvision/internal/store"
	"opsvision/internal/xlsx"
)

const (
	// maxEntryPreviewList is the most entries each list of an import preview
	// holds; its counts are always exact.
	maxEntryPreviewList = 200
	// maxEntryImportYears bounds the fiscal years of stored data one preview
	// loads to compare a file with.
	maxEntryImportYears = 10
)

// entryPlanKey is the object key of an Enter data import's plan.
func entryPlanKey(tenantID, importID string) string {
	return "t/" + tenantID + "/imports/" + importID + ".entry-plan.json"
}

// entryImport reads an Enter data import the caller may use: one of its
// tenant, started from Enter data, by the caller. Anything else is a 404, so
// an ID never confirms another person's or another tenant's import.
func (s *Server) entryImport(ctx context.Context, p auth.Principal, id string) (store.Import, error) {
	im, err := s.getImport(ctx, p.Tenant.ID, id)
	if err != nil {
		return store.Import{}, err
	}
	if im.Profile != profileEnterData || im.CreatedBy != p.UserID {
		return store.Import{}, notFound("import not found")
	}
	return im, nil
}

// entryWriter returns the caller and scorecard of an Enter data import
// request when the caller's role may enter data.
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

// ---- template ------------------------------------------------------------------

// GetEntryTemplate serves the one-metric sheet of a fiscal year: a row per
// subject the caller may edit the metric for in some month of the year, a
// column per measure and period, filled in with the saved values. Derived
// measures are left out for non-admins because they are not editable.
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
	l, reported := templateLayout(p, in, sc.ID, req.Params.Metric, fy)
	if !reported {
		return nil, badRequest("request validation failed", detail{Path: "metric", Message: fmt.Sprintf("metric %q is not reported on this scorecard in FY%d", req.Params.Metric, fy)})
	}
	if len(l.Rows) == 0 {
		return nil, forbidden(fmt.Sprintf("you may not enter data for %s in FY%d", l.MetricName, fy))
	}
	var buf bytes.Buffer
	if err := xlsx.Write(&buf, entryimport.BuildSheet(l)); err != nil {
		return nil, err
	}
	disposition := fmt.Sprintf("attachment; filename=%q", fmt.Sprintf("%s-%s-FY%d.xlsx", sc.ID, l.MetricKey, fy))
	return GetEntryTemplate200ApplicationvndOpenxmlformatsOfficedocumentSpreadsheetmlSheetResponse{
		Body:          &buf,
		ContentLength: int64(buf.Len()),
		Headers:       GetEntryTemplate200ResponseHeaders{ContentDisposition: &disposition},
	}, nil
}

// templateLayout builds the one-metric sheet from the Enter data months of
// fiscal year fy. reported is false when no month of the year reports the
// metric.
func templateLayout(p auth.Principal, in *engine.Input, scorecardID, metric string, fy int) (entryimport.Layout, bool) {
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
		em := entryMonthOf(p, in, month)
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

// columnLabel names a period for a column heading: "Jan 2026",
// "Q2 (Apr-Jun 2026)", "H1 (Jan-Jun 2026)" or "FY2026".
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

// ---- create ---------------------------------------------------------------------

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

// ---- preview --------------------------------------------------------------------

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
	im, err := s.entryImport(ctx, p, req.Id)
	if err != nil {
		return nil, err
	}
	if im.Status == importApplied {
		return nil, alreadyApplied("this import was already applied")
	}
	wb, err := readWorkbook(ctx, objs, im.ObjectKey)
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
	if err := objs.Put(ctx, entryPlanKey(p.Tenant.ID, im.ID), "application/json", raw); err != nil {
		return nil, err
	}
	im.Status = importParsed
	if err := s.store.PutImport(ctx, p.Tenant.ID, im); err != nil {
		return nil, err
	}
	return PreviewEntryImport200JSONResponse(apiEntryPreview(plan, board)), nil
}

// readOffer recognizes an uploaded workbook and reads its values. A
// workbook with the meta sheet is a one-metric sheet. Any other is read
// with the legacy workbook template of this scorecard that maps the most of
// its sheets, all of which it must have; ties go to the lower template ID.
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
	var best *store.Template
	var bestTpl legacy.Template
	for i, t := range tpls {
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
		if n := len(tb.Template.Sheets); best == nil || n > len(bestTpl.Sheets) || (n == len(bestTpl.Sheets) && t.ID < best.ID) {
			best, bestTpl = &tpls[i], tb.Template
		}
	}
	if best == nil {
		return entryimport.Offer{}, badRequest("This file is not an import sheet for this scorecard. Download the Excel sheet from Enter data and fill it in.")
	}

	in, err := s.loadInput(ctx, *p.Tenant, scorecardID, nil)
	if err != nil {
		return entryimport.Offer{}, err
	}
	vals := legacy.ParseValues(wb, bestTpl, in)
	o := entryimport.Offer{
		Format: entryimport.FormatLegacyWorkbook, TemplateID: best.ID, TemplateName: best.Name,
		Cells: make([]entryimport.Cell, 0, len(vals.Cells)), Problems: []entryimport.Problem{},
	}
	for _, c := range vals.Cells {
		dp := c.Write.Point
		r := entryimport.NA(dp.NAReason)
		if dp.Value != nil {
			r = entryimport.Number(*dp.Value)
		}
		o.Cells = append(o.Cells, entryimport.Cell{
			Key:     entryimport.Key{Measure: dp.MeasureKey, Subject: dp.SubjectID, Period: dp.Period},
			Reading: r,
			Origin:  c.Sheet + "!" + c.Ref,
		})
	}
	for _, f := range vals.Findings {
		if f.Severity == changeset.SeverityInfo {
			continue
		}
		origin := findingPath(f)
		o.Problems = append(o.Problems, entryimport.Problem{Origin: origin, Message: strings.TrimPrefix(f.Message, origin+": ")})
	}
	return o, nil
}

// apiEntryPreview is the API view of a plan, with names from the board.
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
	pv.Counts.Skipped = len(plan.Skipped)
	pv.Counts.OtherMonths = len(plan.OtherMonths)
	pv.Counts.Problems = len(plan.Problems)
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
	for _, c := range plan.OtherMonths[:min(len(plan.OtherMonths), maxEntryPreviewList)] {
		pv.OtherMonths = append(pv.OtherMonths, change(c.Key, c.Origin, c.From, c.To))
	}
	for _, c := range plan.Skipped[:min(len(plan.Skipped), maxEntryPreviewList)] {
		reason := EntryImportSkipReasonOutsideScope
		if c.Reason == entryimport.DeniedDerived {
			reason = EntryImportSkipReasonDerived
		}
		pv.Skipped = append(pv.Skipped, EntryImportSkip{
			MeasureKey: c.Key.Measure, MeasureName: b.Measures[c.Key.Measure],
			SubjectId: c.Key.Subject, SubjectName: b.Subjects[c.Key.Subject],
			Period: c.Key.Period.String(), Origin: optional(c.Origin), To: apiReading(c.To), Reason: reason,
		})
	}
	for _, c := range plan.Problems[:min(len(plan.Problems), maxEntryPreviewList)] {
		pv.Problems = append(pv.Problems, EntryImportProblem{Origin: optional(c.Origin), Message: c.Message})
	}
	return pv
}

// apiReading is a reading as the API shows it; not available without a
// reason shows the reason it is saved with.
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

// ---- apply ----------------------------------------------------------------------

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
	im, err := s.entryImport(ctx, p, req.Id)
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
	if !ok || plan.ID != req.Body.PlanId || plan.ScorecardID != sc.ID {
		return nil, previewOutOfDate("this is not the latest preview of the import; preview it again")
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

func loadEntryPlan(ctx context.Context, objs objects.Store, tenantID, importID string) (entryimport.Plan, bool, error) {
	rc, _, err := objs.Get(ctx, entryPlanKey(tenantID, importID))
	if errors.Is(err, objects.ErrNotFound) {
		return entryimport.Plan{}, false, nil
	}
	if err != nil {
		return entryimport.Plan{}, false, err
	}
	defer rc.Close()
	var plan entryimport.Plan
	if err := json.NewDecoder(io.LimitReader(rc, objects.MaxUploadBytes*4)).Decode(&plan); err != nil {
		return entryimport.Plan{}, false, fmt.Errorf("httpapi: decode the plan of import %s: %w", importID, err)
	}
	return plan, true, nil
}

// applyEntryImport is the only code that writes data imported from Excel on
// Enter data, so a check on the period an import writes, such as a period
// lock, belongs here and nowhere else.
//
// It authorizes every change again against what Enter data shows the caller
// now; when the caller's access or the methodology no longer allows one,
// nothing is written. It then writes the plan's changes as one change set,
// audited as import.apply on the caller's channel, each change expecting the
// revision the preview saw, so a value changed since then fails the whole
// write with *store.ConflictError. A plan with no changes writes nothing and
// records no audit entry.
func (s *Server) applyEntryImport(ctx context.Context, p auth.Principal, scorecardID string, plan entryimport.Plan) (changeset.ApplyResult, error) {
	if err := dataWriter(p); err != nil {
		return changeset.ApplyResult{}, err
	}
	em, err := s.loadEntryMonth(ctx, p, scorecardID, plan.Month, nil)
	if err != nil {
		return changeset.ApplyResult{}, err
	}
	allowed := make(map[entryimport.Key]bool, len(em.slots))
	for _, sl := range em.slots {
		allowed[sl.key.entryKey()] = sl.denial == entryimport.Allowed
	}
	for _, c := range plan.Changes {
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
	return changeset.ApplyVia(ctx, s.store, p.Tenant.ID, scorecardID, cs, p.UserID, p.Channel)
}
