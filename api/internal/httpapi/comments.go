package httpapi

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"opsvision/internal/auth"
	"opsvision/internal/domain"
	"opsvision/internal/engine"
	"opsvision/internal/notify"
	"opsvision/internal/period"
	"opsvision/internal/periodlock"
	"opsvision/internal/store"
)

// Audit of comment threads. The audit entries name the thread and its
// state, never the comment text.
const (
	auditCommentThread  = "comment_thread"
	auditCommentCreate  = "create"
	auditCommentReply   = "reply"
	auditCommentAssign  = "assign"
	auditCommentResolve = "resolve"
)

// commentRetries is how often a reply or update retries after another writer
// changed the same thread first.
const commentRetries = 4

// commentNoticeTimeout bounds the delivery of the notices of one comment.
const commentNoticeTimeout = 20 * time.Second

// commentTarget is a thread's target resolved against the scorecard: what to
// call it, where it lives in the app, and who may read it.
type commentTarget struct {
	t     domain.CommentTarget
	label string
	path  string // in the app, with a query
	// canRead reports whether a member may read the target. It is the same
	// rule that lets the member read the data the thread is about.
	canRead func(domain.Membership) bool
}

// commentLoad is what resolving targets needs of a scorecard.
type commentLoad struct {
	s  *Server
	in *engine.Input
	sc domain.Scorecard
}

func (s *Server) commentLoad(ctx context.Context, p auth.Principal, scID string) (*commentLoad, error) {
	sc, err := s.store.GetScorecard(ctx, p.Tenant.ID, scID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, notFound("scorecard not found")
	}
	if err != nil {
		return nil, err
	}
	in, err := s.loadInput(ctx, *p.Tenant, scID, nil)
	if err != nil {
		return nil, err
	}
	return &commentLoad{s: s, in: in, sc: sc}, nil
}

// memberAccess answers read questions for m, who is not necessarily the caller.
func (l *commentLoad) memberAccess(m domain.Membership) *access {
	return newAccess(auth.Principal{UserID: m.UserID, Membership: &m}, l.in, periodlock.Set{})
}

// metricName is the name of key in the newest version that has it.
func (l *commentLoad) metricName(key string) (string, bool) {
	for i := len(l.in.Versions) - 1; i >= 0; i-- {
		for _, m := range l.in.Versions[i].Content.Metrics {
			if m.Key == key {
				return m.Name, true
			}
		}
	}
	return "", false
}

func (l *commentLoad) subjectName(id string) string {
	if u, ok := l.in.Tree.Unit(id); ok {
		return u.Name
	}
	for _, it := range l.in.Items {
		if it.ID == id {
			return it.Name
		}
	}
	return id
}

// metricReadable is whether m may read a metric's data anywhere: a viewer
// whose scope names metrics only reads those.
func metricReadable(m domain.Membership, key string) bool {
	if m.Role == domain.RoleAdmin || m.Role == domain.RoleContributor {
		return true
	}
	return len(m.Scope.MetricKeys) == 0 || slices.Contains(m.Scope.MetricKeys, key)
}

// reader returns the read rule of a stored target. It checks nothing about
// whether the target still exists in the methodology, so a thread whose
// metric was later removed stays reachable by whoever could read it.
func (l *commentLoad) reader(t domain.CommentTarget) func(domain.Membership) bool {
	switch t.Kind {
	case domain.CommentOnDataPoint:
		per, err := period.Parse(t.Period)
		month, ok := lastMonth(l.in.Cal, per)
		return func(m domain.Membership) bool {
			if m.Role == domain.RoleAdmin {
				return true
			}
			return err == nil && ok && l.memberAccess(m).canRead(t.SubjectID, []string{t.MetricKey}, month)
		}
	case domain.CommentOnMetric:
		return func(m domain.Membership) bool { return metricReadable(m, t.MetricKey) }
	}
	// A period and a report are scorecard-wide, readable by every member.
	return func(domain.Membership) bool { return true }
}

