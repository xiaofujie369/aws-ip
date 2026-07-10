package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/example/aws-auto-ip-recovery/backend/internal/security"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

var allowedHistory = map[string]string{"check_rounds": "started_at", "probe_results": "checked_at", "recovery_jobs": "started_at"}

func (s *Server) history(table, column string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		order, ok := allowedHistory[table]
		if !ok {
			apiError(w, 500, "internal_error", "invalid history table")
			return
		}
		items, e := queryMaps(r, s.Store.DB, fmt.Sprintf("SELECT * FROM %s WHERE %s=? ORDER BY %s DESC LIMIT ?", table, column, order), chi.URLParam(r, "id"), pageLimit(r))
		if e != nil {
			apiError(w, 500, "database_error", e.Error())
			return
		}
		jsonOut(w, 200, items)
	}
}
func (s *Server) instanceChildren(table string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if table != "probe_definitions" && table != "dns_bindings" {
			apiError(w, 500, "internal_error", "invalid child table")
			return
		}
		items, e := queryMaps(r, s.Store.DB, "SELECT * FROM "+table+" WHERE instance_id=? ORDER BY created_at", chi.URLParam(r, "id"))
		if e != nil {
			apiError(w, 500, "database_error", e.Error())
			return
		}
		jsonOut(w, 200, items)
	}
}
func (s *Server) getRecovery(w http.ResponseWriter, r *http.Request) {
	j, e := s.Store.Recovery(r.Context(), chi.URLParam(r, "id"))
	if e != nil {
		notFound(w, e)
		return
	}
	jsonOut(w, 200, j)
}
func (s *Server) recoveryEvents(w http.ResponseWriter, r *http.Request) {
	items, e := queryMaps(r, s.Store.DB, "SELECT id,recovery_job_id,step,status,message,metadata_json,created_at FROM recovery_events WHERE recovery_job_id=? ORDER BY id", chi.URLParam(r, "id"))
	if e != nil {
		apiError(w, 500, "database_error", e.Error())
		return
	}
	jsonOut(w, 200, items)
}
func (s *Server) recoveryStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		apiError(w, 500, "stream_unsupported", "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	id := chi.URLParam(r, "id")
	last := int64(0)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		rows, e := s.Store.DB.QueryContext(r.Context(), "SELECT id,step,status,message,created_at FROM recovery_events WHERE recovery_job_id=? AND id>? ORDER BY id", id, last)
		if e != nil {
			return
		}
		terminal := false
		for rows.Next() {
			var eventID int64
			var step, status string
			var message sql.NullString
			var created time.Time
			if rows.Scan(&eventID, &step, &status, &message, &created) != nil {
				continue
			}
			last = eventID
			b, _ := json.Marshal(map[string]any{"id": eventID, "step": step, "status": status, "message": message.String, "created_at": created})
			fmt.Fprintf(w, "id: %d\nevent: recovery\ndata: %s\n\n", eventID, b)
			if step == "succeeded" || step == "partially_succeeded" || step == "failed" || step == "cancelled" {
				terminal = true
			}
		}
		rows.Close()
		flusher.Flush()
		if terminal {
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Server) listProbeAgents(w http.ResponseWriter, r *http.Request) {
	items, e := queryMaps(r, s.Store.DB, "SELECT id,name,token_prefix,region,labels_json,enabled,allowed_ports_json,last_seen_at,last_ip,version,created_at FROM probe_agents ORDER BY name")
	if e != nil {
		apiError(w, 500, "database_error", e.Error())
		return
	}
	jsonOut(w, 200, items)
}
func (s *Server) createProbeAgent(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name         string            `json:"name"`
		Region       string            `json:"region"`
		Labels       map[string]string `json:"labels"`
		AllowedPorts []int             `json:"allowed_ports"`
	}
	if decode(w, r, &in) != nil {
		return
	}
	if cleanName(in.Name) == "" {
		apiError(w, 400, "validation_error", "name is required")
		return
	}
	token, _ := security.RandomToken(32)
	id := uuid.NewString()
	labels, _ := json.Marshal(in.Labels)
	ports, _ := json.Marshal(in.AllowedPorts)
	_, e := s.Store.DB.ExecContext(r.Context(), "INSERT INTO probe_agents(id,name,token_prefix,token_hash,region,labels_json,allowed_ports_json,created_at) VALUES(?,?,?,?,?,?,?,UTC_TIMESTAMP(6))", id, cleanName(in.Name), token[:8], security.HashToken(token), in.Region, string(labels), string(ports))
	if e != nil {
		apiError(w, 409, "create_failed", e.Error())
		return
	}
	s.audit(r, "probe_agent.create", "probe_agent", id, "success", nil)
	jsonOut(w, 201, map[string]any{"id": id, "token": token, "warning": "This token is displayed only once"})
}
func (s *Server) agentAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		if auth == "" {
			apiError(w, 401, "unauthorized", "agent token required")
			return
		}
		var id string
		var enabled bool
		e := s.Store.DB.QueryRowContext(r.Context(), "SELECT id,enabled FROM probe_agents WHERE token_hash=?", security.HashToken(auth)).Scan(&id, &enabled)
		if e != nil || !enabled {
			apiError(w, 401, "unauthorized", "invalid agent token")
			return
		}
		_, _ = s.Store.DB.ExecContext(r.Context(), "UPDATE probe_agents SET last_seen_at=UTC_TIMESTAMP(6),last_ip=?,version=? WHERE id=?", clientIP(r), r.Header.Get("X-Probe-Version"), id)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), contextKey("agent_id"), id)))
	})
}
func (s *Server) agentTasks(w http.ResponseWriter, r *http.Request) {
	agent, _ := r.Context().Value(contextKey("agent_id")).(string)
	tx, e := s.Store.DB.BeginTx(r.Context(), nil)
	if e != nil {
		apiError(w, 500, "database_error", e.Error())
		return
	}
	defer tx.Rollback()
	rows, e := tx.QueryContext(r.Context(), "SELECT id,payload_json FROM probe_tasks WHERE agent_id=? AND (status='queued' OR (status='leased' AND lease_until<UTC_TIMESTAMP(6))) ORDER BY created_at LIMIT 10 FOR UPDATE", agent)
	if e != nil {
		apiError(w, 500, "database_error", e.Error())
		return
	}
	var ids []string
	var tasks []map[string]any
	for rows.Next() {
		var id string
		var payload []byte
		if rows.Scan(&id, &payload) != nil {
			continue
		}
		var task map[string]any
		_ = json.Unmarshal(payload, &task)
		task["id"] = id
		ids = append(ids, id)
		tasks = append(tasks, task)
	}
	rows.Close()
	for _, id := range ids {
		_, e = tx.ExecContext(r.Context(), "UPDATE probe_tasks SET status='leased',lease_until=DATE_ADD(UTC_TIMESTAMP(6),INTERVAL 30 SECOND) WHERE id=?", id)
		if e != nil {
			apiError(w, 500, "database_error", e.Error())
			return
		}
	}
	if e = tx.Commit(); e != nil {
		apiError(w, 500, "database_error", e.Error())
		return
	}
	jsonOut(w, 200, tasks)
}
func (s *Server) agentResult(w http.ResponseWriter, r *http.Request) {
	agent, _ := r.Context().Value(contextKey("agent_id")).(string)
	var result map[string]any
	if decode(w, r, &result) != nil {
		return
	}
	b, _ := json.Marshal(result)
	res, e := s.Store.DB.ExecContext(r.Context(), "UPDATE probe_tasks SET status='completed',result_json=?,completed_at=UTC_TIMESTAMP(6) WHERE id=? AND agent_id=? AND status='leased'", string(b), chi.URLParam(r, "id"), agent)
	if e != nil {
		apiError(w, 500, "database_error", e.Error())
		return
	}
	if n, _ := res.RowsAffected(); n != 1 {
		apiError(w, 409, "invalid_task", "task is not leased to this agent")
		return
	}
	w.WriteHeader(204)
}

