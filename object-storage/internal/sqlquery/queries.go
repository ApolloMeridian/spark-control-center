package sqlquery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

const historyTypeField = `CASE
  WHEN statement_plan->>'statementType' IN ('SetCommand','ResetCommand','SetCatalogAndNamespace') THEN 'SESSION'
  WHEN statement_plan->>'statementType'<>'CallStatement' AND COALESCE(statement_plan->>'Kind',statement_plan->>'kind')='metadata' THEN 'METADATA'
  ELSE COALESCE(NULLIF(statement_type,''),CASE
  WHEN statement_count>1 THEN 'SCRIPT'
  WHEN statement_plan->>'statementType'='CallStatement' THEN 'MAINTENANCE'
  WHEN COALESCE(statement_plan->>'Kind',statement_plan->>'kind')='query' THEN 'SELECT'
  WHEN COALESCE(statement_plan->>'Kind',statement_plan->>'kind')='metadata' THEN 'METADATA'
  WHEN statement_plan->>'statementType' IN ('InsertIntoStatement','DeleteFromTable','UpdateTable','MergeIntoTable','TruncateTable') THEN 'DML'
  WHEN statement_plan IS NOT NULL THEN 'DDL' ELSE '' END) END`

const queryFields = `id::text,state,tables,columns,rows,pages,truncated,message,operation,created_at,expires_at,table_uuids,catalog,write_table,statement_plan,ordinal,
  CASE WHEN statement_count>1 AND EXISTS(SELECT 1 FROM console_sql_queries child
       WHERE child.parent_id=console_sql_queries.id AND child.state='succeeded' AND child.expires_at<=now()) THEN 'expired'
       WHEN state <> 'succeeded' OR expires_at IS NULL OR (pages=0 AND columns IN ('[]'::jsonb,'null'::jsonb)) THEN 'none'
       WHEN expires_at <= now() THEN 'expired' ELSE 'available' END,
  error_class,COALESCE(NULLIF(error_summary,''),NULLIF(message,''),''),
  driver_log<>'' OR (statement_count>1 AND EXISTS(SELECT 1 FROM console_sql_queries child
       WHERE child.parent_id=console_sql_queries.id AND child.tenant=console_sql_queries.tenant
       AND child.user_id=console_sql_queries.user_id AND child.driver_log<>'')),
  started_at,finished_at,duration_ms,actor_name,user_id,
  COALESCE(NULLIF(statement_preview,''),left(statement,320)),
  ` + historyTypeField + `,
  operation_name,CASE WHEN cardinality(target_resources)>0 THEN target_resources
      WHEN write_table<>'' THEN array_prepend(write_table,tables) ELSE tables END,statement_count`

const detailedQueryFields = queryFields + `,driver_log,phase_times`

func scanQuery(row pgx.Row, detail bool) (query, []string, error) {
	var q query
	var ids []string
	fields := []any{&q.ID, &q.State, &q.Tables, &q.Columns, &q.Rows, &q.Pages, &q.Truncated, &q.Message, &q.Operation, &q.Created, &q.Expires, &ids, &q.Catalog, &q.Write, &q.Plan, &q.Ordinal, &q.ResultState,
		&q.ErrorClass, &q.ErrorSummary, &q.HasDriverLog, &q.Started, &q.Finished, &q.DurationMS, &q.ActorName, &q.OwnerID, &q.Preview, &q.StatementType, &q.OperationName, &q.TargetResources, &q.StatementCount}
	if detail {
		fields = append(fields, &q.DriverLog, &q.Times)
	}
	err := row.Scan(fields...)
	q.Preview = limitText(redactDiagnostic(q.Preview), 512)
	q.ErrorSummary = limitText(redactDiagnostic(q.ErrorSummary), 1024)
	if q.Plan != nil {
		for _, reference := range q.Plan.References {
			if reference.Kind == "safetyDefault" {
				q.SafetyDefaults = append(q.SafetyDefaults, reference.Value)
			}
		}
	}
	return q, ids, err
}