// resolve validates a requested target and returns it with its read rule.
// The caller must still pass the rule. Field paths in problems start with path.
func (l *commentLoad) resolve(path string, in CommentTarget) (commentTarget, error) {
	var pr problems
	t := domain.CommentTarget{Kind: domain.CommentTargetKind(in.Kind)}
	if in.MetricKey != nil {
		t.MetricKey = *in.MetricKey
	}
	if in.SubjectId != nil {
		t.SubjectID = *in.SubjectId
	}
	if in.Period != nil {
		t.Period = *in.Period
	}
	out := commentTarget{t: t}
	scID := url.PathEscape(l.sc.ID)

	var per period.Period
	needs := func(field string, present bool) {
		if !present {
			pr.add(path+field, "is required for a %s thread", strings.ReplaceAll(string(t.Kind), "_", " "))
		}
	}
	forbids := func(field string, present bool) {
		if present {
			pr.add(path+field, "is not used by a %s thread", strings.ReplaceAll(string(t.Kind), "_", " "))
		}
	}
	parse := func(month bool) {
		var err error
		per, err = period.Parse(t.Period)
		switch {
		case err != nil:
			pr.add(path+"period", "must be a period such as 2026-M10")
		case month && per.Grain != period.Month:
			pr.add(path+"period", "must be a month such as 2026-M10")
		}
	}

	switch t.Kind {
	case domain.CommentOnDataPoint:
		needs("metricKey", t.MetricKey != "")
		needs("subjectId", t.SubjectID != "")
		needs("period", t.Period != "")
		if pr.err() == nil {
			parse(false)
		}
		if pr.err() == nil {
			v, ok := engine.VersionFor(l.in.Versions, per, l.in.Cal)
			mi := -1
			if ok {
				mi = slices.IndexFunc(v.Content.Metrics, func(m domain.Metric) bool { return m.Key == t.MetricKey })
			}
			switch {
			case mi < 0:
				pr.add(path+"metricKey", "metric %q is not in the methodology in force for %s", t.MetricKey, per)
			default:
				if g, ok := v.Content.Metrics[mi].Frequency.Grain(); ok && g != per.Grain {
					pr.add(path+"period", "%s is reported for whole %s periods", t.MetricKey, grainName(g))
				}
			}
			if _, known := newAccess(auth.Principal{}, l.in, periodlock.Set{}).unitOf(t.SubjectID); !known {
				pr.add(path+"subjectId", "unknown org unit or item %q", t.SubjectID)
			}
		}
		name, _ := l.metricName(t.MetricKey)
		out.label = fmt.Sprintf("%s for %s, %s", name, l.subjectName(t.SubjectID), t.Period)
		out.path = fmt.Sprintf("/scorecards/%s/table?period=%s&focus=%s", scID, url.QueryEscape(t.Period), url.QueryEscape(t.MetricKey))
	case domain.CommentOnMetric:
		needs("metricKey", t.MetricKey != "")
		forbids("subjectId", t.SubjectID != "")
		forbids("period", t.Period != "")
		if pr.err() == nil {
			name, ok := l.metricName(t.MetricKey)
			if !ok {
				pr.add(path+"metricKey", "metric %q is not in this scorecard's methodology", t.MetricKey)
			}
			out.label = name
		}
		out.path = fmt.Sprintf("/scorecards/%s/overview?focus=%s", scID, url.QueryEscape(t.MetricKey))
	case domain.CommentOnPeriod, domain.CommentOnReport:
		forbids("metricKey", t.MetricKey != "")
		forbids("subjectId", t.SubjectID != "")
		needs("period", t.Period != "")
		if pr.err() == nil {
			parse(t.Kind == domain.CommentOnReport)
		}
		if t.Kind == domain.CommentOnPeriod {
			out.label = "period " + t.Period
			out.path = fmt.Sprintf("/scorecards/%s/close?period=%s", scID, url.QueryEscape(t.Period))
		} else {
			out.label = "the report for " + t.Period
			out.path = fmt.Sprintf("/scorecards/%s/report?period=%s", scID, url.QueryEscape(t.Period))
		}
	default:
		pr.add(path+"kind", "must be one of data_point, metric, period, report")
	}
	if err := pr.err(); err != nil {
		return commentTarget{}, err
	}
	out.canRead = l.reader(t)
	return out, nil
}

