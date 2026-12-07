package httpapi

import "context"

// GetCloseConfig implements StrictServerInterface.
func (s *Server) GetCloseConfig(ctx context.Context, req GetCloseConfigRequestObject) (GetCloseConfigResponseObject, error) {
	return GetCloseConfig200JSONResponse{Metrics: []MetricCloseConfig{}}, nil
}

// PutCloseConfig implements StrictServerInterface.
func (s *Server) PutCloseConfig(ctx context.Context, req PutCloseConfigRequestObject) (PutCloseConfigResponseObject, error) {
	return PutCloseConfig200JSONResponse{Metrics: []MetricCloseConfig{}}, nil
}

// AssignCloseOwners implements StrictServerInterface.
func (s *Server) AssignCloseOwners(ctx context.Context, req AssignCloseOwnersRequestObject) (AssignCloseOwnersResponseObject, error) {
	return AssignCloseOwners200JSONResponse{Config: CloseConfig{Metrics: []MetricCloseConfig{}}}, nil
}
