package httpapi

import "context"

func (s *Server) GetEntryTemplate(context.Context, GetEntryTemplateRequestObject) (GetEntryTemplateResponseObject, error) {
	return nil, errNotImplemented
}

func (s *Server) CreateEntryImport(context.Context, CreateEntryImportRequestObject) (CreateEntryImportResponseObject, error) {
	return nil, errNotImplemented
}

func (s *Server) PreviewEntryImport(context.Context, PreviewEntryImportRequestObject) (PreviewEntryImportResponseObject, error) {
	return nil, errNotImplemented
}

func (s *Server) ApplyEntryImport(context.Context, ApplyEntryImportRequestObject) (ApplyEntryImportResponseObject, error) {
	return nil, errNotImplemented
}
