package store

import (
	"context"
	"crypto/sha256"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"spark-control-center/backend/internal/domain"
)

const capacitySchema = `
CREATE TABLE IF NOT EXISTS capacity_ticks(at timestamptz PRIMARY KEY);
CREATE TABLE IF NOT EXISTS capacity_samples(
 at timestamptz NOT NULL, ns text NOT NULL, uid text NOT NULL, app text NOT NULL,
 tenant text NOT NULL, actor text NOT NULL, image text NOT NULL, workflow text NOT NULL, role text NOT NULL,
 pods int NOT NULL, cpu float8 NOT NULL, mem float8 NOT NULL, used_cpu float8, used_mem float8,
 peak_cpu float8, peak_mem float8, PRIMARY KEY(at,ns,uid,role));
CREATE INDEX IF NOT EXISTS capacity_ns_time ON capacity_samples(ns,at);
CREATE TABLE IF NOT EXISTS capacity_pools(
 at timestamptz NOT NULL,pool text NOT NULL,cpu float8,mem float8,free_cpu float8,free_mem float8,
 req_cpu float8 NOT NULL,req_mem float8 NOT NULL,used_cpu float8,used_mem float8, PRIMARY KEY(at,pool));
CREATE TABLE IF NOT EXISTS capacity_engines(
 at timestamptz NOT NULL,engine text NOT NULL,drivers int NOT NULL,executors int NOT NULL,
 cpu float8 NOT NULL,mem float8 NOT NULL,PRIMARY KEY(at,engine));
CREATE INDEX IF NOT EXISTS capacity_engine_time ON capacity_engines(engine,at);`

// Claim a minute and its samples in one transaction. A failed writer leaves no partial bucket.
func (s *PostgresStore) SampleCapacity(ctx context.Context, namespaces []string, days int, pools map[string]*domain.PoolAllocation, engines map[string]domain.EngineUsage) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var at time.Time
	err = tx.QueryRow(ctx, `INSERT INTO capacity_ticks VALUES(date_trunc('minute',now())) ON CONFLICT DO NOTHING RETURNING at`).Scan(&at)
	if err == pgx.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `WITH apps AS (
 SELECT l.*,COALESCE(r.data->'snapshot'->>'name',r.workflow_id,'') AS flow
 FROM live_applications l JOIN application_collections c USING(namespace)
 LEFT JOIN workflow_task_runs t ON t.id=l.payload->>'workflowTaskId'
 LEFT JOIN workflow_runs r ON r.id=t.run_id
 WHERE l.state='RUNNING' AND l.namespace=ANY($2) AND c.collected_at>=now()-interval '30 seconds'
 AND l.tenant_id IS NOT NULL
 AND NOT EXISTS (SELECT 1 FROM workflow_resources w WHERE w.namespace=l.namespace AND w.application_name=l.application_name AND l.tenant_id<>w.tenant_id)
), pods AS (
 SELECT a.*,p.role,p.res FROM apps a CROSS JOIN LATERAL(
 SELECT 'driver'::text AS role,a.payload->'driver' AS res
 UNION ALL SELECT 'executor',x->'resources' FROM jsonb_array_elements(nullif(a.payload->'executors','null'::jsonb)) x WHERE x->>'state'='RUNNING'
 ) p
)
INSERT INTO capacity_samples
SELECT $1,namespace,application_id,application_name,tenant_id,owner_name,COALESCE(payload->>'image',''),flow,role,count(*),
 sum((res#>>'{request,cpu}')::float8),sum((res#>>'{request,memoryGiB}')::float8),
 CASE WHEN bool_and(res#>>'{current,cpu}' IS NOT NULL) THEN sum((res#>>'{current,cpu}')::float8) END,
 CASE WHEN bool_and(res#>>'{current,memoryGiB}' IS NOT NULL) THEN sum((res#>>'{current,memoryGiB}')::float8) END,
 max((res#>>'{current,cpu}')::float8),max((res#>>'{current,memoryGiB}')::float8)
 FROM pods GROUP BY namespace,application_id,application_name,tenant_id,owner_name,payload->>'image',flow,role`, at, namespaces)
	if err != nil {
		return err
	}
	batch := &pgx.Batch{}
	for name, p := range pools {
		if p == nil {
			continue
		}
		var cpu, mem, fc, fm, uc, um any
		if p.Capacity != nil && p.Remaining != nil {
			cpu, mem = p.Capacity.CPU, p.Capacity.MemoryGiB
			fc, fm = p.Remaining.CPU, p.Remaining.MemoryGiB
		}
		if p.NodeUsed != nil {
			uc, um = p.NodeUsed.CPU, p.NodeUsed.MemoryGiB
		}
		batch.Queue(`INSERT INTO capacity_pools VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`, at, name, cpu, mem, fc, fm, p.OtherRequested.CPU, p.OtherRequested.MemoryGiB, uc, um)
	}
	for key, e := range engines {
		batch.Queue(`INSERT INTO capacity_engines VALUES($1,$2,$3,$4,$5,$6)`, at, key, e.Engines, e.Executors, e.Request.CPU, e.Request.MemoryGiB)
	}
	cutoff := at.AddDate(0, 0, -days)
	for _, table := range []string{"capacity_samples", "capacity_pools", "capacity_engines", "capacity_ticks"} {
		batch.Queue("DELETE FROM "+table+" WHERE ctid IN (SELECT ctid FROM "+table+" WHERE at<$1 ORDER BY at LIMIT 10000)", cutoff)
	}
	if err = tx.SendBatch(ctx, batch).Close(); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func amount(cpu, mem *float64) *domain.ResourceAmount {
	if cpu == nil || mem == nil {
		return nil
	}
	return &domain.ResourceAmount{CPU: *cpu, MemoryGiB: *mem}
}

