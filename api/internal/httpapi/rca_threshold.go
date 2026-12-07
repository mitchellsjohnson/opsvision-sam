package httpapi

import (
	"cmp"
	"math"
	"slices"
	"strconv"
	"strings"

	"opsvision/internal/domain"
	"opsvision/internal/engine"
)

// band runs, as the web's statusText intervals: a run of values sharing one
// status, from lo to hi (infinite at the open ends).
type bandRun struct {
	status     string
	lo, hi     float64
	loIn, hiIn bool
}

func ruleBands(rule domain.StatusRule) []domain.Band {
	if rule.Type == domain.RuleScale {
		steps := slices.Clone(rule.Scale)
		slices.SortFunc(steps, func(a, b domain.ScaleStep) int { return cmp.Compare(b.Min, a.Min) })
		out := make([]domain.Band, 0, len(steps))
		for _, s := range steps {
			out = append(out, domain.Band{Status: s.Status, Op: ">=", Value: s.Min})
		}
		return out
	}
	return rule.Bands
}

func evalBands(bands []domain.Band, v float64) string {
	for _, b := range bands {
		switch {
		case b.Op == "", b.Op == ">=" && v >= b.Value, b.Op == ">" && v > b.Value, b.Op == "<=" && v <= b.Value, b.Op == "<" && v < b.Value:
			return b.Status
		}
	}
	return ""
}

func bandRuns(bands []domain.Band) []bandRun {
	var cuts []float64
	for _, b := range bands {
		if b.Op != "" && !slices.Contains(cuts, b.Value) {
			cuts = append(cuts, b.Value)
		}
	}
	slices.Sort(cuts)
	if len(cuts) == 0 {
		return nil
	}
	var pieces []bandRun
	add := func(lo, hi float64, loIn, hiIn bool, probe float64) {
		pieces = append(pieces, bandRun{evalBands(bands, probe), lo, hi, loIn, hiIn})
	}
	add(math.Inf(-1), cuts[0], false, false, cuts[0]-1)
	for i, c := range cuts {
		add(c, c, true, true, c)
		if i+1 == len(cuts) {
			add(c, math.Inf(1), false, false, c+1)
		} else {
			add(c, cuts[i+1], false, false, (c+cuts[i+1])/2)
		}
	}
	var merged []bandRun
	for _, p := range pieces {
		if n := len(merged); n > 0 && merged[n-1].status == p.status {
			merged[n-1].hi, merged[n-1].hiIn = p.hi, p.hiIn
			continue
		}
		merged = append(merged, p)
	}
	return slices.DeleteFunc(merged, func(r bandRun) bool { return r.status == "" })
}

// thresholdValue formats a threshold in the metric's format, with the
// decimals it needs when it is finer than the format shows.
func thresholdValue(format string, v float64) string {
	need := 2
	for d := range 2 {
		s := v * math.Pow10(d)
		if math.Abs(s-math.Round(s)) < 1e-9 {
			need = d
			break
		}
	}
	for _, p := range []string{"percent", "number"} {
		if rest, ok := strings.CutPrefix(format, p); ok {
			if have, err := strconv.Atoi(rest); err == nil && need > have {
				return engine.Format(p+strconv.Itoa(need), v)
			}
		}
	}
	return engine.Format(format, v)
}

func pctText(n float64) string { return trimNumber(math.Abs(n), 1) + "%" }

func changeRangeText(r bandRun) string {
	switch {
	case math.IsInf(r.hi, 1):
		switch {
		case r.lo == 0:
			return "any improvement"
		case r.lo > 0 && r.loIn:
			return pctText(r.lo) + " better or more"
		case r.lo > 0:
			return "more than " + pctText(r.lo) + " better"
		case r.loIn:
			return "no more than " + pctText(r.lo) + " worse"
		}
		return "less than " + pctText(r.lo) + " worse"
	case math.IsInf(r.lo, -1):
		switch {
		case r.hi == 0 && r.hiIn:
			return "no change or worse"
		case r.hi == 0:
			return "any decline"
		case r.hi < 0 && r.hiIn:
			return pctText(r.hi) + " worse or more"
		case r.hi < 0:
			return "more than " + pctText(r.hi) + " worse"
		case r.hiIn:
			return "up to " + pctText(r.hi) + " better or worse"
		}
		return "less than " + pctText(r.hi) + " better or worse"
	case r.hi <= 0:
		if r.hi == 0 {
			return "up to " + pctText(r.lo) + " worse"
		}
		return pctText(r.hi) + " to " + pctText(r.lo) + " worse"
	case r.lo >= 0:
		if r.lo == 0 {
			return "up to " + pctText(r.hi) + " better"
		}
		return pctText(r.lo) + " to " + pctText(r.hi) + " better"
	}
	return "between " + pctText(r.lo) + " worse and " + pctText(r.hi) + " better"
}

