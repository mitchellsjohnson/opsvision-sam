package httpapi

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"opsvision/internal/auth"
	"opsvision/internal/closing"
	"opsvision/internal/domain"
	"opsvision/internal/engine"
	"opsvision/internal/period"
	"opsvision/internal/periodlock"
)

// workCategories is every task category in urgency order.
var workCategories = []WorkTaskCategory{
	WorkTaskCategoryData, WorkTaskCategoryUpload, WorkTaskCategoryExplanation, WorkTaskCategoryThread, WorkTaskCategoryClose,
}

// workTask is a task with what filtering and sorting need.
type workTask struct {
	WorkTask
	owner closing.Owner
	due   domain.Date
}

// workCtx is what computing the tasks of one request needs.
type workCtx struct {
	s     *Server
	p     auth.Principal
	admin bool
	sc    domain.Scorecard
	in    *engine.Input
	acc   *access
	ci    closeIndex
	locks periodlock.Set
	month period.Period
	today domain.Date
}

func (w *workCtx) ownerRef(o closing.Owner) *OwnerRef {
	if o.State == closing.OwnerNone {
		return nil
	}
	r := apiOwner(o)
	return &r
}

func (w *workCtx) dueDate(d closing.Due) *Date {
	if d.Source == closing.DueNone {
		return nil
	}
	return &Date{Time: d.Date.Time}
}

func (w *workCtx) overdue(d closing.Due) bool {
	return d.Source != closing.DueNone && d.Date.Before(w.today)
}

// dueDetail says when something is due, and how late it is.
func (w *workCtx) dueDetail(d closing.Due) string {
	if d.Source == closing.DueNone {
		return "No due date"
	}
	if !w.overdue(d) {
		return "Due " + d.Date.String()
	}
	days := int(w.today.Sub(d.Date.Time).Hours() / 24)
	return fmt.Sprintf("Due %s, %s late", d.Date, plural(days, "day", "days"))
}

// parseWorkParams reads the query. owner is the caller's choice; category is
// empty for every category.
func parseWorkParams(pr *problems, q GetWorkListParams, callerID string) (period.Period, ownerFilter, map[WorkTaskCategory]bool, bool) {
	month, ok := parsePeriod(pr, "period", q.Period)
	if ok && month.Grain != period.Month {
		pr.add("period", "must be a month such as 2026-M10")
	}
	var f ownerFilter
	if q.Owner != nil {
		switch o := *q.Owner; o {
		case "":
			pr.add("owner", "must not be empty")
		case "me":
			f = ownerFilter{kind: ownerUser, userID: callerID}
		case "unassigned":
			f = ownerFilter{kind: ownerUnassigned}
		default:
			f = ownerFilter{kind: ownerUser, userID: o}
		}
	}
	var cats map[WorkTaskCategory]bool
	if q.Category != nil {
		cats = map[WorkTaskCategory]bool{}
		for i, c := range *q.Category {
			if !slices.Contains(workCategories, c) {
				pr.add(indexPath("category", i), "must be data, upload, explanation, thread or close")
				continue
			}
			cats[c] = true
		}
	}
	return month, f, cats, q.IncludeUnitCells != nil && *q.IncludeUnitCells
}

