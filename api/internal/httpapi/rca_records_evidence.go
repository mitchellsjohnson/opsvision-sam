package httpapi

import (
	"fmt"
	"slices"
	"strings"

	"opsvision/internal/domain"
	"opsvision/internal/engine"
	"opsvision/internal/period"
	"opsvision/internal/rca"
	"opsvision/internal/recordimport"
	"opsvision/internal/records"
)

// recordsEvidence sets the records behind a derived cell (spec §6): a
// ratio's misses (priority, then days late), a money plan's overruns, a
// change rule's changes against the compared period, or the largest
// contributions; and, at a leaf, whether the value was typed.
func (e *explainer) recordsEvidence(out *CellAttribution, gin *rca.GapInput, v domain.MethodologyVersion, m domain.Metric, subject string, per, month period.Period, leaf bool) error {
	measures := derivedMeasuresOf(v, m)
	if len(measures) == 0 {
		return nil
	}
	byKey := map[string]domain.Measure{}
	for _, ms := range measures {
		byKey[ms.Key] = ms
	}
	leaves := map[string]bool{}
	for _, id := range cellSubjects(e.in, subject, month, m.RollItemsToOrg) {
		if e.acc.canRead(id, []string{m.Key}, month) {
			leaves[id] = true
		}
	}
	subjectOf := map[[2]string]string{}
	contribs := func(ms domain.Measure, q period.Period) ([]records.Contribution, int, error) {
		ds, err := e.deriveOf(v, ms, q)
		if err != nil {
			return nil, 0, err
		}
		var cs []records.Contribution
		pending := 0
		for _, d := range ds {
			if !leaves[d.SubjectID] {
				continue
			}
			pending += d.Pending
			for _, c := range d.Contributions {
				subjectOf[[2]string{c.Source, c.ExternalID}] = d.SubjectID
				cs = append(cs, c)
			}
		}
		return cs, pending, nil
	}
	if leaf {
		for _, dp := range e.in.Data {
			if dp.SubjectID == subject && dp.Period == per && dp.Source != domain.SourceRecords {
				if _, ok := byKey[dp.MeasureKey]; ok {
					typed := true
					out.Typed = &typed
				}
			}
		}
	}
	num, den, ratio := rca.RatioParts(m.Formula)
	numM, numOK := byKey[num]
	denM, denOK := byKey[den]
	cell := gin.Cell
	per1 := 1.0
	unit := ""
	if ratio {
		if c, ok := cell.Components[den]; ok && c > 0 {
			per1 = c
		}
		if i := slices.IndexFunc(v.Content.Measures, func(ms domain.Measure) bool { return ms.Key == den }); i >= 0 && v.Content.Measures[i].Unit == "days" {
			unit = " a day"
		}
	}
	var ranked []rca.Ranked
	switch {
	case m.Rule.Type == domain.RuleChange && numOK:
		cur, _, err := contribs(numM, per)
		if err != nil {
			return err
		}
		var prior []records.Contribution
		if m.Rule.Compare == domain.ComparePriorPeriod {
			if prior, _, err = contribs(numM, e.in.Cal.Prev(per)); err != nil {
				return err
			}
		}
		ranked = rca.RankChange(cur, prior, per1)
	case ratio && numOK && denOK && engine.ChartKind(m) == "money_plan":
		actual, _, err := contribs(numM, per)
		if err != nil {
			return err
		}
		planned, _, err := contribs(denM, per)
		if err != nil {
			return err
		}
		ranked = rca.RankOverPlan(rca.PlanOverruns(planned, actual))
	case ratio && numOK && denOK && strings.HasPrefix(m.Format, "percent") && m.Direction != domain.DirectionLowerBetter:
		met, _, err := contribs(numM, per)
		if err != nil {
			return err
		}
		all, pending, err := contribs(denM, per)
		if err != nil {
			return err
		}
		// A record can count more than once in a period (two commitments due
		// in it), so misses are the denominator's entries beyond what the
		// numerator counts per record, met ones matched first.
		hits := map[[2]string]int{}
		for _, c := range met {
			if c.Amount > 0 {
				hits[[2]string{c.Source, c.ExternalID}]++
			}
		}
		missed := func(c records.Contribution) bool {
			return c.Reason == records.ReasonMissed || c.Reason == records.ReasonSlipped
		}
		var misses []records.Contribution
		denominator := 0
		for _, late := range []bool{false, true} {
			for _, c := range all {
				if c.Amount <= 0 || missed(c) != late {
					continue
				}
				denominator++
				if id := [2]string{c.Source, c.ExternalID}; hits[id] > 0 {
					hits[id]--
					continue
				}
				misses = append(misses, c)
			}
		}
		rt, _ := e.recordType(denM.Derive.RecordType)
		noun := rca.Nouns(rt.Name, "record").Many
		ranked = rca.RankRatio(misses, rt.AllPriorities())
		for i := range ranked {
			ranked[i].ImpactDisplay = ""
		}
		gin.Records = &rca.RecordSummary{Noun: noun, Misses: len(misses), Denominator: denominator}
		summary := fmt.Sprintf("%d of %d %s missed", len(misses), denominator, noun)
		if pending > 0 && per.Grain == period.Month {
			summary += fmt.Sprintf(" · %d still due this month", pending)
		}
		out.RecordsSummary = &summary
	default:
		ms := measures[0]
		if numOK {
			ms = numM
		}
		cs, _, err := contribs(ms, per)
		if err != nil {
			return err
		}
		ranked = rca.RankAmounts(per1, cs)
	}
	for _, r := range ranked {
		var impact *string
		if r.ImpactDisplay != "" {
			s := r.ImpactDisplay + unit
			impact = &s
		}
		out.Records = append(out.Records, apiRecord(r.C, subjectOf[[2]string{r.C.Source, r.C.ExternalID}], r.Note, impact))
	}
	return nil
}

// apiRecord is a record as the card shows it: its imported text cut and its
// link kept only if it is plain HTTPS.
func apiRecord(c records.Contribution, subject, note string, impact *string) RcaRecord {
	out := apiContribution(c, subject)
	out.ExternalId = rca.ClipID(out.ExternalId, importedKeyRunes)
	out.Title, out.Priority = rca.Clip(out.Title, importedTitleRunes), rca.Clip(out.Priority, importedTagRunes)
	out.Url = httpsOnly(out.Url)
	return RcaRecord{Contribution: out, Note: note, ImpactDisplay: impact}
}

// deriveOf derives measure ms for period per once per request.
func (e *explainer) deriveOf(v domain.MethodologyVersion, ms domain.Measure, per period.Period) ([]records.Derived, error) {
	k := deriveKey{v.ID, ms.Key, per}
	if d, ok := e.derived[k]; ok {
		return d, nil
	}
	if e.din == nil {
		din, err := recordimport.LoadDeriveInput(e.ctx, e.s.store, e.tenant, e.sc)
		if err != nil {
			return nil, err
		}
		e.din = &din
	}
	d, err := records.Derive(*e.din, ms, []period.Period{per})
	if err != nil {
		d = nil // one bad rule leaves its records out; the value stands
	}
	e.derived[k] = d
	return d, nil
}

func (e *explainer) recordType(id string) (domain.RecordType, bool) {
	if e.din == nil {
		return domain.RecordType{}, false
	}
	i := slices.IndexFunc(e.din.Types, func(rt domain.RecordType) bool { return rt.ID == id })
	if i < 0 {
		return domain.RecordType{}, false
	}
	return e.din.Types[i], true
}
