package sqlquery

import (
	"fmt"
	"github.com/jackc/pgx/v5"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type savedSQL struct {
	Version int       `json:"version"`
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	SQL     string    `json:"sql"`
	Updated time.Time `json:"updatedAt"`
}

func (s *Server) listSavedScripts(w http.ResponseWriter, r *http.Request, x user) {
	rows, err := s.db.Query(r.Context(), `SELECT id::text,name,statement,updated_at,version FROM console_sql_scripts
		WHERE tenant=$1 AND user_id=$2 ORDER BY updated_at DESC,id LIMIT 100`, x.Tenant, x.ID)
	if err != nil {
		reply(w, 503, nil, "saved SQL unavailable")
		return
	}
	defer rows.Close()
	items := []savedSQL{}
	for rows.Next() {
		var item savedSQL
		if err := rows.Scan(&item.ID, &item.Name, &item.SQL, &item.Updated, &item.Version); err != nil {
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
		Base int    `json:"baseVersion"`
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
			ON CONFLICT(id) DO UPDATE SET version=console_sql_scripts.last_version+1,last_version=console_sql_scripts.last_version+1,name=excluded.name,statement=excluded.statement,updated_at=now()
			WHERE console_sql_scripts.tenant=$2 AND console_sql_scripts.user_id=$3 AND console_sql_scripts.version=$6
			RETURNING id::text,name,statement,updated_at,version`, id, x.Tenant, x.ID, input.Name, input.SQL, input.Base).
			Scan(&item.ID, &item.Name, &item.SQL, &item.Updated, &item.Version)
		if err == nil && item.Version == 1 && input.Base != 0 {
			reply(w, 409, nil, "Script was removed")
			return
		}
		if err == pgx.ErrNoRows {
			reply(w, 409, nil, "Script has changed. Reload before saving.")
			return
		}
		if err == nil {
			_, err = tx.Exec(ctx, `INSERT INTO console_sql_versions(script,version,name,statement) VALUES($1,$2,$3,$4)`, id, item.Version, item.Name, item.SQL)
		}
		if err == nil {
			err = audit(ctx, tx, x, id, "SQL_SCRIPT_SAVE", "SUCCESS", fmt.Sprintf("version=%d", item.Version))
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

func (s *Server) scriptVersions(w http.ResponseWriter, r *http.Request, x user) {
	id := r.PathValue("id")
	if !uuidPattern.MatchString(id) {
		reply(w, 400, nil, "invalid script")
		return
	}
	before := 2147483647
	if v, err := strconv.Atoi(r.URL.Query().Get("before")); err == nil && v > 0 && v < before {
		before = v
	}
	rows, err := s.db.Query(r.Context(), `SELECT v.script::text,v.name,v.statement,v.created_at,v.version
 FROM console_sql_versions v JOIN console_sql_scripts s ON v.script=s.id
 WHERE s.id=$1 AND s.tenant=$2 AND s.user_id=$3 AND v.version<$4 ORDER BY v.version DESC LIMIT 20`, id, x.Tenant, x.ID, before)
	if err != nil {
		reply(w, 503, nil, "versions unavailable")
		return
	}
	defer rows.Close()
	items := []savedSQL{}
	for rows.Next() {
		var v savedSQL
		if rows.Scan(&v.ID, &v.Name, &v.SQL, &v.Updated, &v.Version) != nil {
			reply(w, 503, nil, "versions unavailable")
			return
		}
		items = append(items, v)
	}
	if rows.Err() != nil {
		reply(w, 503, nil, "versions unavailable")
		return
	}
	reply(w, 200, items, "")
}
func (s *Server) changeVersion(w http.ResponseWriter, r *http.Request, x user) {
	ctx := r.Context()
	id := r.PathValue("id")
	version, err := strconv.Atoi(r.PathValue("version"))
	if err != nil || version < 1 || !uuidPattern.MatchString(id) {
		reply(w, 400, nil, "invalid version")
		return
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		reply(w, 503, nil, "versions unavailable")
		return
	}
	defer tx.Rollback(ctx)
	var current int
	if tx.QueryRow(ctx, `SELECT version FROM console_sql_scripts WHERE id=$1 AND tenant=$2 AND user_id=$3 FOR UPDATE`, id, x.Tenant, x.ID).Scan(&current) != nil {
		reply(w, 404, nil, "script not found")
		return
	}
	if current == version {
		reply(w, 409, nil, "Version is active")
		return
	}
	action := "SQL_SCRIPT_RESTORE"
	statement := `UPDATE console_sql_scripts s SET version=v.version,statement=v.statement,name=v.name,updated_at=now() FROM console_sql_versions v WHERE s.id=v.script AND s.id=$1 AND v.version=$2`
	if r.Method == http.MethodDelete {
		action = "SQL_SCRIPT_VERSION_DELETE"
		statement = `DELETE FROM console_sql_versions WHERE script=$1 AND version=$2`
	}
	tag, err := tx.Exec(ctx, statement, id, version)
	if err == nil && tag.RowsAffected() == 0 {
		reply(w, 404, nil, "version not found")
		return
	}
	if err != nil || audit(ctx, tx, x, id, action, "SUCCESS", fmt.Sprintf("current=%d target=%d", current, version)) != nil || tx.Commit(ctx) != nil {
		reply(w, 503, nil, "version change failed")
		return
	}
	w.WriteHeader(204)
}