// GetWorkList is GET /v1/scorecards/{sc}/work-list.
func (s *Server) GetWorkList(ctx context.Context, req GetWorkListRequestObject) (GetWorkListResponseObject, error) {
	p, err := member(ctx)
	if err != nil {
		return nil, err
	}
	sc, err := s.scorecardOf(ctx, p.Tenant.ID, req.Sc)
	if err != nil {
		return nil, err
	}
	var pr problems
	month, owner, cats, unitCells := parseWorkParams(&pr, req.Params, p.UserID)
	if err := pr.err(); err != nil {
		return nil, err
	}
	today := closing.Today(s.now())
	list := WorkList{Period: month.String(), AsOf: Date{Time: today.Time}, Tasks: []WorkTask{}}

	locks, err := periodlock.Load(ctx, s.store, p.Tenant.ID, sc.ID)
	if err != nil {
		return nil, err
	}
	if l, isLocked := locks.Covering(month); isLocked {
		pl := apiPeriodLock(l)
		list.Lock = &pl
	}
	role := p.Membership.Role
	if role != domain.RoleAdmin && role != domain.RoleContributor {
		return GetWorkList200JSONResponse(list), nil
	}
	admin := role == domain.RoleAdmin
	if !admin {
		owner = ownerFilter{kind: ownerUser, userID: p.UserID}
	}

	in, err := s.loadInput(ctx, *p.Tenant, sc.ID, fiscalYears(true, month))
	if err != nil {
		return nil, err
	}
	ci, err := s.loadCloseIndex(ctx, p, sc.ID)
	if err != nil {
		return nil, err
	}
	w := &workCtx{s: s, p: p, admin: admin, sc: sc, in: in, acc: newAccess(p, in, locks), ci: ci, locks: locks, month: month, today: today}

	var tasks []workTask
	vi, hasVersion := newVersionLookup(in).at(month)
	var data, uploads, explained []workTask
	_, locked := locks.Covering(month)
	// A locked month takes no more edits or imports, so it has no data or upload tasks.
	if hasVersion && !locked {
		data = w.dataTasks(vi)
		if admin {
			if uploads, err = w.uploadTasks(ctx, vi); err != nil {
				return nil, err
			}
		}
	}
	e, err := s.newExplainer(ctx, p, sc.ID, []period.Period{month}, explainOpts{in: in})
	if err != nil {
		return nil, err
	}
	company, unit, unwritten, err := w.explanationTasks(ctx, e, unitCells)
	if err != nil {
		return nil, err
	}
	explained = append(company, unit...)
	threads, err := w.threadTasks(ctx)
	if err != nil {
		return nil, err
	}
	tasks = slices.Concat(data, uploads, explained, threads)

	if admin && hasVersion && len(data)+len(uploads)+len(company) == 0 {
		closeTasks, err := w.closeTasks(ctx, unwritten == 0)
		if err != nil {
			return nil, err
		}
		tasks = append(tasks, closeTasks...)
	}

	tasks = slices.DeleteFunc(tasks, func(t workTask) bool {
		return !owner.matches(t.owner) || (cats != nil && !cats[t.Category])
	})
	slices.SortStableFunc(tasks, func(a, b workTask) int {
		return cmp.Or(
			cmp.Compare(boolRank(b.Overdue), boolRank(a.Overdue)),
			cmp.Compare(slices.Index(workCategories, a.Category), slices.Index(workCategories, b.Category)),
			compareDue(a.due, b.due),
		)
	})
	for _, t := range tasks {
		list.Tasks = append(list.Tasks, t.WorkTask)
		list.Counts.Total++
		if t.Overdue {
			list.Counts.Overdue++
		}
		switch t.Category {
		case WorkTaskCategoryData:
			list.Counts.Data++
		case WorkTaskCategoryUpload:
			list.Counts.Upload++
		case WorkTaskCategoryExplanation:
			list.Counts.Explanation++
		case WorkTaskCategoryThread:
			list.Counts.Thread++
		case WorkTaskCategoryClose:
			list.Counts.Close++
		}
	}
	return GetWorkList200JSONResponse(list), nil
}

func boolRank(b bool) int {
	if b {
		return 1
	}
	return 0
}

// compareDue orders earlier due dates first and no due date last.
func compareDue(a, b domain.Date) int {
	switch {
	case a.IsZero() && b.IsZero():
		return 0
	case a.IsZero():
		return 1
	case b.IsZero():
		return -1
	}
	return a.Time.Compare(b.Time)
}

func strp(s string) *string { return &s }

