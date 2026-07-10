package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/example/aws-auto-ip-recovery/backend/internal/domain"
	"github.com/example/aws-auto-ip-recovery/backend/internal/security"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

func (s *Server) sessions(w http.ResponseWriter, r *http.Request) {
	items, e := queryMaps(r, s.Store.DB, "SELECT id,ip_address,user_agent,expires_at,revoked_at,created_at,last_seen_at FROM sessions WHERE user_id=? ORDER BY created_at DESC", who(r).ID)
	if e != nil {
		apiError(w, 500, "database_error", e.Error())
		return
	}
	jsonOut(w, 200, items)
}
func (s *Server) revokeSession(w http.ResponseWriter, r *http.Request) {
	res, e := s.Store.DB.ExecContext(r.Context(), "UPDATE sessions SET revoked_at=UTC_TIMESTAMP(6) WHERE id=? AND user_id=?", chi.URLParam(r, "id"), who(r).ID)
	if e != nil {
		apiError(w, 500, "database_error", e.Error())
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		apiError(w, 404, "not_found", "session not found")
		return
	}
	s.audit(r, "auth.session_revoke", "session", chi.URLParam(r, "id"), "success", nil)
	w.WriteHeader(204)
}

type probeInput struct {
	Name       string         `json:"name"`
	Type       string         `json:"type"`
	SourceType string         `json:"source_type"`
	SourceRef  string         `json:"source_ref"`
	Enabled    *bool          `json:"enabled"`
	Required   *bool          `json:"required"`
	Weight     float64        `json:"weight"`
	Config     map[string]any `json:"config"`
}

func (s *Server) updateProbe(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var in probeInput
	if decode(w, r, &in) != nil {
		return
	}
	if !inList(in.Type, "tcp", "tls", "http", "https", "icmp", "dns") || !inList(in.SourceType, "controller", "agent") {
		apiError(w, 400, "validation_error", "invalid probe type or source")
		return
	}
	if in.Weight <= 0 {
		in.Weight = 1
	}
	cfg, _ := json.Marshal(in.Config)
	enabled := true
	required := false
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	if in.Required != nil {
		required = *in.Required
	}
	res, e := s.Store.DB.ExecContext(r.Context(), "UPDATE probe_definitions SET name=?,probe_type=?,source_type=?,source_ref=NULLIF(?,''),enabled=?,required=?,weight=?,config_json=?,updated_at=UTC_TIMESTAMP(6) WHERE id=?", in.Name, in.Type, in.SourceType, in.SourceRef, enabled, required, in.Weight, string(cfg), id)
	if e != nil {
		apiError(w, 409, "update_failed", e.Error())
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		apiError(w, 404, "not_found", "probe not found")
		return
	}
	s.audit(r, "probe.update", "probe", id, "success", nil)
	w.WriteHeader(204)
}
func (s *Server) deleteProbe(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if _, e := s.Store.DB.ExecContext(r.Context(), "DELETE FROM probe_definitions WHERE id=?", id); e != nil {
		apiError(w, 409, "delete_failed", e.Error())
		return
	}
	s.audit(r, "probe.delete", "probe", id, "success", nil)
	w.WriteHeader(204)
}

type dnsInput struct {
	CloudflareAccountID string `json:"cloudflare_account_id"`
	ZoneID              string `json:"zone_id"`
	RecordID            string `json:"record_id"`
	RecordType          string `json:"record_type"`
	RecordName          string `json:"record_name"`
	Comment             string `json:"comment"`
	Proxied             *bool  `json:"proxied"`
	Enabled             *bool  `json:"enabled"`
	Required            *bool  `json:"required_for_recovery"`
	Create              *bool  `json:"create_if_missing"`
	TTL                 int    `json:"ttl"`
}

