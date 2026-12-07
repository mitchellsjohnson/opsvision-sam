package domain

import (
	"time"

	"opsvision/internal/period"
)

// MaxLockReasonRunes bounds a lock's reason.
const MaxLockReasonRunes = 280

// PeriodLock is one locked month of a scorecard. Only admins can change the
// data of a locked month, and automatic recalculation leaves it unchanged.
// Period is always month grain.
type PeriodLock struct {
	ScorecardID string        `json:"scorecardId"`
	Period      period.Period `json:"period"`
	LockedBy    string        `json:"lockedBy"`
	LockedAt    time.Time     `json:"lockedAt"`
	Reason      string        `json:"reason"`
}