// dataTasks are the close board's missing and late data points that someone
// can still enter. A measure derived from records is not entered, so it is not
// waiting for data here; the upload tasks cover it.
func (w *workCtx) dataTasks(vi *versionIndex) []workTask {
	stored := make(map[rowKey]bool, len(w.in.Data))
	for _, dp := range w.in.Data {
		stored[rowKey{dp.MeasureKey, dp.SubjectID, dp.Period}] = true
	}
	var out []workTask
	for _, it := range closeItems(w.in, vi, w.acc, w.admin, w.ci, w.month, w.today) {
		if it.state != closing.Missing && it.state != closing.Late {
			continue
		}
		sub := it.point.subject.id
		blank := slices.ContainsFunc(it.point.measures, func(k string) bool {
			return !vi.derived(k) && !stored[rowKey{k, sub, it.point.dataPeriod}]
		})
		if !blank {
			continue
		}
		per := periodString(it.point.dataPeriod)
		late := it.state == closing.Late
		detail := w.dueDetail(it.due)
		if !late && it.due.Source != closing.DueNone {
			detail = "Missing. " + detail
		}
		canEnter := it.canEnter
		out = append(out, workTask{
			WorkTask: WorkTask{
				Id:       fmt.Sprintf("data:%s:%s:%s", it.point.metric.Key, sub, per),
				Category: WorkTaskCategoryData, Action: WorkTaskActionEnterData, Overdue: late,
				Title:  fmt.Sprintf("Enter %s for %s", it.point.metric.Name, it.point.subject.name),
				Detail: detail, Owner: w.ownerRef(it.owner), DueDate: w.dueDate(it.due), Period: strp(per),
				MetricKey: strp(it.point.metric.Key), MetricName: strp(it.point.metric.Name),
				SubjectId: strp(sub), SubjectName: strp(it.point.subject.name), CanAct: &canEnter,
			},
			owner: it.owner, due: it.due.Date,
		})
	}
	return out
}

// uploadTasks are the saved records templates that feed a measure of a
// metric the month closes and have no upload as of the month's last day or
// later. Only admins import, so only admins have these.
func (w *workCtx) uploadTasks(ctx context.Context, vi *versionIndex) ([]workTask, error) {
	tpls, err := w.s.store.ListTemplates(ctx, w.p.Tenant.ID)
	if err != nil {
		return nil, err
	}
	// The metrics the month closes, by the record types their measures derive from.
	feeding := map[string][]domain.Metric{}
	seen := map[string]bool{}
	for _, pt := range expectedPoints(w.in, vi, w.month) {
		if seen[pt.metric.Key] {
			continue
		}
		seen[pt.metric.Key] = true
		types := map[string]bool{}
		for _, k := range pt.measures {
			if !vi.derived(k) {
				continue
			}
			rt := vi.v.Content.Measures[vi.measureIdx[k]].Derive.RecordType
			if !types[rt] {
				types[rt] = true
				feeding[rt] = append(feeding[rt], pt.metric)
			}
		}
	}
	lastDay := domain.Date{Time: w.ci.cal.End(w.month).AddDate(0, 0, -1)}
	var out []workTask
	for _, t := range tpls {
		if t.Profile != profileRecords {
			continue
		}
		body, err := decodeRecordTemplate(t.Body)
		if err != nil || len(feeding[body.RecordType]) == 0 {
			continue
		}
		snaps, err := w.s.store.ListSnapshots(ctx, w.p.Tenant.ID, body.RecordType)
		if err != nil {
			return nil, err
		}
		if slices.ContainsFunc(snaps, func(sn domain.Snapshot) bool { return sn.Source == body.Source && !sn.AsOf.Before(lastDay) }) {
			continue
		}
		var due closing.Due
		for _, m := range feeding[body.RecordType] {
			dp, _ := closing.DataPeriod(w.ci.cal, m, w.month)
			d := closing.DueOf(w.ci.cfg, w.ci.cal, m.Key, dp)
			if d.Source != closing.DueNone && (due.Source == closing.DueNone || d.Date.Before(due.Date)) {
				due = d
			}
		}
		detail := fmt.Sprintf("No upload as of %s or later. %s", lastDay, w.dueDetail(due))
		canImport := true
		out = append(out, workTask{
			WorkTask: WorkTask{
				Id:       fmt.Sprintf("upload:%s:%s", t.ID, w.month),
				Category: WorkTaskCategoryUpload, Action: WorkTaskActionImport, Overdue: w.overdue(due),
				Title:  fmt.Sprintf("Upload the %s file", t.Name),
				Detail: detail, DueDate: w.dueDate(due), Period: strp(w.month.String()),
				TemplateId: strp(t.ID), TemplateName: strp(t.Name), CanAct: &canImport,
			},
			due: due.Date,
		})
	}
	return out, nil
}

