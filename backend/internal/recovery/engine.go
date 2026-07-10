package recovery

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"strings"
	"time"

	"github.com/example/aws-auto-ip-recovery/backend/internal/domain"
	"github.com/example/aws-auto-ip-recovery/backend/internal/metrics"
	"github.com/example/aws-auto-ip-recovery/backend/internal/notifications"
	"github.com/example/aws-auto-ip-recovery/backend/internal/probes"
	"github.com/example/aws-auto-ip-recovery/backend/internal/providers"
	"github.com/example/aws-auto-ip-recovery/backend/internal/store"
)

type Engine struct {
	Store      *store.Store
	AWS        providers.AWSFactory
	Cloudflare providers.CloudflareFactory
	Probes     *probes.Runner
	Log        *slog.Logger
	Notifier   *notifications.Service
}

func ValidateIPChange(oldIP, newIP string, required bool) error {
	n, e := netip.ParseAddr(newIP)
	if e != nil || !n.IsGlobalUnicast() {
		return errors.New("new public IP is invalid")
	}
	if required && oldIP == newIP {
		return errors.New("provider returned the same public IP")
	}
	return nil
}
func DNSOutcome(results []providers.DNSResult) (partial, failed bool) {
	successes := 0
	for _, r := range results {
		if r.Success {
			successes++
		} else if r.Required {
			failed = true
		}
	}
	partial = successes > 0 && successes < len(results)
	return
}

