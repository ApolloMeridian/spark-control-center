package service

import (
	"context"
	"fmt"
	"spark-control-center/backend/internal/domain"
	"spark-control-center/backend/internal/kube"
	"strings"
)

func (s *Service) BatchPreview(ctx context.Context, operation string, items []domain.BatchActionItem) ([]domain.BatchActionItem, error) {
	result := make([]domain.BatchActionItem, 0, len(items))
	for _, item := range items {
		ref := item.Name
		if item.UID != "" {
			ref = "uid:" + item.UID
		}
		object, saved, err := s.resolveApplication(ctx, item.Namespace, ref)
		item.Reason = ""
		if err == nil && saved == nil {
			if item.UID != "" && item.Name != kube.String(object, "metadata", "name") {
				err = fmt.Errorf("application identity changed")
			}
			item.Name = kube.String(object, "metadata", "name")
			item.UID = kube.String(object, "metadata", "uid")
		}
		state := normalizedState(kube.String(object, "status", "applicationState", "state"))
		if err != nil {
			item.Allowed = false
			item.Reason = err.Error()
		} else if saved != nil {
			item.Allowed = false
			item.Reason = "application instance is archived"
		} else if operation == "kill" && !containsString([]string{"RUNNING", "SUBMITTED"}, state) {
			item.Allowed = false
			item.Reason = "application is not running or submitted"
		} else if operation == "delete" && !terminalState(state) {
			item.Allowed = false
			item.Reason = "application is not terminal"
		} else {
			item.Allowed = true
		}
		result = append(result, item)
	}
	return result, nil
}

func (s *Service) BatchExecute(ctx context.Context, operation, operator, reason string, items []domain.BatchActionItem) (domain.BatchActionResult, error) {
	preview, err := s.BatchPreview(ctx, operation, items)
	if err != nil {
		return domain.BatchActionResult{}, err
	}
	result := domain.BatchActionResult{Operation: strings.ToUpper(operation), Items: []domain.OperationAudit{}}
	for _, item := range preview {
		if !item.Allowed {
			audit := domain.NewOperationAudit(newID(), item.Namespace, item.Name, operator, strings.ToUpper(operation), reason, "FAILED", item.Reason)
			_ = s.persistAudit(ctx, audit)
			result.Items = append(result.Items, audit)
			continue
		}
		ref := item.Name
		if item.UID != "" {
			ref = "uid:" + item.UID
		}
		var audit domain.OperationAudit
		if operation == "kill" {
			audit, err = s.KillApplication(ctx, item.Namespace, ref, operator, reason)
		} else {
			audit, err = s.DeleteApplication(ctx, item.Namespace, ref, operator, reason)
		}
		if err != nil && audit.ID == "" {
			audit = domain.NewOperationAudit(newID(), item.Namespace, item.Name, operator, strings.ToUpper(operation), reason, "FAILED", err.Error())
			_ = s.persistAudit(ctx, audit)
		}
		result.Items = append(result.Items, audit)
	}
	return result, nil
}
