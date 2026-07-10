package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/example/aws-auto-ip-recovery/backend/internal/domain"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

func (s *Server) listInstances(w http.ResponseWriter, r *http.Request) {
	items, e := s.Store.Instances(r.Context())
	if e != nil {
		apiError(w, 500, "database_error", e.Error())
		return
	}
	jsonOut(w, 200, items)
}
func (s *Server) getInstance(w http.ResponseWriter, r *http.Request) {
	i, e := s.Store.Instance(r.Context(), chi.URLParam(r, "id"))
	if e != nil {
		notFound(w, e)
		return
	}
	jsonOut(w, 200, i)
}

type instanceInput struct {
	Name                string        `json:"name"`
	Provider            string        `json:"provider"`
	AWSAccountID        string        `json:"aws_account_id"`
	Region              string        `json:"region"`
	AWSIdentifier       string        `json:"aws_identifier"`
	Enabled             *bool         `json:"enabled"`
	MonitoringEnabled   *bool         `json:"monitoring_enabled"`
	AutoRecoveryEnabled *bool         `json:"auto_recovery_enabled"`
	MaintenanceMode     *bool         `json:"maintenance_mode"`
	Policy              domain.Policy `json:"policy"`
}

func (s *Server) createInstance(w http.ResponseWriter, r *http.Request) {
	var in instanceInput
	if decode(w, r, &in) != nil {
		return
	}
	if required(in.Name, "name") != nil || !inList(in.Provider, "lightsail", "ec2") || validateUUID(in.AWSAccountID) != nil || required(in.Region, "region") != nil || required(in.AWSIdentifier, "aws_identifier") != nil {
		apiError(w, 400, "validation_error", "name, valid provider/account, region, and identifier are required")
		return
	}
	in.Policy.Normalize()
	b, _ := json.Marshal(in.Policy)
	id := uuid.NewString()
	enabled := true
	monitor := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	if in.MonitoringEnabled != nil {
		monitor = *in.MonitoringEnabled
	}
	_, e := s.Store.DB.ExecContext(r.Context(), `INSERT INTO instances(id,name,provider,aws_account_id,region,aws_identifier,enabled,monitoring_enabled,auto_recovery_enabled,maintenance_mode,policy_json,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,UTC_TIMESTAMP(6),UTC_TIMESTAMP(6))`, id, cleanName(in.Name), in.Provider, in.AWSAccountID, cleanName(in.Region), cleanName(in.AWSIdentifier), enabled, monitor, in.AutoRecoveryEnabled != nil && *in.AutoRecoveryEnabled, in.MaintenanceMode != nil && *in.MaintenanceMode, string(b))
	if e != nil {
		apiError(w, 409, "create_failed", e.Error())
		return
	}
	s.audit(r, "instance.create", "instance", id, "success", nil)
	i, _ := s.Store.Instance(r.Context(), id)
	jsonOut(w, 201, i)
}
func (s *Server) updateInstance(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var in instanceInput
	if decode(w, r, &in) != nil {
		return
	}
	current, e := s.Store.Instance(r.Context(), id)
	if e != nil {
		notFound(w, e)
		return
	}
	if in.Name == "" {
		in.Name = current.Name
	}
	if in.Policy.CheckIntervalSeconds == 0 {
		in.Policy = current.Policy
	}
	in.Policy.Normalize()
	b, _ := json.Marshal(in.Policy)
	enabled := current.Enabled
	monitor := current.MonitoringEnabled
	auto := current.AutoRecoveryEnabled
	maintenance := current.MaintenanceMode
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	if in.MonitoringEnabled != nil {
		monitor = *in.MonitoringEnabled
	}
	if in.AutoRecoveryEnabled != nil {
		auto = *in.AutoRecoveryEnabled
	}
	if in.MaintenanceMode != nil {
		maintenance = *in.MaintenanceMode
	}
	if auto && current.EligibilityStatus != "eligible" {
		apiError(w, 409, "ineligible", "automatic recovery cannot be enabled until preflight succeeds")
		return
	}
	_, e = s.Store.DB.ExecContext(r.Context(), "UPDATE instances SET name=?,enabled=?,monitoring_enabled=?,auto_recovery_enabled=?,maintenance_mode=?,policy_json=?,version=version+1,health_state=IF(?,'maintenance',IF(health_state='maintenance','unknown',health_state)),updated_at=UTC_TIMESTAMP(6) WHERE id=?", cleanName(in.Name), enabled, monitor, auto, maintenance, string(b), maintenance, id)
	if e != nil {
		apiError(w, 409, "update_failed", e.Error())
		return
	}
	s.audit(r, "instance.update", "instance", id, "success", nil)
	i, _ := s.Store.Instance(r.Context(), id)
	jsonOut(w, 200, i)
}
func (s *Server) deleteInstance(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var n int
	_ = s.Store.DB.QueryRowContext(r.Context(), "SELECT COUNT(*) FROM recovery_jobs WHERE instance_id=? AND status IN ('queued','running','verifying')", id).Scan(&n)
	if n > 0 {
		apiError(w, 409, "active_recovery", "cannot remove an instance while recovery is active")
		return
	}
	if _, e := s.Store.DB.ExecContext(r.Context(), "DELETE FROM instances WHERE id=?", id); e != nil {
		apiError(w, 409, "delete_failed", e.Error())
		return
	}
	s.audit(r, "instance.remove_from_controller", "instance", id, "success", map[string]any{"aws_resources_modified": false})
	w.WriteHeader(204)
}
func (s *Server) preflight(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	i, e := s.Store.Instance(r.Context(), id)
	if e != nil {
		notFound(w, e)
		return
	}
	p, e := s.AWS.Provider(r.Context(), i)
	if e != nil {
		apiError(w, 400, "aws_credentials", e.Error())
		return
	}
	elig, e := p.Eligibility(r.Context(), i)
	status := "eligible"
	msg := ""
	if e != nil {
		status = "error"
		msg = e.Error()
	} else if !elig.Eligible {
		status = "ineligible"
		msg = elig.Error
	}
	_, _ = s.Store.DB.ExecContext(r.Context(), "UPDATE instances SET eligibility_status=?,eligibility_error=NULLIF(?,''),aws_state=?,current_public_ipv4=NULLIF(?,''),auto_recovery_enabled=IF(?='eligible',auto_recovery_enabled,FALSE),updated_at=UTC_TIMESTAMP(6) WHERE id=?", status, msg, elig.State, elig.PublicIPv4, status, id)
	s.audit(r, "instance.preflight", "instance", id, status, map[string]any{"error": msg})
	if e != nil {
		apiError(w, 400, "preflight_failed", msg)
		return
	}
	jsonOut(w, 200, elig)
}
func (s *Server) checkNow(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if s.idempotentReplay(w, r, "check:"+id) {
		return
	}
	if _, e := s.Store.Instance(r.Context(), id); e != nil {
		notFound(w, e)
		return
	}
	if e := s.Store.Enqueue(r.Context(), "check", id); e != nil {
		apiError(w, 503, "queue_error", e.Error())
		return
	}
	s.audit(r, "instance.check", "instance", id, "success", nil)
	response := map[string]string{"status": "queued"}
	s.rememberIdempotency(r, "check:"+id, 202, response)
	jsonOut(w, 202, response)
}
func (s *Server) recoverNow(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	key := r.Header.Get("Idempotency-Key")
	if key == "" || len(key) > 128 {
		apiError(w, 400, "idempotency_required", "Idempotency-Key header is required and must be at most 128 characters")
		return
	}
	j, e := s.Store.CreateRecovery(r.Context(), id, "manual", "manual", key, who(r).ID)
	if e != nil {
		apiError(w, 409, "recovery_rejected", e.Error())
		return
	}
	if e = s.Store.Enqueue(r.Context(), "recovery", j.ID); e != nil {
		apiError(w, 503, "queue_error", e.Error())
		return
	}
	s.audit(r, "instance.recover", "instance", id, "success", map[string]string{"job_id": j.ID})
	jsonOut(w, 202, j)
}
func (s *Server) startStop(start bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := chi.URLParam(r, "id")
		op := "stop:" + id
		if start {
			op = "start:" + id
		}
		if s.idempotentReplay(w, r, op) {
			return
		}
		i, e := s.Store.Instance(r.Context(), id)
		if e != nil {
			notFound(w, e)
			return
		}
		p, e := s.AWS.Provider(r.Context(), i)
		if e == nil {
			if start {
				e = p.Start(r.Context(), i)
			} else {
				e = p.Stop(r.Context(), i, false)
			}
		}
		action := "instance.stop"
		if start {
			action = "instance.start"
		}
		if e != nil {
			s.audit(r, action, "instance", id, "failed", map[string]string{"error": e.Error()})
			apiError(w, 400, "provider_error", e.Error())
			return
		}
		s.audit(r, action, "instance", id, "success", nil)
		response := map[string]string{"status": "requested"}
		s.rememberIdempotency(r, op, 202, response)
		jsonOut(w, 202, response)
	}
}
func (s *Server) syncDNS(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if s.idempotentReplay(w, r, "sync-dns:"+id) {
		return
	}
	i, e := s.Store.Instance(r.Context(), id)
	if e != nil {
		notFound(w, e)
		return
	}
	p, e := s.AWS.Provider(r.Context(), i)
	if e != nil {
		apiError(w, 400, "provider_error", e.Error())
		return
	}
	state, e := p.Describe(r.Context(), i)
	if e != nil || state.PublicIPv4 == "" {
		if e == nil {
			e = errors.New("instance has no public IPv4")
		}
		apiError(w, 400, "provider_error", e.Error())
		return
	}
	bindings, e := s.Cloudflare.Bindings(r.Context(), id)
	if e != nil {
		apiError(w, 500, "database_error", e.Error())
		return
	}
	results := make([]any, 0, len(bindings))
	for _, b := range bindings {
		res, _ := s.Cloudflare.Sync(r.Context(), "", b, state.PublicIPv4)
		results = append(results, res)
	}
	s.audit(r, "instance.sync_dns", "instance", id, "success", nil)
	s.rememberIdempotency(r, "sync-dns:"+id, 200, results)
	jsonOut(w, 200, results)
}