func (e *Engine) Process(ctx context.Context, jobID string) (err error) {
	startedMetric := time.Now()
	defer func() {
		metrics.RecoveryDuration.Observe(time.Since(startedMetric).Seconds())
		if err != nil {
			metrics.RecoveryJobs.WithLabelValues("failed").Inc()
		} else {
			metrics.RecoveryJobs.WithLabelValues("succeeded").Inc()
		}
	}()
	j, err := e.Store.Recovery(ctx, jobID)
	if err != nil {
		return err
	}
	i, err := e.Store.Instance(ctx, j.InstanceID)
	if err != nil {
		return e.fail(ctx, j, i, "instance_lookup", err)
	}
	conn, err := e.Store.DB.Conn(ctx)
	if err != nil {
		return e.fail(ctx, j, i, "database_lock", err)
	}
	defer conn.Close()
	var acquired int
	if err = conn.QueryRowContext(ctx, "SELECT GET_LOCK(?,0)", "awsair:recovery:"+i.ID).Scan(&acquired); err != nil || acquired != 1 {
		if err == nil {
			err = errors.New("recovery lock is busy")
		}
		return err
	}
	defer conn.ExecContext(context.Background(), "SELECT RELEASE_LOCK(?)", "awsair:recovery:"+i.ID)
	leaseKey := "awsair:recovery-lock:" + i.ID
	redisLease, _ := e.Store.Redis.SetNX(ctx, leaseKey, jobID, 30*time.Minute).Result()
	if redisLease {
		defer e.Store.Redis.Del(context.Background(), leaseKey)
	}
	provider, err := e.AWS.Provider(ctx, i)
	if err != nil {
		return e.fail(ctx, j, i, "aws_credentials", err)
	}
	// If a failure occurs after a stop request, always reconcile and start a stopped instance.
	stopMayHaveHappened := stepIndex(j.CurrentStep) >= stepIndex("stop_requested") && stepIndex(j.CurrentStep) < stepIndex("running")
	defer func() {
		if err != nil && stopMayHaveHappened {
			state, se := provider.Describe(context.Background(), i)
			if se == nil && (state.State == "stopped" || state.State == "stopping") {
				safeCtx, cancel := context.WithTimeout(context.Background(), time.Duration(i.Policy.StartTimeoutSeconds)*time.Second)
				defer cancel()
				if state.State == "stopping" {
					_, _ = provider.Wait(safeCtx, i, "stopped", time.Duration(i.Policy.StopTimeoutSeconds)*time.Second)
				}
				_ = provider.Start(safeCtx, i)
			}
		}
	}()

	if stepIndex(j.CurrentStep) < stepIndex("preflight_passed") {
		if err = e.transition(ctx, &j, "lock_acquired", "Exclusive recovery lock acquired"); err != nil {
			return err
		}
		if err = e.transition(ctx, &j, "preflight_started", "Safety preflight started"); err != nil {
			return err
		}
		if err = e.preflight(ctx, i, j, provider); err != nil {
			return e.fail(ctx, j, i, "preflight", err)
		}
		if err = e.transition(ctx, &j, "preflight_passed", "Safety preflight passed"); err != nil {
			return err
		}
	}
	state, err := provider.Describe(ctx, i)
	if err != nil {
		return e.fail(ctx, j, i, "aws_describe", err)
	}
	oldIP := j.OldIP
	if oldIP == "" {
		oldIP = state.PublicIPv4
		if oldIP == "" {
			oldIP = i.CurrentIP
		}
		if err = e.Store.UpdateRecoveryIPs(ctx, j.ID, oldIP, ""); err != nil {
			return err
		}
		j.OldIP = oldIP
	}

	if stepIndex(j.CurrentStep) < stepIndex("start_requested") {
		switch state.State {
		case "running":
			if err = e.transition(ctx, &j, "stop_requested", "AWS stop requested"); err != nil {
				return err
			}
			if err = provider.Stop(ctx, i, i.Policy.AllowForceStop); err != nil {
				return e.fail(ctx, j, i, "stop_request", err)
			}
			stopMayHaveHappened = true
			if err = e.transition(ctx, &j, "waiting_for_stopped", "Waiting for AWS stopped state"); err != nil {
				return err
			}
			state, err = provider.Wait(ctx, i, "stopped", time.Duration(i.Policy.StopTimeoutSeconds)*time.Second)
			if err != nil {
				return e.fail(ctx, j, i, "stop_timeout", err)
			}
		case "stopping":
			state, err = provider.Wait(ctx, i, "stopped", time.Duration(i.Policy.StopTimeoutSeconds)*time.Second)
			if err != nil {
				return e.fail(ctx, j, i, "stop_timeout", err)
			}
		case "stopped":
		default:
			return e.fail(ctx, j, i, "invalid_aws_state", fmt.Errorf("instance state %q is not safe for recovery", state.State))
		}
		if err = e.transition(ctx, &j, "stopped", "AWS confirmed instance stopped"); err != nil {
			return err
		}
		if err = e.transition(ctx, &j, "holding_stopped", fmt.Sprintf("Holding stopped for %d seconds", i.Policy.StopHoldSeconds)); err != nil {
			return err
		}
		if err = sleep(ctx, time.Duration(i.Policy.StopHoldSeconds)*time.Second); err != nil {
			return e.fail(ctx, j, i, "cancelled", err)
		}
		if err = e.transition(ctx, &j, "start_requested", "AWS start requested"); err != nil {
			return err
		}
		if err = provider.Start(ctx, i); err != nil {
			return e.fail(ctx, j, i, "start_request", err)
		}
	}
	if err = e.transition(ctx, &j, "waiting_for_running", "Waiting for AWS running state"); err != nil {
		return err
	}
	state, err = provider.Wait(ctx, i, "running", time.Duration(i.Policy.StartTimeoutSeconds)*time.Second)
	if err != nil {
		return e.fail(ctx, j, i, "start_timeout", err)
	}
	stopMayHaveHappened = false
	if err = e.transition(ctx, &j, "running", "AWS confirmed instance running"); err != nil {
		return err
	}
	if err = e.transition(ctx, &j, "waiting_for_boot", fmt.Sprintf("Waiting %d seconds for services", i.Policy.BootWaitSeconds)); err != nil {
		return err
	}
	if err = sleep(ctx, time.Duration(i.Policy.BootWaitSeconds)*time.Second); err != nil {
		return e.fail(ctx, j, i, "cancelled", err)
	}
	if err = e.transition(ctx, &j, "fetching_new_ip", "Fetching new public IP"); err != nil {
		return err
	}
	deadline := time.Now().Add(time.Duration(i.Policy.IPChangeTimeoutSeconds) * time.Second)
	newIP := ""
	for {
		state, err = provider.Describe(ctx, i)
		if err == nil && state.PublicIPv4 != "" {
			newIP = state.PublicIPv4
			if !i.Policy.RequireIPChange || newIP != oldIP {
				break
			}
		}
		if time.Now().After(deadline) {
			if err == nil {
				err = errors.New("new public IP did not change before timeout")
			}
			return e.fail(ctx, j, i, "no_ip_change", err)
		}
		if err = sleep(ctx, 5*time.Second); err != nil {
			return e.fail(ctx, j, i, "cancelled", err)
		}
	}
	if err = ValidateIPChange(oldIP, newIP, i.Policy.RequireIPChange); err != nil {
		return e.fail(ctx, j, i, "no_ip_change", err)
	}
	j.NewIP = newIP
	if err = e.Store.UpdateRecoveryIPs(ctx, j.ID, oldIP, newIP); err != nil {
		return err
	}
	if err = e.transition(ctx, &j, "new_ip_obtained", "New public IP obtained"); err != nil {
		return err
	}

	if err = e.transition(ctx, &j, "syncing_dns", "Synchronizing Cloudflare DNS"); err != nil {
		return err
	}
	bindings, err := e.Cloudflare.Bindings(ctx, i.ID)
	if err != nil {
		return e.fail(ctx, j, i, "dns_lookup", err)
	}
	dnsResults := make([]providers.DNSResult, 0, len(bindings))
	for _, b := range bindings {
		r, syncErr := e.Cloudflare.Sync(ctx, j.ID, b, newIP)
		if syncErr != nil {
			e.Log.Warn("dns synchronization failed", "job_id", j.ID, "binding_id", b.ID, "error", syncErr)
		}
		dnsResults = append(dnsResults, r)
	}
	partial, dnsFailed := DNSOutcome(dnsResults)
	if dnsFailed {
		return e.fail(ctx, j, i, "required_dns_failed", errors.New("one or more required DNS records failed to synchronize"))
	}
	if len(bindings) > 0 {
		if err = e.transition(ctx, &j, "waiting_for_dns", "Waiting for DNS convergence"); err != nil {
			return err
		}
		if err = sleep(ctx, time.Duration(i.Policy.DNSPropagationWaitSeconds)*time.Second); err != nil {
			return e.fail(ctx, j, i, "cancelled", err)
		}
	}
	if err = e.transition(ctx, &j, "verifying", "Running post-recovery verification probes"); err != nil {
		return err
	}
	i.CurrentIP = newIP
	defs, err := e.Store.Probes(ctx, i.ID)
	if err != nil {
		return e.fail(ctx, j, i, "probe_load", err)
	}
	verified := len(defs) == 0
	var last domain.Decision
	for attempt := 0; attempt < i.Policy.VerificationAttempts && !verified; attempt++ {
		results, d := e.Probes.RunAll(ctx, i, defs)
		last = d
		_, _ = e.Store.SaveCheck(ctx, i, "recovery_verification", results, d)
		verified = d.Healthy
		if !verified && attempt+1 < i.Policy.VerificationAttempts {
			if err = sleep(ctx, time.Duration(i.Policy.VerificationIntervalSeconds)*time.Second); err != nil {
				return e.fail(ctx, j, i, "cancelled", err)
			}
		}
	}
	if !verified {
		return e.fail(ctx, j, i, "verification_failed", fmt.Errorf("post-recovery verification failed: %s", last.Reason))
	}
	if err = e.Store.CompleteRecovery(ctx, j, newIP, time.Duration(i.Policy.CooldownSeconds)*time.Second, partial); err != nil {
		return err
	}
	e.Log.Info("recovery completed", "job_id", j.ID, "instance_id", i.ID, "new_ip", newIP, "partial", partial)
	if e.Notifier != nil {
		e.Notifier.Emit(ctx, j.ID+":completed", "recovery_succeeded", map[string]any{"instance": i.Name, "old_ip": oldIP, "new_ip": newIP, "partial": partial})
	}
	return nil
}

