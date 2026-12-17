package sqlquery

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
)

// Never accept a Kyuubi handle from a client. The revision pins planning to the
// scope used by the worker, even when several API replicas share the queue.
type worksheet struct {
	ID, Handle, Binding, Revision string
	Context                       sheetContext
	saved                         bool
}
type sheetContext struct {
	Namespace string
	Views     map[string][]objectAccess
	Branch    bool
}

func (sh worksheet) scope() planningContext {
	c := sh.Context
	if c.Views == nil {
		c.Views = make(map[string][]objectAccess)
	}
	return planningContext{namespace: c.Namespace, tempViews: c.Views, wapBranch: c.Branch}
}
func (s *Server) readSheet(ctx context.Context, x user, id string) (worksheet, error) {
	sh := worksheet{ID: id}
	if id == "" {
		return sh, nil
	}
	var valid bool
	err := s.db.QueryRow(ctx, `SELECT handle::text,binding::text,revision::text,context,expires_at>now() AND catalog=$4
 FROM console_sql_worksheets WHERE tenant=$1 AND user_id=$2 AND sheet=$3`, x.Tenant, x.ID, id, s.cfg.catalogID()).Scan(&sh.Handle, &sh.Binding, &sh.Revision, &sh.Context, &valid)
	if errors.Is(err, pgx.ErrNoRows) {
		return sh, nil
	}
	if err != nil || !valid {
		return sh, errors.New("Worksheet session expired. Reset the worksheet session.")
	}
	return sh, nil
}

// All callers hold the same advisory lock as submit and claim.
func (s *Server) checkSheet(ctx context.Context, tx pgx.Tx, x user, id string, creating bool) (string, error) {
	var rev string
	var busy bool
	var count int
	err := tx.QueryRow(ctx, `SELECT COALESCE((SELECT revision::text FROM console_sql_worksheets WHERE tenant=$1 AND user_id=$2 AND sheet=$3),''),
 EXISTS(SELECT 1 FROM console_sql_queries WHERE tenant=$1 AND user_id=$2 AND worksheet_id=$3 AND state IN ('queued','running')),
 (SELECT count(*) FROM (SELECT sheet FROM console_sql_worksheets WHERE tenant=$1 AND user_id=$2
 UNION SELECT worksheet_id FROM console_sql_queries WHERE tenant=$1 AND user_id=$2 AND worksheet_id IS NOT NULL AND state IN ('queued','running')) active)`, x.Tenant, x.ID, id).Scan(&rev, &busy, &count)
	if busy || creating && rev == "" && count >= 16 {
		return "", errors.New("worksheet busy or limit reached")
	}
	return rev, err
}

func (sh *worksheet) apply(ctx context.Context, s *Server, job work, plan statementPlan) error {
	scope := sh.scope()
	scope.apply(plan)
	return sh.persist(ctx, s, job, scope)
}
func (sh *worksheet) persist(ctx context.Context, s *Server, job work, scope planningContext) error {
	if sh.ID == "" {
		return nil
	}
	if len(scope.tempViews) > 64 {
		return errors.New("Too many temporary views. Reset the session.")
	}
	tag, err := s.db.Exec(ctx, `INSERT INTO console_sql_worksheets(tenant,user_id,sheet,catalog,handle,binding,revision,context,expires_at)
 SELECT $1,$2,$3,$4,$5,$6,$7,$8,now()+interval '5 minutes' FROM console_sql_queries
 WHERE id=$7 AND state='running' AND worker_deadline>now() AND NOT cancel_requested
 ON CONFLICT(tenant,user_id,sheet) DO UPDATE SET revision=excluded.revision, context=excluded.context, expires_at=excluded.expires_at
 WHERE console_sql_worksheets.handle=excluded.handle`, job.x.Tenant, job.x.ID, sh.ID, job.q.Catalog, sh.Handle, sh.Binding, job.q.ID, sheetContext{scope.namespace, scope.tempViews, scope.wapBranch})
	if err != nil || tag.RowsAffected() != 1 {
		return errors.New("Worksheet session state unavailable. Check execution history before retrying.")
	}
	sh.saved = true
	return nil
}
func (sh *worksheet) release(s *Server, p Profile) func() {
	return func() {
		if sh.saved {
			return
		}
		// An uncertain operation must never leave stale parser state on a reusable session.
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = s.clients.engine(ctx, p, http.MethodDelete, "/sessions/"+sh.Handle, nil, nil)
		_, _ = s.db.Exec(ctx, `DELETE FROM console_sql_worksheets WHERE sheet=$1 AND handle=$2 AND binding=$3 AND revision=$4`, sh.ID, sh.Handle, sh.Binding, sh.Revision)
	}
}