func (s *Server) idempotentReplay(w http.ResponseWriter, r *http.Request, operation string) bool {
	key := r.Header.Get("Idempotency-Key")
	if key == "" || len(key) > 128 {
		apiError(w, 400, "idempotency_required", "Idempotency-Key header is required and must be at most 128 characters")
		return true
	}
	var status int
	var raw []byte
	e := s.Store.DB.QueryRowContext(r.Context(), "SELECT status_code,response_json FROM idempotency_keys WHERE actor_id=? AND operation=? AND idempotency_key=?", who(r).ID, operation, key).Scan(&status, &raw)
	if e == nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write(raw)
		return true
	}
	return false
}
func (s *Server) rememberIdempotency(r *http.Request, operation string, status int, response any) {
	b, _ := json.Marshal(response)
	_, _ = s.Store.DB.ExecContext(r.Context(), "INSERT IGNORE INTO idempotency_keys(actor_id,operation,idempotency_key,status_code,response_json,created_at) VALUES(?,?,?,?,?,UTC_TIMESTAMP(6))", who(r).ID, operation, r.Header.Get("Idempotency-Key"), status, string(b))
}

func (s *Server) createProbe(w http.ResponseWriter, r *http.Request) {
	instance := chi.URLParam(r, "id")
	var in struct {
		Name       string         `json:"name"`
		Type       string         `json:"type"`
		SourceType string         `json:"source_type"`
		SourceRef  string         `json:"source_ref"`
		Enabled    *bool          `json:"enabled"`
		Required   *bool          `json:"required"`
		Weight     float64        `json:"weight"`
		Config     map[string]any `json:"config"`
	}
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
	if in.Config == nil {
		in.Config = map[string]any{}
	}
	b, _ := json.Marshal(in.Config)
	id := uuid.NewString()
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	_, e := s.Store.DB.ExecContext(r.Context(), "INSERT INTO probe_definitions(id,instance_id,name,probe_type,source_type,source_ref,enabled,required,weight,config_json,created_at,updated_at) VALUES(?,?,?,?,?,NULLIF(?,''),?,?,?,?,UTC_TIMESTAMP(6),UTC_TIMESTAMP(6))", id, instance, cleanName(in.Name), in.Type, in.SourceType, in.SourceRef, enabled, in.Required != nil && *in.Required, in.Weight, string(b))
	if e != nil {
		apiError(w, 409, "create_failed", e.Error())
		return
	}
	s.audit(r, "probe.create", "probe", id, "success", nil)
	jsonOut(w, 201, map[string]string{"id": id})
}
func (s *Server) createDNS(w http.ResponseWriter, r *http.Request) {
	instance := chi.URLParam(r, "id")
	var in struct {
		CloudflareAccountID string `json:"cloudflare_account_id"`
		ZoneID              string `json:"zone_id"`
		RecordID            string `json:"record_id"`
		RecordType          string `json:"record_type"`
		RecordName          string `json:"record_name"`
		Comment             string `json:"comment"`
		Proxied             *bool  `json:"proxied"`
		Enabled             *bool  `json:"enabled"`
		RequiredForRecovery *bool  `json:"required_for_recovery"`
		CreateIfMissing     *bool  `json:"create_if_missing"`
		TTL                 int    `json:"ttl"`
	}
	if decode(w, r, &in) != nil {
		return
	}
	if in.RecordType == "" {
		in.RecordType = "A"
	}
	if !inList(in.RecordType, "A", "AAAA") || validateUUID(in.CloudflareAccountID) != nil || required(in.ZoneID, "zone_id") != nil || required(in.RecordName, "record_name") != nil {
		apiError(w, 400, "validation_error", "invalid DNS binding")
		return
	}
	if in.TTL == 0 {
		in.TTL = 60
	}
	enabled := true
	requiredDNS := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	if in.RequiredForRecovery != nil {
		requiredDNS = *in.RequiredForRecovery
	}
	id := uuid.NewString()
	_, e := s.Store.DB.ExecContext(r.Context(), "INSERT INTO dns_bindings(id,instance_id,cloudflare_account_id,zone_id,record_id,record_type,record_name,proxied,ttl,comment,enabled,required_for_recovery,create_if_missing,created_at,updated_at) VALUES(?,?,?,?,NULLIF(?,''),?,?,?,?,?,?,?,?,UTC_TIMESTAMP(6),UTC_TIMESTAMP(6))", id, instance, in.CloudflareAccountID, in.ZoneID, in.RecordID, in.RecordType, strings.ToLower(in.RecordName), in.Proxied != nil && *in.Proxied, in.TTL, in.Comment, enabled, requiredDNS, in.CreateIfMissing != nil && *in.CreateIfMissing)
	if e != nil {
		apiError(w, 409, "create_failed", e.Error())
		return
	}
	s.audit(r, "dns_binding.create", "dns_binding", id, "success", nil)
	jsonOut(w, 201, map[string]string{"id": id})
}

