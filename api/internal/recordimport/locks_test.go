package recordimport

import (
	"fmt"
	"testing"

	"opsvision/internal/domain"
	"opsvision/internal/period"
	"opsvision/internal/store"
)

func (f *fixture) lock(p period.Period) {
	f.t.Helper()
	if _, _, err := f.st.PutPeriodLock(f.ctx, acme.ID, domain.PeriodLock{ScorecardID: scID, Period: p, LockedBy: "admin-1"}); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) unlock(p period.Period) {
	f.t.Helper()
	if _, _, err := f.st.DeletePeriodLock(f.ctx, acme.ID, scID, p); err != nil {
		f.t.Fatal(err)
	}
}

func hasLine(lines []StoryLine, metric, subject string, p period.Period) bool {
	for _, l := range lines {
		if l.MetricKey == metric && l.SubjectID == subject && l.Period == p {
			return true
		}
	}
	return false
}

func TestBuildLeavesLockedMonthsWaiting(t *testing.T) {
	f := newFixture(t)
	open := f.build(octoberEpics(), "2026-10-31", Answers{})
	if !hasLine(open.Story.Lines, "on_time", "checkout", oct) {
		t.Fatalf("unlocked preview lines = %+v, want the October checkout line", open.Story.Lines)
	}

	f.lock(oct)
	p := f.build(octoberEpics(), "2026-10-31", Answers{})
	for _, w := range p.Writes {
		if w.Point.Period == oct {
			t.Errorf("plan writes the locked month: %+v", w)
		}
	}
	if hasLine(p.Story.Lines, "on_time", "checkout", oct) {
		t.Errorf("story lines list the locked month: %+v", p.Story.Lines)
	}
	if len(p.Story.LockedWaiting) != len(open.Story.Lines) {
		t.Fatalf("locked waiting = %+v, want the %d lines the unlocked preview showed", p.Story.LockedWaiting, len(open.Story.Lines))
	}
	for i, l := range open.Story.Lines {
		if w := p.Story.LockedWaiting[i]; w.MetricKey != l.MetricKey || w.SubjectID != l.SubjectID || w.Period != l.Period ||
			w.BeforeDisplay != l.BeforeDisplay || w.AfterDisplay != l.AfterDisplay || w.AfterStatus != l.AfterStatus {
			t.Errorf("waiting line %d = %+v, want %+v", i, w, l)
		}
	}

	f.apply(p, Answers{})
	if v, _, ok := f.value("epics_on_time", "checkout", oct); ok {
		t.Errorf("apply wrote the locked month: epics_on_time = %v", v)
	}
	again := f.build(octoberEpics(), "2026-10-31", Answers{})
	if again.Story.NothingChanged || len(again.Story.LockedWaiting) == 0 {
		t.Errorf("re-upload with changes waiting: nothing changed = %v, waiting = %+v", again.Story.NothingChanged, again.Story.LockedWaiting)
	}

	f.unlock(oct)
	if ws := f.recalc(nil); len(ws) == 0 {
		t.Errorf("after the unlock recalculation writes nothing, want the waiting October values")
	}
}

func TestLockedWaitingCountsTheLinesBeyondTheList(t *testing.T) {
	f := newFixture(t)
	var rows []epic
	for i := range maxStoryLines + 10 {
		name := fmt.Sprintf("P%02d", i)
		u := domain.OrgUnit{ID: fmt.Sprintf("p%02d", i), Name: name, LevelID: "product", ParentID: "commerce", SourceKeys: []string{name}}
		if err := f.st.PutOrgUnit(f.ctx, acme.ID, u); err != nil {
			t.Fatal(err)
		}
		rows = append(rows, doneEpic(name+"-1", name, "2026-10-10", "2026-10-08"))
	}
	open := f.build(epicTable(rows...), "2026-10-31", Answers{})
	total := len(open.Story.Lines) + open.Story.More
	if total <= maxStoryLines {
		t.Fatalf("unlocked preview has %d lines, want more than %d", total, maxStoryLines)
	}

	f.lock(oct)
	p := f.build(epicTable(rows...), "2026-10-31", Answers{})
	if len(p.Story.LockedWaiting) != maxStoryLines || p.Story.LockedWaitingMore != total-maxStoryLines {
		t.Errorf("locked waiting = %d lines and %d more, want %d and %d", len(p.Story.LockedWaiting), p.Story.LockedWaitingMore, maxStoryLines, total-maxStoryLines)
	}
}

func TestRecalculateWritesOnlyTheUnfrozenCellsOfALockedMonth(t *testing.T) {
	f := newFixture(t)
	f.load(octoberEpics(), "2026-10-31")
	clear := store.DataWrite{Point: domain.DataPoint{MeasureKey: "epics_on_time", SubjectID: "checkout", Period: oct}, Delete: true, ExpectedRevision: store.Unconditional}
	if _, err := f.st.PutDataPoints(f.ctx, acme.ID, scID, []store.DataWrite{clear}); err != nil {
		t.Fatal(err)
	}
	f.lock(oct)

	recalc := func(unfreeze ...CellRef) []store.DataWrite {
		t.Helper()
		ws, err := Recalculate(f.ctx, f.st, acme, scID, nil, unfreeze)
		if err != nil {
			t.Fatal(err)
		}
		return ws
	}
	if ws := recalc(); len(ws) != 0 {
		t.Errorf("recalculation writes the locked month: %+v", ws)
	}
	if ws := recalc(CellRef{"epics_on_time", "checkout", mon(2026, 11)}); len(ws) != 0 {
		t.Errorf("unfreezing an open month's cell writes the locked one: %+v", ws)
	}
	if ws := recalc(CellRef{"epics_on_time", "billing", oct}); len(ws) != 0 {
		t.Errorf("unfreezing another cell of the locked month writes this one: %+v", ws)
	}
	ws := recalc(CellRef{"epics_on_time", "checkout", oct})
	if w, ok := writeFor(ws, "epics_on_time", "checkout", oct); !ok || *w.Point.Value != 2 {
		t.Errorf("with October written, recalculation = %+v, want epics_on_time 2 restored", ws)
	}
}
