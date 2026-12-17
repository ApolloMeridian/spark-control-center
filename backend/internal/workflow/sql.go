package workflow

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"spark-control-center/backend/internal/domain"
	"spark-control-center/backend/internal/sqlidentity"
)

func hasSQL(flow domain.Workflow) bool {
	for _, n := range flow.Nodes {
		if n.Kind == "sql" {
			return true
		}
	}
	return false
}

var parameterName = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z_0-9]{0,63}$`)
var parameterValue = regexp.MustCompile(`^[a-zA-Z0-9_.: -]{0,256}$`)

func renderSQL(n domain.WorkflowNode, values map[string]string, at time.Time, zone, id string, attempt int) (string, string, error) {
	if len(values) != len(n.Parameters) {
		return "", "", invalid("duplicate SQL parameter")
	}
	sql, err := ExpandDates(n.Manifest, at, zone)
	if err != nil {
		return "", "", err
	}
	for _, p := range n.Parameters {
		v := values[p.Name]
		if !parameterName.MatchString(p.Name) || !parameterValue.MatchString(v) || strings.Contains(v, "--") || p.Required && v == "" {
			return "", "", invalid("invalid SQL parameter name or value")
		}
		sql = strings.ReplaceAll(sql, "{{"+p.Name+"}}", v)
	}
	if len(sql) > 32768 || strings.TrimSpace(sql) == "" || strings.Contains(sql, "{{") || strings.ContainsRune(sql, 0) {
		return "", "", invalid("invalid SQL or unresolved parameter")
	}
	return sql, fmt.Sprintf("sql-%s-%d", id, attempt), nil
}

// One stable request key per attempt, including recovery after an ambiguous HTTP response.
func taskRequestID(id string, attempt int) string {
	h := sha256.Sum256([]byte(fmt.Sprintf("workflow:%s:%d", id, attempt)))
	return fmt.Sprintf("%x-%x-%x-%x-%x", h[:4], h[4:6], h[6:8], h[8:10], h[10:16])
}

var gatewayClient = &http.Client{Timeout: 19 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

type sqlDenied string

func (e sqlDenied) Error() string { return string(e) }

func (s *Service) sqlRPC(ctx context.Context, userID, tenantID, path string, body any) (string, error) {
	if !s.cfg.SQLEnabled || userID == "" || tenantID == "" {
		return "", sqlDenied("SQL access required")
	}
	data, err := json.Marshal(body)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.cfg.SQLURL+path, bytes.NewReader(data))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	sqlidentity.Sign(req, userID, tenantID, s.cfg.SQLSigningKey)
	res, err := gatewayClient.Do(req)
	if err != nil {
		return "", errors.New("SQL gateway unavailable")
	}
	defer res.Body.Close()
	if res.StatusCode == 409 && strings.HasSuffix(path, "/cancel") {
		return "", nil
	}
	if res.StatusCode >= 500 || res.StatusCode == 429 {
		return "", errors.New("SQL gateway busy or unavailable")
	}
	if res.StatusCode == 409 {
		return "", sqlDenied("SQL requires interactive confirmation or conflicts with a previous request")
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return "", sqlDenied(fmt.Sprintf("SQL gateway rejected task (HTTP %d). Check SQL permissions and syntax.", res.StatusCode))
	}
	var out struct {
		ID    string
		Valid bool
	}
	if json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&out) != nil || (!out.Valid && len(out.ID) != 36) {
		return "", errors.New("invalid SQL gateway reply")
	}
	return out.ID, nil
}

func (s *Service) sqlEffect(ctx context.Context, e workflowEffect, run domain.WorkflowRun, t domain.TaskRun) (effectResult, error) {
	key := taskRequestID(t.ID, t.Attempt)
	var query string
	err := s.pool.QueryRow(ctx, `SELECT id::text FROM console_sql_queries WHERE tenant=$1 AND user_id=$2 AND request_key=$3 AND parent_id IS NULL`, run.Snapshot.TenantID, run.OwnerID, key).Scan(&query)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return effectResult{}, err
	}
	if e.Kind == "kill" {
		if query == "" || query != t.QueryID {
			return effectResult{Missing: true}, nil
		}
		_, err = s.sqlRPC(ctx, run.OwnerID, run.Snapshot.TenantID, "/v1/queries/"+query+"/cancel", nil)
	} else if query == "" {
		if terminal(run.Status) || run.Status == "cancelling" || run.Status == "paused" || !s.runAuthorized(ctx, run) {
			if e.Uncertain {
				return effectResult{}, errors.New("SQL submission reconciliation pending")
			}
			return effectResult{Skipped: true}, nil
		}
		query, err = s.sqlRPC(ctx, run.OwnerID, run.Snapshot.TenantID, "/v1/queries", map[string]string{"requestId": key, "sql": t.Manifest})
	}
	var denied sqlDenied
	if errors.As(err, &denied) {
		return effectResult{TerminalFailure: true, Message: err.Error()}, nil
	}
	return effectResult{UID: query, Accepted: err == nil}, err
}

func (s *Service) queryState(ctx context.Context, t domain.TaskRun) (string, error) {
	var state string
	err := s.pool.QueryRow(ctx, `SELECT q.state FROM console_sql_queries q JOIN workflow_runs r ON r.id=$1
 WHERE q.id=$2 AND q.request_key=$3 AND q.tenant=r.data#>>'{snapshot,tenantId}' AND q.user_id=r.data->>'ownerId'`, t.RunID, t.QueryID, taskRequestID(t.ID, t.Attempt)).Scan(&state)
	if errors.Is(err, pgx.ErrNoRows) {
		return "FAILED", nil
	}
	if err != nil {
		return "", err
	}
	switch state {
	case "succeeded":
		return "COMPLETED", nil
	case "running", "queued":
		return "RUNNING", nil
	default:
		return "FAILED", nil
	}
}
