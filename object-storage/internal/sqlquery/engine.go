package sqlquery

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

var errEngineOperationIdentity = errors.New("Kyuubi operation identity does not match the authenticated user")

type handle struct {
	ID string `json:"identifier"`
}
type engineRow struct {
	Fields []struct {
		Type  string          `json:"dataType"`
		Value json.RawMessage `json:"value"`
	} `json:"fields"`
}
type engineResult struct {
	Rows []engineRow `json:"rows"`
}

func (s *Server) monitorEngineAuth(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	p := Profile{KyuubiUser: "console_00000000000000000000000000000000"}
	for ctx.Err() == nil {
		probe, cancel := context.WithTimeout(ctx, 8*time.Second)
		err := s.clients.checkKyuubiAuth(probe, p)
		cancel()
		s.engineHealthMu.Lock()
		s.engineHealthAt, s.engineHealthErr = time.Now(), err
		s.engineHealthMu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Server) engineAuthReady() error {
	s.engineHealthMu.RLock()
	defer s.engineHealthMu.RUnlock()
	if s.engineHealthErr != nil {
		return s.engineHealthErr
	}
	if time.Since(s.engineHealthAt) > 75*time.Second {
		return errors.New("Kyuubi authentication verification is pending")
	}
	return nil
}

func (s *Server) run(ctx context.Context, job work) {
	ctx, end := context.WithTimeout(ctx, s.cfg.Timeout)
	defer end()
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	go s.keepLease(ctx, job, stop)
	if job.sheet.ID != "" {
		sh, err := s.readSheet(ctx, job.x, job.sheet.ID)
		if err != nil || sh.Revision != job.sheet.Revision {
			s.finish(job, job.q, errors.New("Worksheet expired or changed. Reset the session."))
			return
		}
		job.sheet = sh
	}
	if job.q.statementPlan().Kind == "script" {
		finished, err := s.executeScript(ctx, job)
		if !finished {
			s.finish(job, job.q, executionError(ctx, err))
		}
		return
	}
	if statements, err := splitStatements(job.SQL); err != nil || len(statements) != 1 {
		s.finish(job, job.q, errors.New("could not recover the queued SQL statement"))
		return
	} else {
		job.SQL = statements[0]
	}
	q, err := s.execute(ctx, job)
	s.finish(job, q, executionError(ctx, err))
}

func executionError(ctx context.Context, err error) error {
	if err != nil && ctx.Err() != nil {
		return context.Cause(ctx)
	}
	return err
}

func (s *Server) execute(ctx context.Context, job work) (query, error) {
	parsed, err := s.planStatement(ctx, job.SQL, job.sheet.scope())
	if err != nil {
		return job.q, failedDuring("planning", err)
	}
	if err := checkRisks(parsed.Risks, 1, job.AcknowledgedRisks); err != nil {
		return job.q, failedDuring("confirmation", err)
	}
	submitted := job.q.statementPlan()
	if !slices.EqualFunc(submitted.Targets, parsed.Targets, func(a, b statementTarget) bool {
		return a.Resource == b.Resource && a.Type == b.Type && a.UUID == b.UUID
	}) {
		return job.q, failedDuring("binding", errors.New("SQL target changed after submission"))
	}
	job.q.Plan = &parsed
	bindings, err := s.bindQuery(ctx, job)
	if err != nil {
		return job.q, err
	}
	p, session, closeSession, err := s.openEngineSession(ctx, &job)
	if err != nil {
		return job.q, err
	}
	defer closeSession()
	q, err := s.executeStatement(ctx, job, p, session, job.q.ID, bindings)
	if err == nil {
		err = job.sheet.apply(ctx, s, job, parsed)
	}
	return q, err
}

func (s *Server) openEngineSession(ctx context.Context, job *work) (Profile, string, func(), error) {
	started := time.Now()
	job.q.Times.Reused = job.sheet.Handle != ""
	defer func() { job.q.Times.Session = time.Since(started).Milliseconds() }()
	p := engineProfile(job.x)
	if _, err := s.actualUser(ctx, job.x.actor); err != nil {
		return p, "", nil, errors.New("SQL access was revoked")
	}
	if err := s.engineAuthReady(); err != nil {
		return p, "", nil, err
	}
	if job.sheet.Handle != "" {
		path := "/sessions/" + job.sheet.Handle
		if err := s.verifyDriver(ctx, p, path, job.sheet.Binding); err != nil {
			return p, "", nil, errors.New("Worksheet session unavailable. Reset the session and retry.")
		}
		// Fence a lost worker. A stale parser snapshot must never be paired with
		// a session on which the previous statement may already have executed.
		tag, err := s.db.Exec(ctx, `UPDATE console_sql_worksheets SET expires_at='-infinity'
          WHERE tenant=$1 AND user_id=$2 AND sheet=$3 AND revision=$4 AND expires_at>now()`, job.x.Tenant, job.x.ID, job.sheet.ID, job.sheet.Revision)
		if err != nil || tag.RowsAffected() != 1 {
			return p, "", nil, errors.New("Worksheet session changed. Reset and retry.")
		}
		return p, path, job.sheet.release(s, p), nil
	}
	var session handle
	status, err := s.clients.engine(ctx, p, http.MethodPost, "/sessions", map[string]any{"configs": map[string]string{
		"spark.sql.sparkconsole.session":            job.q.ID,
		"spark.sql.iceberg.merge-schema":            "false",
		"spark.sql.sources.partitionOverwriteMode":  "dynamic",
		"spark.sql.thriftServer.incrementalCollect": "true",
	}}, &session)
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return p, "", nil, fmt.Errorf("Kyuubi REST rejected the signed console identity (HTTP %d); verify the shared signing key", status)
	}
	if err != nil || !uuidPattern.MatchString(session.ID) {
		return p, "", nil, errors.New("could not open Kyuubi SQL session")
	}
	sessionPath := "/sessions/" + session.ID
	closeSession := func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		_, _ = s.clients.engine(cleanup, p, http.MethodDelete, sessionPath, nil, nil)
	}
	if err := s.verifyDriver(ctx, p, sessionPath, job.q.ID); err != nil {
		closeSession()
		return p, "", nil, err
	}
	if job.sheet.ID != "" {
		job.sheet.Handle, job.sheet.Binding = session.ID, job.q.ID
		return p, sessionPath, job.sheet.release(s, p), nil
	}
	return p, sessionPath, closeSession, nil
}

