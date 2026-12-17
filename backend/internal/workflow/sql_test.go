package workflow

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"spark-control-center/backend/internal/domain"
	"strings"
	"testing"
	"time"
)

func TestWorkflowSQL(t *testing.T) {
	s, u, p, apps := fixture(t)
	ctx := t.Context()
	n := domain.WorkflowNode{ID: "node1", Name: "query", Kind: "sql", Manifest: "SELECT '$[yyyy-MM-dd-1]'", Namespace: "spark"}
	f := domain.Workflow{Nodes: []domain.WorkflowNode{n}, ProjectID: p.ID, TimeZone: "UTC", Name: "SQL", Enabled: true, Strategy: "parallel", MaxParallel: 1}
	if _, err := s.SaveWorkflow(ctx, u, f); err == nil {
		t.Fatal("SQL disabled")
	}
	if _, err := s.pool.Exec(ctx, `CREATE TABLE console_sql_queries(id uuid,request_key uuid,tenant text,user_id text,state text,parent_id uuid)`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.pool.Exec(ctx, `UPDATE tenants SET permissions=permissions || '{"sqlQuery":true}' WHERE id=$1`, u.TenantID); err != nil {
		t.Fatal(err)
	}
	u, err := s.store.FindUserByID(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	const id = "40000000-0000-0000-0000-000000000000"
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Spark-SQL-Identity") == "" || r.URL.Path != "/v1/queries" {
			t.Error("invalid SQL dispatch")
		}
		var input map[string]string
		if json.NewDecoder(r.Body).Decode(&input) != nil || !strings.Contains(input["sql"], "2026-12-15") {
			t.Error(input)
		}
		if _, e := s.pool.Exec(ctx, `INSERT INTO console_sql_queries VALUES($1,$2,$3,$4,'succeeded',NULL)`, id, input["requestId"], u.TenantID, u.ID); e != nil {
			t.Error(e)
		}
		json.NewEncoder(w).Encode(map[string]string{"id": id})
	}))
	defer gateway.Close()
	s.cfg.SQLEnabled = true
	s.cfg.SQLURL = gateway.URL
	s.cfg.SQLSigningKey = strings.Repeat("s", 32)
	f, err = s.SaveWorkflow(ctx, u, f)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)
	if _, err = s.Trigger(ctx, u, p.ID, f.ID, now, nil); err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		if err = s.tickForTest(ctx, now.Add(time.Duration(i)*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	run := runsOf(t, s, u, p.ID)[0]
	if run.Status != "succeeded" || run.Tasks[0].QueryID != id || apps.submitted != 0 {
		t.Fatalf("%+v", run)
	}
}
