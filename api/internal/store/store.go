// Package store defines the persistence interfaces the OpsVision API depends
// on. Implementations (in-memory, DynamoDB) must satisfy the shared contract
// suite in package storetest.
//
// Every tenant-scoped method takes the tenant ID immediately after the
// context, and an implementation must never return or modify another
// tenant's data.
package store

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"opsvision/internal/domain"
	"opsvision/internal/period"
)

// Sentinel errors. Implementations return them (possibly wrapped) so callers
// can test with errors.Is.
var (
	// ErrNotFound means the requested item does not exist (in that tenant).
	ErrNotFound = errors.New("not found")
	// ErrConflict means a uniqueness or optimistic-concurrency check failed.
	ErrConflict = errors.New("conflict")
	// ErrPeriodLocked means a write into a locked month was refused.
	ErrPeriodLocked = errors.New("period locked")
)

// PendingUserPrefix is domain.PendingUserPrefix.
const PendingUserPrefix = domain.PendingUserPrefix

// ValidUserID reports whether s can be a user ID: non-empty and free of '#',
// which the table store uses to separate the parts of a key. A user ID with a
// '#' would put that user's keys inside another user's key range.
func ValidUserID(s string) bool { return s != "" && !strings.Contains(s, "#") }

// UserIDRule describes ValidUserID to a caller whose user ID fails it.
const UserIDRule = "must be non-empty and must not contain '#'"

// ExpectedRevision values for DataWrite.
const (
	// MustNotExist requires that no data point exists yet.
	MustNotExist = 0
	// Unconditional writes regardless of the current revision (imports).
	Unconditional = -1
)

// TenantStore manages tenants and their memberships.
type TenantStore interface {
	// CreateTenant stores a new tenant. A duplicate ID, or a duplicate
	// non-empty Auth0OrgID, returns ErrConflict.
	CreateTenant(ctx context.Context, t domain.Tenant) error
	GetTenant(ctx context.Context, id string) (domain.Tenant, error)
	TenantByAuth0Org(ctx context.Context, orgID string) (domain.Tenant, error)
	// ListTenants returns all tenants sorted by Name then ID.
	ListTenants(ctx context.Context) ([]domain.Tenant, error)

	// PutMembership upserts a membership by UserID.
	PutMembership(ctx context.Context, tenantID string, m domain.Membership) error
	GetMembership(ctx context.Context, tenantID, userID string) (domain.Membership, error)
	// DeleteMembership also deletes the user's access tokens in the tenant,
	// so adding the user back does not revive them. It returns ErrNotFound
	// if the membership is absent.
	DeleteMembership(ctx context.Context, tenantID, userID string) error
	// ListMemberships returns memberships sorted by UserID.
	ListMemberships(ctx context.Context, tenantID string) ([]domain.Membership, error)
	// TenantsForUser returns the sorted IDs of tenants the user belongs to.
	TenantsForUser(ctx context.Context, userID string) ([]string, error)
}

// OrgStore manages the org model: levels, units, moves, item kinds, items.
// All Put methods upsert by ID (moves by UnitID + EffectiveMonth); all List
// methods return a non-nil slice.
type OrgStore interface {
	// PutLevels replaces the full set of levels.
	PutLevels(ctx context.Context, tenantID string, ls []domain.Level) error
	// ListLevels returns levels sorted by Depth, then ID.
	ListLevels(ctx context.Context, tenantID string) ([]domain.Level, error)

	PutOrgUnit(ctx context.Context, tenantID string, u domain.OrgUnit) error
	// ListOrgUnits returns units sorted by ID.
	ListOrgUnits(ctx context.Context, tenantID string) ([]domain.OrgUnit, error)

	PutOrgMove(ctx context.Context, tenantID string, m domain.OrgMove) error
	// ListOrgMoves returns moves sorted by UnitID then EffectiveMonth.
	ListOrgMoves(ctx context.Context, tenantID string) ([]domain.OrgMove, error)

	PutItemKind(ctx context.Context, tenantID string, k domain.ItemKind) error
	// ListItemKinds returns kinds sorted by ID.
	ListItemKinds(ctx context.Context, tenantID string) ([]domain.ItemKind, error)

	PutTrackedItem(ctx context.Context, tenantID string, it domain.TrackedItem) error
	// ListTrackedItems returns items sorted by ID.
	ListTrackedItems(ctx context.Context, tenantID string) ([]domain.TrackedItem, error)
}