type awsAccountInput struct {
	Name            string `json:"name"`
	AuthType        string `json:"auth_type"`
	AccessKeyID     string `json:"access_key_id"`
	SecretAccessKey string `json:"secret_access_key"`
	SessionToken    string `json:"session_token"`
	RoleARN         string `json:"role_arn"`
	ExternalID      string `json:"external_id"`
	DefaultRegion   string `json:"default_region"`
	Enabled         *bool  `json:"enabled"`
}

func (s *Server) createAWSAccount(w http.ResponseWriter, r *http.Request) {
	var in awsAccountInput
	if decode(w, r, &in) != nil {
		return
	}
	if required(in.Name, "name") != nil || required(in.AccessKeyID, "access_key_id") != nil || required(in.SecretAccessKey, "secret_access_key") != nil {
		apiError(w, 400, "validation_error", "name and AWS credentials are required")
		return
	}
	id := uuid.NewString()
	if in.AuthType == "" {
		in.AuthType = "access_key"
	}
	access, e := s.Vault.Encrypt(in.AccessKeyID, "aws:"+id+":access")
	if e != nil {
		apiError(w, 500, "encryption_error", e.Error())
		return
	}
	secret, _ := s.Vault.Encrypt(in.SecretAccessKey, "aws:"+id+":secret")
	session := ""
	if in.SessionToken != "" {
		session, _ = s.Vault.Encrypt(in.SessionToken, "aws:"+id+":session")
	}
	external := ""
	if in.ExternalID != "" {
		external, _ = s.Vault.Encrypt(in.ExternalID, "aws:"+id+":external")
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	_, e = s.Store.DB.ExecContext(r.Context(), "INSERT INTO aws_accounts(id,name,auth_type,access_key_id_encrypted,secret_access_key_encrypted,session_token_encrypted,role_arn,external_id_encrypted,default_region,enabled,created_at,updated_at) VALUES(?,?,?,?,?,NULLIF(?,''),NULLIF(?,''),NULLIF(?,''),NULLIF(?,''),?,UTC_TIMESTAMP(6),UTC_TIMESTAMP(6))", id, cleanName(in.Name), in.AuthType, access, secret, session, in.RoleARN, external, in.DefaultRegion, enabled)
	if e != nil {
		apiError(w, 409, "create_failed", e.Error())
		return
	}
	s.audit(r, "aws_account.create", "aws_account", id, "success", nil)
	jsonOut(w, 201, map[string]any{"id": id, "name": in.Name, "access_key_id": "****" + last4(in.AccessKeyID)})
}
func (s *Server) updateAWSAccount(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var in awsAccountInput
	if decode(w, r, &in) != nil {
		return
	}
	sets := []string{"updated_at=UTC_TIMESTAMP(6)"}
	args := []any{}
	if in.Name != "" {
		sets = append(sets, "name=?")
		args = append(args, cleanName(in.Name))
	}
	if in.AccessKeyID != "" {
		v, _ := s.Vault.Encrypt(in.AccessKeyID, "aws:"+id+":access")
		sets = append(sets, "access_key_id_encrypted=?")
		args = append(args, v)
	}
	if in.SecretAccessKey != "" {
		v, _ := s.Vault.Encrypt(in.SecretAccessKey, "aws:"+id+":secret")
		sets = append(sets, "secret_access_key_encrypted=?")
		args = append(args, v)
	}
	if in.SessionToken != "" {
		v, _ := s.Vault.Encrypt(in.SessionToken, "aws:"+id+":session")
		sets = append(sets, "session_token_encrypted=?")
		args = append(args, v)
	}
	if in.DefaultRegion != "" {
		sets = append(sets, "default_region=?")
		args = append(args, in.DefaultRegion)
	}
	if in.Enabled != nil {
		sets = append(sets, "enabled=?")
		args = append(args, *in.Enabled)
	}
	args = append(args, id)
	if _, e := s.Store.DB.ExecContext(r.Context(), "UPDATE aws_accounts SET "+strings.Join(sets, ",")+" WHERE id=?", args...); e != nil {
		apiError(w, 409, "update_failed", e.Error())
		return
	}
	s.audit(r, "aws_account.update", "aws_account", id, "success", nil)
	w.WriteHeader(204)
}
func (s *Server) deleteAWSAccount(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if _, e := s.Store.DB.ExecContext(r.Context(), "DELETE FROM aws_accounts WHERE id=?", id); e != nil {
		apiError(w, 409, "in_use", "account is in use")
		return
	}
	s.audit(r, "aws_account.delete", "aws_account", id, "success", nil)
	w.WriteHeader(204)
}
func (s *Server) listAWSAccounts(w http.ResponseWriter, r *http.Request) {
	items, e := queryMaps(r, s.Store.DB, "SELECT id,name,auth_type,role_arn,default_region,enabled,last_test_status,last_test_error,last_tested_at,created_at,updated_at FROM aws_accounts ORDER BY name")
	if e != nil {
		apiError(w, 500, "database_error", e.Error())
		return
	}
	jsonOut(w, 200, items)
}
func (s *Server) testAWSAccount(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var region sql.NullString
	if e := s.Store.DB.QueryRowContext(r.Context(), "SELECT default_region FROM aws_accounts WHERE id=?", id).Scan(&region); e != nil {
		notFound(w, e)
		return
	}
	provider := r.URL.Query().Get("provider")
	if provider == "" {
		provider = "lightsail"
	}
	i := domain.Instance{AWSAccountID: id, Region: region.String, Provider: provider}
	p, e := s.AWS.Provider(r.Context(), i)
	if e == nil {
		_, e = p.Discover(r.Context(), i.Region)
	}
	status := "success"
	msg := ""
	if e != nil {
		status = "failed"
		msg = e.Error()
	}
	_, _ = s.Store.DB.ExecContext(r.Context(), "UPDATE aws_accounts SET last_test_status=?,last_test_error=NULLIF(?,''),last_tested_at=UTC_TIMESTAMP(6) WHERE id=?", status, msg, id)
	if e != nil {
		apiError(w, 400, "credential_test_failed", msg)
		return
	}
	jsonOut(w, 200, map[string]string{"status": "success"})
}
func (s *Server) discoverAWS(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	provider := r.URL.Query().Get("provider")
	region := r.URL.Query().Get("region")
	if !inList(provider, "lightsail", "ec2") || region == "" {
		apiError(w, 400, "validation_error", "provider and region are required")
		return
	}
	p, e := s.AWS.Provider(r.Context(), domain.Instance{AWSAccountID: id, Provider: provider, Region: region})
	if e != nil {
		apiError(w, 400, "provider_error", e.Error())
		return
	}
	items, e := p.Discover(r.Context(), region)
	if e != nil {
		apiError(w, 400, "provider_error", e.Error())
		return
	}
	jsonOut(w, 200, items)
}

type cfAccountInput struct {
	Name      string `json:"name"`
	APIToken  string `json:"api_token"`
	AccountID string `json:"account_id"`
	Enabled   *bool  `json:"enabled"`
}

func (s *Server) createCFAccount(w http.ResponseWriter, r *http.Request) {
	var in cfAccountInput
	if decode(w, r, &in) != nil {
		return
	}
	if in.Name == "" || in.APIToken == "" {
		apiError(w, 400, "validation_error", "name and API token are required")
		return
	}
	id := uuid.NewString()
	enc, e := s.Vault.Encrypt(in.APIToken, "cloudflare:"+id+":token")
	if e != nil {
		apiError(w, 500, "encryption_error", e.Error())
		return
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	_, e = s.Store.DB.ExecContext(r.Context(), "INSERT INTO cloudflare_accounts(id,name,api_token_encrypted,account_id,enabled,created_at,updated_at) VALUES(?,?,?,NULLIF(?,''),?,UTC_TIMESTAMP(6),UTC_TIMESTAMP(6))", id, cleanName(in.Name), enc, in.AccountID, enabled)
	if e != nil {
		apiError(w, 409, "create_failed", e.Error())
		return
	}
	s.audit(r, "cloudflare_account.create", "cloudflare_account", id, "success", nil)
	jsonOut(w, 201, map[string]any{"id": id, "name": in.Name, "api_token": "********"})
}
func (s *Server) updateCFAccount(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var in cfAccountInput
	if decode(w, r, &in) != nil {
		return
	}
	sets := []string{"updated_at=UTC_TIMESTAMP(6)"}
	args := []any{}
	if in.Name != "" {
		sets = append(sets, "name=?")
		args = append(args, cleanName(in.Name))
	}
	if in.APIToken != "" {
		enc, _ := s.Vault.Encrypt(in.APIToken, "cloudflare:"+id+":token")
		sets = append(sets, "api_token_encrypted=?")
		args = append(args, enc)
	}
	if in.AccountID != "" {
		sets = append(sets, "account_id=?")
		args = append(args, in.AccountID)
	}
	if in.Enabled != nil {
		sets = append(sets, "enabled=?")
		args = append(args, *in.Enabled)
	}
	args = append(args, id)
	if _, e := s.Store.DB.ExecContext(r.Context(), "UPDATE cloudflare_accounts SET "+strings.Join(sets, ",")+" WHERE id=?", args...); e != nil {
		apiError(w, 409, "update_failed", e.Error())
		return
	}
	s.audit(r, "cloudflare_account.update", "cloudflare_account", id, "success", nil)
	w.WriteHeader(204)
}
func (s *Server) deleteCFAccount(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if _, e := s.Store.DB.ExecContext(r.Context(), "DELETE FROM cloudflare_accounts WHERE id=?", id); e != nil {
		apiError(w, 409, "in_use", "account is in use")
		return
	}
	s.audit(r, "cloudflare_account.delete", "cloudflare_account", id, "success", nil)
	w.WriteHeader(204)
}
func (s *Server) listCFAccounts(w http.ResponseWriter, r *http.Request) {
	items, e := queryMaps(r, s.Store.DB, "SELECT id,name,account_id,enabled,last_test_status,last_test_error,last_tested_at,created_at,updated_at FROM cloudflare_accounts ORDER BY name")
	if e != nil {
		apiError(w, 500, "database_error", e.Error())
		return
	}
	jsonOut(w, 200, items)
}
func (s *Server) testCFAccount(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	e := s.Cloudflare.VerifyToken(r.Context(), id)
	status := "success"
	msg := ""
	if e != nil {
		status = "failed"
		msg = e.Error()
	}
	_, _ = s.Store.DB.ExecContext(r.Context(), "UPDATE cloudflare_accounts SET last_test_status=?,last_test_error=NULLIF(?,''),last_tested_at=UTC_TIMESTAMP(6) WHERE id=?", status, msg, id)
	if e != nil {
		apiError(w, 400, "credential_test_failed", msg)
		return
	}
	jsonOut(w, 200, map[string]string{"status": "success"})
}

var _ = aws.String

func last4(v string) string {
	if len(v) <= 4 {
		return v
	}
	return v[len(v)-4:]
}
