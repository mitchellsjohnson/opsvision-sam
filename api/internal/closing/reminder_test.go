package closing

import (
	"testing"
	"time"

	"opsvision/internal/domain"
)

func day(y int, m time.Month, d int) domain.Date {
	return domain.Date{Time: time.Date(y, m, d, 0, 0, 0, 0, time.UTC)}
}

func TestPreviousBusinessDay(t *testing.T) {
	for _, c := range []struct{ in, want domain.Date }{
		{day(2026, 11, 11), day(2026, 11, 10)}, // Wed -> Tue
		{day(2026, 11, 9), day(2026, 11, 6)},   // Mon -> Fri
		{day(2026, 11, 8), day(2026, 11, 6)},   // Sun -> Fri
	} {
		if got := PreviousBusinessDay(c.in); !got.Equal(c.want.Time) {
			t.Errorf("PreviousBusinessDay(%s) = %s, want %s", c.in, got, c.want)
		}
	}
}

func TestReminderStage(t *testing.T) {
	due := day(2026, 11, 12) // Thursday
	for _, c := range []struct {
		today domain.Date
		want  Stage
		ok    bool
	}{
		{day(2026, 11, 10), "", false},
		{day(2026, 11, 11), StageUpcoming, true},
		{day(2026, 11, 12), StageDue, true},
		{day(2026, 11, 13), StageOverdue, true},
		{day(2026, 11, 14), StageOverdue, true}, // Saturday after the first overdue day
		{day(2026, 11, 19), StageOverdue, true}, // 5th business day after
		{day(2026, 11, 20), "", false},
	} {
		got, ok := ReminderStage(due, c.today)
		if got != c.want || ok != c.ok {
			t.Errorf("ReminderStage(%s, %s) = %q, %v; want %q, %v", due, c.today, got, ok, c.want, c.ok)
		}
	}
	// A due Friday: the weekend after it is still the due stage, overdue starts Monday.
	fri := day(2026, 11, 13)
	if s, _ := ReminderStage(fri, day(2026, 11, 14)); s != StageDue {
		t.Errorf("Saturday after a Friday due date: %q", s)
	}
	if s, _ := ReminderStage(fri, day(2026, 11, 16)); s != StageOverdue {
		t.Errorf("Monday after a Friday due date: %q", s)
	}
	// A due Monday: the upcoming stage starts the Friday before.
	mon := day(2026, 11, 16)
	if s, ok := ReminderStage(mon, day(2026, 11, 13)); !ok || s != StageUpcoming {
		t.Errorf("Friday before a Monday due date: %q, %v", s, ok)
	}
}
