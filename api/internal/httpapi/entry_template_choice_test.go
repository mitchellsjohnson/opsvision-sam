package httpapi

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"opsvision/internal/domain"
	"opsvision/internal/store"
	"opsvision/internal/xlsx"
	"opsvision/internal/xlsx/xlsxtest"
)

func choiceTemplate(id, scorecardID string, sheets ...string) store.Template {
	var sm, rows []string
	for _, sh := range sheets {
		sm = append(sm, fmt.Sprintf(`{"sheet": %q, "fiscalYear": 2026, "labelColumn": "A", "monthColumns": {"B": 10}}`, sh))
		rows = append(rows, fmt.Sprintf(`{"sheet": %q, "label": "Product One", "metric": "m", "subject": "prod-1", "convert": "value", "measures": {"value": "v"}}`, sh))
	}
	body := fmt.Sprintf(`{"scorecardId": %q, "sheets": [%s], "rows": [%s], "methodology": []}`, scorecardID, strings.Join(sm, ","), strings.Join(rows, ","))
	return store.Template{ID: id, Name: id, Profile: profileLegacyWorkbook, Body: []byte(body)}
}

func TestBestLegacyTemplate(t *testing.T) {
	raw := xlsxtest.Build(t, []xlsxtest.Sheet{{Name: "Summary"}, {Name: "Detail"}})
	wb, err := xlsx.Open(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	one := []domain.Scorecard{{ID: "ops"}}
	two := []domain.Scorecard{{ID: "ops"}, {ID: "other"}}
	records := store.Template{ID: "a-records", Profile: "records", Body: []byte(`{}`)}

	cases := []struct {
		name string
		tpls []store.Template
		scs  []domain.Scorecard
		want string
	}{
		{"the template mapping more sheets wins", []store.Template{choiceTemplate("a", "ops", "Summary"), choiceTemplate("b", "ops", "Summary", "Detail")}, one, "b"},
		{"a tie goes to the lower ID", []store.Template{choiceTemplate("z", "ops", "Detail"), choiceTemplate("m", "ops", "Summary")}, one, "m"},
		{"a template needs every sheet it maps", []store.Template{choiceTemplate("a", "ops", "Summary", "Missing"), choiceTemplate("b", "ops", "Detail")}, one, "b"},
		{"another scorecard's template is ignored", []store.Template{choiceTemplate("a", "other", "Summary", "Detail"), choiceTemplate("b", "ops", "Summary")}, two, "b"},
		{"a template naming no scorecard serves the only scorecard", []store.Template{choiceTemplate("a", "", "Summary")}, one, "a"},
		{"a template naming no scorecard serves none of several", []store.Template{choiceTemplate("a", "", "Summary")}, two, ""},
		{"records templates are ignored", []store.Template{records}, one, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, _, ok := bestLegacyTemplate(c.tpls, c.scs, "ops", wb)
			if !ok {
				got = store.Template{}
			}
			if got.ID != c.want {
				t.Errorf("chose %q, want %q", got.ID, c.want)
			}
		})
	}
}
