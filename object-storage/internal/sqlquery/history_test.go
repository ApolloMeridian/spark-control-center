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
	testWorksheets(t, dbTest)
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

func testWorksheets(t *testing.T, db *pgxpool.Pool) {
	t.Helper()
	ctx := t.Context()
	const sheet = "10000000-0000-0000-0000-000000000001"
	const reqID = "20000000-0000-0000-0000-000000000001"
	const handleID = "30000000-0000-0000-0000-000000000001"
	x := user{actor: actor{ID: "a", Tenant: "a"}, Name: "a"}
	if _, err := db.Exec(ctx, `CREATE TABLE operation_audit(id text,tenant_id text,application_name text,namespace text,operator_name text,operation text,reason text,occurred_at timestamptz,result text,message text,sql_details jsonb);
 CREATE TABLE local_users(id text,tenant_id text);
 CREATE TABLE capacity_engines(at timestamptz, engine text, executors int,cpu float8,mem float8);`); err != nil {
		t.Fatal(err)
	}
	srv := &Server{db: db, cfg: Config{Workers: 2, PerUser: 2}, clients: &clients{http: &http.Client{Transport: testTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("query\nstatement\tSelect"))}, nil
	})}}}
	call := func(fn func(http.ResponseWriter, *http.Request, user), method, body, ver string, want int) {
		r := httptest.NewRequest(method, "/", strings.NewReader(body))
		r.SetPathValue("id", sheet)
		r.SetPathValue("version", ver)
		w := httptest.NewRecorder()
		fn(w, r, x)
		if w.Code != want {
			t.Fatalf("worksheet %s wanted %d, got %d %s", body, want, w.Code, w.Body.String())
		}
	}
	call(srv.saveScript, "PUT", `{"name":"one","sql":"select 1"}`, "", 200)
	call(srv.saveScript, "PUT", `{"name":"two","sql":"select 2","baseVersion":1}`, "", 200)
	call(srv.saveScript, "PUT", `{"name":"stale","sql":"select 2","baseVersion":1}`, "", 409)
	call(srv.changeVersion, "POST", "", "1", 204)
	call(srv.changeVersion, "DELETE", "", "1", 409)
	call(srv.changeVersion, "DELETE", "", "2", 204)
	call(srv.saveScript, "PUT", `{"name":"three","sql":"select 3","baseVersion":1}`, "", 200)
	var version int
	if err := db.QueryRow(ctx, `SELECT version FROM console_sql_scripts WHERE id=$1`, sheet).Scan(&version); err != nil || version != 3 {
		t.Fatal(version, err)
	}
	call(srv.submit, "POST", `{"sql":"SELECT 1","requestId":"`+reqID+`","worksheetId":"`+sheet+`"}`, "", 202)
	call(srv.submit, "POST", `{"sql":"SELECT 1","requestId":"`+handleID+`","worksheetId":"`+sheet+`"}`, "", 409)
	call(srv.submit, "POST", `{"sql":"SELECT 1","requestId":"`+reqID+`","worksheetId":"`+handleID+`"}`, "", 409)
	job, err := srv.claim(ctx)
	if err != nil || job.sheet.ID != sheet {
		t.Fatal(job.sheet, err)
	}
	job.sheet.Binding = job.q.ID
	job.sheet.Handle = handleID
	scope := job.sheet.scope()
	scope.apply(statementPlan{Kind: "use", Value: "polaris.test"})
	scope.apply(statementPlan{Kind: "temp", Value: "v", Access: []objectAccess{{Scope: "table", Action: "read", Resource: "polaris.test.t"}}})
	if err = job.sheet.persist(ctx, srv, job, scope); err != nil {
		t.Fatal(err)
	}
	loaded, err := srv.readSheet(ctx, x, sheet)
	if err != nil || loaded.scope().namespace != "polaris.test" || len(loaded.scope().tempViews["v"]) != 1 || loaded.Handle != handleID {
		t.Fatal(loaded, err)
	}
	for _, other := range []user{{actor: actor{ID: "b", Tenant: "a"}}, {actor: actor{ID: "a", Tenant: "b"}}} {
		hidden, err := srv.readSheet(ctx, other, sheet)
		if err != nil || hidden.Handle != "" {
			t.Fatal(hidden, err)
		}
	}
	start := time.Now().UTC().Truncate(time.Minute)
	end := start.Add(20 * time.Second)
	if _, err = db.Exec(ctx, `INSERT INTO capacity_engines VALUES($1,$2,3,4,8)`, start, strings.TrimPrefix(engineProfile(x).KyuubiUser, "console_")); err != nil {
		t.Fatal(err)
	}
	cost := srv.cost(ctx, x, query{Started: &start, Finished: &end})
	if cost == nil || cost.Cores != 80 || cost.Memory != 160 {
		t.Fatal(cost)
	}
	if _, err = db.Exec(ctx, `DELETE FROM console_sql_queries WHERE user_id='a'`); err != nil {
		t.Fatal(err)
	}
	call(srv.resetSheet, "DELETE", "", "", 204)
	call(srv.submit, "POST", `{"sql":"SELECT 1","requestId":"`+reqID+`","worksheetId":"`+sheet+`","worksheetRevision":"`+job.q.ID+`"}`, "", 409)
	call(srv.submit, "POST", `{"sql":"SELECT 1","requestId":"`+reqID+`","worksheetId":"`+sheet+`","worksheetRevision":""}`, "", 202)
	if _, err = db.Exec(ctx, `DELETE FROM console_sql_queries WHERE user_id='a'`); err != nil {
		t.Fatal(err)
	}
}