// MethodologyStore manages scorecards and their revisioned versions.
type MethodologyStore interface {
	PutScorecard(ctx context.Context, tenantID string, s domain.Scorecard) error
	GetScorecard(ctx context.Context, tenantID, id string) (domain.Scorecard, error)
	// ListScorecards returns scorecards sorted by ID.
	ListScorecards(ctx context.Context, tenantID string) ([]domain.Scorecard, error)

	// PutVersion saves a version with optimistic concurrency. With
	// expectedRevision 0 the version must not exist and is stored with
	// Revision 1. Otherwise expectedRevision must equal the stored Revision,
	// and the stored Revision becomes expectedRevision+1. A mismatch, or an
	// existing version on create, returns ErrConflict. The Revision field of v
	// is ignored. A non-create write to a missing version returns ErrConflict.
	PutVersion(ctx context.Context, tenantID string, v domain.MethodologyVersion, expectedRevision int) error
	GetVersion(ctx context.Context, tenantID, scorecardID, versionID string) (domain.MethodologyVersion, error)
	// ListVersions returns versions sorted by EffectiveFrom then ID.
	ListVersions(ctx context.Context, tenantID, scorecardID string) ([]domain.MethodologyVersion, error)
}

// DataWrite is one data point write with its concurrency expectation.
type DataWrite struct {
	Point domain.DataPoint
	// ExpectedRevision: 0 (MustNotExist) = the point must not exist;
	// -1 (Unconditional) = write regardless; n>0 = must equal the current
	// Revision.
	ExpectedRevision int
	// Delete removes the current point instead of writing Point's value. Only
	// Point's identity (MeasureKey, SubjectID, Period) and its EnteredBy and
	// EnteredAt are used. The revision check is the same as for a write: a
	// stale ExpectedRevision conflicts and Unconditional deletes regardless.
	// The history gains a tombstone revision (Deleted true, Source records,
	// no value), and the point disappears from ListData. Deleting a point
	// that does not exist is a no-op, unless its ExpectedRevision is a
	// positive revision, which conflicts like any write against a missing
	// point.
	Delete bool
}

// DataConflict describes one rejected write. Current is the stored point, or
// nil when none exists (an expected revision n>0 against a missing point).
type DataConflict struct {
	Write   DataWrite
	Current *domain.DataPoint
}

// ConflictError is returned by PutDataPoints when one or more writes fail
// their revision check. It matches ErrConflict under errors.Is.
type ConflictError struct {
	Conflicts []DataConflict
}

// Error implements error.
func (e *ConflictError) Error() string {
	return fmt.Sprintf("conflict: %d data point(s) changed", len(e.Conflicts))
}

// Is makes errors.Is(err, ErrConflict) true.
func (e *ConflictError) Is(target error) bool { return target == ErrConflict }

// PeriodLockedError is a write refused because months it touches are locked.
// It matches ErrPeriodLocked under errors.Is.
type PeriodLockedError struct {
	Months []period.Period // sorted, distinct, at least one
}

func (e *PeriodLockedError) Error() string {
	ms := make([]string, len(e.Months))
	for i, m := range e.Months {
		ms[i] = m.String()
	}
	return "period locked: " + strings.Join(ms, ", ")
}

func (e *PeriodLockedError) Is(target error) bool { return target == ErrPeriodLocked }

// WriteGuard is a condition PutDataPoints checks atomically with its writes.
type WriteGuard int

const (
	// RequireUnlocked refuses the writes with a *PeriodLockedError when the
	// LastMonth of any write's period is locked in the scorecard. A store
	// that commits a batch in several transactions checks each transaction's
	// months as it commits, so a month locked part-way leaves the earlier
	// transactions saved.
	RequireUnlocked WriteGuard = iota + 1
)

