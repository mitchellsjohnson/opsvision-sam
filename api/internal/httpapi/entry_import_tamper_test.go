package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"

	"opsvision/internal/domain"
	"opsvision/internal/entryimport"
	"opsvision/internal/objects"
	"opsvision/internal/period"
	"opsvision/internal/store"
)

func TestEntryImportApplyRefusesATamperedPlan(t *testing.T) {
	for _, tc := range []struct {
		name   string
		tamper func(p *entryimport.Plan, otherImport string)
		// key is the one the tamper aims to write.
		key [3]string
	}{
		{"an other month moved into the changes", func(p *entryimport.Plan, other string) {
			om := p.OtherMonths.Kept[0]
			p.Changes = append(p.Changes, entryimport.Change{Key: om.Key, To: om.To})
			p.OtherMonths = entryimport.List[entryimport.OtherMonth]{}
		}, [3]string{"on_time", "prod-1", "2026-M09"}},
		{"a change for a subject outside the scope", func(p *entryimport.Plan, other string) {
			p.Changes[0].Key.Subject = "prod-3"
		}, [3]string{"on_time", "prod-3", "2026-M10"}},
		{"a change to a derived measure", func(p *entryimport.Plan, other string) {
			p.Changes[0].Key.Measure = "defects"
		}, [3]string{"defects", "prod-1", "2026-M10"}},
		{"the month changed", func(p *entryimport.Plan, other string) {
			p.Month = period.Period{Grain: period.Month, FY: 2026, Index: 11}
		}, [3]string{"on_time", "prod-1", "2026-M10"}},
		{"another import's ID", func(p *entryimport.Plan, other string) {
			p.ImportID = other
		}, [3]string{"on_time", "prod-1", "2026-M10"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newTestEnv(t)
			seedEntry(t, e)
			contributor := e.tokens["t1-contributor"]
			wb, _, _ := e.template(t, contributor, "on_time_pct", 2026)
			file := edit(t, wb, map[string]any{
				findCell(t, wb, "On time", "Oct 2026", "prod-1"): 8.0,
				findCell(t, wb, "On time", "Sep 2026", "prod-1"): 5.0,
			})
			other := e.upload(t, contributor, file)
			pv := e.preview(t, contributor, e.upload(t, contributor, file), "2026-M10")
			if pv.counts() != "1/0/0/1/0" {
				t.Fatalf("preview counts = %s, want one change and one other month", pv.counts())
			}
			ctx := context.Background()
			plan, ok, err := loadEntryPlan(ctx, e.objs, "t1", pv.ImportID)
			if err != nil || !ok {
				t.Fatalf("stored plan: %v (found %v)", err, ok)
			}
			tc.tamper(&plan, other)
			raw, err := json.Marshal(plan)
			if err != nil {
				t.Fatal(err)
			}
			if err := e.objs.Put(ctx, entryPlanKey("t1", pv.ImportID), "application/json", raw); err != nil {
				t.Fatal(err)
			}
			e.expectError(t, 409, "preview_out_of_date", contributor, "POST", "/scorecards/ops/entry/imports/"+pv.ImportID+"/apply", map[string]string{"planId": pv.PlanID})
			e.wantNotStored(t, tc.key[0], tc.key[1], tc.key[2])
		})
	}
}

func TestEntryImportApplyAsksForANewPreviewOfAPlanItCannotRead(t *testing.T) {
	for _, tc := range []struct {
		name  string
		spoil func(t *testing.T, raw []byte) []byte
		// log is the warning the apply writes, with what it adds after the import ID.
		log, logged string
	}{
		{"a plan stored before skips were capped", func(t *testing.T, raw []byte) []byte {
			var m map[string]any
			if err := json.Unmarshal(raw, &m); err != nil {
				t.Fatal(err)
			}
			m["skipped"], m["otherMonths"] = []any{}, []any{}
			out, err := json.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}
			return out
		}, "entry import plan does not decode", " bytes="},
		{"a plan over the read limit", func(t *testing.T, raw []byte) []byte {
			old := maxEntryPlanBytes
			maxEntryPlanBytes = int64(len(raw)) - 1
			t.Cleanup(func() { maxEntryPlanBytes = old })
			return raw
		}, "entry import plan is over the read limit", " limit="},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			prev := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
			t.Cleanup(func() { slog.SetDefault(prev) })

			e := newTestEnv(t)
			seedEntry(t, e)
			contributor := e.tokens["t1-contributor"]
			wb, _, _ := e.template(t, contributor, "on_time_pct", 2026)
			file := edit(t, wb, map[string]any{findCell(t, wb, "On time", "Oct 2026", "prod-1"): 8.0})
			pv := e.preview(t, contributor, e.upload(t, contributor, file), "2026-M10")
			ctx := context.Background()
			rc, _, err := e.objs.Get(ctx, entryPlanKey("t1", pv.ImportID))
			if err != nil {
				t.Fatal(err)
			}
			raw, err := io.ReadAll(rc)
			rc.Close()
			if err != nil {
				t.Fatal(err)
			}
			if err := e.objs.Put(ctx, entryPlanKey("t1", pv.ImportID), "application/json", tc.spoil(t, raw)); err != nil {
				t.Fatal(err)
			}
			e.expectError(t, 409, "preview_out_of_date", contributor, "POST", "/scorecards/ops/entry/imports/"+pv.ImportID+"/apply", map[string]string{"planId": pv.PlanID})
			e.wantNotStored(t, "on_time", "prod-1", "2026-M10")
			var line string
			for _, l := range strings.Split(logs.String(), "\n") {
				if strings.Contains(l, tc.log) {
					line = l
				}
			}
			want := "level=WARN msg=\"httpapi: " + tc.log + "\" tenant=t1 import=" + pv.ImportID + tc.logged
			if !strings.Contains(line, want) {
				t.Errorf("log = %q, want a line with %q", logs.String(), want)
			}
			if tc.logged == " bytes=" && !strings.Contains(line, " err=") {
				t.Errorf("log line %q does not say why the plan does not decode", line)
			}
		})
	}
}