// validCommentText checks a comment's text, which is plain text: no markup is
// ever interpreted, and control characters other than line breaks and tabs
// are refused.
func validCommentText(pr *problems, path, text string) {
	trimmed := strings.TrimSpace(text)
	switch {
	case trimmed == "":
		pr.add(path, "must not be empty")
	case !utf8.ValidString(text):
		pr.add(path, "must be valid UTF-8")
	case utf8.RuneCountInString(text) > domain.MaxCommentRunes:
		pr.add(path, "must be at most %d characters", domain.MaxCommentRunes)
	case strings.IndexFunc(text, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\t' && r != '\r' }) >= 0:
		pr.add(path, "must not contain control characters")
	}
}

// commentMembers are a tenant's active members by user ID.
type commentMembers map[string]domain.Membership

func (s *Server) commentMembers(ctx context.Context, tenantID string) (commentMembers, error) {
	ms, err := s.store.ListMemberships(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	out := make(commentMembers, len(ms))
	for _, m := range ms {
		if !m.Pending() {
			out[m.UserID] = m
		}
	}
	return out, nil
}

const formerMember = "Former member"

func (ms commentMembers) name(id string) string {
	m, ok := ms[id]
	switch {
	case !ok:
		return formerMember
	case m.Name != "":
		return m.Name
	}
	return m.Email
}

func (ms commentMembers) member(id string) CommentMember {
	return CommentMember{UserId: id, Name: ms.name(id)}
}

// mentionable lists the members who may read the target, by name.
func (ms commentMembers) mentionable(t commentTarget) []CommentMember {
	out := []CommentMember{}
	for id, m := range ms {
		if t.canRead(m) {
			out = append(out, ms.member(id))
		}
	}
	slices.SortFunc(out, func(a, b CommentMember) int {
		if c := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); c != 0 {
			return c
		}
		return strings.Compare(a.UserId, b.UserId)
	})
	return out
}

// checkMembers validates the user IDs that a comment mentions or a thread is
// assigned to: each must be an active member of the tenant who can read the
// target. The error names the path of the first failure of each.
func (ms commentMembers) check(pr *problems, path string, t commentTarget, id string) {
	m, ok := ms[id]
	if !ok {
		pr.add(path, "is not a member of this organization")
		return
	}
	if !t.canRead(m) {
		pr.add(path, "cannot read what this thread is about")
	}
}

// cleanMentions validates and de-duplicates mentioned user IDs.
func (ms commentMembers) cleanMentions(pr *problems, t commentTarget, in *[]UserId) []string {
	out := []string{}
	if in == nil {
		return out
	}
	if len(*in) > domain.MaxCommentMentions {
		pr.add("mentions", "at most %d members can be mentioned in one comment", domain.MaxCommentMentions)
		return out
	}
	for i, id := range *in {
		if slices.Contains(out, id) {
			continue
		}
		before := len(pr.list)
		ms.check(pr, fmt.Sprintf("mentions[%d]", i), t, id)
		if len(pr.list) == before {
			out = append(out, id)
		}
	}
	return out
}

// parseDue parses an optional due date.
func parseDue(d *Date) string {
	if d == nil || d.IsZero() {
		return ""
	}
	return d.Format(domain.CommentDueDateLayout)
}

func apiThread(t domain.CommentThread, ms commentMembers) CommentThread {
	out := CommentThread{
		Id: t.ID, ScorecardId: t.ScorecardID,
		Target:    CommentTarget{Kind: CommentTargetKind(t.Target.Kind)},
		Comments:  make([]Comment, 0, len(t.Comments)),
		Resolved:  t.Resolved,
		CreatedBy: t.CreatedBy, CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt, Revision: t.Revision,
	}
	if t.Target.MetricKey != "" {
		k := t.Target.MetricKey
		out.Target.MetricKey = &k
	}
	if t.Target.SubjectID != "" {
		k := t.Target.SubjectID
		out.Target.SubjectId = &k
	}
	if t.Target.Period != "" {
		k := t.Target.Period
		out.Target.Period = &k
	}
	for _, c := range t.Comments {
		ac := Comment{Id: c.ID, AuthorId: c.AuthorID, AuthorName: c.AuthorName, Text: c.Text, CreatedAt: c.CreatedAt, Mentions: []CommentMember{}}
		for _, id := range c.Mentions {
			ac.Mentions = append(ac.Mentions, ms.member(id))
		}
		out.Comments = append(out.Comments, ac)
	}
	if t.AssigneeID != "" {
		a := ms.member(t.AssigneeID)
		out.Assignee = &a
		if d, err := domain.ParseDate(t.DueDate); err == nil {
			out.DueDate = &Date{Time: d.Time}
		}
	}
	if t.Resolved {
		r := ms.member(t.ResolvedBy)
		out.ResolvedBy, out.ResolvedAt = &r, t.ResolvedAt
	}
	return out
}

// auditThread is what the audit log records of a thread: its state, not its text.
type auditThread struct {
	ID         string               `json:"id"`
	Target     domain.CommentTarget `json:"target"`
	Comments   int                  `json:"comments"`
	AssigneeID string               `json:"assigneeId,omitempty"`
	DueDate    string               `json:"dueDate,omitempty"`
	Resolved   bool                 `json:"resolved"`
}

func auditOfThread(t domain.CommentThread) auditThread {
	return auditThread{ID: t.ID, Target: t.Target, Comments: len(t.Comments), AssigneeID: t.AssigneeID, DueDate: t.DueDate, Resolved: t.Resolved}
}

// commentWriter returns the caller when it is a person in the web app. A
// comment can email people, so an access token or an agent cannot write one.
func commentWriter(ctx context.Context) (auth.Principal, error) {
	p, err := member(ctx)
	if err != nil {
		return p, err
	}
	if err := inWebApp(p, "comments can only be written in the web app"); err != nil {
		return p, err
	}
	return p, nil
}

const msgCannotRead = "you cannot read what this thread is about"

// ListCommentThreads lists the threads of one target the caller can read.
func (s *Server) ListCommentThreads(ctx context.Context, req ListCommentThreadsRequestObject) (ListCommentThreadsResponseObject, error) {
	p, err := member(ctx)
	if err != nil {
		return nil, err
	}
	l, err := s.commentLoad(ctx, p, req.Sc)
	if err != nil {
		return nil, err
	}
	tgt, err := l.resolve("", CommentTarget{Kind: req.Params.Kind, MetricKey: req.Params.MetricKey, SubjectId: req.Params.SubjectId, Period: req.Params.Period})
	if err != nil {
		return nil, err
	}
	if !tgt.canRead(*p.Membership) {
		return nil, forbidden(msgCannotRead)
	}
	all, err := s.store.ListCommentThreads(ctx, p.Tenant.ID, req.Sc)
	if err != nil {
		return nil, err
	}
	ms, err := s.commentMembers(ctx, p.Tenant.ID)
	if err != nil {
		return nil, err
	}
	out := CommentThreadList{Threads: []CommentThread{}, Mentionable: ms.mentionable(tgt)}
	for _, t := range all {
		if t.Target == tgt.t {
			out.Threads = append(out.Threads, apiThread(t, ms))
		}
	}
	return ListCommentThreads200JSONResponse(out), nil
}

// CreateCommentThread starts a thread.
func (s *Server) CreateCommentThread(ctx context.Context, req CreateCommentThreadRequestObject) (CreateCommentThreadResponseObject, error) {
	p, err := commentWriter(ctx)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, badRequest("request body is required")
	}
	b := req.Body
	l, err := s.commentLoad(ctx, p, req.Sc)
	if err != nil {
		return nil, err
	}
	tgt, err := l.resolve("target.", b.Target)
	if err != nil {
		return nil, err
	}
	if !tgt.canRead(*p.Membership) {
		return nil, forbidden(msgCannotRead)
	}
	ms, err := s.commentMembers(ctx, p.Tenant.ID)
	if err != nil {
		return nil, err
	}
	var pr problems
	validCommentText(&pr, "text", b.Text)
	mentions := ms.cleanMentions(&pr, tgt, b.Mentions)
	var assignee, due string
	if b.Assign != nil {
		assignee, due = b.Assign.AssigneeId, parseDue(b.Assign.DueDate)
		ms.check(&pr, "assign.assigneeId", tgt, assignee)
	}
	if err := pr.err(); err != nil {
		return nil, err
	}

	now := s.now()
	t := domain.CommentThread{
		ID: s.newID(), ScorecardID: req.Sc, Target: tgt.t,
		Comments:   []domain.Comment{s.newComment(p, b.Text, mentions, now)},
		AssigneeID: assignee, DueDate: due,
		CreatedBy: p.UserID, CreatedAt: now, UpdatedAt: now,
	}
	stored, err := s.store.PutCommentThread(ctx, p.Tenant.ID, t, 0)
	if err != nil {
		return nil, err
	}
	if err := s.audit(ctx, p, p.Tenant.ID, auditCommentCreate, auditCommentThread, stored.ID, nil, auditOfThread(stored)); err != nil {
		return nil, err
	}
	s.notifyComment(ctx, p, l, tgt, stored, ms, mentions, assignee)
	return CreateCommentThread201JSONResponse(apiThread(stored, ms)), nil
}