// thresholdText is the sentence that decides a cell's status, as the web's
// thresholdText writes it at the focus surface (dashboard §3.5): "Green at
// 99.90% or better", "Lower is better · Yellow above 450 · Red above 600",
// "Lower is better · judged on change vs the prior month · Green: any
// improvement · …", prefixed "Reported quarterly" for coarse metrics. The
// rule is the cell's own (per-subject bands applied).
func thresholdText(m domain.Metric, rule domain.StatusRule, label func(string) string) string {
	var parts []string
	switch m.Frequency {
	case domain.FrequencyQuarterly:
		parts = append(parts, "Reported quarterly")
	case domain.FrequencyBiannual:
		parts = append(parts, "Reported twice a year")
	case domain.FrequencyAnnual:
		parts = append(parts, "Reported yearly")
	}
	chart := engine.ChartKind(m)
	direction := "Higher is better"
	if m.Direction == domain.DirectionLowerBetter {
		switch chart {
		case "days":
			direction = "Fewer days is better"
		case "money_plan":
			direction = "Under plan is fine"
		default:
			direction = "Lower is better"
		}
	}
	runs := bandRuns(ruleBands(rule))
	if rule.Type == domain.RuleChange {
		unit := map[domain.Frequency]string{domain.FrequencyMonthly: "month", domain.FrequencyQuarterly: "quarter",
			domain.FrequencyBiannual: "half", domain.FrequencyAnnual: "year"}[m.Frequency]
		against := "the prior " + cmp.Or(unit, "month")
		switch rule.Compare {
		case domain.ComparePriorYearAverage:
			against = "the prior year's average"
		case domain.CompareBaseline:
			against = "the baseline"
		}
		parts = append(parts, direction, "judged on change vs "+against)
		for i := len(runs) - 1; i >= 0; i-- {
			parts = append(parts, label(runs[i].status)+": "+changeRangeText(runs[i]))
		}
		return strings.Join(parts, " · ")
	}
	if m.Direction == domain.DirectionLowerBetter {
		parts = append(parts, direction)
	}
	return strings.Join(append(parts, bandClauses(runs, m.Format, m.Direction, chart, label)...), " · ")
}

func bandClauses(runs []bandRun, format string, dir domain.Direction, chart string, label func(string) string) []string {
	if len(runs) < 2 {
		return nil
	}
	value := func(v float64) string { return thresholdValue(format, v) }
	lowest, highest := runs[0], runs[len(runs)-1]
	bestOnly := chart == "uptime"
	pick := func(in bool, yes, no string) string {
		if in {
			return yes
		}
		return no
	}
	if dir != domain.DirectionLowerBetter {
		best := label(highest.status) + " " + pick(highest.loIn, "at "+value(highest.lo)+" or better", "above "+value(highest.lo))
		if bestOnly {
			return []string{best}
		}
		return []string{best, label(lowest.status) + " " + pick(lowest.hiIn, "at "+value(lowest.hi)+" or below", "below "+value(lowest.hi))}
	}
	if chart == "days" {
		best := label(lowest.status) + " " + pick(lowest.hiIn, "at "+value(lowest.hi)+" or fewer", "below "+value(lowest.hi))
		if bestOnly {
			return []string{best}
		}
		return []string{best, label(highest.status) + " " + pick(highest.loIn, "at "+value(highest.lo)+" or more", "above "+value(highest.lo))}
	}
	if bestOnly {
		return []string{label(lowest.status) + " " + pick(lowest.hiIn, "at "+value(lowest.hi)+" or below", "below "+value(lowest.hi))}
	}
	var out []string
	for _, r := range runs[1:] {
		out = append(out, label(r.status)+" "+pick(r.loIn, "at "+value(r.lo)+" or above", "above "+value(r.lo)))
	}
	return out
}
