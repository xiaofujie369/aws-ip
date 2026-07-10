package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/example/aws-auto-ip-recovery/backend/internal/domain"
	"github.com/example/aws-auto-ip-recovery/backend/internal/security"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

type Store struct {
	DB    *sql.DB
	Redis *redis.Client
}

func New(db *sql.DB, redisURL string) (*Store, error) {
	opt, e := redis.ParseURL(redisURL)
	if e != nil {
		return nil, e
	}
	return &Store{DB: db, Redis: redis.NewClient(opt)}, nil
}
func (s *Store) Close() error { return s.Redis.Close() }
func (s *Store) Ready(ctx context.Context) error {
	if e := s.DB.PingContext(ctx); e != nil {
		return e
	}
	return s.Redis.Ping(ctx).Err()
}

func (s *Store) SeedAdmin(ctx context.Context, email, password string) error {
	if email == "" || password == "" {
		return nil
	}
	var n int
	if e := s.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM users").Scan(&n); e != nil {
		return e
	}
	if n > 0 {
		return nil
	}
	h, e := security.HashPassword(password)
	if e != nil {
		return e
	}
	_, e = s.DB.ExecContext(ctx, "INSERT INTO users(id,email,password_hash,role,must_change_password,created_at,updated_at) VALUES(?,?,?,'owner',TRUE,UTC_TIMESTAMP(6),UTC_TIMESTAMP(6))", uuid.NewString(), email, h)
	return e
}

type User struct {
	ID, Email, PasswordHash, Role string
	Active, MustChangePassword    bool
}

func (s *Store) UserByEmail(ctx context.Context, email string) (User, error) {
	var u User
	e := s.DB.QueryRowContext(ctx, "SELECT id,email,password_hash,role,is_active,must_change_password FROM users WHERE email=?", email).Scan(&u.ID, &u.Email, &u.PasswordHash, &u.Role, &u.Active, &u.MustChangePassword)
	return u, e
}
func (s *Store) UserByID(ctx context.Context, id string) (User, error) {
	var u User
	e := s.DB.QueryRowContext(ctx, "SELECT id,email,password_hash,role,is_active,must_change_password FROM users WHERE id=?", id).Scan(&u.ID, &u.Email, &u.PasswordHash, &u.Role, &u.Active, &u.MustChangePassword)
	return u, e
}
func (s *Store) CreateSession(ctx context.Context, userID, tokenHash, csrfHash, ip, ua string, expiry time.Time) (string, error) {
	id := uuid.NewString()
	_, e := s.DB.ExecContext(ctx, "INSERT INTO sessions(id,user_id,token_hash,csrf_hash,ip_address,user_agent,expires_at,created_at,last_seen_at) VALUES(?,?,?,?,?,?,?,UTC_TIMESTAMP(6),UTC_TIMESTAMP(6))", id, userID, tokenHash, csrfHash, ip, ua, expiry.UTC())
	return id, e
}
func (s *Store) SessionUser(ctx context.Context, tokenHash string) (User, string, error) {
	var u User
	var csrf string
	e := s.DB.QueryRowContext(ctx, `SELECT u.id,u.email,u.password_hash,u.role,u.is_active,u.must_change_password,s.csrf_hash FROM sessions s JOIN users u ON u.id=s.user_id WHERE s.token_hash=? AND s.revoked_at IS NULL AND s.expires_at>UTC_TIMESTAMP(6)`, tokenHash).Scan(&u.ID, &u.Email, &u.PasswordHash, &u.Role, &u.Active, &u.MustChangePassword, &csrf)
	if e == nil {
		_, _ = s.DB.ExecContext(ctx, "UPDATE sessions SET last_seen_at=UTC_TIMESTAMP(6) WHERE token_hash=?", tokenHash)
	}
	return u, csrf, e
}
func (s *Store) RevokeSession(ctx context.Context, hash string) error {
	_, e := s.DB.ExecContext(ctx, "UPDATE sessions SET revoked_at=UTC_TIMESTAMP(6) WHERE token_hash=?", hash)
	return e
}
func (s *Store) ChangePassword(ctx context.Context, userID, hash string) error {
	_, e := s.DB.ExecContext(ctx, "UPDATE users SET password_hash=?,must_change_password=FALSE,updated_at=UTC_TIMESTAMP(6) WHERE id=?", hash, userID)
	if e == nil {
		_, e = s.DB.ExecContext(ctx, "UPDATE sessions SET revoked_at=UTC_TIMESTAMP(6) WHERE user_id=?", userID)
	}
	return e
}