// actorName is how the comments call the caller.
func actorName(p auth.Principal) string {
	name := p.Membership.Name
	if name == "" {
		name = p.Name
	}
	if name == "" {
		name = p.Email
	}
	return name
}

func (s *Server) newComment(p auth.Principal, text string, mentions []string, now time.Time) domain.Comment {
	return domain.Comment{ID: s.newID(), AuthorID: p.UserID, AuthorName: actorName(p), Text: text, Mentions: mentions, CreatedAt: now}
}

// loadCommentThread reads a thread and the read rule of its target, and refuses a
// caller who cannot read the target. A thread that does not exist, or that is
// on another scorecard, is a 404.
func (s *Server) loadCommentThread(ctx context.Context, p auth.Principal, l *commentLoad, id string) (domain.CommentThread, commentTarget, error) {
	t, err := s.store.GetCommentThread(ctx, p.Tenant.ID, l.sc.ID, id)
	if errors.Is(err, store.ErrNotFound) {
		return t, commentTarget{}, notFound("comment thread not found")
	}
	if err != nil {
		return t, commentTarget{}, err
	}
	tgt := commentTarget{t: t.Target, canRead: l.reader(t.Target)}
	if !tgt.canRead(*p.Membership) {
		// The same answer as a missing thread: a thread the caller cannot
		// read is not confirmed to exist.
		return t, tgt, notFound("comment thread not found")
	}
	return t, tgt, nil
}

