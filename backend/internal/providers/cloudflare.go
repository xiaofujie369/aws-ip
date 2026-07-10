package providers

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/example/aws-auto-ip-recovery/backend/internal/security"
)

type DNSBinding struct {
	ID, AccountID, ZoneID, RecordID, Type, Name, Comment string
	Proxied, Enabled, Required, CreateIfMissing          bool
	TTL                                                  int
}
type DNSResult struct {
	BindingID, RecordID string
	Success, Required   bool
	Error               string
}
type CloudflareFactory struct {
	DB    *sql.DB
	Vault *security.Vault
	HTTP  *http.Client
}
type cfEnvelope struct {
	Success bool `json:"success"`
	Errors  []struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"errors"`
	Result json.RawMessage `json:"result"`
}
type cfRecord struct {
	ID, Type, Name, Content, Comment string
	TTL                              int
	Proxied                          bool
}

func (f CloudflareFactory) token(ctx context.Context, account string) (string, error) {
	var enc string
	if e := f.DB.QueryRowContext(ctx, "SELECT api_token_encrypted FROM cloudflare_accounts WHERE id=? AND enabled=TRUE", account).Scan(&enc); e != nil {
		return "", e
	}
	return f.Vault.Decrypt(enc, "cloudflare:"+account+":token")
}
func (f CloudflareFactory) Bindings(ctx context.Context, instance string) ([]DNSBinding, error) {
	rows, e := f.DB.QueryContext(ctx, "SELECT id,cloudflare_account_id,zone_id,COALESCE(record_id,''),record_type,record_name,COALESCE(comment,''),proxied,enabled,required_for_recovery,create_if_missing,ttl FROM dns_bindings WHERE instance_id=? AND enabled=TRUE", instance)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var out []DNSBinding
	for rows.Next() {
		var b DNSBinding
		if e = rows.Scan(&b.ID, &b.AccountID, &b.ZoneID, &b.RecordID, &b.Type, &b.Name, &b.Comment, &b.Proxied, &b.Enabled, &b.Required, &b.CreateIfMissing, &b.TTL); e != nil {
			return nil, e
		}
		out = append(out, b)
	}
	return out, rows.Err()
}
func (f CloudflareFactory) VerifyToken(ctx context.Context, accountID string) error {
	token, e := f.token(ctx, accountID)
	if e != nil {
		return e
	}
	var out any
	return f.call(ctx, token, http.MethodGet, "/user/tokens/verify", nil, &out)
}
func (f CloudflareFactory) Sync(ctx context.Context, recoveryID string, b DNSBinding, newIP string) (DNSResult, error) {
	r := DNSResult{BindingID: b.ID, Required: b.Required}
	token, e := f.token(ctx, b.AccountID)
	if e != nil {
		r.Error = e.Error()
		return r, e
	}
	recordID := b.RecordID
	if recordID == "" {
		records, e := f.find(ctx, token, b)
		if e != nil {
			r.Error = e.Error()
			return r, e
		}
		if len(records) > 0 {
			recordID = records[0].ID
		} else if !b.CreateIfMissing {
			e = errors.New("Cloudflare record not found and create_if_missing is false")
			r.Error = e.Error()
			return r, e
		}
	}
	payload := map[string]any{"type": b.Type, "name": b.Name, "content": newIP, "ttl": b.TTL, "proxied": b.Proxied, "comment": b.Comment}
	var rec cfRecord
	if recordID == "" {
		e = f.call(ctx, token, http.MethodPost, "/zones/"+b.ZoneID+"/dns_records", payload, &rec)
	} else {
		e = f.call(ctx, token, http.MethodPut, "/zones/"+b.ZoneID+"/dns_records/"+recordID, payload, &rec)
	}
	if e != nil {
		r.Error = e.Error()
		f.recordDNS(ctx, recoveryID, b.ID, newIP, "failed", e.Error())
		return r, e
	}
	r.Success = true
	r.RecordID = rec.ID
	_, _ = f.DB.ExecContext(ctx, "UPDATE dns_bindings SET record_id=?,last_synced_ip=?,last_sync_status='success',last_sync_error=NULL,last_synced_at=UTC_TIMESTAMP(6),updated_at=UTC_TIMESTAMP(6) WHERE id=?", rec.ID, newIP, b.ID)
	f.recordDNS(ctx, recoveryID, b.ID, newIP, "success", "")
	return r, nil
}
func (f CloudflareFactory) find(ctx context.Context, token string, b DNSBinding) ([]cfRecord, error) {
	var recs []cfRecord
	path := "/zones/" + b.ZoneID + "/dns_records?type=" + url.QueryEscape(b.Type) + "&name=" + url.QueryEscape(b.Name)
	return recs, f.call(ctx, token, http.MethodGet, path, nil, &recs)
}
func (f CloudflareFactory) call(ctx context.Context, token, method, path string, body any, out any) error {
	var reader io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		reader = bytes.NewReader(b)
	}
	req, e := http.NewRequestWithContext(ctx, method, "https://api.cloudflare.com/client/v4"+path, reader)
	if e != nil {
		return e
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	client := f.HTTP
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	resp, e := client.Do(req)
	if e != nil {
		return e
	}
	defer resp.Body.Close()
	data, e := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if e != nil {
		return e
	}
	var env cfEnvelope
	if e = json.Unmarshal(data, &env); e != nil {
		return fmt.Errorf("invalid Cloudflare response: %w", e)
	}
	if resp.StatusCode >= 300 || !env.Success {
		if len(env.Errors) > 0 {
			return fmt.Errorf("Cloudflare %d: %s", env.Errors[0].Code, env.Errors[0].Message)
		}
		return fmt.Errorf("Cloudflare HTTP %d", resp.StatusCode)
	}
	if out != nil && len(env.Result) > 0 {
		return json.Unmarshal(env.Result, out)
	}
	return nil
}
func (f CloudflareFactory) recordDNS(ctx context.Context, job, binding, ip, status, message string) {
	_, _ = f.DB.ExecContext(ctx, "INSERT INTO dns_updates(id,recovery_job_id,dns_binding_id,new_ip,status,error_message,created_at,finished_at) VALUES(UUID(),NULLIF(?,''),?,?,?,?,UTC_TIMESTAMP(6),UTC_TIMESTAMP(6))", job, binding, ip, status, nullString(message))
}
func nullString(s string) any {
	if s == "" {
		return nil
	}
	return s
}