func (s *Store) Audit(ctx context.Context, actorType, actorID, action, resType, resID, ip, ua, result string, meta any) {
	b, _ := json.Marshal(meta)
	_, _ = s.DB.ExecContext(ctx, "INSERT INTO audit_logs(actor_type,actor_id,action,resource_type,resource_id,ip_address,user_agent,result,metadata_json,created_at) VALUES(?,?,?,?,?,?,?,?,?,UTC_TIMESTAMP(6))", actorType, null(actorID), action, null(resType), null(resID), null(ip), null(ua), result, string(b))
}

func scanInstance(row interface{ Scan(...any) error }) (domain.Instance, error) {
	var i domain.Instance
	var policy []byte
	var lastCheck, lastRecovery, cooldown sql.NullTime
	e := row.Scan(&i.ID, &i.Name, &i.Provider, &i.AWSAccountID, &i.Region, &i.AWSIdentifier, &i.Enabled, &i.MonitoringEnabled, &i.AutoRecoveryEnabled, &i.MaintenanceMode, &i.EligibilityStatus, &i.EligibilityError, &i.AWSState, &i.HealthState, &i.CurrentIP, &i.PreviousIP, &i.ConsecutiveFailures, &i.ConsecutiveSuccesses, &lastCheck, &lastRecovery, &cooldown, &policy)
	if e != nil {
		return i, e
	}
	if lastCheck.Valid {
		i.LastCheckedAt = &lastCheck.Time
	}
	if lastRecovery.Valid {
		i.LastRecoveryAt = &lastRecovery.Time
	}
	if cooldown.Valid {
		i.CooldownUntil = &cooldown.Time
	}
	if e = json.Unmarshal(policy, &i.Policy); e != nil {
		return i, e
	}
	i.Policy.Normalize()
	return i, nil
}

const instanceCols = `id,name,provider,aws_account_id,region,aws_identifier,enabled,monitoring_enabled,auto_recovery_enabled,maintenance_mode,eligibility_status,COALESCE(eligibility_error,''),COALESCE(aws_state,''),health_state,COALESCE(current_public_ipv4,''),COALESCE(previous_public_ipv4,''),consecutive_failures,consecutive_successes,last_checked_at,last_recovery_at,cooldown_until,policy_json`

func (s *Store) Instance(ctx context.Context, id string) (domain.Instance, error) {
	return scanInstance(s.DB.QueryRowContext(ctx, "SELECT "+instanceCols+" FROM instances WHERE id=?", id))
}
func (s *Store) Instances(ctx context.Context) ([]domain.Instance, error) {
	rows, e := s.DB.QueryContext(ctx, "SELECT "+instanceCols+" FROM instances ORDER BY name")
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var out []domain.Instance
	for rows.Next() {
		i, e := scanInstance(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, i)
	}
	return out, rows.Err()
}
func (s *Store) DueInstances(ctx context.Context, limit int) ([]domain.Instance, error) {
	rows, e := s.DB.QueryContext(ctx, "SELECT "+instanceCols+" FROM instances WHERE enabled=TRUE AND monitoring_enabled=TRUE AND maintenance_mode=FALSE AND (next_check_at IS NULL OR next_check_at<=UTC_TIMESTAMP(6)) ORDER BY COALESCE(next_check_at,created_at) LIMIT ?", limit)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var out []domain.Instance
	for rows.Next() {
		i, e := scanInstance(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, i)
	}
	return out, rows.Err()
}
func (s *Store) ScheduleNext(ctx context.Context, id string, seconds int) error {
	_, e := s.DB.ExecContext(ctx, "UPDATE instances SET next_check_at=DATE_ADD(UTC_TIMESTAMP(6),INTERVAL ? SECOND) WHERE id=?", seconds, id)
	return e
}