func (s *Server) submit(w http.ResponseWriter, r *http.Request, x user) {
	var input struct {
		SQL               string   `json:"sql"`
		ValidateOnly      bool     `json:"validateOnly"`
		Sheet             string   `json:"worksheetId"`
		ExpectedRevision  *string  `json:"worksheetRevision"`
		RequestID         string   `json:"requestId"`
		AcknowledgedRisks []string `json:"acknowledgedRisks"`
	}
	if !decode(w, r, &input) {
		return
	}
	if input.ExpectedRevision != nil && (input.Sheet == "" || (*input.ExpectedRevision != "" && !uuidPattern.MatchString(*input.ExpectedRevision))) {
		reply(w, 400, nil, "invalid worksheet revision")
		return
	}
	if (input.Sheet != "" && !uuidPattern.MatchString(input.Sheet)) || len(input.SQL) > 32768 || strings.IndexByte(input.SQL, 0) >= 0 || !uuidPattern.MatchString(input.RequestID) || len(input.AcknowledgedRisks) > 20 {
		reply(w, 400, nil, "invalid SQL or request ID")
		return
	}
	statements, err := splitSQL(input.SQL)
	if err != nil {
		s.recordDenied(r.Context(), x, input.RequestID, fingerprint(input.SQL), statementPlan{}, failedDuring("planning", err))
		reply(w, 400, nil, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 18*time.Second)
	defer cancel()
	sheet, err := s.readSheet(ctx, x, input.Sheet)
	// Don't silently execute an unqualified statement in a different namespace
	// after idle eviction, a worker failure or an edit from a second browser tab.
	if err != nil || input.ExpectedRevision != nil && !strings.EqualFold(*input.ExpectedRevision, sheet.Revision) {
		reply(w, 409, map[string]string{"code": "SQL_WORKSHEET_CHANGED", "message": "Worksheet session expired or changed. Reset it and restore your namespace and temporary views."}, "")
		return
	}
	hash := fingerprint(input.SQL)
	plan := statementPlan{Kind: "script"}
	ids := []string{}
	var policy string
	var risks []statementRisk
	var resources []string
	if len(statements) == 1 {
		plan, err = s.planStatement(ctx, statements[0].text, sheet.scope())
		if err != nil {
			s.recordDenied(ctx, x, input.RequestID, hash, plan, failedDuring("planning", err))
			replyPlanningFailure(w, input.SQL, statements[0], 1, err)
			return
		}
		ids, err = s.authorize(ctx, x, plan.Access)
		if err != nil {
			s.recordDenied(ctx, x, input.RequestID, hash, plan, failedDuring("authorization", err))
			reply(w, 403, nil, err.Error())
			return
		}
		risks = numberedRisks(plan.Risks, 1)
	} else {
		scope := sheet.scope()
		for i, part := range statements {
			step, err := s.clients.parse(ctx, part.text, scope)
			if err != nil {
				failure := fmt.Errorf("Statement %d: %w", i+1, err)
				s.recordDenied(ctx, x, input.RequestID, hash, step, failedDuring("planning", failure))
				replyPlanningFailure(w, input.SQL, part, i+1, failure)
				return
			}
			risks = append(risks, numberedRisks(step.Risks, i+1)...)
			resources = mergeResourceNames(resources, step.targetsForHistory())
			scope.apply(step)
		}
		plan.Risks = risks
	}
	resources = mergeResourceNames(resources, plan.targetsForHistory())
	acknowledged := make([]string, 0, len(risks))
	for _, risk := range risks {
		if !slices.Contains(input.AcknowledgedRisks, risk.token()) {
			reply(w, http.StatusConflict, map[string]any{
				"code": "SQL_RISK_CONFIRMATION_REQUIRED", "message": "Confirm the listed SQL operations to continue", "risks": risks,
			}, "")
			return
		}
		acknowledged = append(acknowledged, risk.token())
	}
	if input.ValidateOnly {
		reply(w, 200, map[string]bool{"valid": true}, "")
		return
	}
	names, write := plan.resources()
	tx, err := s.db.Begin(ctx)
	if err != nil {
		reply(w, 503, nil, "query database unavailable")
		return
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(16001602)"); err != nil {
		reply(w, 503, nil, "query queue unavailable")
		return
	}
	var id, previous, previousSheet string
	err = tx.QueryRow(ctx, `SELECT id::text,fingerprint,coalesce(worksheet_id::text,'') FROM console_sql_queries
		WHERE tenant=$1 AND user_id=$2 AND request_key=$3`, x.Tenant, x.ID, input.RequestID).Scan(&id, &previous, &previousSheet)
	if err == nil {
		if previous != hash || !strings.EqualFold(previousSheet, input.Sheet) {
			reply(w, 409, nil, "request ID already used")
			return
		}
		reply(w, 202, map[string]string{"id": id}, "")
		return
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		reply(w, 503, nil, "query queue unavailable")
		return
	}
	if input.Sheet != "" {
		latest, e := s.checkSheet(ctx, tx, x, input.Sheet, true)
		if e != nil || latest != sheet.Revision {
			reply(w, 409, nil, "Worksheet busy or changed. Refresh before running again.")
			return
		}
	}
	var pending, ownerPending int
	err = tx.QueryRow(ctx, `SELECT count(*),count(*) FILTER(WHERE tenant=$1 AND user_id=$2)
		FROM console_sql_queries WHERE parent_id IS NULL AND state IN ('queued','running')`, x.Tenant, x.ID).Scan(&pending, &ownerPending)
	if err != nil {
		reply(w, 503, nil, "query queue unavailable")
		return
	}
	if pending >= 64 || ownerPending >= max(3, s.cfg.PerUser*2) {
		reply(w, 429, nil, "query queue is full")
		return
	}
	err = tx.QueryRow(ctx, `INSERT INTO console_sql_queries(id,tenant,user_id,actor_name,statement,fingerprint,request_key,tables,table_uuids,catalog,write_table,statement_plan,statement_count,policy_version,acknowledged_risks,statement_preview,statement_type,operation_name,target_resources,worksheet_id,worksheet_revision)
		VALUES(gen_random_uuid(),$1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,NULLIF($19,'')::uuid,NULLIF($20,'')::uuid) RETURNING id::text`, x.Tenant, x.ID, x.Name, input.SQL, hash, input.RequestID, names, ids, s.cfg.catalogID(), write, plan, len(statements), policy, acknowledged, statementPreview(input.SQL), plan.historyType(), plan.historyOperation(), resources, input.Sheet, sheet.Revision).Scan(&id)
	if err == nil {
		event := sqlAuditDetails{RequestFingerprint: hash, State: "queued", Plan: plan}
		if len(statements) > 1 {
			event.Script = &scriptAuditCounts{Total: len(statements)}
		}
		err = auditSQL(ctx, tx, x, id, "SQL_SUBMIT", "SUCCESS", event, nil)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		reply(w, 503, nil, "query queue unavailable")
		return
	}
	s.notify()
	reply(w, 202, map[string]string{"id": id}, "")
}

func replyPlanningFailure(w http.ResponseWriter, source string, part sqlSegment, ordinal int, err error) {
	status := planningStatus(err)
	var failure parseFailure
	if status != http.StatusBadRequest || !errors.As(err, &failure) {
		reply(w, status, nil, err.Error())
		return
	}
	line, column := planningPosition(source, part, failure.line, failure.column)
	reply(w, status, map[string]any{
		"message": err.Error(),
		"error":   map[string]any{"class": "PARSE_SYNTAX_ERROR", "statement": ordinal, "line": line, "column": column},
	}, "")
}

func (s *Server) recordDenied(ctx context.Context, x user, id, hash string, plan statementPlan, failure error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		dbError(err)
		return
	}
	defer tx.Rollback(ctx)
	if err = auditSQL(ctx, tx, x, id, "SQL_DENIED", "FAILED",
		sqlAuditDetails{RequestFingerprint: hash, State: "rejected", Plan: plan}, failure); err == nil {
		err = tx.Commit(ctx)
	}
	dbError(err)
}