// AddComment replies in a thread.
func (s *Server) AddComment(ctx context.Context, req AddCommentRequestObject) (AddCommentResponseObject, error) {
	p, err := commentWriter(ctx)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, badRequest("request body is required")
	}
	b := req.Body
	l, err := s.commentLoad(ctx, p, req.Sc)
	if err != nil {
		return nil, err
	}
	ms, err := s.commentMembers(ctx, p.Tenant.ID)
	if err != nil {
		return nil, err
	}
	for attempt := 0; ; attempt++ {
		t, tgt, err := s.loadCommentThread(ctx, p, l, req.Id)
		if err != nil {
			return nil, err
		}
		var pr problems
		validCommentText(&pr, "text", b.Text)
		mentions := ms.cleanMentions(&pr, tgt, b.Mentions)
		if len(t.Comments) >= domain.MaxThreadComments {
			pr.add("text", "this thread already has %d comments; start a new thread", domain.MaxThreadComments)
		}
		if err := pr.err(); err != nil {
			return nil, err
		}
		before := auditOfThread(t)
		now := s.now()
		t.Comments = append(t.Comments, s.newComment(p, b.Text, mentions, now))
		t.UpdatedAt = now
		if t.Resolved {
			t.Resolved, t.ResolvedBy, t.ResolvedAt = false, "", nil
		}
		stored, err := s.store.PutCommentThread(ctx, p.Tenant.ID, t, t.Revision)
		if errors.Is(err, store.ErrConflict) && attempt < commentRetries {
			continue
		}
		if errors.Is(err, store.ErrConflict) {
			return nil, conflict("Someone else changed this thread while you were writing. Try again.")
		}
		if err != nil {
			return nil, err
		}
		if err := s.audit(ctx, p, p.Tenant.ID, auditCommentReply, auditCommentThread, stored.ID, before, auditOfThread(stored)); err != nil {
			return nil, err
		}
		s.notifyComment(ctx, p, l, tgt, stored, ms, mentions, "")
		return AddComment201JSONResponse(apiThread(stored, ms)), nil
	}
}

