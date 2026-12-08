package sqlquery

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestHistoryTypesAndLiveLogScope(t *testing.T) {
	dsn := os.Getenv("TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN required")
	}
	ctx := t.Context()
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	schemaName := pgx.Identifier{"sql_history_test_" + time.Now().Format("150405.000000000")}.Sanitize()
	if _, err := db.Exec(ctx, "CREATE SCHEMA "+schemaName); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, err := db.Exec(cleanup, "DROP SCHEMA "+schemaName+" CASCADE")
		if err != nil {
			t.Error(err)
		}
	}()
	config := db.Config()
	config.ConnConfig.RuntimeParams["search_path"] = schemaName
	dbTest, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer dbTest.Close()
	for _, sql := range []string{schema, permissionSchema, lifecycleSchema, lifecycleSchema} {
		if _, err := dbTest.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	const run = "00000000-0000-0000-0000-000000000001"
	const step = "00000000-0000-0000-0000-000000000002"
	const operation = "00000000-0000-0000-0000-000000000003"
	for _, item := range []struct {
		id, oldType, plan, want string
	}{
		{run, "SCRIPT", `{"Kind":"script"}`, "SCRIPT"},
		{step, "DDL", `{"Kind":"metadata","statementType":"SetCommand"}`, "SESSION"},
		{"00000000-0000-0000-0000-000000000004", "DDL", `{"Kind":"metadata","statementType":"ShowTables"}`, "METADATA"},
		{"00000000-0000-0000-0000-000000000005", "", `{"Kind":"metadata","statementType":"CallStatement"}`, "MAINTENANCE"},
	} {
		var kind string
		err := dbTest.QueryRow(ctx, `INSERT INTO console_sql_queries (id, tenant, user_id, actor_name,
			statement, fingerprint, request_key, tables, table_uuids, statement_type, statement_plan)
			VALUES ($1,'tenant','owner','owner','','',gen_random_uuid(),'{}','{}',$2,$3)
			RETURNING `+historyTypeField, item.id, item.oldType, item.plan).Scan(&kind)
		if err != nil || kind != item.want {
			t.Fatalf("history type %s: got %s, want %s (error=%v)", item.plan, kind, item.want, err)
		}
	}
	if _, err := dbTest.Exec(ctx, `UPDATE console_sql_queries SET statement_count=2 WHERE id=$1`, run); err != nil {
		t.Fatal(err)
	}
	if _, err := dbTest.Exec(ctx, `UPDATE console_sql_queries SET state='running',parent_id=$1,operation=$2 WHERE id=$3`,
		run, operation, step); err != nil {
		t.Fatal(err)
	}
	pulls := 0
	client := &http.Client{Transport: testTransport(func(r *http.Request) (*http.Response, error) {
		pulls++
		tail := `{"logRowSet":["WARN Secret=fixture-value","INFO statement progress"]}`
		if pulls > 1 {
			tail = `{"logRowSet":[]}`
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(tail))}, nil
	})}
	s := &Server{db: dbTest, cfg: Config{HistoryRetention: time.Hour},
		clients: &clients{http: client, cfg: Config{Kyuubi: "http://kyuubi.test"}}}
	status := func(id string, actor user, params string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/queries/"+id+params, nil).WithContext(ctx)
		req.SetPathValue("id", id)
		reply := httptest.NewRecorder()
		s.status(reply, req, actor)
		return reply
	}
	owner := user{actor: actor{Tenant: "tenant", ID: "owner"}}
	for _, visitor := range []user{
		{actor: actor{Tenant: "foreign", ID: "manager"}, Manager: true},
		{actor: actor{Tenant: "tenant", ID: "other"}},
	} {
		if res := status(step, visitor, "?logs=1"); res.Code != http.StatusNotFound {
			t.Fatalf("unauthorized actor can access a running statement: %d", res.Code)
		}
	}
	var log operationLog
	profile, path := engineProfile(owner), "/operations/"+operation
	s.sampleOperationLog(ctx, profile, path, step, &log)
	if pulls != 0 {
		t.Fatal("without a viewer, the worker should not consume operation logs")
	}
	if res := status(step, owner, "?logs=1"); res.Code != http.StatusOK {
		t.Fatalf("owner cannot subscribe to logs: %d, %s", res.Code, res.Body)
	}
	s.sampleOperationLog(ctx, profile, path, step, &log)
	if res := status(step, owner, ""); strings.Contains(res.Body.String(), "statement progress") {
		t.Fatal("regular running query status includes the operation log")
	}
	if res := status(step, owner, "?logs=1"); res.Code != http.StatusOK ||
		!strings.Contains(res.Body.String(), "statement progress") || strings.Contains(res.Body.String(), "fixture-value") {
		t.Fatalf("unexpected live log result: %d, %s", res.Code, res.Body)
	}
	var parent query
	res := status(run, owner, "")
	if err := json.Unmarshal(res.Body.Bytes(), &parent); err != nil || !parent.HasDriverLog || parent.DriverLog != "" {
		t.Fatalf("parent must indicate step logs without repeating their contents: %d, %s, %v", res.Code, res.Body, err)
	}
}