func TestEntryImportPreviewRefusesAPlanTooLargeToReadBack(t *testing.T) {
	e := newTestEnv(t)
	seedEntry(t, e)
	contributor := e.tokens["t1-contributor"]
	wb, _, _ := e.template(t, contributor, "on_time_pct", 2026)
	file := edit(t, wb, map[string]any{findCell(t, wb, "On time", "Oct 2026", "prod-1"): 8.0})
	fits := e.preview(t, contributor, e.upload(t, contributor, file), "2026-M10")
	ctx := context.Background()
	rc, _, err := e.objs.Get(ctx, entryPlanKey("t1", fits.ImportID))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(rc)
	rc.Close()
	if err != nil {
		t.Fatal(err)
	}
	old := maxEntryPlanBytes
	maxEntryPlanBytes = int64(len(raw)) - 1
	t.Cleanup(func() { maxEntryPlanBytes = old })

	id := e.upload(t, contributor, file)
	got := e.expectError(t, 400, "invalid", contributor, "POST", "/scorecards/ops/entry/imports/"+id+"/preview", map[string]string{"period": "2026-M10"})
	if msg := got.Error.Message; !strings.Contains(msg, "changes more values than one import from Enter data takes") || !strings.Contains(msg, "fewer rows or sheets") {
		t.Errorf("message = %q, want it to say the file changes too many values and to import fewer rows or sheets at a time", msg)
	}
	if _, _, err := e.objs.Get(ctx, entryPlanKey("t1", id)); !errors.Is(err, objects.ErrNotFound) {
		t.Errorf("plan lookup err = %v, want no plan stored", err)
	}
	im, err := e.store.GetImport(ctx, "t1", id)
	if err != nil {
		t.Fatal(err)
	}
	if im.Status != importUploaded {
		t.Errorf("import status = %q, want %q", im.Status, importUploaded)
	}
}

type countingDataStore struct {
	store.Store
	puts *int
}

func (s countingDataStore) PutDataPoints(ctx context.Context, tenantID, scorecardID string, pts []store.DataWrite, guards ...store.WriteGuard) ([]domain.DataPoint, error) {
	*s.puts++
	return s.Store.PutDataPoints(ctx, tenantID, scorecardID, pts, guards...)
}

// memstore refuses a key written twice in one batch anyway, so only a
// count of writes shows that the apply refused the plan before writing.
func TestEntryImportApplyRefusesAChangeListedTwiceBeforeWriting(t *testing.T) {
	puts := 0
	e := newTestEnvWith(t, func(st store.Store) store.Store { return countingDataStore{Store: st, puts: &puts} })
	seedEntry(t, e)
	contributor := e.tokens["t1-contributor"]
	wb, _, _ := e.template(t, contributor, "on_time_pct", 2026)
	file := edit(t, wb, map[string]any{findCell(t, wb, "On time", "Oct 2026", "prod-1"): 8.0})
	pv := e.preview(t, contributor, e.upload(t, contributor, file), "2026-M10")
	ctx := context.Background()
	plan, ok, err := loadEntryPlan(ctx, e.objs, "t1", pv.ImportID)
	if err != nil || !ok {
		t.Fatalf("stored plan: %v (found %v)", err, ok)
	}
	plan.Changes = append(plan.Changes, plan.Changes[0])
	raw, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.objs.Put(ctx, entryPlanKey("t1", pv.ImportID), "application/json", raw); err != nil {
		t.Fatal(err)
	}
	puts = 0
	got := e.expectError(t, 409, "preview_out_of_date", contributor, "POST", "/scorecards/ops/entry/imports/"+pv.ImportID+"/apply", map[string]string{"planId": pv.PlanID})
	if got.Error.Message != staleEntryPreview {
		t.Errorf("message = %q, want %q", got.Error.Message, staleEntryPreview)
	}
	if puts != 0 {
		t.Errorf("the apply wrote data %d times, want none", puts)
	}
	e.wantNotStored(t, "on_time", "prod-1", "2026-M10")
}