// UpdateCommentThread assigns, unassigns, resolves or reopens a thread.
func (s *Server) UpdateCommentThread(ctx context.Context, req UpdateCommentThreadRequestObject) (UpdateCommentThreadResponseObject, error) {
	p, err := commentWriter(ctx)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, badRequest("request body is required")
	}
	b := req.Body
	unassign := b.Unassign != nil && *b.Unassign
	if b.Assign == nil && !unassign && b.Resolved == nil {
		return nil, badRequest("request validation failed", detail{Path: "", Message: "send assign, unassign or resolved"})
	}
	if b.Assign != nil && unassign {
		return nil, badRequest("request validation failed", detail{Path: "unassign", Message: "cannot be combined with assign"})
	}
	l, err := s.commentLoad(ctx, p, req.Sc)
	if err != nil {
		return nil, err
	}
	ms, err := s.commentMembers(ctx, p.Tenant.ID)
	if err != nil {
		return nil, err
	}
	for attempt := 0; ; attempt++ {
		t, tgt, err := s.loadCommentThread(ctx, p, l, req.Id)
		if err != nil {
			return nil, err
		}
		var pr problems
		var assignee, due string
		if b.Assign != nil {
			assignee, due = b.Assign.AssigneeId, parseDue(b.Assign.DueDate)
			ms.check(&pr, "assign.assigneeId", tgt, assignee)
		}
		if err := pr.err(); err != nil {
			return nil, err
		}
		before := auditOfThread(t)
		action := auditCommentAssign
		now := s.now()
		newAssignee := ""
		switch {
		case b.Assign != nil:
			if assignee != t.AssigneeID {
				newAssignee = assignee
			}
			t.AssigneeID, t.DueDate = assignee, due
		case unassign:
			t.AssigneeID, t.DueDate = "", ""
		}
		if b.Resolved != nil {
			if b.Assign == nil && !unassign {
				action = auditCommentResolve
			}
			switch {
			case *b.Resolved && !t.Resolved:
				t.Resolved, t.ResolvedBy = true, p.UserID
				t.ResolvedAt = &now
			case !*b.Resolved:
				t.Resolved, t.ResolvedBy, t.ResolvedAt = false, "", nil
			}
		}
		t.UpdatedAt = now
		stored, err := s.store.PutCommentThread(ctx, p.Tenant.ID, t, t.Revision)
		if errors.Is(err, store.ErrConflict) && attempt < commentRetries {
			continue
		}
		if errors.Is(err, store.ErrConflict) {
			return nil, conflict("Someone else changed this thread while you were editing. Try again.")
		}
		if err != nil {
			return nil, err
		}
		if err := s.audit(ctx, p, p.Tenant.ID, action, auditCommentThread, stored.ID, before, auditOfThread(stored)); err != nil {
			return nil, err
		}
		if newAssignee != "" {
			s.notifyComment(ctx, p, l, tgt, stored, ms, nil, newAssignee)
		}
		return UpdateCommentThread200JSONResponse(apiThread(stored, ms)), nil
	}
}

// ---- notices -------------------------------------------------------------------

const slackExcerptRunes = 300

func commentExcerpt(text string, n int) string {
	text = strings.Join(strings.Fields(text), " ")
	if utf8.RuneCountInString(text) <= n {
		return text
	}
	return string([]rune(text)[:n]) + "…"
}