func (s *Server) updateDNS(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var in dnsInput
	if decode(w, r, &in) != nil {
		return
	}
	if !inList(in.RecordType, "A", "AAAA") || in.TTL < 1 {
		apiError(w, 400, "validation_error", "invalid DNS binding")
		return
	}
	proxied, enabled, required, create := false, true, true, false
	if in.Proxied != nil {
		proxied = *in.Proxied
	}
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	if in.Required != nil {
		required = *in.Required
	}
	if in.Create != nil {
		create = *in.Create
	}
	res, e := s.Store.DB.ExecContext(r.Context(), "UPDATE dns_bindings SET cloudflare_account_id=?,zone_id=?,record_id=NULLIF(?,''),record_type=?,record_name=?,comment=NULLIF(?,''),proxied=?,enabled=?,required_for_recovery=?,create_if_missing=?,ttl=?,updated_at=UTC_TIMESTAMP(6) WHERE id=?", in.CloudflareAccountID, in.ZoneID, in.RecordID, in.RecordType, in.RecordName, in.Comment, proxied, enabled, required, create, in.TTL, id)
	if e != nil {
		apiError(w, 409, "update_failed", e.Error())
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		apiError(w, 404, "not_found", "DNS binding not found")
		return
	}
	s.audit(r, "dns_binding.update", "dns_binding", id, "success", nil)
	w.WriteHeader(204)
}
func (s *Server) deleteDNS(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if _, e := s.Store.DB.ExecContext(r.Context(), "DELETE FROM dns_bindings WHERE id=?", id); e != nil {
		apiError(w, 409, "delete_failed", e.Error())
		return
	}
	s.audit(r, "dns_binding.delete", "dns_binding", id, "success", nil)
	w.WriteHeader(204)
}
func (s *Server) deleteProbeAgent(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if _, e := s.Store.DB.ExecContext(r.Context(), "DELETE FROM probe_agents WHERE id=?", id); e != nil {
		apiError(w, 409, "in_use", "agent is referenced by a probe or task")
		return
	}
	s.audit(r, "probe_agent.delete", "probe_agent", id, "success", nil)
	w.WriteHeader(204)
}
func (s *Server) deleteNotification(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if _, e := s.Store.DB.ExecContext(r.Context(), "DELETE FROM notification_channels WHERE id=?", id); e != nil {
		apiError(w, 409, "delete_failed", e.Error())
		return
	}
	s.audit(r, "notification.delete", "notification", id, "success", nil)
	w.WriteHeader(204)
}

type userInput struct {
	Email, Password, Role string
	Active                *bool
}

func (s *Server) createUser(w http.ResponseWriter, r *http.Request) {
	var in userInput
	if decode(w, r, &in) != nil {
		return
	}
	if in.Email == "" || !inList(in.Role, "owner", "operator", "viewer") {
		apiError(w, 400, "validation_error", "email and valid role are required")
		return
	}
	h, e := security.HashPassword(in.Password)
	if e != nil {
		apiError(w, 400, "weak_password", e.Error())
		return
	}
	id := uuid.NewString()
	active := true
	if in.Active != nil {
		active = *in.Active
	}
	_, e = s.Store.DB.ExecContext(r.Context(), "INSERT INTO users(id,email,password_hash,role,is_active,must_change_password,created_at,updated_at) VALUES(?,?,?,?,?,TRUE,UTC_TIMESTAMP(6),UTC_TIMESTAMP(6))", id, in.Email, h, in.Role, active)
	if e != nil {
		apiError(w, 409, "create_failed", e.Error())
		return
	}
	s.audit(r, "user.create", "user", id, "success", nil)
	jsonOut(w, 201, map[string]string{"id": id})
}
func (s *Server) updateUser(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var in userInput
	if decode(w, r, &in) != nil {
		return
	}
	if !inList(in.Role, "owner", "operator", "viewer") {
		apiError(w, 400, "validation_error", "valid role is required")
		return
	}
	active := true
	if in.Active != nil {
		active = *in.Active
	}
	if id == who(r).ID && (!active || in.Role != "owner") {
		apiError(w, 409, "self_lockout", "owner cannot demote or disable the current session")
		return
	}
	if _, e := s.Store.DB.ExecContext(r.Context(), "UPDATE users SET role=?,is_active=?,updated_at=UTC_TIMESTAMP(6) WHERE id=?", in.Role, active, id); e != nil {
		apiError(w, 500, "database_error", e.Error())
		return
	}
	s.audit(r, "user.update", "user", id, "success", nil)
	w.WriteHeader(204)
}

