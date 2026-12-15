package workflow

import (
	"context"
	"encoding/json"
	"github.com/jackc/pgx/v5"
	"spark-control-center/backend/internal/domain"
)

// Project access and every node namespace in the saved version are required.
// The list never transports task manifests. Fetch a single run for the DAG.
func (s *Service) QueryRuns(ctx context.Context, u domain.User, project string, tasks bool, f domain.PageFilter) (domain.Page[json.RawMessage], error) {
	out := domain.Page[json.RawMessage]{Items: []json.RawMessage{}}
	err := s.readTransaction(ctx, func(tx pgx.Tx) error {
		if err := projectAccess(ctx, tx, u, project); err != nil {
			return err
		}
		selectData, join, alias := "r.data-'snapshot'-'tasks'", "", "r"
		if tasks {
			selectData, join, alias = "t.data-'manifest'", " JOIN workflow_task_runs t ON t.run_id=r.id AND t.project_id=r.project_id ", "t"
		} else if f.ID != "" {
			selectData = "r.data"
		}
		rows, err := tx.Query(ctx, `SELECT `+selectData+`,count(*) OVER() FROM workflow_runs r `+join+`
 WHERE r.project_id=$1 AND (coalesce(cardinality($2::text[]),0)=0 OR
 (jsonb_typeof(r.data->'snapshot'->'nodes')='array' AND NOT EXISTS (
 SELECT 1 FROM jsonb_array_elements(r.data->'snapshot'->'nodes') n
 WHERE NOT coalesce((n->>'namespace')=ANY($2),false))))
 AND ($3='' OR r.workflow_id=$3) AND ($4='' OR `+alias+`.state=$4)
 AND ($5='' OR r.data->>'trigger'=$5) AND ($6='' OR strpos(r.data->>'createdBy',$6)>0)
 AND ($7::timestamptz IS NULL OR r.created_at>=$7) AND ($8::timestamptz IS NULL OR r.created_at<=$8)
 AND ($9='' OR r.id=$9)
 ORDER BY r.created_at DESC,`+alias+`.id DESC LIMIT $10 OFFSET $11`, project, u.Namespaces, f.Workflow, f.Result, f.Trigger, f.Operator, f.From, f.To, f.ID, f.Size, (f.Page-1)*f.Size)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var raw json.RawMessage
			if err := rows.Scan(&raw, &out.Total); err != nil {
				return err
			}
			out.Items = append(out.Items, raw)
		}
		return rows.Err()
	})
	return out, err
}

func (s *Service) RunCounts(ctx context.Context, u domain.User, project string) (map[string]int, error) {
	var active, success int
	err := s.readTransaction(ctx, func(tx pgx.Tx) error {
		if err := projectAccess(ctx, tx, u, project); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT count(*) FILTER(WHERE state NOT IN ('succeeded','failed','cancelled','discarded')), count(*) FILTER(WHERE state='succeeded')
 FROM workflow_runs r WHERE r.project_id=$1 AND (coalesce(cardinality($2::text[]),0)=0 OR
 (jsonb_typeof(r.data->'snapshot'->'nodes')='array' AND NOT EXISTS (
 SELECT 1 FROM jsonb_array_elements(r.data->'snapshot'->'nodes') n
 WHERE NOT coalesce((n->>'namespace')=ANY($2),false))))`, project, u.Namespaces).Scan(&active, &success)
	})
	return map[string]int{"active": active, "success": success}, err
}
