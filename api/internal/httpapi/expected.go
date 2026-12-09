package httpapi

import (
	"opsvision/internal/closing"
	"opsvision/internal/domain"
	"opsvision/internal/engine"
	"opsvision/internal/entryimport"
	"opsvision/internal/period"
)

type reportedAt struct {
	levels, kinds map[string]bool
}

func reportedAtOf(m domain.Metric) reportedAt {
	r := reportedAt{levels: map[string]bool{}, kinds: map[string]bool{}}
	for _, s := range m.ReportedAt {
		switch s.Kind {
		case domain.SubjectLevel:
			r.levels[s.ID] = true
		case domain.SubjectItemKind:
			r.kinds[s.ID] = true
		}
	}
	return r
}

func (r reportedAt) has(s entrySubject) bool {
	return (s.level != "" && r.levels[s.level]) || (s.kind != "" && r.kinds[s.kind])
}

type expectedPoint struct {
	metric     domain.Metric
	metricIdx  int
	subject    entrySubject
	dataPeriod period.Period
	measures   []string
}

func expectedPoints(in *engine.Input, vi *versionIndex, month period.Period) []expectedPoint {
	subjects := entrySubjects(in, month)
	var out []expectedPoint
	for mi, m := range vi.v.Content.Metrics {
		dp, ok := closing.DataPeriod(in.Cal, m, month)
		if !ok || len(vi.idents[m.Key]) == 0 {
			continue
		}
		r := reportedAtOf(m)
		for _, sub := range subjects {
			if r.has(sub) {
				out = append(out, expectedPoint{metric: m, metricIdx: mi, subject: sub, dataPeriod: dp, measures: vi.idents[m.Key]})
			}
		}
	}
	return out
}

func entryEditable(acc *access, vi *versionIndex, admin bool, measure, subjectID string, month period.Period) bool {
	return writeDenial(acc, vi, admin, subjectID, measure, month) == entryimport.Allowed
}