// explainedBy are the comment threads, resolved or not, that explain a result.
type explainedBy struct {
	metric map[string]bool // metric threads, by metric key
	cell   map[string]bool // data point threads, by metric, subject and period
}

func cellKey(metric, subject, per string) string { return metric + "\x00" + subject + "\x00" + per }

// explanationTasks are off-track results nothing explains. Company-level
// ones come from the exec summary standing; unit ones, when asked for, are
// off-track cells of org units with no comment thread on them.
func (w *workCtx) explanationTasks(ctx context.Context, e *explainer, unitCells bool) (company, unit []workTask, unwritten int, err error) {
	threads, err := w.s.store.ListCommentThreads(ctx, w.p.Tenant.ID, w.sc.ID)
	if err != nil {
		return nil, nil, 0, err
	}
	by := explainedBy{metric: map[string]bool{}, cell: map[string]bool{}}
	for _, t := range threads {
		if len(t.Comments) == 0 {
			continue
		}
		switch t.Target.Kind {
		case domain.CommentOnMetric:
			by.metric[t.Target.MetricKey] = true
		case domain.CommentOnDataPoint:
			by.cell[cellKey(t.Target.MetricKey, t.Target.SubjectID, t.Target.Period)] = true
		}
	}
	items, err := e.items(w.month)
	if err != nil {
		return nil, nil, 0, err
	}
	scale := e.base.scale
	minRank := 0
	for i, l := range scale {
		if i == 0 || l.Rank < minRank {
			minRank = l.Rank
		}
	}
	label := func(status string) string {
		for _, l := range scale {
			if l.Key == status {
				return l.Label
			}
		}
		return status
	}
	offTrack := func(status string) bool {
		for _, l := range scale {
			if l.Key == status {
				return l.Rank > minRank
			}
		}
		return false
	}
	for _, it := range items {
		if it.state == SummaryStateMissing {
			unwritten++
		}
		per := it.per.String()
		due := closing.DueOf(w.ci.cfg, w.ci.cal, it.m.Key, it.per)
		if !w.acc.canRead(it.root, []string{it.m.Key}, w.month) {
			continue
		}
		if it.state == SummaryStateMissing && !by.metric[it.m.Key] && !by.cell[cellKey(it.m.Key, it.root, per)] ||
			it.state == SummaryStateStale {
			owner := closing.OwnerOf(w.ci.cfg, w.ci.dir, it.m.Key, it.root)
			state := it.state
			title := fmt.Sprintf("Explain %s", it.m.Name)
			detail := it.facts.req.Reason
			if state == SummaryStateStale {
				title = fmt.Sprintf("Review the exec summary of %s", it.m.Name)
				detail = "The numbers changed since it was written"
				if len(it.reasons) > 0 {
					detail = it.reasons[0]
				}
			} else if detail == "" {
				detail = "Off track"
			}
			target := CommentTarget{Kind: CommentTargetKindMetric, MetricKey: strp(it.m.Key)}
			canWrite := w.admin
			t := WorkTask{
				Id:       fmt.Sprintf("explanation:%s:%s:%s", it.m.Key, it.root, per),
				Category: WorkTaskCategoryExplanation, Overdue: w.overdue(due),
				Title: title, Detail: strings.TrimRight(detail, ".") + ". " + w.dueDetail(due), Owner: w.ownerRef(owner), DueDate: w.dueDate(due), Period: strp(per),
				MetricKey: strp(it.m.Key), MetricName: strp(it.m.Name), SubjectId: strp(it.root), SubjectName: strp(e.names[it.root]),
				SummaryState: &state, ThreadTarget: &target, CanAct: &canWrite,
			}
			if st := it.facts.standing.Status; st != "" {
				t.Status = strp(st)
			}
			t.Action = WorkTaskActionOpenThread
			if canWrite {
				t.Action = WorkTaskActionWriteSummary
			}
			company = append(company, workTask{WorkTask: t, owner: owner, due: due.Date})
		}
		if !unitCells {
			continue
		}
		if last, ok := lastMonth(w.in.Cal, it.per); !ok || last != w.month {
			continue
		}
		ref, err := e.column(it.per)
		if err != nil {
			return nil, nil, 0, err
		}
		for _, r := range ref.rows {
			if r.MetricKey != it.m.Key || r.SubjectKind != engine.SubjectUnit || r.SubjectID == it.root || ref.col >= len(r.Cells) {
				continue
			}
			c := r.Cells[ref.col]
			if !offTrack(c.Status) || by.cell[cellKey(it.m.Key, r.SubjectID, per)] || !w.acc.canRead(r.SubjectID, []string{it.m.Key}, w.month) {
				continue
			}
			owner := closing.OwnerOf(w.ci.cfg, w.ci.dir, it.m.Key, r.SubjectID)
			target := CommentTarget{Kind: CommentTargetKindDataPoint, MetricKey: strp(it.m.Key), SubjectId: strp(r.SubjectID), Period: strp(per)}
			canComment := true
			unit = append(unit, workTask{
				WorkTask: WorkTask{
					Id:       fmt.Sprintf("explanation:%s:%s:%s", it.m.Key, r.SubjectID, per),
					Category: WorkTaskCategoryExplanation, Action: WorkTaskActionOpenThread, Overdue: w.overdue(due),
					Title:  fmt.Sprintf("Explain %s for %s", it.m.Name, r.SubjectName),
					Detail: fmt.Sprintf("%s with no comment thread. %s", label(c.Status), w.dueDetail(due)),
					Owner:  w.ownerRef(owner), DueDate: w.dueDate(due), Period: strp(per),
					MetricKey: strp(it.m.Key), MetricName: strp(it.m.Name), SubjectId: strp(r.SubjectID), SubjectName: strp(r.SubjectName),
					Status: strp(c.Status), ThreadTarget: &target, CanAct: &canComment,
				},
				owner: owner, due: due.Date,
			})
		}
	}
	return company, unit, unwritten, nil
}