func (s *Store) Probes(ctx context.Context, instanceID string) ([]domain.ProbeDefinition, error) {
	rows, e := s.DB.QueryContext(ctx, "SELECT id,instance_id,name,probe_type,source_type,COALESCE(source_ref,''),enabled,required,weight,config_json FROM probe_definitions WHERE instance_id=? AND enabled=TRUE ORDER BY name", instanceID)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var out []domain.ProbeDefinition
	for rows.Next() {
		var p domain.ProbeDefinition
		var cfg []byte
		if e = rows.Scan(&p.ID, &p.InstanceID, &p.Name, &p.Type, &p.SourceType, &p.SourceRef, &p.Enabled, &p.Required, &p.Weight, &cfg); e != nil {
			return nil, e
		}
		if e = json.Unmarshal(cfg, &p.Config); e != nil {
			return nil, e
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
func (s *Store) SaveCheck(ctx context.Context, instance domain.Instance, trigger string, results []domain.ProbeResult, d domain.Decision) (string, error) {
	tx, e := s.DB.BeginTx(ctx, nil)
	if e != nil {
		return "", e
	}
	defer tx.Rollback()
	id := uuid.NewString()
	decision := "healthy"
	if d.Failed {
		decision = "failed"
	} else if !d.Healthy {
		decision = "inconclusive"
	}
	_, e = tx.ExecContext(ctx, "INSERT INTO check_rounds(id,instance_id,trigger_type,status,success_weight,failure_weight,unavailable_weight,decision,started_at,finished_at) VALUES(?,?,?,'completed',?,?,?,?,UTC_TIMESTAMP(6),UTC_TIMESTAMP(6))", id, instance.ID, trigger, d.SuccessWeight, d.FailureWeight, d.UnavailableWeight, decision)
	if e != nil {
		return "", e
	}
	for _, r := range results {
		meta, _ := json.Marshal(map[string]any{"source": r.Source})
		_, e = tx.ExecContext(ctx, "INSERT INTO probe_results(id,check_round_id,instance_id,probe_definition_id,success,available,latency_ms,resolved_ip,http_status,error_category,error_message,metadata_json,checked_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)", uuid.NewString(), id, instance.ID, r.ProbeID, r.Success, r.Available, nullInt(r.LatencyMS), null(r.ResolvedIP), nullInt(int64(r.HTTPStatus)), null(r.ErrorCategory), null(r.ErrorMessage), string(meta), r.CheckedAt.UTC())
		if e != nil {
			return "", e
		}
	}
	state, failures, successes := domain.NextHealth(instance.HealthState, instance.ConsecutiveFailures, instance.ConsecutiveSuccesses, d.Failed, d.Healthy, instance.Policy)
	_, e = tx.ExecContext(ctx, "UPDATE instances SET consecutive_failures=?,consecutive_successes=?,health_state=?,last_checked_at=UTC_TIMESTAMP(6),last_success_at=IF(?='healthy',UTC_TIMESTAMP(6),last_success_at),last_failure_at=IF(? IN ('suspect','unhealthy'),UTC_TIMESTAMP(6),last_failure_at),updated_at=UTC_TIMESTAMP(6) WHERE id=?", failures, successes, state, state, state, instance.ID)
	if e != nil {
		return "", e
	}
	return id, tx.Commit()
}

func (s *Store) CreateRecovery(ctx context.Context, instanceID, trigger, reason, idempotency, userID string) (domain.RecoveryJob, error) {
	tx, e := s.DB.BeginTx(ctx, nil)
	if e != nil {
		return domain.RecoveryJob{}, e
	}
	defer tx.Rollback()
	var ignored string
	if e = tx.QueryRowContext(ctx, "SELECT id FROM instances WHERE id=? FOR UPDATE", instanceID).Scan(&ignored); e != nil {
		return domain.RecoveryJob{}, e
	}
	if idempotency != "" {
		var existing string
		e = tx.QueryRowContext(ctx, "SELECT id FROM recovery_jobs WHERE idempotency_key=?", idempotency).Scan(&existing)
		if e == nil {
			tx.Rollback()
			return s.Recovery(ctx, existing)
		}
		if !errors.Is(e, sql.ErrNoRows) {
			return domain.RecoveryJob{}, e
		}
	}
	var active int
	if e = tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM recovery_jobs WHERE instance_id=? AND status IN ('queued','running','verifying')", instanceID).Scan(&active); e != nil {
		return domain.RecoveryJob{}, e
	}
	if active > 0 {
		return domain.RecoveryJob{}, errors.New("a recovery is already active")
	}
	id := uuid.NewString()
	_, e = tx.ExecContext(ctx, "INSERT INTO recovery_jobs(id,instance_id,idempotency_key,trigger_type,reason,status,current_step,requested_by_user_id,started_at,heartbeat_at,created_at,updated_at) VALUES(?,?,NULLIF(?,''),?,?, 'queued','created',NULLIF(?,''),UTC_TIMESTAMP(6),UTC_TIMESTAMP(6),UTC_TIMESTAMP(6),UTC_TIMESTAMP(6))", id, instanceID, idempotency, trigger, reason, userID)
	if e != nil {
		return domain.RecoveryJob{}, e
	}
	_, e = tx.ExecContext(ctx, "INSERT INTO recovery_events(recovery_job_id,step,status,message,created_at) VALUES(?,'created','completed','Recovery job created',UTC_TIMESTAMP(6))", id)
	if e != nil {
		return domain.RecoveryJob{}, e
	}
	if e = tx.Commit(); e != nil {
		return domain.RecoveryJob{}, e
	}
	return s.Recovery(ctx, id)
}
func (s *Store) Recovery(ctx context.Context, id string) (domain.RecoveryJob, error) {
	var j domain.RecoveryJob
	e := s.DB.QueryRowContext(ctx, "SELECT id,instance_id,trigger_type,reason,status,current_step,COALESCE(old_ip,''),COALESCE(new_ip,''),COALESCE(error_category,''),COALESCE(error_message,''),started_at FROM recovery_jobs WHERE id=?", id).Scan(&j.ID, &j.InstanceID, &j.TriggerType, &j.Reason, &j.Status, &j.CurrentStep, &j.OldIP, &j.NewIP, &j.ErrorCategory, &j.ErrorMessage, &j.StartedAt)
	return j, e
}
func (s *Store) ActiveRecoveries(ctx context.Context) ([]domain.RecoveryJob, error) {
	rows, e := s.DB.QueryContext(ctx, "SELECT id FROM recovery_jobs WHERE status IN ('queued','running','verifying') ORDER BY created_at")
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if e = rows.Scan(&id); e != nil {
			return nil, e
		}
		ids = append(ids, id)
	}
	var out []domain.RecoveryJob
	for _, id := range ids {
		j, e := s.Recovery(ctx, id)
		if e != nil {
			return nil, e
		}
		out = append(out, j)
	}
	return out, nil
}
func (s *Store) Transition(ctx context.Context, jobID, step, status, message string, meta any) error {
	b, _ := json.Marshal(meta)
	tx, e := s.DB.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	jobStatus := "running"
	var finished any = nil
	if step == "verifying" {
		jobStatus = "verifying"
	}
	if step == "succeeded" || step == "partially_succeeded" {
		jobStatus = "succeeded"
		finished = time.Now().UTC()
	}
	if step == "failed" || step == "cancelled" {
		jobStatus = step
		finished = time.Now().UTC()
	}
	_, e = tx.ExecContext(ctx, "UPDATE recovery_jobs SET current_step=?,status=?,heartbeat_at=UTC_TIMESTAMP(6),finished_at=?,updated_at=UTC_TIMESTAMP(6) WHERE id=?", step, jobStatus, finished, jobID)
	if e != nil {
		return e
	}
	_, e = tx.ExecContext(ctx, "INSERT INTO recovery_events(recovery_job_id,step,status,message,metadata_json,created_at) VALUES(?,?,?,?,?,UTC_TIMESTAMP(6))", jobID, step, status, message, string(b))
	if e != nil {
		return e
	}
	return tx.Commit()
}
func (s *Store) UpdateRecoveryIPs(ctx context.Context, jobID, oldIP, newIP string) error {
	_, e := s.DB.ExecContext(ctx, "UPDATE recovery_jobs SET old_ip=NULLIF(?,''),new_ip=NULLIF(?,''),updated_at=UTC_TIMESTAMP(6) WHERE id=?", oldIP, newIP, jobID)
	return e
}
func (s *Store) FailRecovery(ctx context.Context, j domain.RecoveryJob, category, message string, cooldown time.Duration) error {
	tx, e := s.DB.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	_, e = tx.ExecContext(ctx, "UPDATE recovery_jobs SET status='failed',current_step='failed',error_category=?,error_message=?,finished_at=UTC_TIMESTAMP(6),cooldown_until=DATE_ADD(UTC_TIMESTAMP(6),INTERVAL ? SECOND),updated_at=UTC_TIMESTAMP(6) WHERE id=?", category, message, int(cooldown.Seconds()), j.ID)
	if e != nil {
		return e
	}
	_, e = tx.ExecContext(ctx, "INSERT INTO recovery_events(recovery_job_id,step,status,message,created_at) VALUES(?,'failed','failed',?,UTC_TIMESTAMP(6))", j.ID, message)
	if e != nil {
		return e
	}
	_, e = tx.ExecContext(ctx, "UPDATE instances SET health_state='cooldown',cooldown_until=DATE_ADD(UTC_TIMESTAMP(6),INTERVAL ? SECOND),consecutive_failed_recoveries=consecutive_failed_recoveries+1,last_recovery_at=UTC_TIMESTAMP(6),updated_at=UTC_TIMESTAMP(6) WHERE id=?", int(cooldown.Seconds()), j.InstanceID)
	if e != nil {
		return e
	}
	return tx.Commit()
}
func (s *Store) CompleteRecovery(ctx context.Context, j domain.RecoveryJob, newIP string, cooldown time.Duration, partial bool) error {
	step := "succeeded"
	if partial {
		step = "partially_succeeded"
	}
	tx, e := s.DB.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	_, e = tx.ExecContext(ctx, "UPDATE recovery_jobs SET status='succeeded',current_step=?,new_ip=?,finished_at=UTC_TIMESTAMP(6),cooldown_until=DATE_ADD(UTC_TIMESTAMP(6),INTERVAL ? SECOND),updated_at=UTC_TIMESTAMP(6) WHERE id=?", step, newIP, int(cooldown.Seconds()), j.ID)
	if e != nil {
		return e
	}
	_, e = tx.ExecContext(ctx, "INSERT INTO recovery_events(recovery_job_id,step,status,message,created_at) VALUES(?,?, 'completed','Recovery completed',UTC_TIMESTAMP(6))", j.ID, step)
	if e != nil {
		return e
	}
	_, e = tx.ExecContext(ctx, "UPDATE instances SET previous_public_ipv4=current_public_ipv4,current_public_ipv4=?,health_state='cooldown',cooldown_until=DATE_ADD(UTC_TIMESTAMP(6),INTERVAL ? SECOND),last_recovery_at=UTC_TIMESTAMP(6),consecutive_failed_recoveries=0,updated_at=UTC_TIMESTAMP(6) WHERE id=?", newIP, int(cooldown.Seconds()), j.InstanceID)
	if e != nil {
		return e
	}
	return tx.Commit()
}
func (s *Store) DailyRecoveryCount(ctx context.Context, instanceID string) (int, error) {
	var n int
	e := s.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM recovery_jobs WHERE instance_id=? AND started_at>=UTC_DATE()", instanceID).Scan(&n)
	return n, e
}
func (s *Store) FailedRecoveryCount(ctx context.Context, instanceID string) (int, error) {
	var n int
	e := s.DB.QueryRowContext(ctx, "SELECT consecutive_failed_recoveries FROM instances WHERE id=?", instanceID).Scan(&n)
	return n, e
}
func (s *Store) Enqueue(ctx context.Context, kind, id string) error {
	return s.Redis.LPush(ctx, "awsair:queue", kind+":"+id).Err()
}
func (s *Store) Dequeue(ctx context.Context, wait time.Duration) (string, error) {
	r, e := s.Redis.BRPop(ctx, wait, "awsair:queue").Result()
	if e != nil {
		return "", e
	}
	if len(r) != 2 {
		return "", fmt.Errorf("invalid queue result")
	}
	return r[1], nil
}

func null(s string) any {
	if s == "" {
		return nil
	}
	return s
}
func nullInt(v int64) any {
	if v == 0 {
		return nil
	}
	return v
}