type exportedInstance struct {
	Name, Provider, AWSAccountID, Region, AWSIdentifier              string
	Enabled, MonitoringEnabled, AutoRecoveryEnabled, MaintenanceMode bool
	Policy                                                           domain.Policy
}
type exportedProbe struct {
	InstanceName, Name, Type, SourceType, SourceRef string
	Enabled, Required                               bool
	Weight                                          float64
	Config                                          map[string]any
}
type exportedDNS struct {
	InstanceName, CloudflareAccountID, ZoneID, RecordID, RecordType, RecordName, Comment string
	Proxied, Enabled, RequiredForRecovery, CreateIfMissing                               bool
	TTL                                                                                  int
}
type configBundle struct {
	Version     int                `json:"version"`
	ExportedAt  time.Time          `json:"exported_at"`
	Instances   []exportedInstance `json:"instances"`
	Probes      []exportedProbe    `json:"probes"`
	DNSBindings []exportedDNS      `json:"dns_bindings"`
}

func (s *Server) exportConfiguration(w http.ResponseWriter, r *http.Request) {
	bundle := configBundle{Version: 1, ExportedAt: time.Now().UTC()}
	rows, e := s.Store.DB.QueryContext(r.Context(), "SELECT name,provider,aws_account_id,region,aws_identifier,enabled,monitoring_enabled,auto_recovery_enabled,maintenance_mode,policy_json FROM instances ORDER BY name")
	if e != nil {
		apiError(w, 500, "database_error", e.Error())
		return
	}
	for rows.Next() {
		var x exportedInstance
		var raw []byte
		if rows.Scan(&x.Name, &x.Provider, &x.AWSAccountID, &x.Region, &x.AWSIdentifier, &x.Enabled, &x.MonitoringEnabled, &x.AutoRecoveryEnabled, &x.MaintenanceMode, &raw) == nil {
			_ = json.Unmarshal(raw, &x.Policy)
			bundle.Instances = append(bundle.Instances, x)
		}
	}
	rows.Close()
	pRows, _ := s.Store.DB.QueryContext(r.Context(), "SELECT i.name,p.name,p.probe_type,p.source_type,COALESCE(p.source_ref,''),p.enabled,p.required,p.weight,p.config_json FROM probe_definitions p JOIN instances i ON i.id=p.instance_id ORDER BY i.name,p.name")
	if pRows != nil {
		for pRows.Next() {
			var x exportedProbe
			var raw []byte
			if pRows.Scan(&x.InstanceName, &x.Name, &x.Type, &x.SourceType, &x.SourceRef, &x.Enabled, &x.Required, &x.Weight, &raw) == nil {
				_ = json.Unmarshal(raw, &x.Config)
				bundle.Probes = append(bundle.Probes, x)
			}
		}
		pRows.Close()
	}
	dRows, _ := s.Store.DB.QueryContext(r.Context(), "SELECT i.name,d.cloudflare_account_id,d.zone_id,COALESCE(d.record_id,''),d.record_type,d.record_name,COALESCE(d.comment,''),d.proxied,d.enabled,d.required_for_recovery,d.create_if_missing,d.ttl FROM dns_bindings d JOIN instances i ON i.id=d.instance_id ORDER BY i.name,d.record_name")
	if dRows != nil {
		for dRows.Next() {
			var x exportedDNS
			if dRows.Scan(&x.InstanceName, &x.CloudflareAccountID, &x.ZoneID, &x.RecordID, &x.RecordType, &x.RecordName, &x.Comment, &x.Proxied, &x.Enabled, &x.RequiredForRecovery, &x.CreateIfMissing, &x.TTL) == nil {
				bundle.DNSBindings = append(bundle.DNSBindings, x)
			}
		}
		dRows.Close()
	}
	s.audit(r, "configuration.export", "configuration", "", "success", nil)
	jsonOut(w, 200, bundle)
}
func (s *Server) previewConfiguration(w http.ResponseWriter, r *http.Request) {
	var b configBundle
	if decode(w, r, &b) != nil {
		return
	}
	conflicts, err := s.configurationConflicts(r, b)
	if err != nil {
		apiError(w, 500, "database_error", err.Error())
		return
	}
	jsonOut(w, 200, map[string]any{"valid": b.Version == 1 && len(conflicts) == 0, "conflicts": conflicts, "instances": len(b.Instances), "probes": len(b.Probes), "dns_bindings": len(b.DNSBindings)})
}
func (s *Server) configurationConflicts(r *http.Request, b configBundle) ([]string, error) {
	var out []string
	for _, x := range b.Instances {
		var n int
		if e := s.Store.DB.QueryRowContext(r.Context(), "SELECT COUNT(*) FROM instances WHERE name=?", x.Name).Scan(&n); e != nil {
			return nil, e
		}
		if n > 0 {
			out = append(out, "instance:"+x.Name)
		}
	}
	return out, nil
}
func (s *Server) importConfiguration(w http.ResponseWriter, r *http.Request) {
	var b configBundle
	if decode(w, r, &b) != nil {
		return
	}
	if b.Version != 1 {
		apiError(w, 400, "unsupported_version", "configuration version must be 1")
		return
	}
	conflicts, e := s.configurationConflicts(r, b)
	if e != nil {
		apiError(w, 500, "database_error", e.Error())
		return
	}
	if len(conflicts) > 0 {
		jsonOut(w, 409, map[string]any{"error": map[string]any{"code": "conflict", "message": "configuration conflicts detected", "conflicts": conflicts}})
		return
	}
	tx, e := s.Store.DB.BeginTx(r.Context(), nil)
	if e != nil {
		apiError(w, 500, "database_error", e.Error())
		return
	}
	defer tx.Rollback()
	ids := map[string]string{}
	for _, x := range b.Instances {
		id := uuid.NewString()
		policy, _ := json.Marshal(x.Policy)
		_, e = tx.ExecContext(r.Context(), "INSERT INTO instances(id,name,provider,aws_account_id,region,aws_identifier,enabled,monitoring_enabled,auto_recovery_enabled,maintenance_mode,policy_json,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,UTC_TIMESTAMP(6),UTC_TIMESTAMP(6))", id, x.Name, x.Provider, x.AWSAccountID, x.Region, x.AWSIdentifier, x.Enabled, x.MonitoringEnabled, false, x.MaintenanceMode, string(policy))
		if e != nil {
			apiError(w, 400, "import_failed", e.Error())
			return
		}
		ids[x.Name] = id
	}
	for _, x := range b.Probes {
		id := ids[x.InstanceName]
		cfg, _ := json.Marshal(x.Config)
		_, e = tx.ExecContext(r.Context(), "INSERT INTO probe_definitions(id,instance_id,name,probe_type,source_type,source_ref,enabled,required,weight,config_json,created_at,updated_at) VALUES(?,?,?,?,?,NULLIF(?,''),?,?,?,?,UTC_TIMESTAMP(6),UTC_TIMESTAMP(6))", uuid.NewString(), id, x.Name, x.Type, x.SourceType, x.SourceRef, x.Enabled, x.Required, x.Weight, string(cfg))
		if e != nil {
			apiError(w, 400, "import_failed", e.Error())
			return
		}
	}
	for _, x := range b.DNSBindings {
		id := ids[x.InstanceName]
		_, e = tx.ExecContext(r.Context(), "INSERT INTO dns_bindings(id,instance_id,cloudflare_account_id,zone_id,record_id,record_type,record_name,comment,proxied,enabled,required_for_recovery,create_if_missing,ttl,created_at,updated_at) VALUES(?,?,?,?,NULLIF(?,''),?,?,?,?,?,?,?,?,UTC_TIMESTAMP(6),UTC_TIMESTAMP(6))", uuid.NewString(), id, x.CloudflareAccountID, x.ZoneID, x.RecordID, x.RecordType, x.RecordName, x.Comment, x.Proxied, x.Enabled, x.RequiredForRecovery, x.CreateIfMissing, x.TTL)
		if e != nil {
			apiError(w, 400, "import_failed", e.Error())
			return
		}
	}
	if e = tx.Commit(); e != nil {
		apiError(w, 500, "database_error", e.Error())
		return
	}
	s.audit(r, "configuration.import", "configuration", "", "success", map[string]int{"instances": len(b.Instances)})
	jsonOut(w, 201, map[string]int{"instances": len(b.Instances), "probes": len(b.Probes), "dns_bindings": len(b.DNSBindings)})
}

var _ = sql.ErrNoRows
var _ = errors.Is