func (s *Server) listNotifications(w http.ResponseWriter, r *http.Request) {
	items, e := queryMaps(r, s.Store.DB, "SELECT id,name,type,enabled,events_json,created_at,updated_at FROM notification_channels ORDER BY name")
	if e != nil {
		apiError(w, 500, "database_error", e.Error())
		return
	}
	jsonOut(w, 200, items)
}
func (s *Server) createNotification(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name    string         `json:"name"`
		Type    string         `json:"type"`
		Enabled *bool          `json:"enabled"`
		Events  []string       `json:"events"`
		Config  map[string]any `json:"config"`
	}
	if decode(w, r, &in) != nil {
		return
	}
	if !inList(in.Type, "telegram", "webhook", "smtp") || in.Name == "" {
		apiError(w, 400, "validation_error", "valid name and notification type are required")
		return
	}
	id := uuid.NewString()
	cfg, _ := json.Marshal(in.Config)
	enc, e := s.Vault.Encrypt(string(cfg), "notification:"+id+":config")
	if e != nil {
		apiError(w, 500, "encryption_error", e.Error())
		return
	}
	events, _ := json.Marshal(in.Events)
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	_, e = s.Store.DB.ExecContext(r.Context(), "INSERT INTO notification_channels(id,name,type,config_encrypted,enabled,events_json,created_at,updated_at) VALUES(?,?,?,?,?,?,UTC_TIMESTAMP(6),UTC_TIMESTAMP(6))", id, in.Name, in.Type, enc, enabled, string(events))
	if e != nil {
		apiError(w, 409, "create_failed", e.Error())
		return
	}
	s.audit(r, "notification.create", "notification", id, "success", nil)
	jsonOut(w, 201, map[string]string{"id": id})
}

