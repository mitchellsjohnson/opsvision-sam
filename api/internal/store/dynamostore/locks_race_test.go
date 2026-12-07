package dynamostore

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"

	"opsvision/internal/domain"
	"opsvision/internal/period"
	"opsvision/internal/store"
)

// lockBeforeCommit is memDynamo running before once, just ahead of the first
// transaction: after PutDataPoints has planned and read, before it commits.
type lockBeforeCommit struct {
	*memDynamo
	before func()
}

func (d *lockBeforeCommit) TransactWriteItems(ctx context.Context, in *dynamodb.TransactWriteItemsInput, opts ...func(*dynamodb.Options)) (*dynamodb.TransactWriteItemsOutput, error) {
	if f := d.before; f != nil {
		d.before = nil
		f()
	}
	return d.memDynamo.TransactWriteItems(ctx, in, opts...)
}

func TestPutDataPointsRefusesAMonthLockedBetweenReadAndCommit(t *testing.T) {
	ctx := context.Background()
	for _, guarded := range []bool{true, false} {
		d := &lockBeforeCommit{memDynamo: newMemDynamo()}
		s := New(d, "mem-table")
		s.backoff = 0
		d.before = func() {
			if _, _, err := s.PutPeriodLock(ctx, "t1", domain.PeriodLock{ScorecardID: "sc", Period: testPeriod, LockedBy: "admin-1", LockedAt: testAt}); err != nil {
				t.Fatal(err)
			}
		}
		var guards []store.WriteGuard
		if guarded {
			guards = []store.WriteGuard{store.RequireUnlocked}
		}
		_, err := s.PutDataPoints(ctx, "t1", "sc", []store.DataWrite{{Point: testPoint("m1", 7), ExpectedRevision: store.MustNotExist}}, guards...)
		pts, _, lerr := s.ListData(ctx, "t1", "sc", []int{testPeriod.FY})
		if lerr != nil {
			t.Fatal(lerr)
		}
		if d.before != nil {
			t.Fatal("the lock was never stored before the commit")
		}

		if !guarded {
			if err != nil || len(pts) != 1 {
				t.Errorf("unguarded write after the lock: err = %v, stored = %+v; want it saved", err, pts)
			}
			continue
		}
		var le *store.PeriodLockedError
		if !errors.As(err, &le) || !slices.Equal(le.Months, []period.Period{testPeriod}) {
			t.Errorf("guarded write into a month locked before its commit: err = %v, want *store.PeriodLockedError naming %s", err, testPeriod)
		}
		if len(pts) != 0 {
			t.Errorf("guarded write stored %+v, want nothing", pts)
		}
	}
}