func (s *Server) resetSheet(w http.ResponseWriter, r *http.Request, x user) {
	id := r.PathValue("id")
	if !uuidPattern.MatchString(id) {
		reply(w, 400, nil, "invalid worksheet")
		return
	}
	ctx := r.Context()
	tx, err := s.db.Begin(ctx)
	if err != nil {
		reply(w, 503, nil, "worksheet unavailable")
		return
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(16001602)"); err != nil {
		reply(w, 503, nil, "worksheet unavailable")
		return
	}
	if _, err = s.checkSheet(ctx, tx, x, id, false); err != nil {
		reply(w, 409, nil, "worksheet busy")
		return
	}
	var handle string
	err = tx.QueryRow(ctx, `DELETE FROM console_sql_worksheets WHERE tenant=$1 AND user_id=$2 AND sheet=$3 RETURNING handle::text`, x.Tenant, x.ID, id).Scan(&handle)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) || tx.Commit(ctx) != nil {
		reply(w, 503, nil, "worksheet unavailable")
		return
	}
	if handle != "" {
		_, _ = s.clients.engine(ctx, engineProfile(x), http.MethodDelete, "/sessions/"+handle, nil, nil)
	}
	w.WriteHeader(204)
}

func (s *Server) expireSheets(ctx context.Context) {
	rows, err := s.db.Query(ctx, `DELETE FROM console_sql_worksheets WHERE ctid IN (SELECT w.ctid FROM console_sql_worksheets w WHERE expires_at<=now()
 AND NOT EXISTS(SELECT 1 FROM console_sql_queries q WHERE q.worksheet_id=w.sheet AND q.tenant=w.tenant AND q.user_id=w.user_id AND state IN ('queued','running'))
 ORDER BY expires_at LIMIT 32 FOR UPDATE SKIP LOCKED) RETURNING tenant,user_id,handle::text`)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var x user
		var h string
		if rows.Scan(&x.Tenant, &x.ID, &h) != nil {
			return
		}
		_, _ = s.clients.engine(ctx, engineProfile(x), http.MethodDelete, "/sessions/"+h, nil, nil)
	}
}

// Observed reservations over overlapping minute buckets. Concurrent queries
// share the same engine, so these values cannot be summed as billing data.
type queryCost struct {
	Samples   int     `json:"samples"`
	Seconds   float64 `json:"seconds"`
	Cores     float64 `json:"coreSeconds"`
	Memory    float64 `json:"gibSeconds"`
	Executors int     `json:"maxExecutors"`
}

func (s *Server) cost(ctx context.Context, x user, q query) *queryCost {
	var c queryCost
	hash := sha256.Sum256([]byte(x.Tenant + "\n" + x.ID))
	err := s.db.QueryRow(ctx, `WITH samples AS (
 SELECT cpu,mem,executors,extract(epoch from least(at+interval '1 minute',$3)-greatest(at,$2)) AS seconds
 FROM capacity_engines WHERE engine=$1 AND at>($2::timestamptz-interval '1 minute') AND at<$3)
 SELECT count(*),sum(seconds),sum(cpu*seconds),sum(mem*seconds),max(executors) FROM samples HAVING count(*)>0`, fmt.Sprintf("%x", hash[:16]), q.Started, q.Finished).Scan(&c.Samples, &c.Seconds, &c.Cores, &c.Memory, &c.Executors)
	if err != nil {
		return nil
	}
	return &c
}