func (s *Server) owned(r *http.Request, x user) (query, []string, error) {
	id := r.PathValue("id")
	if !uuidPattern.MatchString(id) {
		return query{}, nil, pgx.ErrNoRows
	}
	return scanQuery(s.db.QueryRow(r.Context(), `SELECT `+queryFields+` FROM console_sql_queries WHERE id=$1 AND tenant=$2 AND user_id=$3`, id, x.Tenant, x.ID), false)
}

func statementPreview(sql string) string {
	return limitText(strings.TrimSpace(redactDiagnostic(sql)), 512)
}

func (plan statementPlan) historyType() string {
	switch {
	case plan.Kind == "script":
		return "SCRIPT"
	case plan.StatementType == "CallStatement":
		return "MAINTENANCE"
	case slices.Contains([]string{"SetCommand", "ResetCommand", "SetCatalogAndNamespace"}, plan.StatementType):
		return "SESSION"
	case plan.Kind == "metadata":
		return "METADATA"
	case plan.Kind == "query":
		return "SELECT"
	case slices.Contains([]string{"InsertIntoStatement", "DeleteFromTable", "UpdateTable", "MergeIntoTable", "TruncateTable"}, plan.StatementType):
		return "DML"
	default:
		return "DDL"
	}
}

func (plan statementPlan) historyOperation() string {
	if plan.Operation != "" {
		return plan.Operation
	}
	if plan.StatementType == "" {
		return plan.historyType()
	}
	var words strings.Builder
	for i, ch := range plan.StatementType {
		if i > 0 && ch >= 'A' && ch <= 'Z' {
			words.WriteByte(' ')
		}
		words.WriteRune(ch)
	}
	return strings.ToUpper(words.String())
}

