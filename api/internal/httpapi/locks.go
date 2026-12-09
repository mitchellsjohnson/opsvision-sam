package httpapi

import (
	"context"
	"log/slog"
	"strings"
	"unicode/utf8"

	"opsvision/internal/auth"
	"opsvision/internal/domain"
	"opsvision/internal/period"
	"opsvision/internal/periodlock"
	"opsvision/internal/store"
)

func apiPeriodLock(l domain.PeriodLock) PeriodLock {
	return PeriodLock{
		ScorecardId: l.ScorecardID,
		Period:      l.Period.String(),
		LockedBy:    l.LockedBy,
		LockedAt:    l.LockedAt,
		Reason:      l.Reason,
	}
}

func periodLockTarget(scorecardID string, month period.Period) string {
	return scorecardID + "/" + month.String()
}

func lockAdmin(p auth.Principal) error {
	if !auth.Can(p, auth.ActionTenantAdmin, auth.Resource{}, nil, period.Period{}) {
		return forbidden("admin role required to lock or unlock a month")
	}
	return nil
}

func (s *Server) ListPeriodLocks(ctx context.Context, req ListPeriodLocksRequestObject) (ListPeriodLocksResponseObject, error) {
	p, err := member(ctx)
	if err != nil {
		return nil, err
	}
	sc, err := s.scorecardOf(ctx, p.Tenant.ID, req.Sc)
	if err != nil {
		return nil, err
	}
	ls, err := s.store.ListPeriodLocks(ctx, p.Tenant.ID, sc.ID)
	if err != nil {
		return nil, err
	}
	out := PeriodLockList{Locks: make([]PeriodLock, len(ls))}
	for i, l := range ls {
		out.Locks[i] = apiPeriodLock(l)
	}
	return ListPeriodLocks200JSONResponse(out), nil
}

func (s *Server) LockPeriod(ctx context.Context, req LockPeriodRequestObject) (LockPeriodResponseObject, error) {
	p, err := member(ctx)
	if err != nil {
		return nil, err
	}
	sc, err := s.scorecardOf(ctx, p.Tenant.ID, req.Sc)
	if err != nil {
		return nil, err
	}
	if err := lockAdmin(p); err != nil {
		return nil, err
	}
	var pr problems
	month, _ := parseReportMonth(&pr, "period", req.Period)
	reason := ""
	if req.Body != nil {
		reason = strings.TrimSpace(derefString(req.Body.Reason))
	}
	if utf8.RuneCountInString(reason) > domain.MaxLockReasonRunes {
		pr.add("reason", "must be at most %d characters", domain.MaxLockReasonRunes)
	}
	if err := pr.err(); err != nil {
		return nil, err
	}

	stored, created, err := s.store.PutPeriodLock(ctx, p.Tenant.ID, domain.PeriodLock{
		ScorecardID: sc.ID,
		Period:      month,
		LockedBy:    p.UserID,
		LockedAt:    s.now(),
		Reason:      reason,
	})
	if err != nil {
		return nil, err
	}
	out := apiPeriodLock(stored)
	if created {
		if err := s.audit(ctx, p, p.Tenant.ID, "period.lock", "period_lock", periodLockTarget(sc.ID, month), nil, out); err != nil {
			return nil, err
		}
	}
	return LockPeriod200JSONResponse(out), nil
}

func (s *Server) UnlockPeriod(ctx context.Context, req UnlockPeriodRequestObject) (UnlockPeriodResponseObject, error) {
	p, err := member(ctx)
	if err != nil {
		return nil, err
	}
	sc, err := s.scorecardOf(ctx, p.Tenant.ID, req.Sc)
	if err != nil {
		return nil, err
	}
	if err := lockAdmin(p); err != nil {
		return nil, err
	}
	var pr problems
	month, _ := parseReportMonth(&pr, "period", req.Period)
	if err := pr.err(); err != nil {
		return nil, err
	}
	removed, ok, err := s.store.DeletePeriodLock(ctx, p.Tenant.ID, sc.ID, month)
	if err != nil {
		return nil, err
	}
	if ok {
		if err := s.audit(ctx, p, p.Tenant.ID, "period.unlock", "period_lock", periodLockTarget(sc.ID, month), apiPeriodLock(removed), nil); err != nil {
			return nil, err
		}
	}
	return UnlockPeriod204Response{}, nil
}

const (
	revisionDataBatch      = "data.batch"
	revisionImportApply    = "import.apply"
	revisionOverridePut    = "override.put"
	revisionOverrideDelete = "override.delete"
)

const maxRevisionKeys = 500

// auditLockedWrites records an admin's writes into locked months as one
// period.revise entry and records nothing for writes into open months. pts and
// ovs are what was committed; requested points serve where the write is all or
// nothing. A non-admin's write records nothing: RequireUnlocked already proved
// every month it touched was open at commit, and a lock that lands after the
// commit does not make it a revision. before is the lock set the caller
// checked; for an admin the locks are read again here because a month locked
// after that check still took the write.
func (s *Server) auditLockedWrites(ctx context.Context, p auth.Principal, scorecardID, via, importID string, before periodlock.Set, pts []domain.DataPoint, ovs []domain.Override) error {
	if p.Membership.Role != domain.RoleAdmin {
		return nil
	}
	current, err := periodlock.Load(ctx, s.store, p.Tenant.ID, scorecardID)
	if err != nil {
		return err
	}
	locks := before.Union(current)
	var written []period.Period
	keys := []string{}
	for _, dp := range pts {
		if _, ok := locks.Covering(dp.Period); ok {
			written, keys = append(written, dp.Period), append(keys, writeKey(dp))
		}
	}
	for _, o := range ovs {
		if _, ok := locks.Covering(o.Period); ok {
			written, keys = append(written, o.Period), append(keys, overrideTarget(o))
		}
	}
	months := locks.Months(written...)
	if len(months) == 0 {
		return nil
	}
	periods := make([]string, len(months))
	for i, m := range months {
		periods[i] = m.String()
	}
	after := struct {
		Via      string   `json:"via"`
		ImportID string   `json:"importId,omitempty"`
		Periods  []string `json:"periods"`
		Keys     []string `json:"keys"`
	}{via, importID, periods, keys[:min(len(keys), maxRevisionKeys)]}
	if err := s.audit(ctx, p, p.Tenant.ID, "period.revise", "scorecard", scorecardID, nil, after); err != nil {
		slog.Error("httpapi: period.revise audit failed after the revision was saved",
			"tenant", p.Tenant.ID, "scorecard", scorecardID, "actor", p.UserID, "via", via, "importId", importID,
			"months", periods, "keys", keys, "err", err)
		return err
	}
	return nil
}

// lockGuards make a non-admin's data writes fail at commit when a month they
// touch was locked after the handler checked.
func lockGuards(admin bool) []store.WriteGuard {
	if admin {
		return nil
	}
	return []store.WriteGuard{store.RequireUnlocked}
}

func points(ws []store.DataWrite) []domain.DataPoint {
	out := make([]domain.DataPoint, len(ws))
	for i, w := range ws {
		out[i] = w.Point
	}
	return out
}