func (s *Server) executeStatement(ctx context.Context, job work, p Profile, sessionPath, sessionID, bindings string) (query, error) {
	q := job.q
	plan := q.statementPlan()
	if plan.Operation != "" || len(plan.References) != 0 {
		q.AuditObjects = auditedObjectUUIDs(s.cfg.catalogName(), bindings)
	}
	if _, err := s.actualUser(ctx, job.x.actor); err != nil {
		return q, errors.New("SQL access was revoked")
	}
	grants, err := s.authorize(ctx, job.x, plan.Access)
	if err != nil || !grantBindingsMatch(grants, job.UUIDs) {
		return q, errors.New("table permission changed")
	}
	var operation handle
	sql := job.SQL
	if plan.Rewrite != "" {
		sql = plan.Rewrite
	}
	binding := sessionID
	if job.sheet.Binding != "" {
		binding = job.sheet.Binding
	}
	if err := s.installTicket(ctx, p, sessionPath, binding, job, sql, bindings); err != nil {
		return q, err
	}
	var active bool
	if err := s.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM console_sql_queries
		WHERE id=$1 AND state='running' AND NOT cancel_requested AND worker_deadline>now())`, sessionID).Scan(&active); err != nil || !active {
		return q, errors.New("SQL run is no longer active")
	}
	engineStart := time.Now()
	_, err = s.clients.engine(ctx, p, http.MethodPost, sessionPath+"/operations/statement", map[string]any{
		"statement": sql, "runAsync": true, "queryTimeout": int(s.cfg.Timeout.Seconds()),
	}, &operation)
	if err != nil || !uuidPattern.MatchString(operation.ID) {
		return q, errors.New("Kyuubi did not accept the statement")
	}
	q.Operation = operation.ID
	op := "/operations/" + operation.ID
	finished := false
	var log operationLog
	var nextLogCheck time.Time
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		if !finished || ctx.Err() != nil {
			_, _ = s.clients.engine(cleanup, p, http.MethodPut, op, map[string]string{"action": "cancel"}, nil)
		}
		_, _ = s.clients.engine(cleanup, p, http.MethodPut, op, map[string]string{"action": "close"}, nil)
	}()
	tag, err := s.db.Exec(ctx, `UPDATE console_sql_queries SET operation=$2 WHERE id=$1 AND state='running'
		AND (worker_deadline>now() OR EXISTS(SELECT 1 FROM console_sql_queries p WHERE p.id=$3
			AND p.state='running' AND p.worker_deadline>now() AND NOT p.cancel_requested))`, q.ID, q.Operation, sessionID)
	if err != nil || tag.RowsAffected() != 1 {
		return q, errors.New("could not record the operation")
	}
	err = s.waitOperation(ctx, p, op, func() {
		if time.Now().Before(nextLogCheck) {
			return
		}
		nextLogCheck = time.Now().Add(3 * time.Second)
		s.sampleOperationLog(ctx, p, op, q.ID, &log)
	})
	q.Times.Engine = time.Since(engineStart).Milliseconds()
	var failure engineFailure
	if !errors.Is(err, errEngineOperationIdentity) && (log.count > 0 || err != nil) {
		logCtx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		s.readOperationLog(logCtx, p, op, &log, 50)
		cancel()
		q.DriverLog = log.excerpt()
		if errors.As(err, &failure) {
			err = failureFromLog(failure, q.DriverLog)
		} else if err != nil && ctx.Err() == nil {
			failure = failureFromLog(engineEvent{}.failure(), q.DriverLog)
			if failure.Class != "" {
				err = failure
			}
		}
	}
	if err != nil {
		return q, err
	}
	finished = true
	q.EngineSucceeded = len(q.AuditObjects) != 0
	if plan.Kind != "query" && plan.Kind != "metadata" {
		return q, nil
	}

	materialize := time.Now()
	var metadata struct {
		Columns []column `json:"columns"`
	}
	status, err := s.clients.engine(ctx, p, http.MethodGet, op+"/resultsetmetadata", nil, &metadata)
	if plan.Kind == "metadata" && (status == http.StatusNotFound || (err == nil && len(metadata.Columns) == 0)) {
		return q, nil
	}
	if err != nil || len(metadata.Columns) == 0 || len(metadata.Columns) > 512 {
		return q, errors.New("result schema unavailable or too wide")
	}
	q.Columns = metadata.Columns
	q, err = s.savePages(ctx, p, op, q)
	q.Times.Result = time.Since(materialize).Milliseconds()
	return q, err
}

func (s *Server) bindQuery(ctx context.Context, job work) (string, error) {
	q := job.q
	plan := q.statementPlan()
	grants, err := s.authorize(ctx, job.x, plan.Access)
	if err != nil || !grantBindingsMatch(grants, job.UUIDs) {
		return "", errors.New("table permission changed")
	}
	if len(grants) == 0 {
		return "-", nil
	}
	check, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	catalog, err := s.clients.catalog(check)
	if err != nil {
		return "", err
	}
	for _, target := range plan.Targets {
		if target.Type != "renameTo" {
			continue
		}
		if _, err := catalog.table(check, target.Resource); err == nil {
			return "", errors.New("rename destination already exists")
		} else if !isCatalogNotFound(err) {
			return "", errors.New("could not verify rename destination")
		}
		if _, err := catalog.view(check, target.Resource); err == nil {
			return "", errors.New("rename destination already exists")
		} else if !isCatalogNotFound(err) {
			return "", errors.New("could not verify rename destination")
		}
	}
	bindings := []string{}
	tableUUIDs := make(map[string]string)
	for i, target := range plan.Access {
		if target.Scope != "table" && target.Scope != "view" {
			continue
		}
		name := target.Resource
		var uuid string
		var version string
		if target.Scope == "view" {
			info, err := catalog.view(check, name)
			if err != nil || (target.ViewVersion != 0 && target.ViewVersion != info.CurrentVersion) {
				return "", errors.New("view unavailable or has been replaced")
			}
			uuid = info.UUID
			version = ":" + strconv.Itoa(info.CurrentVersion)
		} else {
			uuid = tableUUIDs[name]
			if uuid == "" {
				info, err := catalog.table(check, name)
				if err != nil {
					if isCatalogNotFound(err) && slices.Contains([]string{"write", "overwrite", "update", "merge", "deleteRows"}, target.Action) {
						return "", errors.New("write target must be an existing managed Iceberg table; views are read-only")
					}
					return "", errors.New("table unavailable or has been replaced")
				}
				uuid = info.UUID
				tableUUIDs[name] = uuid
			}
		}
		expected := tableUUID(grants[i])
		if expected != "" && expected != uuid {
			return "", errors.New("catalog object has been replaced")
		}
		binding := withoutCatalog(name) + "=" + uuid + version
		if !slices.Contains(bindings, binding) {
			bindings = append(bindings, binding)
		}
		if target.Scope == "table" && target.Action == "snapshotRead" {
			historical := "@history:" + withoutCatalog(name) + "=" + uuid
			if !slices.Contains(bindings, historical) {
				bindings = append(bindings, historical)
			}
		}
		if target.Scope == "table" && target.Action == "branchWrite" {
			wap := "@wap:" + withoutCatalog(target.Resource) + "=" + uuid
			if !slices.Contains(bindings, wap) {
				bindings = append(bindings, wap)
			}
		}
		if target.BranchTable != "" {
			base, ok := branchBase(target.BranchTable)
			if !ok || base != name || target.Scope != "table" {
				return "", errors.New("invalid Iceberg branch binding")
			}
			branch := "@branch:" + withoutCatalog(target.BranchTable) + "=" + uuid
			if !slices.Contains(bindings, branch) {
				bindings = append(bindings, branch)
			}
		}
		if plan.Kind == "metadata" && len(plan.Access) == 1 && target.Scope == "table" && slices.Contains(maintenanceActions, target.Action) {
			marker := "@maintenance"
			if target.Action == "rewriteDataFiles" {
				marker = "@compaction"
			}
			bindings = append(bindings, marker+"="+uuid)
		}
		if target.MetadataTable != "" {
			base, ok := metadataBase(target.MetadataTable)
			if !ok || base != name || target.Scope != "table" {
				return "", errors.New("invalid Iceberg metadata relation binding")
			}
			metadata := withoutCatalog(target.MetadataTable) + "=" + uuid + ":metadata"
			if !slices.Contains(bindings, metadata) {
				bindings = append(bindings, metadata)
			}
		}
	}
	for _, target := range plan.Targets {
		if target.Type != "replace" && target.Type != "replaceOrCreate" {
			continue
		}
		name := withoutCatalog(target.Resource)
		if target.UUID != "" {
			if tableUUIDs[target.Resource] != target.UUID {
				return "", errors.New("replacement target identity changed")
			}
			bindings = append(bindings, "@replace:"+name+"="+target.UUID)
		} else {
			bindings = append(bindings, "@create:"+name+"=00000000-0000-0000-0000-000000000000")
		}
	}
	if len(bindings) == 0 {
		return "-", nil
	}
	return strings.Join(bindings, ","), nil
}

func (s *Server) waitOperation(ctx context.Context, p Profile, path string, onRunning func()) error {
	ticker := time.NewTicker(350 * time.Millisecond)
	defer ticker.Stop()
	for ctx.Err() == nil {
		var status engineEvent
		if _, err := s.clients.engine(ctx, p, http.MethodGet, path+"/event", nil, &status); err != nil {
			return err
		}
		if status.User != p.KyuubiUser {
			return errEngineOperationIdentity
		}
		switch strings.TrimSuffix(status.State, "_STATE") {
		case "FINISHED":
			return nil
		case "INITIALIZED", "PENDING", "RUNNING", "COMPILED", "UNKNOWN":
			if onRunning != nil {
				onRunning()
			}
		default:
			return status.failure()
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
	return ctx.Err()
}

func (s *Server) verifyDriver(ctx context.Context, p Profile, path, sessionID string) error {
	values := []string{
		"spark-console-driver-v7", sessionID,
		"org.sparkconsole.ManagedSparkCatalog", "org.sparkconsole.ManagedRESTCatalog",
		s.cfg.PolarisID, "PRINCIPAL_ROLE:" + s.cfg.PolarisRole, s.cfg.Polaris, s.cfg.Warehouse,
		"false", s.cfg.catalogName(), s.cfg.Realm, "false", "false", "dynamic", "true",
	}
	mac := hmac.New(sha256.New, []byte(s.cfg.SigningKey))
	mac.Write([]byte(strings.Join(values, "\n")))
	if err := s.verifySQLValue(ctx, p, path, "SELECT spark_console_guard_handshake()", base64.StdEncoding.EncodeToString(mac.Sum(nil)), 0); err != nil {
		return errors.New("Spark Driver Guard v7 handshake failed; verify the Driver JAR, signing key and managed catalog settings")
	}
	return nil
}

func (s *Server) installTicket(ctx context.Context, p Profile, session, sessionID string, job work, sql, bindings string) error {
	deadline, _ := ctx.Deadline()
	procedure, err := job.q.statementPlan().procedureBinding()
	if err != nil {
		return err
	}
	raw := strings.Join([]string{
		sessionID, job.x.ID, job.x.Tenant, job.q.Catalog,
		fingerprint(strings.Join(job.UUIDs, "\n")), fingerprint(sql),
		strconv.FormatInt(deadline.Unix()+15, 10), job.q.statementPlan().description(), bindings, procedure,
	}, "\n")
	payload := base64.RawURLEncoding.EncodeToString([]byte(raw))
	mac := hmac.New(sha256.New, []byte(s.cfg.SigningKey))
	mac.Write([]byte("spark-console-driver-v2\n" + payload))
	ticket := payload + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	var result handle
	_, err = s.clients.engine(ctx, p, http.MethodPost, session+"/operations/statement", map[string]any{
		"statement": "SET spark.sql.sparkconsole.authorizationToken=" + ticket, "runAsync": true,
	}, &result)
	if err != nil || !uuidPattern.MatchString(result.ID) {
		return errors.New("could not install Spark Driver authorization")
	}
	op := "/operations/" + result.ID
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		_, _ = s.clients.engine(cleanup, p, http.MethodPut, op, map[string]string{"action": "close"}, nil)
	}()
	if err := s.waitOperation(ctx, p, op, nil); err != nil {
		return errors.New("Spark Driver rejected session authorization")
	}
	return nil
}

func (s *Server) verifySQLValue(ctx context.Context, p Profile, session, statement, expected string, column int) error {
	var result handle
	_, err := s.clients.engine(ctx, p, http.MethodPost, session+"/operations/statement", map[string]any{
		"statement": statement, "runAsync": false, "queryTimeout": 180,
	}, &result)
	if err != nil || !uuidPattern.MatchString(result.ID) {
		return errors.New("Kyuubi SQL catalog policy is unavailable")
	}
	op := "/operations/" + result.ID
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		_, _ = s.clients.engine(cleanup, p, http.MethodPut, op, map[string]string{"action": "close"}, nil)
	}()
	var values engineResult
	_, err = s.clients.engine(ctx, p, http.MethodGet, op+"/rowset?maxrows=1&fetchorientation=FETCH_NEXT", nil, &values)
	var value string
	if err != nil || len(values.Rows) != 1 || len(values.Rows[0].Fields) <= column ||
		json.Unmarshal(values.Rows[0].Fields[column].Value, &value) != nil || value != expected {
		return errors.New("Kyuubi SQL catalog policy does not match the configured user")
	}
	return nil
}

func (s *Server) savePages(ctx context.Context, p Profile, path string, q query) (query, error) {
	used := 0
	page := resultPage{Rows: [][]json.RawMessage{}}
	pageBytes := 0
	flush := func() error {
		if len(page.Rows) == 0 {
			return nil
		}
		raw, err := json.Marshal(page)
		if err == nil {
			err = s.clients.put(ctx, q.ID, q.Pages+1, raw)
		}
		if err != nil {
			return errors.New("could not store query result page")
		}
		q.Pages++
		page.Rows = page.Rows[:0]
		pageBytes = 0
		return nil
	}
	for !q.Truncated {
		var batch engineResult
		batchSize := min(200, s.cfg.MaxRows-q.Rows+1)
		fetchPath := path + "/rowset?maxrows=" + strconv.Itoa(batchSize) + "&fetchorientation=FETCH_NEXT"
		if _, err := s.clients.engine(ctx, p, http.MethodGet, fetchPath, nil, &batch); err != nil {
			return q, err
		}
		if len(batch.Rows) == 0 {
			break
		}
		if len(batch.Rows) > batchSize {
			return q, errors.New("invalid Kyuubi fetch batch")
		}
		for _, row := range batch.Rows {
			if len(row.Fields) != len(q.Columns) {
				return q, errors.New("invalid Kyuubi result row")
			}
			values := make([]json.RawMessage, len(row.Fields))
			for i, f := range row.Fields {
				if len(f.Value) == 0 {
					f.Value = json.RawMessage("null")
				}
				// Preserve numeric precision across JavaScript JSON parsing.
				if (f.Type == "I64_VAL" || strings.HasPrefix(f.Type, "DECIMAL")) &&
					f.Value[0] != '"' && string(f.Value) != "null" {
					f.Value, _ = json.Marshal(string(f.Value))
				}
				values[i] = f.Value
			}
			if q.Rows == 0 && q.Plan != nil && q.Plan.Operation != "" {
				q.AuditOutcome = snapshotOutcome(q.Plan.Operation, q.Columns, values)
			}
			data, err := json.Marshal(values)
			if err != nil || len(data) > 128<<10 {
				return q, fmt.Errorf("result row exceeds 128 KiB")
			}
			if q.Rows >= s.cfg.MaxRows || used+len(data)+1 > s.cfg.MaxBytes {
				q.Truncated = true
				break
			}
			if len(page.Rows) == 200 || pageBytes+len(data) > 1<<20 {
				if err := flush(); err != nil {
					return q, err
				}
			}
			page.Rows = append(page.Rows, values)
			q.Rows++
			used += len(data) + 1
			pageBytes += len(data) + 1
		}
	}
	return q, flush()
}
