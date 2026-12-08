package sqlquery

import (
	"net/http"
	"strings"
	"time"
)

type savedSQL struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	SQL     string    `json:"sql"`
	Updated time.Time `json:"updatedAt"`
}

func (s *Server) listSavedScripts(w http.ResponseWriter, r *http.Request, x user) {
	rows, err := s.db.Query(r.Context(), `SELECT id::text,name,statement,updated_at FROM console_sql_scripts
		WHERE tenant=$1 AND user_id=$2 ORDER BY updated_at DESC,id LIMIT 100`, x.Tenant, x.ID)
	if err != nil {
		reply(w, 503, nil, "saved SQL unavailable")
		return
	}
	defer rows.Close()
	items := []savedSQL{}
	for rows.Next() {
		var item savedSQL
		if err := rows.Scan(&item.ID, &item.Name, &item.SQL, &item.Updated); err != nil {
			reply(w, 503, nil, "saved SQL unavailable")
			return
		}
		items = append(items, item)
	}
	if rows.Err() != nil {
		reply(w, 503, nil, "saved SQL unavailable")
		return
	}
	reply(w, 200, items, "")
}

func (s *Server) saveScript(w http.ResponseWriter, r *http.Request, x user) {
	id := r.PathValue("id")
	var input struct {
		Name string `json:"name"`
		SQL  string `json:"sql"`
	}
	if !decode(w, r, &input) {
		return
	}
	input.Name = strings.TrimSpace(input.Name)
	if !uuidPattern.MatchString(id) || len(input.Name) == 0 || len(input.Name) > 160 ||
		len(input.SQL) > 32768 || strings.TrimSpace(input.SQL) == "" || strings.ContainsRune(input.SQL+input.Name, 0) {
		reply(w, 400, nil, "invalid saved SQL")
		return
	}
	ctx := r.Context()
	tx, err := s.db.Begin(ctx)
	if err != nil {
		reply(w, 503, nil, "saved SQL unavailable")
		return
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,16001603))`, x.Tenant+"/"+x.ID); err != nil {
		reply(w, 503, nil, "saved SQL unavailable")
		return
	}
	var count int
	err = tx.QueryRow(ctx, `SELECT count(*) FROM console_sql_scripts WHERE tenant=$1 AND user_id=$2 AND id<>$3`, x.Tenant, x.ID, id).Scan(&count)
	if err == nil && count >= 100 {
		reply(w, 409, nil, "saved SQL limit reached")
		return
	}
	if err == nil {
		var item savedSQL
		err = tx.QueryRow(ctx, `INSERT INTO console_sql_scripts(id,tenant,user_id,name,statement) VALUES($1,$2,$3,$4,$5)
			ON CONFLICT(id) DO UPDATE SET name=excluded.name,statement=excluded.statement,updated_at=now()
			WHERE console_sql_scripts.tenant=$2 AND console_sql_scripts.user_id=$3
			RETURNING id::text,name,statement,updated_at`, id, x.Tenant, x.ID, input.Name, input.SQL).
			Scan(&item.ID, &item.Name, &item.SQL, &item.Updated)
		if err == nil {
			err = audit(ctx, tx, x, id, "SQL_SCRIPT_SAVE", "SUCCESS", "saved SQL script updated")
		}
		if err == nil && tx.Commit(ctx) == nil {
			reply(w, 200, item, "")
			return
		}
	}
	reply(w, 503, nil, "could not save SQL script")
}

func (s *Server) deleteScript(w http.ResponseWriter, r *http.Request, x user) {
	id := r.PathValue("id")
	if !uuidPattern.MatchString(id) {
		reply(w, 404, nil, "saved SQL not found")
		return
	}
	ctx := r.Context()
	tx, err := s.db.Begin(ctx)
	if err != nil {
		reply(w, 503, nil, "saved SQL unavailable")
		return
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `DELETE FROM console_sql_scripts WHERE id=$1 AND tenant=$2 AND user_id=$3`, id, x.Tenant, x.ID)
	if err == nil && tag.RowsAffected() == 0 {
		reply(w, 404, nil, "saved SQL not found")
		return
	}
	if err == nil {
		err = audit(ctx, tx, x, id, "SQL_SCRIPT_DELETE", "SUCCESS", "saved SQL script deleted")
	}
	if err != nil || tx.Commit(ctx) != nil {
		reply(w, 503, nil, "could not delete SQL script")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
