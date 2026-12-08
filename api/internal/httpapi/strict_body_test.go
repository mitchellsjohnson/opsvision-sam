package httpapi

import (
	"strings"
	"testing"
)

func TestEveryStrictBodyOperationRefusesUnknownKeys(t *testing.T) {
	schemas, err := strictBodySchemas()
	if err != nil {
		t.Fatal(err)
	}
	e := newTestEnv(t)
	seedDelivery(t, e)
	for pattern := range schemas {
		method, route, _ := strings.Cut(pattern, " ")
		path := strings.TrimPrefix(strings.ReplaceAll(route, "{sc}", "delivery"), apiBaseURL)
		got := e.expectError(t, 400, "invalid", e.tokens["t1-admin"], method, path, map[string]any{"notInTheSchema": 1})
		found := false
		for _, d := range got.Error.Details {
			found = found || (d.Path == "notInTheSchema" && d.Message == "unknown field")
		}
		if !found {
			t.Errorf("%s: an unknown key was not refused by the strict body check: %+v", pattern, got.Error)
		}
	}
}
