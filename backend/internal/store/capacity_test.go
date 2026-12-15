package store

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"spark-control-center/backend/internal/domain"
	"testing"
	"time"
)

func TestCapacityIntegration(t *testing.T) {
	dsn := os.Getenv("TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("requires test PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	db, err := Open(ctx, dsn, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ns := fmt.Sprintf("capacity-%d", time.Now().UnixNano())
	now := time.Now().UTC()
	req := domain.ResourceAmount{CPU: 2, MemoryGiB: 8}
	used := domain.ResourceAmount{CPU: 1, MemoryGiB: 4}
	app := domain.SparkApplication{Namespace: ns, ID: ns, Name: "demo", Image: "demo:v2", Owner: "analyst", State: "RUNNING", CreatedAt: now.Format(time.RFC3339), Driver: domain.PodResource{Request: req, Current: &used}, Executors: []domain.ExecutorPod{{State: "RUNNING", Resources: domain.PodResource{Request: req}}, {State: "FAILED", Resources: domain.PodResource{Request: req}}}}
	if err = db.CollectApplicationNamespace(ctx, ns, func(context.Context) ([]domain.SparkApplication, error) { return []domain.SparkApplication{app}, nil }); err != nil {
		t.Fatal(err)
	}
	if _, err = db.pool.Exec(ctx, `UPDATE live_applications SET tenant_id='a' WHERE namespace=$1`, ns); err != nil {
		t.Fatal(err)
	}
	if _, err = db.pool.Exec(ctx, `CREATE TEMP TABLE console_sql_queries(tenant text,user_id text,parent_id uuid,created_at timestamptz,started_at timestamptz,duration_ms bigint,state text);
 INSERT INTO console_sql_queries VALUES('a','alice',NULL,now(),now(),4500,'succeeded'),('a','bob',NULL,now(),now(),75000,'succeeded')`); err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256([]byte("a\nalice"))
	for range 2 {
		if err = db.SampleCapacity(ctx, []string{ns}, 30, map[string]*domain.PoolAllocation{"elastic": {OtherRequested: req}}, map[string]domain.EngineUsage{fmt.Sprintf("%x", hash[:16]): {Engines: 1, Request: req}}); err != nil {
			t.Fatal(err)
		}
	}
	f := domain.CapacityFilter{From: now.Add(-time.Hour), To: now.Add(time.Hour), User: domain.User{TenantID: "a", ID: "alice"}, Namespaces: []string{ns}, Owner: "ANALYST", Image: "v2", SQL: true}
	d, err := db.Capacity(ctx, f)
	if err != nil || len(d.Points) != 1 || d.Points[0].Samples != 1 || d.Points[0].Used != nil || d.Points[0].Request.CPU != 4 || len(d.Groups) != 2 || d.Groups[0].PodPeak.CPU != 1 || len(d.Pools) != 1 || d.Pools[0].Capacity != nil || len(d.Engine) != 1 || len(d.SQL) != 1 || d.SQL[0].Tier != "quick" {
		t.Fatalf("%+v %v", d, err)
	}
	f.User.TenantID = "b"
	d, err = db.Capacity(ctx, f)
	if err != nil || len(d.Points)+len(d.Groups)+len(d.Engine)+len(d.SQL) > 0 {
		t.Fatal(d, err)
	}
}
