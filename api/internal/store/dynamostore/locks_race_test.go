package dynamostore

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"opsvision/internal/domain"
	"opsvision/internal/period"
	"opsvision/internal/store"
)

// lockBeforeCommit runs before once, ahead of the first transaction, so after
// PutDataPoints has read and planned and before anything commits.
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

// relockAfterRead replaces a lock right after GetItem reads it, so a lock
// read before its delete is no longer the lock the delete removes. removed is
// the item DeleteItem actually took out.
type relockAfterRead struct {
	*memDynamo
	relock  func()
	removed avMap
}

func (d *relockAfterRead) GetItem(ctx context.Context, in *dynamodb.GetItemInput, opts ...func(*dynamodb.Options)) (*dynamodb.GetItemOutput, error) {
	out, err := d.memDynamo.GetItem(ctx, in, opts...)
	if f := d.relock; f != nil && err == nil && out.Item != nil {
		d.relock = nil
		f()
	}
	return out, err
}

func (d *relockAfterRead) DeleteItem(ctx context.Context, in *dynamodb.DeleteItemInput, opts ...func(*dynamodb.Options)) (*dynamodb.DeleteItemOutput, error) {
	all := *in
	all.ReturnValues = types.ReturnValueAllOld
	out, err := d.memDynamo.DeleteItem(ctx, &all, opts...)
	if err != nil {
		return nil, err
	}
	d.removed = out.Attributes
	if in.ReturnValues != types.ReturnValueAllOld {
		return &dynamodb.DeleteItemOutput{}, nil
	}
	return out, nil
}

func TestDeletePeriodLockReturnsTheLockItRemoved(t *testing.T) {
	ctx := context.Background()
	d := &relockAfterRead{memDynamo: newMemDynamo()}
	s := New(d, "mem-table")
	first := domain.PeriodLock{ScorecardID: "sc", Period: testPeriod, LockedBy: "admin-1", LockedAt: testAt}
	if _, _, err := s.PutPeriodLock(ctx, "t1", first); err != nil {
		t.Fatal(err)
	}
	d.relock = func() {
		if _, err := d.memDynamo.DeleteItem(ctx, &dynamodb.DeleteItemInput{TableName: &s.table, Key: s.keyOf(tenantPK("t1"), periodLockSK("sc", testPeriod))}); err != nil {
			t.Fatal(err)
		}
		second := domain.PeriodLock{ScorecardID: "sc", Period: testPeriod, LockedBy: "admin-2", LockedAt: testAt.Add(time.Minute), Reason: "relocked"}
		if _, _, err := s.PutPeriodLock(ctx, "t1", second); err != nil {
			t.Fatal(err)
		}
	}

	got, ok, err := s.DeletePeriodLock(ctx, "t1", "sc", testPeriod)
	if err != nil || !ok {
		t.Fatalf("DeletePeriodLock: ok = %v, err = %v; want the lock removed", ok, err)
	}
	item, err := unmarshal[periodLockItem](d.removed)
	if err != nil {
		t.Fatal(err)
	}
	want, err := item.domain()
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("DeletePeriodLock returned %+v, but removed %+v", got, want)
	}
	if left, err := s.ListPeriodLocks(ctx, "t1", "sc"); err != nil || len(left) != 0 {
		t.Errorf("locks after delete = %+v, err = %v; want none", left, err)
	}
}
