package store

import (
	"context"
	"spark-control-center/backend/internal/domain"
	"time"
)

// Apply tenant and namespace restrictions before pagination, including jobs
// with an outstanding submit intent and no workflow_resources binding yet.
func (s *PostgresStore) QueryAudit(ctx context.Context, u domain.User, f domain.PageFilter) (domain.Page[domain.OperationAudit], error) {
	out := domain.Page[domain.OperationAudit]{Items: []domain.OperationAudit{}}
	tenant := u.TenantID
	if tenant == "" {
		tenant = "default"
	}
	rows, err := s.pool.Query(ctx, `
 WITH blocked AS (
 SELECT namespace,application_name FROM workflow_resources WHERE tenant_id<>$1
 UNION ALL
 SELECT t.data->>'namespace',t.data->>'applicationName' FROM workflow_task_runs t
 JOIN projects p ON p.id=t.project_id WHERE p.tenant_id<>$1 AND t.state IN ('submitting','running')
 AND EXISTS(SELECT 1 FROM workflow_effects e WHERE e.task_id=t.id AND e.attempt=(t.data->>'attempt')::integer AND e.kind='submit' AND e.state<>'completed')
 )
 SELECT id,application_name,namespace,operator_name,operation,reason,occurred_at,result,message,tenant_id,sql_details,count(*) OVER()
 FROM operation_audit a
 WHERE (tenant_id='' OR tenant_id=$1)
 AND (namespace='' OR coalesce(cardinality($2::text[]),0)=0 OR namespace=ANY($2))
 AND (namespace='' OR application_name='' OR NOT EXISTS(SELECT 1 FROM blocked b WHERE b.namespace=a.namespace AND b.application_name=a.application_name))
 AND ($3='' OR operator_name=$3) AND ($4='' OR operation=$4) AND ($5='' OR result=$5)
 AND ($6::timestamptz IS NULL OR occurred_at>=$6) AND ($7::timestamptz IS NULL OR occurred_at<=$7)
 AND ($8='' OR strpos(lower(concat_ws(' ',id,application_name,namespace,operator_name,operation,result,reason,message,tenant_id,sql_details::text)),lower($8))>0)
 ORDER BY occurred_at DESC,id DESC LIMIT $9 OFFSET $10`, tenant, u.Namespaces, f.Operator, f.Operation, f.Result, f.From, f.To, f.Query, f.Size, (f.Page-1)*f.Size)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var x domain.OperationAudit
		var t time.Time
		if err := rows.Scan(&x.ID, &x.ApplicationName, &x.Namespace, &x.Operator, &x.Operation, &x.Reason, &t, &x.Result, &x.Message, &x.TenantID, &x.SQLDetails, &out.Total); err != nil {
			return out, err
		}
		x.Timestamp = t.UTC().Format(time.RFC3339Nano)
		out.Items = append(out.Items, x)
	}
	return out, rows.Err()
}