// DataStore manages data points, their revision history, and overrides.
type DataStore interface {
	// PutDataPoints saves points with per-point revision checks. The saved
	// Revision is current+1 (1 if new); EnteredAt etc. are stored as given.
	// If any write conflicts, nothing is saved (in memstore) and a
	// *ConflictError is returned. Returns the saved points in input order.
	// A deleted point is returned as its tombstone (Deleted true); a no-op
	// delete is returned with Deleted true and Revision 0. A point written
	// after a delete continues the revision numbering past the tombstone and
	// behaves as new (it satisfies MustNotExist). Each guard must hold when
	// the writes commit.
	PutDataPoints(ctx context.Context, tenantID, scorecardID string, pts []DataWrite, guards ...WriteGuard) ([]domain.DataPoint, error)
	// ListData returns current points and overrides whose Period.FY is in
	// fiscalYears. Deleted points are not listed. Both slices are non-nil.
	ListData(ctx context.Context, tenantID, scorecardID string, fiscalYears []int) ([]domain.DataPoint, []domain.Override, error)
	// LatestDataMonth returns the newest month-grain period, no later than
	// the month notAfter, with a current (not deleted) data point, searching
	// notAfter's fiscal year and the one before it. The bool is false when
	// there is none or notAfter is not a month.
	LatestDataMonth(ctx context.Context, tenantID, scorecardID string, notAfter period.Period) (period.Period, bool, error)
	// History returns every revision (including the current one) of a point,
	// newest first. A deleted point's history ends with its tombstone.
	History(ctx context.Context, tenantID, scorecardID, measureKey, subjectID string, p period.Period) ([]domain.DataPoint, error)
	// PutOverride upserts by (MetricKey, SubjectID, Period).
	PutOverride(ctx context.Context, tenantID, scorecardID string, o domain.Override) error
	// DeleteOverride returns ErrNotFound if the override is absent.
	DeleteOverride(ctx context.Context, tenantID, scorecardID, metricKey, subjectID string, p period.Period) error
}

// AuditStore holds the append-only audit log.
type AuditStore interface {
	AppendAudit(ctx context.Context, tenantID string, e domain.AuditEntry) error
	// ListAudit returns entries with from <= At < to sorted by At then ID.
	ListAudit(ctx context.Context, tenantID string, from, to time.Time) ([]domain.AuditEntry, error)
}

// Import is the record of one bulk data import.
type Import struct {
	ID         string          `json:"id"`
	Status     string          `json:"status"`
	ObjectKey  string          `json:"objectKey"`
	Profile    string          `json:"profile"`
	TemplateID string          `json:"templateId"`
	CreatedBy  string          `json:"createdBy"`
	CreatedAt  time.Time       `json:"createdAt"`
	ChangeSet  json.RawMessage `json:"changeSet,omitempty"`
}

// Template is a saved import mapping. Revision counts the saves of the
// template (1 after the first); the store assigns it. LastUsed is the last
// time the template was applied, set by the caller.
type Template struct {
	ID       string          `json:"id"`
	Name     string          `json:"name"`
	Profile  string          `json:"profile"`
	Body     json.RawMessage `json:"body,omitempty"`
	Revision int             `json:"revision,omitempty"`
	LastUsed *time.Time      `json:"lastUsed,omitempty"`
}

// TemplateContentChanged reports whether next differs from prev in content,
// that is in Name, Profile or Body. ID, Revision and LastUsed are not content.
// Bodies are compared as JSON after compaction, so whitespace differences do
// not count; a Body that is not valid JSON is compared byte for byte, and an
// empty Body equals a nil one. Stores use it to decide whether PutTemplate
// increments Revision.
func TemplateContentChanged(prev, next Template) bool {
	if prev.Name != next.Name || prev.Profile != next.Profile {
		return true
	}
	return !bytes.Equal(compactJSON(prev.Body), compactJSON(next.Body))
}

func compactJSON(b json.RawMessage) []byte {
	var buf bytes.Buffer
	if err := json.Compact(&buf, b); err != nil {
		return b
	}
	return buf.Bytes()
}

// ImportStore holds imports and import templates. Puts upsert by ID.
type ImportStore interface {
	PutImport(ctx context.Context, tenantID string, im Import) error
	GetImport(ctx context.Context, tenantID, id string) (Import, error)
	// PutTemplate upserts a template. A new template is stored with Revision
	// 1. For an existing one the Revision increments only when the content
	// changes (see TemplateContentChanged: Name, Profile or Body); a save that
	// changes only LastUsed keeps the stored Revision. The Revision field of
	// t is ignored. LastUsed is stored as given, so a caller that edits a
	// template must carry the stored value forward.
	PutTemplate(ctx context.Context, tenantID string, t Template) error
	// ListTemplates returns templates sorted by ID.
	ListTemplates(ctx context.Context, tenantID string) ([]Template, error)
	// DeleteTemplate removes a template; ErrNotFound if it does not exist.
	DeleteTemplate(ctx context.Context, tenantID, id string) error
}