func (plan statementPlan) targetsForHistory() []string {
	names, write := plan.resources()
	if write != "" {
		names = append(names, write)
	}
	for _, target := range plan.Targets {
		names = append(names, target.Resource)
	}
	return names
}

func mergeResourceNames(names, extra []string) []string {
	if names == nil {
		names = []string{}
	}
	for _, name := range extra {
		if !slices.Contains(names, name) && len(names) < 128 {
			names = append(names, name)
		}
	}
	return names
}

func (s *Server) canRead(ctx context.Context, x user, q query, ids []string) bool {
	if q.Catalog != s.cfg.catalogID() || q.ResultState != "available" || q.Expires == nil || !q.Expires.After(time.Now()) {
		return false
	}
	if _, err := s.actualUser(ctx, x.actor); err != nil {
		return false
	}
	now, err := s.authorize(ctx, x, q.statementPlan().Access)
	return err == nil && grantBindingsMatch(now, ids)
}

func grantBindingsMatch(current, original []string) bool {
	if len(current) != len(original) {
		return false
	}
	for i, g := range current {
		if pinned := tableUUID(g); pinned != "" && pinned != tableUUID(original[i]) {
			return false
		}
	}
	return true
}

func (q query) statementPlan() statementPlan {
	if q.Plan != nil {
		return *q.Plan
	}
	plan := statementPlan{Kind: "query"}
	for _, name := range q.Tables {
		plan.Access = append(plan.Access, objectAccess{Scope: "table", Action: "read", Resource: name})
	}
	if q.Write != "" {
		plan.Kind = "command"
		plan.Access = append(plan.Access, objectAccess{Scope: "table", Action: "write", Resource: q.Write})
	}
	return plan
}

func (plan statementPlan) description() string {
	items := []string{plan.Kind}
	if plan.StatementType != "" {
		items = append(items, "statement="+plan.StatementType)
	}
	if plan.Operation != "" {
		items = append(items, "icebergOperation="+plan.Operation)
	}
	for _, risk := range plan.Risks {
		items = append(items, "risk="+risk.token())
	}
	for _, ref := range plan.References {
		items = append(items, "reference."+ref.Kind+"="+ref.Value)
	}
	for _, target := range plan.Targets {
		items = append(items, "target."+target.Type+"="+target.Resource)
	}
	for _, target := range plan.Access {
		if target.MetadataTable != "" {
			if item := "metadataTable=" + target.MetadataTable; !slices.Contains(items, item) {
				items = append(items, item)
			}
		}
		items = append(items, target.Action+"="+target.Resource)
	}
	return strings.Join(items, " ")
}

func (plan statementPlan) resources() ([]string, string) {
	names := []string{}
	var write string
	for _, target := range plan.Access {
		if target.Action == "write" {
			write = target.Resource
		} else if !slices.Contains(names, target.Resource) {
			names = append(names, target.Resource)
		}
	}
	return names, write
}