func (e *Engine) preflight(ctx context.Context, i domain.Instance, j domain.RecoveryJob, p providers.ComputeProvider) error {
	count, err := e.Store.DailyRecoveryCount(ctx, i.ID)
	if err != nil {
		return err
	}
	failed, err := e.Store.FailedRecoveryCount(ctx, i.ID)
	if err != nil {
		return err
	}
	guard := domain.RecoveryGuard{Enabled: i.Enabled, Maintenance: i.MaintenanceMode, Automatic: j.TriggerType == "automatic", CooldownUntil: i.CooldownUntil, DailyCount: count, MaxDaily: i.Policy.MaxRecoveriesPerDay, FailedCount: failed, MaxFailed: i.Policy.MaxConsecutiveFailedRecoveries}
	if reason := guard.Rejection(time.Now()); reason != "" {
		return fmt.Errorf("recovery rejected: %s", reason)
	}
	elig, err := p.Eligibility(ctx, i)
	if err != nil {
		return err
	}
	if !elig.Eligible {
		return errors.New(elig.Error)
	}
	if elig.State != "running" && stepIndex(j.CurrentStep) < stepIndex("stop_requested") {
		return fmt.Errorf("AWS state must be running, got %q", elig.State)
	}
	bindings, err := e.Cloudflare.Bindings(ctx, i.ID)
	if err != nil {
		return err
	}
	for _, b := range bindings {
		if b.Required {
			if err = e.Cloudflare.VerifyToken(ctx, b.AccountID); err != nil {
				return fmt.Errorf("required Cloudflare credentials invalid: %w", err)
			}
		}
	}
	return nil
}
func (e *Engine) transition(ctx context.Context, j *domain.RecoveryJob, step, message string) error {
	if stepIndex(step) <= stepIndex(j.CurrentStep) {
		return nil
	}
	if err := e.Store.Transition(ctx, j.ID, step, "completed", message, nil); err != nil {
		return err
	}
	j.CurrentStep = step
	return nil
}
func (e *Engine) fail(ctx context.Context, j domain.RecoveryJob, i domain.Instance, category string, cause error) error {
	if cause == nil {
		return nil
	}
	e.Log.Error("recovery failed", "job_id", j.ID, "instance_id", j.InstanceID, "category", category, "error", cause)
	if e.Notifier != nil {
		e.Notifier.Emit(ctx, j.ID+":failed", "recovery_failed", map[string]any{"instance": i.Name, "old_ip": j.OldIP, "new_ip": j.NewIP, "reason": category})
	}
	cooldown := time.Duration(i.Policy.CooldownSeconds) * time.Second
	if cooldown <= 0 {
		cooldown = 30 * time.Minute
	}
	if err := e.Store.FailRecovery(ctx, j, category, safe(cause), cooldown); err != nil {
		return fmt.Errorf("%v; additionally failed to persist recovery failure: %w", cause, err)
	}
	return cause
}
func sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

var steps = []string{"created", "lock_acquired", "preflight_started", "preflight_passed", "stop_requested", "waiting_for_stopped", "stopped", "holding_stopped", "start_requested", "waiting_for_running", "running", "waiting_for_boot", "fetching_new_ip", "new_ip_obtained", "syncing_dns", "waiting_for_dns", "verifying", "succeeded", "partially_succeeded", "failed", "cancelled"}

func stepIndex(step string) int {
	for i, s := range steps {
		if s == step {
			return i
		}
	}
	return -1
}
func safe(e error) string {
	s := strings.ReplaceAll(e.Error(), "\n", " ")
	if len(s) > 1000 {
		s = s[:1000]
	}
	return s
}

var _ = sql.ErrNoRows