// RecordRevisionWrite is one record revision to store with a snapshot. The
// record is identified by (Source, ExternalID) within record type Type; Rev
// carries the revision's AsOf, SnapshotID and fields.
type RecordRevisionWrite struct {
	Source, ExternalID, Type string
	Rev                      domain.RecordRevision
}

// ReportStore holds report summaries and published-revision indexes.
type ReportStore interface {
	// GetReportSummary returns the summary for one month. ErrNotFound when absent.
	GetReportSummary(ctx context.Context, tenantID, scorecardID, period string) (domain.ReportSummary, error)
	// PutReportSummary saves a summary with optimistic concurrency: expectedRevision
	// 0 creates revision 1; otherwise expectedRevision must match the stored
	// revision, which becomes expectedRevision+1. A mismatch returns ErrConflict.
	PutReportSummary(ctx context.Context, tenantID, scorecardID, period, text, by string, expectedRevision int, at time.Time) (domain.ReportSummary, error)
	// ListReportRevisions returns every published revision, newest period first,
	// then highest revision within a period.
	ListReportRevisions(ctx context.Context, tenantID, scorecardID string) ([]domain.ReportRevision, error)
	// PutReportRevision records one published revision. ErrConflict when that
	// revision number already exists for the period.
	PutReportRevision(ctx context.Context, tenantID, scorecardID string, rev domain.ReportRevision) error
}

// LayoutStore holds per-user scorecard layouts and tenant defaults.
type LayoutStore interface {
	// GetLayout returns a user's layout. ErrNotFound when absent.
	GetLayout(ctx context.Context, tenantID, userID, scorecardID string) (domain.Layout, error)
	// PutLayout saves a user's layout. expectedRevision 0 creates revision 1;
	// otherwise expectedRevision must equal the stored revision, which becomes
	// expectedRevision+1. A mismatch or an existing layout on create returns
	// ErrConflict. The returned layout has the new revision.
	PutLayout(ctx context.Context, tenantID, userID, scorecardID string, items []domain.LayoutItem, expectedRevision int) (domain.Layout, error)
	// GetDefaultLayout returns the tenant default for a scorecard.
	GetDefaultLayout(ctx context.Context, tenantID, scorecardID string) (domain.Layout, error)
	// PutDefaultLayout saves the tenant default with the same revision rules
	// as PutLayout.
	PutDefaultLayout(ctx context.Context, tenantID, scorecardID string, items []domain.LayoutItem, expectedRevision int) (domain.Layout, error)
}

// PreferenceStore holds per-user preferences within a tenant.
type PreferenceStore interface {
	// GetPreferences returns a user's preferences. ErrNotFound when none
	// were saved.
	GetPreferences(ctx context.Context, tenantID, userID string) (domain.UserPreferences, error)
	// PutPreferences replaces a user's preferences (last write wins).
	PutPreferences(ctx context.Context, tenantID, userID string, p domain.UserPreferences) error
}

// TokenStore holds personal access tokens. A token belongs to one user in one
// tenant and is found at authentication time by the hash of its secret.
type TokenStore interface {
	// PutToken upserts a token by (TenantID, UserID, ID). Hashes are
	// assumed unique (they hash 32 random bytes); the store does not check.
	PutToken(ctx context.Context, t domain.AccessToken) error
	// TokenByHash returns the token whose secret hashes to hash, in any
	// tenant. ErrNotFound when there is none, including right after
	// DeleteToken.
	TokenByHash(ctx context.Context, hash [32]byte) (domain.AccessToken, error)
	// ListTokens returns a user's tokens (expired ones included) sorted by
	// CreatedAt then ID.
	ListTokens(ctx context.Context, tenantID, userID string) ([]domain.AccessToken, error)
	// DeleteToken removes a user's token; ErrNotFound if it does not exist.
	DeleteToken(ctx context.Context, tenantID, userID, id string) error
	// TouchToken sets a token's LastUsedAt. ErrNotFound if it does not
	// exist; it never re-creates a deleted token.
	TouchToken(ctx context.Context, tenantID, userID, id string, at time.Time) error
}