// threadTasks are the unresolved comment threads assigned to a member that the
// caller may read, of any month.
func (w *workCtx) threadTasks(ctx context.Context) ([]workTask, error) {
	threads, err := w.s.store.ListCommentThreads(ctx, w.p.Tenant.ID, w.sc.ID)
	if err != nil {
		return nil, err
	}
	l := &commentLoad{s: w.s, in: w.in, sc: w.sc}
	var out []workTask
	for _, t := range threads {
		if t.Resolved || t.AssigneeID == "" || !l.reader(t.Target)(*w.p.Membership) {
			continue
		}
		label := "a comment thread"
		if tgt, err := l.resolve("", apiCommentTarget(t.Target)); err == nil {
			label = tgt.label
		}
		var due closing.Due
		if d, err := domain.ParseDate(t.DueDate); err == nil {
			due = closing.Due{Date: d, Source: closing.DueFromScorecard}
		}
		owner := w.ci.dir.Owner(t.AssigneeID)
		detail := w.dueDetail(due)
		if len(t.Comments) > 0 {
			detail = fmt.Sprintf("%q. %s", commentExcerpt(t.Comments[0].Text, 80), detail)
		}
		target := apiCommentTarget(t.Target)
		canAct := true
		wt := WorkTask{
			Id:       "thread:" + t.ID,
			Category: WorkTaskCategoryThread, Action: WorkTaskActionOpenThread, Overdue: w.overdue(due),
			Title:  "Follow up on the thread on " + label,
			Detail: detail, Owner: w.ownerRef(owner), DueDate: w.dueDate(due),
			ThreadId: strp(t.ID), ThreadTarget: &target, CanAct: &canAct,
		}
		if t.Target.Period != "" {
			wt.Period = strp(t.Target.Period)
		}
		if t.Target.MetricKey != "" {
			wt.MetricKey = strp(t.Target.MetricKey)
			if name, ok := l.metricName(t.Target.MetricKey); ok {
				wt.MetricName = strp(name)
			}
		}
		if t.Target.SubjectID != "" {
			wt.SubjectId = strp(t.Target.SubjectID)
			wt.SubjectName = strp(l.subjectName(t.Target.SubjectID))
		}
		out = append(out, workTask{WorkTask: wt, owner: owner, due: due.Date})
	}
	return out, nil
}