const sampleFilter = ` FROM capacity_samples WHERE at>=$1 AND at<=$2 AND ns=ANY($3)
 AND (tenant='' OR tenant=$4)
 AND ($5='' OR strpos(lower(actor),lower($5))>0) AND ($6='' OR strpos(lower(image),lower($6))>0)
 AND ($7='' OR ($7='workflow' AND workflow<>'') OR ($7='direct' AND workflow=''))
 AND ($8='' OR strpos(lower(workflow),lower($8))>0)`

func (s *PostgresStore) Capacity(ctx context.Context, f domain.CapacityFilter) (domain.CapacityReport, error) {
	d := domain.CapacityReport{Points: []domain.CapacityPoint{}, Groups: []domain.CapacityGroup{}, Pools: []domain.CapacityPool{}}
	d.BucketMinutes = max(1, int(f.To.Sub(f.From).Minutes()/240)+1)
	args := []any{f.From, f.To, f.Namespaces, f.User.TenantID, f.Owner, f.Image, f.Source, f.Workflow}
	rows, err := s.pool.Query(ctx, `WITH by_minute AS (
 SELECT at,sum(cpu) cpu,sum(mem) mem,
 CASE WHEN count(used_cpu)=count(*) THEN sum(used_cpu) END uc,
 CASE WHEN count(used_mem)=count(*) THEN sum(used_mem) END um`+sampleFilter+` GROUP BY at)
 SELECT date_bin(make_interval(mins=>$9),at,$1),avg(cpu),avg(mem),avg(uc),avg(um),max(uc),max(um),count(*),count(uc)
 FROM by_minute GROUP BY 1 ORDER BY 1`, append(args, d.BucketMinutes)...)
	if err != nil {
		return d, err
	}
	for rows.Next() {
		var p domain.CapacityPoint
		var uc, um, pc, pm *float64
		if err = rows.Scan(&p.At, &p.Request.CPU, &p.Request.MemoryGiB, &uc, &um, &pc, &pm, &p.Samples, &p.Complete); err != nil {
			rows.Close()
			return d, err
		}
		p.Used = amount(uc, um)
		p.Peak = amount(pc, pm)
		d.Points = append(d.Points, p)
	}
	if err = rows.Err(); err != nil {
		return d, err
	}
	rows, err = s.pool.Query(ctx, `SELECT ns,uid,app,actor,image,workflow,role,count(*),count(used_cpu),min(pods),max(pods),
 avg(cpu),avg(mem),avg(used_cpu),avg(used_mem),max(used_cpu),max(used_mem),
 max(peak_cpu),max(peak_mem),max(cpu/NULLIF(pods, 0)),max(mem/NULLIF(pods, 0))`+sampleFilter+` GROUP BY ns,uid,app,actor,image,workflow,role ORDER BY sum(cpu) DESC,ns,uid,role LIMIT 200`, args...)
	if err != nil {
		return d, err
	}
	for rows.Next() {
		var g domain.CapacityGroup
		var uc, um, pc, pm, xc, xm *float64
		if err = rows.Scan(&g.Namespace, &g.UID, &g.Application, &g.Owner, &g.Image, &g.Workflow, &g.Role, &g.Samples, &g.Complete, &g.MinInstances, &g.Instances, &g.Request.CPU, &g.Request.MemoryGiB, &uc, &um, &pc, &pm, &xc, &xm, &g.PodRequest.CPU, &g.PodRequest.MemoryGiB); err != nil {
			rows.Close()
			return d, err
		}
		if !f.User.Can("workflowsRead") {
			g.Workflow = ""
		}
		g.Used = amount(uc, um)
		g.Peak = amount(pc, pm)
		g.PodPeak = amount(xc, xm)
		d.Groups = append(d.Groups, g)
	}
	if err = rows.Err(); err != nil {
		return d, err
	}
	rows, err = s.pool.Query(ctx, `SELECT date_bin(make_interval(mins=>$3),at,$1),pool,
 CASE WHEN count(cpu)=count(*) THEN avg(cpu) END,CASE WHEN count(mem)=count(*) THEN avg(mem) END,
 CASE WHEN count(cpu)=count(*) THEN min(free_cpu) END,CASE WHEN count(mem)=count(*) THEN min(free_mem) END,
 avg(req_cpu),avg(req_mem),avg(used_cpu),avg(used_mem),
 CASE WHEN bool_and(coalesce(cpu>0 AND mem>0,false)) THEN max(greatest(0,1-free_cpu/NULLIF(cpu, 0),1-free_mem/NULLIF(mem, 0))) END
 FROM capacity_pools WHERE at>=$1 AND at<=$2 GROUP BY 1,2 ORDER BY 1,2`, f.From, f.To, d.BucketMinutes)
	if err != nil {
		return d, err
	}
	for rows.Next() {
		var p domain.CapacityPool
		var c, m, fc, fm, uc, um *float64
		if err = rows.Scan(&p.At, &p.Pool, &c, &m, &fc, &fm, &p.Requested.CPU, &p.Requested.MemoryGiB, &uc, &um, &p.Pressure); err != nil {
			rows.Close()
			return d, err
		}
		p.Capacity = amount(c, m)
		p.Remaining = amount(fc, fm)
		p.Used = amount(uc, um)
		d.Pools = append(d.Pools, p)
	}
	if err = rows.Err(); err != nil {
		return d, err
	}
	if f.SQL && f.User.ID != "" && f.User.TenantID != "" {
		if err = s.capacitySQL(ctx, f, &d); err != nil {
			d.SQLUnavailable = true
		}
	}
	return d, nil
}