// AssistantStore holds users' sealed assistant credentials and tenants'
// assistant settings.
type AssistantStore interface {
	// PutCredential replaces a user's credential.
	PutCredential(ctx context.Context, tenantID, userID string, c domain.AssistantCredential) error
	// GetCredential returns a user's credential. ErrNotFound when none.
	GetCredential(ctx context.Context, tenantID, userID string) (domain.AssistantCredential, error)
	// DeleteCredential removes a user's credential; ErrNotFound if none.
	DeleteCredential(ctx context.Context, tenantID, userID string) error
	// GetAssistantSettings returns the tenant's settings, or
	// domain.DefaultAssistantSettings when none were saved.
	GetAssistantSettings(ctx context.Context, tenantID string) (domain.AssistantSettings, error)
	// PutAssistantSettings replaces the tenant's settings (last write wins).
	PutAssistantSettings(ctx context.Context, tenantID string, s domain.AssistantSettings) error
}

// AssistantThreadStore holds users' private assistant threads. A thread is
// keyed by (tenant, user, thread ID): no method reads or changes another
// user's threads.
type AssistantThreadStore interface {
	// PutThread saves t's header (Title, Context, CreatedAt, UpdatedAt) and
	// upserts msgs by message ID, with optimistic concurrency like
	// PutLayout: expectedRevision 0 creates the thread (ErrConflict if it
	// exists); otherwise expectedRevision must equal the stored Revision
	// (ErrConflict when it does not or the thread is gone). Header and
	// messages are written together or not at all, and the stored Revision
	// becomes expectedRevision+1. t.Revision and t.Messages are ignored;
	// messages not in msgs are kept as they are.
	PutThread(ctx context.Context, tenantID string, t domain.AssistantThread, msgs []domain.AssistantMessage, expectedRevision int) error
	// GetThread returns a thread with its messages sorted by CreatedAt then
	// ID. ErrNotFound when the user has no such thread.
	GetThread(ctx context.Context, tenantID, userID, id string) (domain.AssistantThread, error)
	// ListThreads returns a user's threads without messages (Messages nil),
	// newest UpdatedAt first, then ID descending.
	ListThreads(ctx context.Context, tenantID, userID string) ([]domain.AssistantThread, error)
	// DeleteThread removes a thread and its messages; ErrNotFound if absent.
	DeleteThread(ctx context.Context, tenantID, userID, id string) error
}

// AssistantDraftStore holds users' private report summary drafts, keyed by
// (tenant, user, draft ID): no method reads or changes another user's
// drafts.
type AssistantDraftStore interface {
	// PutDraft saves d with optimistic concurrency like PutThread:
	// expectedRevision 0 creates it (ErrConflict if it exists); otherwise
	// expectedRevision must equal the stored Revision (ErrConflict when it
	// does not or the draft is gone). The stored Revision becomes
	// expectedRevision+1; d.Revision is ignored.
	PutDraft(ctx context.Context, tenantID string, d domain.AssistantDraft, expectedRevision int) error
	// GetDraft returns one draft; ErrNotFound when the user has no such
	// draft.
	GetDraft(ctx context.Context, tenantID, userID, id string) (domain.AssistantDraft, error)
	// ListDrafts returns a user's drafts, newest CreatedAt first, then ID
	// descending.
	ListDrafts(ctx context.Context, tenantID, userID string) ([]domain.AssistantDraft, error)
	// DeleteDraft removes a draft; ErrNotFound if absent.
	DeleteDraft(ctx context.Context, tenantID, userID, id string) error
}