func (s *Server) history(w http.ResponseWriter, r *http.Request, x user) {
	params := r.URL.Query()
	page, size := 1, 20
	for _, field := range []struct {
		name string
		to   *int
	}{{"page", &page}, {"pageSize", &size}} {
		if raw := params.Get(field.name); raw != "" {
			value, err := strconv.Atoi(raw)
			if err != nil || value < 1 || value > 100000 {
				reply(w, 400, nil, "invalid history pagination")
				return
			}
			*field.to = value
		}
	}
	if !slices.Contains([]int{10, 20, 50}, size) {
		reply(w, 400, nil, "invalid history page size")
		return
	}
	tenantScope := params.Get("scope") == "tenant"
	if tenantScope && !x.Manager {
		reply(w, 403, nil, "tenant SQL history requires SQL management permission")
		return
	}
	states := []string{}
	if raw := params.Get("state"); raw != "" {
		states = strings.Split(raw, ",")
		for _, state := range states {
			if !slices.Contains([]string{"queued", "running", "succeeded", "failed", "cancelled", "interrupted"}, state) {
				reply(w, 400, nil, "invalid history state")
				return
			}
		}
	}
	kind, keyword := params.Get("type"), strings.TrimSpace(params.Get("q"))
	if len(keyword) > 256 || strings.IndexByte(keyword, 0) >= 0 ||
		!slices.Contains([]string{"", "SELECT", "DDL", "DML", "MAINTENANCE", "SCRIPT", "SESSION", "METADATA"}, kind) {
		reply(w, 400, nil, "invalid history search")
		return
	}
	var from, to *time.Time
	for _, filter := range []struct {
		name  string
		value **time.Time
	}{{"from", &from}, {"to", &to}} {
		if raw := params.Get(filter.name); raw != "" {
			at, err := time.Parse(time.RFC3339, raw)
			if err != nil {
				reply(w, 400, nil, "invalid history time range")
				return
			}
			*filter.value = &at
		}
	}
	if from != nil && to != nil && from.After(*to) {
		reply(w, 400, nil, "invalid history time range")
		return
	}
	filter := ` FROM console_sql_queries WHERE tenant=$1 AND ($3 OR user_id=$2) AND parent_id IS NULL
		AND created_at>=now()-make_interval(secs=>$4)
		AND (cardinality($5::text[])=0 OR state=ANY($5))
		AND ($6='' OR ` + historyTypeField + `=$6)
		AND ($7='' OR strpos(lower(statement),lower($7))>0 OR strpos(lower(array_to_string(target_resources || tables,' ') || ' ' || write_table),lower($7))>0
			OR strpos(lower(error_class || ' ' || error_summary || ' ' || operation_name),lower($7))>0)
		AND ($8::timestamptz IS NULL OR created_at >= $8) AND ($9::timestamptz IS NULL OR created_at <= $9)`
	args := []any{x.Tenant, x.ID, tenantScope, s.cfg.HistoryRetention.Seconds(), states, kind, keyword, from, to}
	tx, err := s.db.BeginTx(r.Context(), pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		reply(w, 503, nil, "query history unavailable")
		return
	}
	defer tx.Rollback(r.Context())
	var total int
	if err := tx.QueryRow(r.Context(), "SELECT count(*)"+filter, args...).Scan(&total); err != nil {
		reply(w, 503, nil, "query history unavailable")
		return
	}
	rows, err := tx.Query(r.Context(), "SELECT "+queryFields+filter+
		" ORDER BY created_at DESC,id DESC LIMIT $10 OFFSET $11", append(args, size, (page-1)*size)...)
	if err != nil {
		reply(w, 503, nil, "query history unavailable")
		return
	}
	defer rows.Close()
	all := []query{}
	for rows.Next() {
		q, _, err := scanQuery(rows, false)
		if err != nil {
			reply(w, 503, nil, "query history unavailable")
			return
		}
		// History metadata does not include result schema after a grant is revoked.
		q.Columns = nil
		all = append(all, q)
	}
	if rows.Err() != nil {
		reply(w, 503, nil, "query history unavailable")
		return
	}
	reply(w, 200, map[string]any{"queries": all, "total": total, "page": page, "pageSize": size, "hasNext": page*size < total}, "")
}

func (s *Server) statementText(w http.ResponseWriter, r *http.Request, x user) {
	id := r.PathValue("id")
	if !uuidPattern.MatchString(id) {
		reply(w, 404, nil, "query not found")
		return
	}
	var statement string
	err := s.db.QueryRow(r.Context(), `SELECT statement FROM console_sql_queries
		WHERE id=$1 AND tenant=$2 AND (user_id=$3 OR $5) AND created_at >= now()-make_interval(secs=>$4)`, id, x.Tenant, x.ID, s.cfg.HistoryRetention.Seconds(), x.Manager).Scan(&statement)
	if errors.Is(err, pgx.ErrNoRows) {
		reply(w, 404, nil, "query not found")
	} else if err != nil {
		reply(w, 503, nil, "query text unavailable")
	} else {
		reply(w, 200, map[string]string{"sql": statement}, "")
	}
}