// SQL history belongs to the signed-in user. Query latency is a workload band,
// not an estimate of CPU consumed by any single query on a shared engine.
func (s *PostgresStore) capacitySQL(ctx context.Context, f domain.CapacityFilter, d *domain.CapacityReport) error {
	args := []any{f.From, f.To, f.User.TenantID, f.User.ID}
	rows, err := s.pool.Query(ctx, `SELECT CASE WHEN duration_ms<10000 THEN 'quick' WHEN duration_ms<60000 THEN 'standard' ELSE 'long' END,
 count(*),avg(duration_ms)/1000,avg(greatest(0,extract(epoch from started_at-created_at)))
 FROM console_sql_queries WHERE created_at BETWEEN $1 AND $2 AND tenant=$3 AND user_id=$4 AND parent_id IS NULL AND state='succeeded' AND started_at IS NOT NULL GROUP BY 1 ORDER BY 3`, args...)
	if err != nil {
		return err
	}
	for rows.Next() {
		var q domain.SQLTier
		if err = rows.Scan(&q.Tier, &q.Count, &q.Duration, &q.Queue); err != nil {
			rows.Close()
			return err
		}
		d.SQL = append(d.SQL, q)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	hash := sha256.Sum256([]byte(f.User.TenantID + "\n" + f.User.ID))
	rows, err = s.pool.Query(ctx, `WITH engines AS (
 SELECT date_bin(make_interval(mins=>$5),at,$1) bucket,max(drivers) drivers,max(executors) executors,avg(cpu) cpu,avg(mem) mem
 FROM capacity_engines WHERE at BETWEEN $1 AND $2 AND engine=$6 GROUP BY 1
 ),queries AS (
 SELECT date_bin(make_interval(mins=>$5),created_at,$1) bucket,count(*) n
 FROM console_sql_queries WHERE tenant=$3 AND user_id=$4 AND parent_id IS NULL AND created_at BETWEEN $1 AND $2 GROUP BY 1)
 SELECT e.bucket,drivers,executors,cpu,mem,coalesce(n,0) FROM engines e LEFT JOIN queries USING(bucket) ORDER BY 1`, append(args, d.BucketMinutes, fmt.Sprintf("%x", hash[:16]))...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var p domain.EnginePoint
		if err = rows.Scan(&p.At, &p.Engines, &p.Executors, &p.Request.CPU, &p.Request.MemoryGiB, &p.Queries); err != nil {
			return err
		}
		d.Engine = append(d.Engine, p)
	}
	return rows.Err()
}
