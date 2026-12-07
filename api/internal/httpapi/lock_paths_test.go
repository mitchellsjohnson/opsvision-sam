package httpapi

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"opsvision/internal/domain"
)

type revisionJSON struct {
	Via      string   `json:"via"`
	ImportID string   `json:"importId"`
	Periods  []string `json:"periods"`
	Keys     []string `json:"keys"`
}

// revisions lists the period.revise audit entries of t1's scorecard sc.
func revisions(t *testing.T, e *testEnv, sc string) []revisionJSON {
	t.Helper()
	all, err := e.store.ListAudit(context.Background(), "t1", time.Time{}, time.Now().Add(24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	var out []revisionJSON
	for _, a := range all {
		if a.Action != "period.revise" {
			continue
		}
		if a.TargetType != "scorecard" || a.TargetID != sc {
			t.Errorf("period.revise target = %s %s, want scorecard %s", a.TargetType, a.TargetID, sc)
		}
		var r revisionJSON
		if err := json.Unmarshal(a.After, &r); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

func wantOneRevision(t *testing.T, e *testEnv, sc, via string, periods ...string) revisionJSON {
	t.Helper()
	rs := revisions(t, e, sc)
	if len(rs) != 1 || rs[0].Via != via || !slices.Equal(rs[0].Periods, periods) {
		t.Fatalf("period.revise entries = %+v, want one via %s naming %v", rs, via, periods)
	}
	return rs[0]
}

func wantLocked(t *testing.T, got apiErrorBody, months ...string) {
	t.Helper()
	if !slices.Equal(got.Error.LockedPeriods, months) {
		t.Errorf("lockedPeriods = %v, want %v", got.Error.LockedPeriods, months)
	}
	for _, m := range months {
		if !strings.Contains(got.Error.Message, m) {
			t.Errorf("message %q does not name %s", got.Error.Message, m)
		}
	}
}

func wantDetailPaths(t *testing.T, got apiErrorBody, paths ...string) {
	t.Helper()
	var have []string
	for _, d := range got.Error.Details {
		have = append(have, d.Path)
	}
	if !slices.Equal(have, paths) {
		t.Errorf("details = %+v, want paths %v", got.Error.Details, paths)
	}
}

const batchPath = "/scorecards/ops/data:batch"

// lockedOps is the ops scorecard of seedEntry with 2026-M10 locked by an
// admin. The contributor may write seg-a (prod-1, prod-2), not prod-3.
func lockedOps(t *testing.T) *testEnv {
	t.Helper()
	e := newTestEnv(t)
	seedEntry(t, e)
	lockMonth(t, e, "ops", "2026-M10")
	return e
}

// contributorOctoberFile is a contributor's template for FY2026 with
// prod-1's October on-time value set to 8, read before any lock.
func contributorOctoberFile(t *testing.T, e *testEnv) []byte {
	t.Helper()
	wb, _, _ := e.template(t, e.tokens["t1-contributor"], "on_time_pct", 2026)
	return edit(t, wb, map[string]any{findCell(t, wb, "On time", "Oct 2026", "prod-1"): 8.0})
}

func TestPeriodLockWritePaths(t *testing.T) {
	t.Run("batch/contributor/month row", func(t *testing.T) {
		e := lockedOps(t)
		got := e.expectError(t, 409, "period_locked", e.tokens["t1-contributor"], "POST", batchPath, batchBody(wr("on_time", "prod-1", "2026-M10", 5, 0)))
		wantLocked(t, got, "2026-M10")
		wantDetailPaths(t, got, "writes[0]")
		e.wantNotStored(t, "on_time", "prod-1", "2026-M10")
	})

	t.Run("batch/contributor/quarter ending in a locked month", func(t *testing.T) {
		e := newTestEnv(t)
		seedEntry(t, e)
		lockMonth(t, e, "ops", "2026-M12")
		got := e.expectError(t, 409, "period_locked", e.tokens["t1-contributor"], "POST", batchPath, batchBody(wr("reviews", "prod-1", "2026-Q4", 3, 0)))
		wantLocked(t, got, "2026-M12")
		e.wantNotStored(t, "reviews", "prod-1", "2026-Q4")
	})

	t.Run("batch/contributor/quarter with only an earlier month locked", func(t *testing.T) {
		e := lockedOps(t)
		e.expect(t, 200, e.tokens["t1-contributor"], "POST", batchPath, batchBody(wr("reviews", "prod-1", "2026-Q4", 3, 0)), nil)
		e.wantStored(t, "reviews", "prod-1", "2026-Q4", 3, domain.SourceGrid)
	})

	t.Run("batch/contributor/open row and locked row", func(t *testing.T) {
		e := lockedOps(t)
		got := e.expectError(t, 409, "period_locked", e.tokens["t1-contributor"], "POST", batchPath, batchBody(
			wr("on_time", "prod-1", "2026-M11", 4, 0), wr("on_time", "prod-1", "2026-M10", 5, 0),
		))
		wantLocked(t, got, "2026-M10")
		wantDetailPaths(t, got, "writes[1]")
		e.wantNotStored(t, "on_time", "prod-1", "2026-M11")
		e.wantNotStored(t, "on_time", "prod-1", "2026-M10")
	})

	t.Run("batch/contributor/out-of-scope row in a locked month", func(t *testing.T) {
		e := lockedOps(t)
		got := e.expectError(t, 409, "period_locked", e.tokens["t1-contributor"], "POST", batchPath, batchBody(
			wr("on_time", "prod-3", "2026-M10", 5, 0), wr("on_time", "prod-3", "2026-M11", 5, 0),
		))
		wantLocked(t, got, "2026-M10")
		wantDetailPaths(t, got, "writes[0]")
		e.wantNotStored(t, "on_time", "prod-3", "2026-M11")
	})

	t.Run("batch/contributor/clear in a locked month", func(t *testing.T) {
		e := newTestEnv(t)
		seedEntry(t, e)
		e.save(t, wr("on_time", "prod-1", "2026-M10", 5, 0))
		lockMonth(t, e, "ops", "2026-M10")
		clear := map[string]any{"measureKey": "on_time", "subjectId": "prod-1", "period": "2026-M10", "clear": true, "expectedRevision": 1}
		e.expectError(t, 409, "period_locked", e.tokens["t1-contributor"], "POST", batchPath, batchBody(clear))
		e.wantStored(t, "on_time", "prod-1", "2026-M10", 5, domain.SourceGrid)
	})

	t.Run("batch/precedence/viewer and validation before the lock", func(t *testing.T) {
		e := lockedOps(t)
		e.expectError(t, 403, "forbidden", e.tokens["t1-viewer"], "POST", batchPath, batchBody(wr("on_time", "prod-1", "2026-M10", 5, 0)))
		e.expectError(t, 400, "invalid", e.tokens["t1-contributor"], "POST", batchPath, batchBody(
			wr("on_time", "prod-1", "2026-M10", 5, 0), wr("nope", "prod-1", "2026-M11", 5, 0),
		))
	})

	t.Run("preview/contributor", func(t *testing.T) {
		e := lockedOps(t)
		got := e.expectError(t, 409, "period_locked", e.tokens["t1-contributor"], "POST", "/scorecards/ops/preview", batchBody(wr("on_time", "prod-1", "2026-M10", 5, 0)))
		wantLocked(t, got, "2026-M10")
	})

	t.Run("batch/contributor PAT", func(t *testing.T) {
		e := lockedOps(t)
		tok := e.createToken(t, e.tokens["t1-contributor"], "Script")
		got := e.expectError(t, 409, "period_locked", tok.Token, "POST", batchPath, batchBody(wr("on_time", "prod-1", "2026-M10", 5, 0)))
		wantLocked(t, got, "2026-M10")
		e.wantNotStored(t, "on_time", "prod-1", "2026-M10")
	})

	t.Run("batch/contributor MCP", func(t *testing.T) {
		e := lockedOps(t)
		out := mcpToolCall(t, e, e.tokens["t1-contributor"], "batch_save_data", map[string]any{
			"sc": "ops", "body": batchBody(wr("on_time", "prod-1", "2026-M10", 5, 0)),
		})
		if !out.IsError || !strings.Contains(out.Text, "period_locked") || !strings.Contains(out.Text, "2026-M10") {
			t.Errorf("MCP batch_save_data = %+v, want a period_locked error naming 2026-M10", out)
		}
		e.wantNotStored(t, "on_time", "prod-1", "2026-M10")
	})

	t.Run("batch/admin/month row", func(t *testing.T) {
		e := lockedOps(t)
		e.expect(t, 200, e.tokens["t1-admin"], "POST", batchPath, batchBody(
			wr("on_time", "prod-1", "2026-M10", 5, 0), wr("on_time", "prod-1", "2026-M11", 6, 0),
		), nil)
		e.wantStored(t, "on_time", "prod-1", "2026-M10", 5, domain.SourceGrid)
		r := wantOneRevision(t, e, "ops", "data.batch", "2026-M10")
		if !slices.Equal(r.Keys, []string{"on_time/prod-1/2026-M10"}) {
			t.Errorf("revision keys = %v, want only the locked month's write", r.Keys)
		}
	})

	t.Run("batch/admin/open month only", func(t *testing.T) {
		e := lockedOps(t)
		e.save(t, wr("on_time", "prod-1", "2026-M11", 6, 0))
		if rs := revisions(t, e, "ops"); len(rs) != 0 {
			t.Errorf("period.revise entries = %+v, want none for an open month", rs)
		}
	})

	t.Run("batch/contributor/after unlock", func(t *testing.T) {
		e := lockedOps(t)
		contributor := e.tokens["t1-contributor"]
		e.expectError(t, 409, "period_locked", contributor, "POST", batchPath, batchBody(wr("on_time", "prod-1", "2026-M10", 5, 0)))
		unlockMonth(t, e, "ops", "2026-M10")
		e.expect(t, 200, contributor, "POST", batchPath, batchBody(wr("on_time", "prod-1", "2026-M10", 5, 0)), nil)
		e.wantStored(t, "on_time", "prod-1", "2026-M10", 5, domain.SourceGrid)
	})

	t.Run("entry/contributor rows are read only", func(t *testing.T) {
		e := lockedOps(t)
		for token, want := range map[string]bool{"t1-contributor": false, "t1-admin": true} {
			var g struct {
				Rows []entryRowJSON `json:"rows"`
			}
			e.expect(t, 200, e.tokens[token], "GET", "/scorecards/ops/entry?period=2026-M10", nil, &g)
			if len(g.Rows) == 0 {
				t.Fatalf("%s: no entry rows", token)
			}
			for _, r := range g.Rows {
				if r.CanEdit != want {
					t.Errorf("%s: row %s/%s canEdit = %v, want %v", token, r.MeasureKey, r.SubjectID, r.CanEdit, want)
				}
			}
		}
	})

	t.Run("entry template/contributor leaves out the locked month", func(t *testing.T) {
		e := lockedOps(t)
		wb, _, _ := e.template(t, e.tokens["t1-contributor"], "on_time_pct", 2026)
		labels := map[string]bool{}
		for _, c := range wb.Sheets[0].Cells {
			labels[c.Text] = true
		}
		if labels["Oct 2026"] || !labels["Nov 2026"] {
			t.Errorf("contributor template has Oct 2026 = %v and Nov 2026 = %v, want only Nov", labels["Oct 2026"], labels["Nov 2026"])
		}
	})

	t.Run("entry import/contributor/locked after the preview", func(t *testing.T) {
		e := newTestEnv(t)
		seedEntry(t, e)
		contributor := e.tokens["t1-contributor"]
		pv := e.preview(t, contributor, e.upload(t, contributor, contributorOctoberFile(t, e)), "2026-M10")
		if pv.Counts.Changes != 1 {
			t.Fatalf("preview counts = %s, want one change", pv.counts())
		}
		lockMonth(t, e, "ops", "2026-M10")
		applyPath := "/scorecards/ops/entry/imports/" + pv.ImportID + "/apply"
		got := e.expectError(t, 409, "period_locked", contributor, "POST", applyPath, map[string]string{"planId": pv.PlanID})
		wantLocked(t, got, "2026-M10")
		e.wantNotStored(t, "on_time", "prod-1", "2026-M10")
		if n := len(importApplyAudits(t, e)); n != 0 {
			t.Errorf("import.apply audits = %d, want 0", n)
		}

		unlockMonth(t, e, "ops", "2026-M10")
		if n := e.apply(t, contributor, pv); n != 1 {
			t.Errorf("written after unlock = %d, want 1", n)
		}
		e.wantStored(t, "on_time", "prod-1", "2026-M10", 8, domain.SourceImport)
	})

	t.Run("entry import/contributor/preview of a locked month", func(t *testing.T) {
		e := newTestEnv(t)
		seedEntry(t, e)
		contributor := e.tokens["t1-contributor"]
		file := contributorOctoberFile(t, e)
		lockMonth(t, e, "ops", "2026-M10")
		pv := e.preview(t, contributor, e.upload(t, contributor, file), "2026-M10")
		if pv.Counts.Changes != 0 || pv.Counts.Skipped != 1 {
			t.Fatalf("preview counts = %s, want the one cell skipped", pv.counts())
		}
		wantEntries(t, "skipped", pv.Skipped, "on_time/prod-1/2026-M10 locked->8")
	})

	t.Run("entry import/admin/apply", func(t *testing.T) {
		e := lockedOps(t)
		admin := e.tokens["t1-admin"]
		wb, _, _ := e.template(t, admin, "on_time_pct", 2026)
		id := e.upload(t, admin, edit(t, wb, map[string]any{findCell(t, wb, "On time", "Oct 2026", "prod-1"): 8.0}))
		pv := e.preview(t, admin, id, "2026-M10")
		if n := e.apply(t, admin, pv); n != 1 {
			t.Fatalf("written = %d, want 1", n)
		}
		e.wantStored(t, "on_time", "prod-1", "2026-M10", 8, domain.SourceImport)
		r := wantOneRevision(t, e, "ops", "import.apply", "2026-M10")
		if r.ImportID != id || !slices.Equal(r.Keys, []string{"on_time/prod-1/2026-M10"}) {
			t.Errorf("revision = %+v, want import %s and its one key", r, id)
		}
	})

	t.Run("workbook import/admin", func(t *testing.T) {
		e := newTestEnv(t)
		seedLegacy(t, e)
		admin := e.tokens["t1-admin"]
		e.putTemplate(t, admin, sampleTemplate(t, "legacy-1"))
		up := e.createImport(t, readSample(t))
		e.parse(t, up.ImportID, "legacy-1")
		lockMonth(t, e, "sc", "2025-M02")
		e.expect(t, 200, admin, "POST", "/imports/"+up.ImportID+"/apply", nil, nil)
		pts, _, err := e.store.ListData(context.Background(), "t1", "sc", []int{2025})
		if err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(pts, func(dp domain.DataPoint) bool {
			return writeKey(dp) == "epics_done/north/2025-M02" && dp.Value != nil && *dp.Value == 50
		}) {
			t.Errorf("the workbook's 2025-M02 value was not stored")
		}
		r := wantOneRevision(t, e, "sc", "import.apply", "2025-M02")
		if r.ImportID != up.ImportID || !slices.Contains(r.Keys, "epics_done/north/2025-M02") || slices.Contains(r.Keys, "epics_done/north/2025-M01") {
			t.Errorf("revision = %+v, want import %s and only 2025-M02 keys", r, up.ImportID)
		}
	})
}
