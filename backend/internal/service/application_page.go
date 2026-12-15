package service

import (
	"context"
	"spark-control-center/backend/internal/domain"
	"spark-control-center/backend/internal/kube"
)

func (s *Service) QueryApplications(ctx context.Context, q domain.ApplicationQuery) (domain.ApplicationList, error) {
	q.Namespaces = allowedNamespaces(s.config.Namespaces, q.Namespaces)
	if index, ok := s.audits.(interface {
		QueryLiveApplications(context.Context, domain.ApplicationQuery) (domain.ApplicationList, error)
	}); ok {
		return index.QueryLiveApplications(ctx, q)
	}
	return domain.ApplicationList{}, &kube.APIError{StatusCode: 503, Message: "application query index is unavailable"}
}

func (s *Service) QueryAudit(ctx context.Context, user domain.User, f domain.PageFilter) (domain.Page[domain.OperationAudit], error) {
	if index, ok := s.audits.(interface {
		QueryAudit(context.Context, domain.User, domain.PageFilter) (domain.Page[domain.OperationAudit], error)
	}); ok {
		return index.QueryAudit(ctx, user, f)
	}
	return domain.Page[domain.OperationAudit]{}, &kube.APIError{StatusCode: 503, Message: "audit index unavailable"}
}