// RecordStore holds record types, records (one stored item per revision),
// and upload snapshots.
type RecordStore interface {
	// PutRecordType saves a record type with optimistic concurrency and the
	// same semantics as PutVersion: expectedRevision 0 creates it with
	// Revision 1; otherwise expectedRevision must equal the stored Revision,
	// which becomes expectedRevision+1. A mismatch, an existing type on
	// create, or a non-create write to a missing type returns ErrConflict.
	// The Revision field of rt is ignored.
	PutRecordType(ctx context.Context, tenantID string, rt domain.RecordType, expectedRevision int) error
	// ListRecordTypes returns record types sorted by ID.
	ListRecordTypes(ctx context.Context, tenantID string) ([]domain.RecordType, error)

	// ApplySnapshot stores the snapshot and the record revisions revs. A
	// snapshot whose ID already exists for its record type returns
	// ErrConflict and stores nothing. A revision is keyed by (Type, Source,
	// ExternalID, AsOf), so writing one again replaces it; when several of
	// revs share a key the last wins. The write is not atomic in DynamoDB:
	// revisions are written before the snapshot, so after a partial failure
	// the snapshot is absent and applying again (with the same or a new ID)
	// is safe.
	ApplySnapshot(ctx context.Context, tenantID string, s domain.Snapshot, revs []RecordRevisionWrite) error
	// ListRecords returns the records of one type sorted by Source then
	// ExternalID, each with its revisions sorted by AsOf (oldest first).
	ListRecords(ctx context.Context, tenantID, recordType string) ([]domain.Record, error)
	// ListSnapshots returns the snapshots of one record type, newest AsOf
	// first (ties: newest CreatedAt first, then ID).
	ListSnapshots(ctx context.Context, tenantID, recordType string) ([]domain.Snapshot, error)
}

// RCAStore holds the RCA notes of scorecard cells, one per (scorecard,
// period, metric, subject). A note's Revision counts its saves.
type RCAStore interface {
	// GetRCA returns one note; ErrNotFound when there is none.
	GetRCA(ctx context.Context, tenantID, scorecardID, metricKey, subjectID string, p period.Period) (domain.CellRCA, error)
	// PutRCA saves r with optimistic concurrency like PutReportSummary:
	// expectedRevision 0 creates it with Revision 1 (ErrConflict if it
	// exists); otherwise expectedRevision must equal the stored Revision
	// (ErrConflict when it does not or the note is gone), which becomes
	// expectedRevision+1. r.Revision is ignored; the returned note carries
	// the new one.
	PutRCA(ctx context.Context, tenantID string, r domain.CellRCA, expectedRevision int) (domain.CellRCA, error)
	// DeleteRCA removes a note whose Revision is expectedRevision:
	// ErrNotFound when there is none, ErrConflict when its revision differs.
	DeleteRCA(ctx context.Context, tenantID, scorecardID, metricKey, subjectID string, p period.Period, expectedRevision int) error
	// ListRCAs returns the notes of one period, sorted by metric then subject.
	ListRCAs(ctx context.Context, tenantID, scorecardID string, p period.Period) ([]domain.CellRCA, error)
	// ListRCAsRange returns, in one query, the notes of every period (of any
	// grain) that ends within from's first month through to's last month,
	// sorted as SortRCAs does.
	ListRCAsRange(ctx context.Context, tenantID, scorecardID string, from, to period.Period) ([]domain.CellRCA, error)
}

// PeriodLockStore holds month locks, at most one per (scorecard, month).
type PeriodLockStore interface {
	// ListPeriodLocks returns a scorecard's locks, earliest month first; a
	// non-nil empty slice when there are none.
	ListPeriodLocks(ctx context.Context, tenantID, scorecardID string) ([]domain.PeriodLock, error)
	// PutPeriodLock locks l.Period of l.ScorecardID. When the month is
	// already locked it changes nothing and returns the stored lock with
	// created false, so a repeated lock converges.
	PutPeriodLock(ctx context.Context, tenantID string, l domain.PeriodLock) (stored domain.PeriodLock, created bool, err error)
	// DeletePeriodLock unlocks a month and returns the lock it removed, with
	// ok false (and no error) when the month was not locked.
	DeletePeriodLock(ctx context.Context, tenantID, scorecardID string, month period.Period) (existed domain.PeriodLock, ok bool, err error)
}

// RCAPeriodEnd returns the last fiscal month of p as (fiscal year, month
// index 1-12): a quarter's third, a half's sixth, a year's twelfth. It needs
// no calendar, because periods are numbered in fiscal months.
func RCAPeriodEnd(p period.Period) (fy, month int) {
	switch p.Grain {
	case period.Quarter:
		return p.FY, p.Index * 3
	case period.Half:
		return p.FY, p.Index * 6
	case period.Year:
		return p.FY, 12
	}
	return p.FY, p.Index
}