func (s *Server) listUsers(w http.ResponseWriter, r *http.Request) {
	items, e := queryMaps(r, s.Store.DB, "SELECT id,email,role,is_active,must_change_password,last_login_at,created_at,updated_at FROM users ORDER BY email")
	if e != nil {
		apiError(w, 500, "database_error", e.Error())
		return
	}
	jsonOut(w, 200, items)
}
func (s *Server) createAPIToken(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name      string     `json:"name"`
		Scopes    []string   `json:"scopes"`
		ExpiresAt *time.Time `json:"expires_at"`
	}
	if decode(w, r, &in) != nil {
		return
	}
	if in.Name == "" {
		apiError(w, 400, "validation_error", "token name is required")
		return
	}
	allowed := map[string]bool{"instances:read": true, "instances:write": true, "checks:run": true, "recoveries:run": true, "dns:sync": true, "credentials:manage": true, "audit:read": true}
	for _, x := range in.Scopes {
		if !allowed[x] {
			apiError(w, 400, "validation_error", "invalid token scope: "+x)
			return
		}
	}
	token, _ := security.RandomToken(32)
	id := uuid.NewString()
	scopes, _ := json.Marshal(in.Scopes)
	_, e := s.Store.DB.ExecContext(r.Context(), "INSERT INTO api_tokens(id,user_id,name,token_prefix,token_hash,scopes,expires_at,created_at) VALUES(?,?,?,?,?,?,?,UTC_TIMESTAMP(6))", id, who(r).ID, in.Name, token[:8], security.HashToken(token), string(scopes), in.ExpiresAt)
	if e != nil {
		apiError(w, 409, "create_failed", e.Error())
		return
	}
	s.audit(r, "api_token.create", "api_token", id, "success", nil)
	jsonOut(w, 201, map[string]any{"id": id, "token": token, "warning": "This token is displayed only once"})
}
func (s *Server) listAPITokens(w http.ResponseWriter, r *http.Request) {
	items, e := queryMaps(r, s.Store.DB, "SELECT id,name,token_prefix,scopes,last_used_at,expires_at,revoked_at,created_at FROM api_tokens WHERE user_id=? ORDER BY created_at DESC", who(r).ID)
	if e != nil {
		apiError(w, 500, "database_error", e.Error())
		return
	}
	jsonOut(w, 200, items)
}
func (s *Server) deleteAPIToken(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	_, e := s.Store.DB.ExecContext(r.Context(), "UPDATE api_tokens SET revoked_at=UTC_TIMESTAMP(6) WHERE id=? AND user_id=?", id, who(r).ID)
	if e != nil {
		apiError(w, 500, "database_error", e.Error())
		return
	}
	s.audit(r, "api_token.revoke", "api_token", id, "success", nil)
	w.WriteHeader(204)
}
func (s *Server) auditLogs(w http.ResponseWriter, r *http.Request) {
	items, e := queryMaps(r, s.Store.DB, "SELECT * FROM audit_logs ORDER BY id DESC LIMIT ?", pageLimit(r))
	if e != nil {
		apiError(w, 500, "database_error", e.Error())
		return
	}
	jsonOut(w, 200, items)
}

func queryMaps(r *http.Request, db *sql.DB, q string, args ...any) ([]map[string]any, error) {
	rows, e := db.QueryContext(r.Context(), q, args...)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	cols, e := rows.Columns()
	if e != nil {
		return nil, e
	}
	out := []map[string]any{}
	for rows.Next() {
		values := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range values {
			ptrs[i] = &values[i]
		}
		if e = rows.Scan(ptrs...); e != nil {
			return nil, e
		}
		m := map[string]any{}
		for i, c := range cols {
			switch v := values[i].(type) {
			case []byte:
				var decoded any
				if (strings.HasSuffix(c, "_json") || c == "scopes") && json.Unmarshal(v, &decoded) == nil {
					m[c] = decoded
				} else {
					m[c] = string(v)
				}
			case time.Time:
				m[c] = v.UTC().Format(time.RFC3339Nano)
			default:
				m[c] = v
			}
		}
		delete(m, "password_hash")
		delete(m, "token_hash")
		delete(m, "config_encrypted")
		delete(m, "access_key_id_encrypted")
		delete(m, "secret_access_key_encrypted")
		delete(m, "session_token_encrypted")
		delete(m, "api_token_encrypted")
		out = append(out, m)
	}
	return out, rows.Err()
}
func notFound(w http.ResponseWriter, e error) {
	if errors.Is(e, sql.ErrNoRows) {
		apiError(w, 404, "not_found", "resource not found")
	} else {
		apiError(w, 500, "database_error", e.Error())
	}
}