func (s *Server) status(w http.ResponseWriter, r *http.Request, x user) {
	w.Header().Set("Cache-Control", "no-store")
	id := r.PathValue("id")
	if !uuidPattern.MatchString(id) {
		reply(w, 404, nil, "query not found")
		return
	}
	q, ids, err := scanQuery(s.db.QueryRow(r.Context(), `SELECT `+detailedQueryFields+` FROM console_sql_queries
		WHERE id=$1 AND tenant=$2 AND (user_id=$3 OR $4)
		AND created_at >= now()-make_interval(secs=>$5)`, id, x.Tenant, x.ID, x.Manager, s.cfg.HistoryRetention.Seconds()), true)
	if err != nil {
		reply(w, 404, nil, "query not found")
		return
	}
	if q.State == "running" && q.Operation != "" && r.URL.Query().Get("logs") == "1" {
		// Only the execution worker consumes the Kyuubi cursor. The viewer renews a short lease.
		_, err = s.db.Exec(r.Context(), `UPDATE console_sql_queries
			SET log_requested_until=now()+interval '12 seconds'
			WHERE id=$1 AND tenant=$2 AND (user_id=$3 OR $4) AND state='running'
			AND (log_requested_until IS NULL OR log_requested_until<now()+interval '6 seconds')`, id, x.Tenant, x.ID, x.Manager)
		if err != nil {
			reply(w, 503, nil, "operation logs unavailable")
			return
		}
	}
	if q.State == "running" && r.URL.Query().Get("logs") != "1" {
		q.DriverLog = ""
	}
	if q.State == "succeeded" && (q.OwnerID != x.ID || !s.canRead(r.Context(), x, q, ids)) {
		q.Columns, q.Pages = nil, 0
		if q.ResultState == "available" {
			q.ResultState = "unavailable"
		}
	}
	if q.Plan != nil && q.Plan.Kind == "script" {
		q.Steps, err = s.querySteps(r.Context(), x, q.ID, q.OwnerID)
		if err != nil {
			reply(w, 503, nil, "SQL statement history unavailable")
			return
		}
	}
	if q.OwnerID == x.ID && q.Started != nil && q.Finished != nil {
		q.Cost = s.cost(r.Context(), x, q)
	}
	q.RefreshBranches = q.affectedBranches()
	reply(w, 200, q, "")
}

func (q query) affectedBranches() []string {
	if q.State != "succeeded" || q.Plan == nil || q.Plan.Kind != "command" {
		return nil
	}
	var branches []string
	for _, target := range q.Plan.Access {
		if !slices.Contains([]string{"create", "metadataWrite", "delete", "purge"}, target.Action) {
			continue
		}
		name := target.Resource
		if target.Scope == "table" || target.Scope == "view" || target.Scope == "namespace" && target.Action == "delete" {
			name = namespaceOf(name)
		}
		if !slices.Contains(branches, name) {
			branches = append(branches, name)
		}
	}
	return branches
}

func (s *Server) cancel(w http.ResponseWriter, r *http.Request, x user) {
	id := r.PathValue("id")
	if !uuidPattern.MatchString(id) {
		reply(w, 404, nil, "query not found")
		return
	}
	ctx := r.Context()
	tx, err := s.db.Begin(ctx)
	if err != nil {
		reply(w, 503, nil, "query database unavailable")
		return
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `UPDATE console_sql_queries SET cancel_requested=true,
		state=CASE WHEN state='queued' THEN 'cancelled' ELSE state END,
		message=CASE WHEN state='queued' THEN 'SQL run cancelled before execution' ELSE message END,
		finished_at=CASE WHEN state='queued' THEN now() ELSE finished_at END
		WHERE id=$1 AND tenant=$2 AND user_id=$3 AND parent_id IS NULL AND NOT cancel_requested AND state IN ('queued','running')`, id, x.Tenant, x.ID)
	if err == nil && tag.RowsAffected() == 0 {
		reply(w, 409, nil, "query is not cancellable")
		return
	}
	if err == nil {
		err = audit(ctx, tx, x, id, "SQL_CANCEL", "SUCCESS", "cancellation requested")
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		reply(w, 503, nil, "cancellation unavailable")
		return
	}
	reply(w, 202, map[string]string{"id": id}, "")
}

