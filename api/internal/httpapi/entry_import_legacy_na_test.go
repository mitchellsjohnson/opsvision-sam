package httpapi

import (
	"testing"

	"opsvision/internal/xlsx/xlsxtest"
)

func TestEntryImportLegacyBareNAMatchesAnyStoredNA(t *testing.T) {
	e := newTestEnv(t)
	seedEntry(t, e)
	e.putTemplate(t, e.tokens["t1-admin"], templateJSON{ID: "ops-workbook", Name: "Operations workbook", Profile: "legacy_workbook", Body: tplBody(t, legacyEntryTemplate)})
	na := func(measure, subject string) map[string]any {
		return map[string]any{"measureKey": measure, "subjectId": subject, "period": "2026-M10", "naReason": "Not available", "expectedRevision": 0}
	}
	e.save(t, na("on_time", "prod-1"), na("committed", "prod-1"), na("on_time", "prod-2"), na("committed", "prod-2"))
	contributor := e.tokens["t1-contributor"]

	wb := xlsxtest.Build(t, []xlsxtest.Sheet{
		{Name: "FY2025", Rows: [][]any{{"Metric", "Oct"}}},
		{Name: "FY2026", Rows: [][]any{
			{"Metric", "Sep", "Oct"},
			{"Product One", nil, "N/A"},
			{"Product Two", nil, " na "},
		}},
	})
	pv := e.preview(t, contributor, e.upload(t, contributor, wb), "2026-M10")
	if pv.Counts.Changes != 0 || pv.Counts.Unchanged != 4 {
		t.Errorf("counts = %s, want the four stored NAs unchanged; changes %q", pv.counts(), entries(pv.Changes))
	}
}
