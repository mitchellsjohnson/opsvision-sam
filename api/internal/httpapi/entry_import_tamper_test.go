package httpapi

import (
	"context"
	"encoding/json"
	"testing"

	"opsvision/internal/entryimport"
	"opsvision/internal/period"
)

func TestEntryImportApplyRefusesATamperedPlan(t *testing.T) {
	for _, tc := range []struct {
		name   string
		tamper func(p *entryimport.Plan, otherImport string)
		// key is the one the tamper aims to write.
		key [3]string
	}{
		{"an other month moved into the changes", func(p *entryimport.Plan, other string) {
			om := p.OtherMonths[0]
			p.Changes = append(p.Changes, entryimport.Change{Key: om.Key, To: om.To})
			p.OtherMonths = nil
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
		{"a change listed twice", func(p *entryimport.Plan, other string) {
			p.Changes = append(p.Changes, p.Changes[0])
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