// notifyComment tells the members a comment mentions, and the member a
// thread was just assigned to, by email, and posts once to the tenant's Slack
// webhook when it has one. It never fails the write: a delivery that fails is
// logged as a warning, without the webhook URL or the comment text.
func (s *Server) notifyComment(ctx context.Context, p auth.Principal, l *commentLoad, tgt commentTarget, t domain.CommentThread, ms commentMembers, mentions []string, assignee string) {
	type notice struct {
		m      domain.Membership
		reason string
	}
	var ns []notice
	seen := map[string]bool{p.UserID: true} // nobody is told of their own comment
	for _, id := range mentions {
		if m, ok := ms[id]; ok && !seen[id] {
			seen[id] = true
			ns = append(ns, notice{m, "mentioned you"})
		}
	}
	if m, ok := ms[assignee]; ok && assignee != "" && !seen[assignee] {
		seen[assignee] = true
		reason := "assigned a thread to you"
		if t.DueDate != "" {
			reason += ", due " + t.DueDate
		}
		ns = append(ns, notice{m, reason})
	}
	if len(ns) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), commentNoticeTimeout)
	defer cancel()

	// A new comment is what its mentions are about; an assignment alone is
	// about the thread, which its first comment opened.
	author, text := actorName(p), t.Comments[0].Text
	if len(mentions) > 0 {
		author, text = t.Comments[len(t.Comments)-1].AuthorName, t.Comments[len(t.Comments)-1].Text
	}
	link := ""
	if s.appOrigin != "" {
		link = s.appOrigin + tgt.path
	}

	if s.email != nil {
		for _, n := range ns {
			if n.m.Email == "" {
				continue
			}
			var b strings.Builder
			if n.m.Name != "" {
				fmt.Fprintf(&b, "Hello %s,\n\n", n.m.Name)
			} else {
				b.WriteString("Hello,\n\n")
			}
			fmt.Fprintf(&b, "%s %s on %s in %s (%s):\n\n%s\n", author, n.reason, tgt.label, l.sc.Name, p.Tenant.Name, text)
			if link != "" {
				fmt.Fprintf(&b, "\nOpen the thread: %s\n", link)
			}
			fmt.Fprintf(&b, "\nYou get this because you are a member of %s on OpsVision.\n", p.Tenant.Name)
			msg := notify.EmailMessage{
				To:      []string{n.m.Email},
				Subject: fmt.Sprintf("[%s] %s %s on %s", p.Tenant.Name, author, n.reason, tgt.label),
				Body:    b.String(),
			}
			if err := s.email.Send(ctx, msg); err != nil {
				slog.Warn("httpapi: a comment email could not be sent", "tenant", p.Tenant.ID, "thread", t.ID, "err", err)
			}
		}
	}

	if s.slack == nil || s.sealer == nil {
		return
	}
	w, err := s.store.GetSlackWebhook(ctx, p.Tenant.ID)
	if errors.Is(err, store.ErrNotFound) {
		return
	}
	if err != nil {
		slog.Warn("httpapi: the Slack webhook could not be read for a comment", "tenant", p.Tenant.ID, "thread", t.ID, "err", err)
		return
	}
	hook, err := s.openWebhook(ctx, p.Tenant.ID, w)
	if err != nil {
		slog.Warn("httpapi: a saved Slack webhook cannot be opened; comment notices go by email only", "tenant", p.Tenant.ID)
		return
	}
	names := make([]string, 0, len(ns))
	for _, n := range ns {
		names = append(names, "*"+notify.EscapeSlack(ms.name(n.m.UserID))+"*")
	}
	var b strings.Builder
	fmt.Fprintf(&b, "*%s* — %s wrote to %s on %s in %s:\n> %s",
		notify.EscapeSlack(p.Tenant.Name), notify.EscapeSlack(author), strings.Join(names, ", "),
		notify.EscapeSlack(tgt.label), notify.EscapeSlack(l.sc.Name), notify.EscapeSlack(commentExcerpt(text, slackExcerptRunes)))
	if link != "" {
		fmt.Fprintf(&b, "\n<%s|Open the thread>", link)
	}
	if err := s.slack.Post(ctx, hook, b.String()); err != nil {
		slog.Warn("httpapi: a comment could not be posted to Slack", "tenant", p.Tenant.ID, "thread", t.ID, "err", err)
	}
}