// LastMonth is the month that locks p: p itself for a month, else the last
// month of the quarter, half, or year.
func LastMonth(p period.Period) period.Period {
	fy, idx := RCAPeriodEnd(p)
	return period.Period{Grain: period.Month, FY: fy, Index: idx}
}

// WriteMonths returns the LastMonth of every write, sorted and distinct.
func WriteMonths(ws []DataWrite) []period.Period {
	out := make([]period.Period, 0, len(ws))
	for _, w := range ws {
		out = append(out, LastMonth(w.Point.Period))
	}
	slices.SortFunc(out, ComparePeriod)
	return slices.Compact(out)
}

// RCAPeriodStart returns the first fiscal month of p as (fiscal year, month
// index 1-12).
func RCAPeriodStart(p period.Period) (fy, month int) {
	switch p.Grain {
	case period.Quarter:
		return p.FY, p.Index*3 - 2
	case period.Half:
		return p.FY, p.Index*6 - 5
	case period.Year:
		return p.FY, 1
	}
	return p.FY, p.Index
}

// RCAInRange reports whether p ends within from's first month through to's
// last month, the range ListRCAsRange lists.
func RCAInRange(p, from, to period.Period) bool {
	ord := func(fy, m int) int { return fy*12 + m }
	end := ord(RCAPeriodEnd(p))
	return end >= ord(RCAPeriodStart(from)) && end <= ord(RCAPeriodEnd(to))
}

// SortRCAs sorts notes by the month their period ends, then by the period
// string (2026-FY, 2026-H2, 2026-M12, 2026-Q4 for periods ending together),
// then metric, then subject. It is the order of the DynamoDB sort key.
func SortRCAs(rs []domain.CellRCA) {
	slices.SortFunc(rs, func(a, b domain.CellRCA) int {
		afy, am := RCAPeriodEnd(a.Period)
		bfy, bm := RCAPeriodEnd(b.Period)
		if c := (afy*12 + am) - (bfy*12 + bm); c != 0 {
			return c
		}
		if c := strings.Compare(a.Period.String(), b.Period.String()); c != 0 {
			return c
		}
		if c := strings.Compare(a.MetricKey, b.MetricKey); c != 0 {
			return c
		}
		return strings.Compare(a.SubjectID, b.SubjectID)
	})
}

// Store is the full persistence surface.
type Store interface {
	TenantStore
	OrgStore
	MethodologyStore
	DataStore
	AuditStore
	ImportStore
	ReportStore
	LayoutStore
	PreferenceStore
	RecordStore
	TokenStore
	AssistantStore
	AssistantThreadStore
	AssistantDraftStore
	RCAStore
	CloseStore
	PeriodLockStore
	NotificationStore
	CommentStore
}

// CloseStore holds each scorecard's close config: metric owners and due rules.
type CloseStore interface {
	// GetCloseConfig returns ErrNotFound when none was ever stored.
	GetCloseConfig(ctx context.Context, tenantID, scorecardID string) (domain.CloseConfig, error)
	// PutCloseConfig saves cfg under cfg.ScorecardID with the revision rules
	// of PutLayout: expectedRevision 0 creates revision 1 (ErrConflict if one
	// exists), otherwise it must equal the stored revision, which becomes
	// expectedRevision+1. cfg.Revision is ignored. It returns the stored config.
	// A cfg that fails cfg.Validate is refused with that error, so one over
	// the size limits wraps domain.ErrCloseConfigTooLarge.
	PutCloseConfig(ctx context.Context, tenantID string, cfg domain.CloseConfig, expectedRevision int) (domain.CloseConfig, error)
}

// NotificationStore holds a tenant's notification settings and the record of
// reminders already sent.
type NotificationStore interface {
	// GetSlackWebhook returns the tenant's Slack incoming webhook.
	// ErrNotFound when none is saved.
	GetSlackWebhook(ctx context.Context, tenantID string) (domain.SlackWebhook, error)
	// PutSlackWebhook replaces the tenant's webhook.
	PutSlackWebhook(ctx context.Context, tenantID string, w domain.SlackWebhook) error
	// DeleteSlackWebhook removes the tenant's webhook; ErrNotFound if none.
	DeleteSlackWebhook(ctx context.Context, tenantID string) error

	// ClaimReminder records that the reminder occurrence key is being sent
	// and reports whether this call recorded it: false when it was already
	// recorded, so exactly one of any number of concurrent or repeated
	// callers sends it. key is opaque and must not be empty.
	ClaimReminder(ctx context.Context, tenantID, key string, at time.Time) (bool, error)
	// ReleaseReminder forgets a claim whose send failed, so a later run
	// sends it again. Releasing an absent key is not an error.
	ReleaseReminder(ctx context.Context, tenantID, key string) error
}