type work struct {
	sheet             worksheet
	q                 query
	x                 user
	SQL               string
	UUIDs             []string
	Policy            string
	AcknowledgedRisks []string
}

func (s *Server) claim(ctx context.Context) (work, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return work{}, err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(16001602)"); err != nil {
		return work{}, err
	}
	if _, err = tx.Exec(ctx, `UPDATE console_sql_queries SET state='interrupted',message='Worker lost; submit a new run',
		cleanup_after=CASE WHEN state='running' THEN now()+interval '30 seconds' ELSE NULL END
		WHERE parent_id IS NULL AND ((state='running' AND worker_deadline<=now()) OR (state='queued' AND catalog<>$1))`, s.cfg.catalogID()); err != nil {
		return work{}, err
	}
	if _, err = tx.Exec(ctx, `UPDATE console_sql_queries step SET state='interrupted',
		message='Worker lost; submit a new run',cleanup_after=now()+interval '30 seconds'
		FROM console_sql_queries parent WHERE step.parent_id=parent.id AND step.state='running'
		AND parent.state NOT IN ('queued','running')`); err != nil {
		return work{}, err
	}
	var job work
	err = tx.QueryRow(ctx, `WITH next AS (
	  SELECT q.id FROM console_sql_queries q WHERE q.state='queued' AND q.parent_id IS NULL AND
	   (SELECT count(*) FROM console_sql_queries r WHERE r.parent_id IS NULL AND r.state='running' AND r.tenant=q.tenant AND r.user_id=q.user_id) < $2
	   AND (SELECT count(*) FROM console_sql_queries WHERE state='running' AND parent_id IS NULL) < $1
	  ORDER BY q.created_at LIMIT 1 FOR UPDATE SKIP LOCKED
	) UPDATE console_sql_queries q SET state='running',started_at=now(),worker_deadline=now()+interval '20 seconds'
	  FROM next WHERE q.id=next.id
	  RETURNING q.id::text,q.tenant,q.user_id,q.actor_name,q.statement,q.tables,q.table_uuids,q.catalog,q.write_table,q.statement_plan,q.policy_version,q.acknowledged_risks,coalesce(q.worksheet_id::text,''),coalesce(q.worksheet_revision::text,'')`, s.cfg.Workers, s.cfg.PerUser).Scan(
		&job.q.ID, &job.x.Tenant, &job.x.ID, &job.x.Name, &job.SQL, &job.q.Tables, &job.UUIDs, &job.q.Catalog, &job.q.Write, &job.q.Plan, &job.Policy, &job.AcknowledgedRisks, &job.sheet.ID, &job.sheet.Revision)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return work{}, err
	}
	// Commit lease recovery even with no newly claimable query.
	if commit := tx.Commit(ctx); commit != nil {
		return work{}, commit
	}
	return job, err
}

func (s *Server) dispatch(ctx context.Context) {
	defer close(s.dispatchDone)
	var jobs sync.WaitGroup
	workerContext, stopWorkers := context.WithCancel(context.WithoutCancel(ctx))
	defer func() {
		timer := time.AfterFunc(18*time.Second, stopWorkers)
		jobs.Wait()
		timer.Stop()
		stopWorkers()
	}()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		case <-ticker.C:
		}
		if len(s.workers) == cap(s.workers) {
			continue
		}
		step, cancel := context.WithTimeout(ctx, 5*time.Second)
		job, err := s.claim(step)
		cancel()
		if err != nil {
			dbError(err)
			continue
		}
		s.workers <- struct{}{}
		jobs.Add(1)
		go func() {
			defer jobs.Done()
			defer func() { <-s.workers; s.notify() }()
			s.run(workerContext, job)
		}()
	}
}

