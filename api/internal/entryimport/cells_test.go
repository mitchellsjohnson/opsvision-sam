package entryimport

import (
	"encoding/json"
	"math"
	"testing"

	"opsvision/internal/domain"
)

func num(v float64) domain.DataPoint { return domain.DataPoint{Value: &v} }

func naPoint(reason string) domain.DataPoint { return domain.DataPoint{NAReason: reason} }

func TestReadingSame(t *testing.T) {
	for _, tc := range []struct {
		name   string
		r      Reading
		stored domain.DataPoint
		want   bool
	}{
		{"equal numbers", Number(42), num(42), true},
		{"different numbers", Number(100.5), num(100), false},
		{"float noise below 15 digits", Number(0.1 + 0.2), num(0.3), true},
		{"16th significant digit", Number(1 + 1e-15), num(1), true},
		{"15th significant digit", Number(1 + 1e-14), num(1), false},
		{"large values at 15 digits", Number(123456789012345.6), num(123456789012345.7), true},
		{"large values that differ", Number(123456789012345), num(123456789012346), false},
		{"negative zero", Number(math.Copysign(0, -1)), num(0), true},
		{"number over NA", Number(0), naPoint("Not available"), false},
		{"bare NA over any NA", NA(""), naPoint("Outage"), true},
		{"NA with the same reason", NA(" Outage "), naPoint("Outage"), true},
		{"NA with another reason", NA("Outage"), naPoint("Holiday"), false},
		{"NA over a number", NA(""), num(3), false},
		{"zero reading", Reading{}, num(0), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.r.Same(tc.stored); got != tc.want {
				t.Errorf("Same = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestReadingJSON(t *testing.T) {
	for _, r := range []Reading{Number(12.5), Number(0), NA(""), NA("Outage")} {
		raw, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		var back Reading
		if err := json.Unmarshal(raw, &back); err != nil {
			t.Fatalf("decode %s: %v", raw, err)
		}
		if back != r {
			t.Errorf("%s decoded to %+v, want %+v", raw, back, r)
		}
	}
	if raw, _ := json.Marshal(Number(3)); string(raw) != `{"value":3}` {
		t.Errorf("number encodes as %s", raw)
	}
	if raw, _ := json.Marshal(NA("x")); string(raw) != `{"naReason":"x"}` {
		t.Errorf("NA encodes as %s", raw)
	}
	for _, bad := range []string{`{}`, `{"value":1,"naReason":"x"}`, `[]`} {
		var r Reading
		if err := json.Unmarshal([]byte(bad), &r); err == nil {
			t.Errorf("%s decoded to %+v, want an error", bad, r)
		}
	}
	if _, err := json.Marshal(Reading{}); err == nil {
		t.Error("the zero Reading encoded")
	}
}