// SortPeriodLocks sorts locks earliest month first, then by scorecard.
func SortPeriodLocks(ls []domain.PeriodLock) {
	slices.SortFunc(ls, func(a, b domain.PeriodLock) int {
		if c := ComparePeriod(a.Period, b.Period); c != 0 {
			return c
		}
		return strings.Compare(a.ScorecardID, b.ScorecardID)
	})
}

// SortDrafts sorts drafts in list order: newest CreatedAt first, then ID
// descending.
func SortDrafts(ds []domain.AssistantDraft) {
	slices.SortFunc(ds, func(a, b domain.AssistantDraft) int {
		if c := b.CreatedAt.Compare(a.CreatedAt); c != 0 {
			return c
		}
		return strings.Compare(b.ID, a.ID)
	})
}

// SortMessages sorts assistant messages in thread order: CreatedAt, then ID.
func SortMessages(ms []domain.AssistantMessage) {
	slices.SortFunc(ms, func(a, b domain.AssistantMessage) int {
		if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
}

// SortThreads sorts assistant threads in list order: newest UpdatedAt first,
// then ID descending.
func SortThreads(ts []domain.AssistantThread) {
	slices.SortFunc(ts, func(a, b domain.AssistantThread) int {
		if c := b.UpdatedAt.Compare(a.UpdatedAt); c != 0 {
			return c
		}
		return strings.Compare(b.ID, a.ID)
	})
}

// AddStandardRecordTypes creates the standard record types the tenant does
// not have yet and returns the ones it created. A type that exists, or that
// appears meanwhile, is left as it is.
func AddStandardRecordTypes(ctx context.Context, s RecordStore, tenantID string) ([]domain.RecordType, error) {
	have, err := s.ListRecordTypes(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	var added []domain.RecordType
	for _, rt := range domain.StandardRecordTypes() {
		if slices.ContainsFunc(have, func(h domain.RecordType) bool { return h.ID == rt.ID }) {
			continue
		}
		switch err := s.PutRecordType(ctx, tenantID, rt, 0); {
		case errors.Is(err, ErrConflict):
			continue
		case err != nil:
			return added, err
		}
		rt.Revision = 1
		added = append(added, rt)
	}
	return added, nil
}

// ComparePeriod orders periods by fiscal year, then grain, then index. It
// returns a negative, zero, or positive number.
func ComparePeriod(a, b period.Period) int {
	switch {
	case a.FY != b.FY:
		return a.FY - b.FY
	case a.Grain != b.Grain:
		return int(a.Grain) - int(b.Grain)
	}
	return a.Index - b.Index
}

// CommentStore holds the live comment threads of scorecards. A thread holds
// all of its comments and is written whole under a revision check.
type CommentStore interface {
	// GetCommentThread returns one thread; ErrNotFound when there is none.
	GetCommentThread(ctx context.Context, tenantID, scorecardID, id string) (domain.CommentThread, error)
	// PutCommentThread saves t with optimistic concurrency: expectedRevision
	// 0 creates it at revision 1 (ErrConflict if it exists), otherwise it must
	// equal the stored revision, which becomes expectedRevision+1. t.Revision
	// is ignored. It returns the stored thread.
	PutCommentThread(ctx context.Context, tenantID string, t domain.CommentThread, expectedRevision int) (domain.CommentThread, error)
	// ListCommentThreads returns every thread of the scorecard, oldest first
	// (CreatedAt, then ID); the non-nil slice is empty when there are none.
	ListCommentThreads(ctx context.Context, tenantID, scorecardID string) ([]domain.CommentThread, error)
}

// SortCommentThreads sorts threads oldest first, then by ID.
func SortCommentThreads(ts []domain.CommentThread) {
	slices.SortFunc(ts, func(a, b domain.CommentThread) int {
		if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
}
