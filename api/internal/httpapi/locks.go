package httpapi

import "context"

func (s *Server) ListPeriodLocks(ctx context.Context, req ListPeriodLocksRequestObject) (ListPeriodLocksResponseObject, error) {
	return nil, errNotImplemented
}

func (s *Server) LockPeriod(ctx context.Context, req LockPeriodRequestObject) (LockPeriodResponseObject, error) {
	return nil, errNotImplemented
}

func (s *Server) UnlockPeriod(ctx context.Context, req UnlockPeriodRequestObject) (UnlockPeriodResponseObject, error) {
	return nil, errNotImplemented
}