func (s *Server) keepLease(ctx context.Context, job work, stop context.CancelCauseFunc) {
	ticker := time.NewTicker(4 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		step, cancel := context.WithTimeout(ctx, 3*time.Second)
		_, auth := s.actualUser(step, job.x.actor)
		err := s.checkAuthorization(step, job)
		tag, lease := s.db.Exec(step, `UPDATE console_sql_queries SET worker_deadline=now()+interval '20 seconds'
			WHERE id=$1 AND state='running' AND NOT cancel_requested AND worker_deadline>now()`, job.q.ID)
		cancel()
		if auth != nil || err != nil {
			stop(failedDuring("authorization", errors.New("SQL access required by the running statement was revoked or could not be verified")))
			return
		}
		if lease != nil || tag.RowsAffected() != 1 {
			stop(context.Canceled)
			return
		}
	}
}

func (s *Server) finish(job work, q query, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tx, e := s.db.Begin(ctx)
	if e != nil {
		dbError(e)
		return
	}
	defer tx.Rollback(ctx)
	e = s.finishInTx(ctx, tx, job, q, err)
	if e == nil {
		e = tx.Commit(ctx)
	}
	dbError(e)
}

func (s *Server) finishInTx(ctx context.Context, tx pgx.Tx, job work, q query, failure error) error {
	state, result := "succeeded", "SUCCESS"
	message := ""
	if failure != nil {
		diagnose(&q, failure)
		state, result, message = "failed", "FAILED", limitText(redactDiagnostic(failure.Error()), 1100)
	}
	encoded, _ := json.Marshal(q.Columns)
	var durationMS int64
	var requestFingerprint string
	var total int
	err := tx.QueryRow(ctx, `UPDATE console_sql_queries SET state=CASE WHEN cancel_requested THEN 'cancelled' ELSE $2 END,
		columns=$3,rows=CASE WHEN statement_count>1 THEN rows ELSE $4 END,pages=$5,truncated=$6,
		message=CASE WHEN cancel_requested THEN 'SQL run cancelled' ELSE $7 END,
		finished_at=now(),duration_ms=COALESCE((extract(epoch FROM now()-started_at)*1000)::bigint,0),
		error_class=CASE WHEN cancel_requested THEN '' ELSE $9 END,
		error_summary=CASE WHEN cancel_requested THEN 'SQL run cancelled' ELSE $10 END,driver_log=$11,phase_times=$12,
		expires_at=CASE WHEN NOT cancel_requested AND $2='succeeded' AND $3::jsonb<>'null'::jsonb THEN now()+make_interval(secs=>$8) END,
		cleanup_after=CASE WHEN cancel_requested OR $2<>'succeeded' THEN now()+interval '30 seconds'
			WHEN $5>0 THEN now()+make_interval(secs=>$8) END WHERE id=$1 AND state='running' AND worker_deadline>now()
		RETURNING state,duration_ms,fingerprint,statement_count`,
		job.q.ID, state, encoded, q.Rows, q.Pages, q.Truncated, message, s.cfg.Retention.Seconds(), q.ErrorClass, q.ErrorSummary, q.DriverLog, q.Times).Scan(&state, &durationMS, &requestFingerprint, &total)
	if err != nil {
		return err
	}
	if state == "cancelled" {
		result = "FAILED"
		failure = failedDuring("cancelled", errors.New("SQL run cancelled"))
	}
	event := sqlAuditDetails{RequestFingerprint: requestFingerprint, State: state, DurationMS: durationMS, Plan: job.q.statementPlan()}
	if event.Plan.Kind == "script" {
		counts := scriptAuditCounts{Total: total}
		err := tx.QueryRow(ctx, `SELECT count(*),count(*) FILTER (WHERE operation<>''),
			COALESCE(min(ordinal) FILTER (WHERE state='failed'),0)
			FROM console_sql_queries WHERE parent_id=$1`, job.q.ID).
			Scan(&counts.Attempted, &counts.EngineAccepted, &counts.FailedStep)
		if err != nil {
			return err
		}
		counts.Skipped = max(0, counts.Total-counts.Attempted)
		event.Script = &counts
	} else {
		event.Step, event.StatementFingerprint, event.OperationID = 1, fingerprint(job.SQL), q.Operation
		event.Outcome = q.AuditOutcome
		event.ObjectUUIDs, event.EngineSucceeded = q.AuditObjects, q.EngineSucceeded
	}
	return auditSQL(ctx, tx, job.x, job.q.ID, "SQL_FINISH", result, event, failure)
}