func apiCommentTarget(t domain.CommentTarget) CommentTarget {
	out := CommentTarget{Kind: CommentTargetKind(t.Kind)}
	if t.MetricKey != "" {
		out.MetricKey = strp(t.MetricKey)
	}
	if t.SubjectID != "" {
		out.SubjectId = strp(t.SubjectID)
	}
	if t.Period != "" {
		out.Period = strp(t.Period)
	}
	return out
}

// closeTasks are what an admin does once nothing else is open for the month:
// lock it, then publish the Report, or publish it again when its data was
// revised after it was published. Publishing waits for every required exec
// summary to be written. A month that has not begun has none.
func (w *workCtx) closeTasks(ctx context.Context, summariesWritten bool) ([]workTask, error) {
	if monthBefore(w.in.Cal.MonthOf(w.s.now()), w.month) {
		return nil, nil
	}
	canAct := true
	task := func(id string, a WorkTaskAction, title, detail string) workTask {
		return workTask{WorkTask: WorkTask{
			Id: "close:" + id + ":" + w.month.String(), Category: WorkTaskCategoryClose, Action: a,
			Title: title, Detail: detail, Period: strp(w.month.String()), CanAct: &canAct,
		}}
	}
	const ready = "All data and explanations are in."
	var out []workTask
	if _, locked := w.locks.Covering(w.month); !locked {
		out = append(out, task("lock", WorkTaskActionLockMonth, "Lock "+w.month.String(), ready+" Lock the month to stop edits."))
	}
	if !summariesWritten {
		// The publish gate wants the exec summary itself; a comment thread
		// does not satisfy it.
		return out, nil
	}
	rev, published, err := latestPublishedRevision(ctx, w.s.store, w.p.Tenant.ID, w.sc.ID, w.month.String())
	if err != nil {
		return nil, err
	}
	if !published {
		return append(out, task("publish", WorkTaskActionPublishReport, "Publish the Report for "+w.month.String(), ready)), nil
	}
	doc, err := w.s.publishedReportDocument(ctx, w.p, w.sc.ID, w.month, rev.Revision, false)
	if err != nil {
		return nil, err
	}
	if d, ok := doc.(GetReportDocument200JSONResponse); ok && d.DataRevised {
		out = append(out, task("republish", WorkTaskActionRepublishReport, "Publish the Report for "+w.month.String()+" again",
			fmt.Sprintf("The data changed after revision %d was published.", rev.Revision)))
	}
	return out, nil
}
