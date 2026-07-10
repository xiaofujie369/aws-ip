package jobs

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"strings"
	"sync"
	"time"

	"github.com/example/aws-auto-ip-recovery/backend/internal/metrics"
	"github.com/example/aws-auto-ip-recovery/backend/internal/probes"
	"github.com/example/aws-auto-ip-recovery/backend/internal/recovery"
	"github.com/example/aws-auto-ip-recovery/backend/internal/store"
	"github.com/redis/go-redis/v9"
)

type Services struct {
	Store       *store.Store
	Probes      *probes.Runner
	Recovery    *recovery.Engine
	Log         *slog.Logger
	Concurrency int
	Tick        time.Duration
}

func (s *Services) Scheduler(ctx context.Context) error {
	ticker := time.NewTicker(s.Tick)
	defer ticker.Stop()
	s.schedule(ctx)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			s.schedule(ctx)
		}
	}
}
func (s *Services) schedule(ctx context.Context) {
	cleanupKey := "awsair:cleanup:" + time.Now().UTC().Format("2006-01-02")
	if ok, _ := s.Store.Redis.SetNX(ctx, cleanupKey, "1", 25*time.Hour).Result(); ok {
		_ = s.Store.Enqueue(ctx, "cleanup", "daily")
	}
	items, e := s.Store.DueInstances(ctx, 100)
	if e != nil {
		s.Log.Error("scheduler query failed", "error", e)
		return
	}
	for _, i := range items {
		lock := "awsair:schedule:" + i.ID
		ok, _ := s.Store.Redis.SetNX(ctx, lock, "1", time.Minute).Result()
		if !ok {
			continue
		}
		if e = s.Store.Enqueue(ctx, "check", i.ID); e != nil {
			s.Log.Error("enqueue check failed", "instance_id", i.ID, "error", e)
			continue
		}
		jitter := rand.IntN(max(2, i.Policy.CheckIntervalSeconds/10))
		_ = s.Store.ScheduleNext(ctx, i.ID, i.Policy.CheckIntervalSeconds+jitter)
	}
}
func (s *Services) Worker(ctx context.Context) error {
	jobs, _ := s.Store.ActiveRecoveries(ctx)
	for _, j := range jobs {
		_ = s.Store.Enqueue(ctx, "recovery", j.ID)
	}
	var wg sync.WaitGroup
	for n := 0; n < s.Concurrency; n++ {
		wg.Add(1)
		go func() { defer wg.Done(); s.worker(ctx) }()
	}
	<-ctx.Done()
	wg.Wait()
	return ctx.Err()
}
func (s *Services) worker(ctx context.Context) {
	for {
		item, e := s.Store.Dequeue(ctx, 5*time.Second)
		if e != nil {
			if errors.Is(e, redis.Nil) || ctx.Err() != nil {
				if ctx.Err() != nil {
					return
				}
				continue
			}
			s.Log.Warn("queue read failed", "error", e)
			continue
		}
		parts := strings.SplitN(item, ":", 2)
		if len(parts) != 2 {
			continue
		}
		switch parts[0] {
		case "check":
			s.runCheck(ctx, parts[1])
		case "recovery":
			if e = s.Recovery.Process(ctx, parts[1]); e != nil {
				s.Log.Error("recovery job failed", "job_id", parts[1], "error", e)
			}
		case "cleanup":
			s.cleanup(ctx)
		}
	}
}

func (s *Services) cleanup(ctx context.Context) {
	queries := []string{"DELETE FROM probe_results WHERE checked_at<DATE_SUB(UTC_TIMESTAMP(6),INTERVAL 30 DAY) ORDER BY checked_at LIMIT 10000", "DELETE FROM check_rounds WHERE started_at<DATE_SUB(UTC_TIMESTAMP(6),INTERVAL 90 DAY) ORDER BY started_at LIMIT 10000", "DELETE FROM notification_deliveries WHERE created_at<DATE_SUB(UTC_TIMESTAMP(6),INTERVAL 90 DAY) ORDER BY created_at LIMIT 10000", "DELETE FROM dns_updates WHERE created_at<DATE_SUB(UTC_TIMESTAMP(6),INTERVAL 365 DAY) ORDER BY created_at LIMIT 10000", "DELETE FROM recovery_jobs WHERE started_at<DATE_SUB(UTC_TIMESTAMP(6),INTERVAL 365 DAY) AND status NOT IN ('queued','running','verifying') ORDER BY started_at LIMIT 10000", "DELETE FROM audit_logs WHERE created_at<DATE_SUB(UTC_TIMESTAMP(6),INTERVAL 365 DAY) ORDER BY created_at LIMIT 10000", "DELETE FROM sessions WHERE expires_at<UTC_TIMESTAMP(6) OR revoked_at<DATE_SUB(UTC_TIMESTAMP(6),INTERVAL 7 DAY)", "DELETE FROM idempotency_keys WHERE created_at<DATE_SUB(UTC_TIMESTAMP(6),INTERVAL 7 DAY)"}
	for _, q := range queries {
		if _, e := s.Store.DB.ExecContext(ctx, q); e != nil {
			s.Log.Warn("retention cleanup failed", "error", e)
			return
		}
	}
}
func (s *Services) runCheck(ctx context.Context, id string) {
	lock := "awsair:check:" + id
	ok, _ := s.Store.Redis.SetNX(ctx, lock, "1", 2*time.Minute).Result()
	if !ok {
		return
	}
	defer s.Store.Redis.Del(context.Background(), lock)
	i, e := s.Store.Instance(ctx, id)
	if e != nil {
		return
	}
	if !i.Enabled || !i.MonitoringEnabled || i.MaintenanceMode {
		return
	}
	defs, e := s.Store.Probes(ctx, id)
	if e != nil {
		s.Log.Error("load probes failed", "instance_id", id, "error", e)
		return
	}
	results, d := s.Probes.RunAll(ctx, i, defs)
	for n, res := range results {
		kind := "unknown"
		if n < len(defs) {
			kind = defs[n].Type
		}
		result := "success"
		if !res.Available {
			result = "unavailable"
		} else if !res.Success {
			result = "failed"
		}
		metrics.ProbeRuns.WithLabelValues(kind, result).Inc()
		metrics.ProbeLatency.WithLabelValues(kind).Observe(float64(res.LatencyMS) / 1000)
	}
	round, e := s.Store.SaveCheck(ctx, i, "scheduled", results, d)
	if e != nil {
		s.Log.Error("save check failed", "instance_id", id, "error", e)
		return
	}
	updated, e := s.Store.Instance(ctx, id)
	if e == nil && updated.HealthState == "unhealthy" && updated.AutoRecoveryEnabled {
		j, e := s.Store.CreateRecovery(ctx, id, "automatic", "probe_failure", "auto:"+round, "")
		if e == nil {
			_ = s.Store.Enqueue(ctx, "recovery", j.ID)
		}
	}
}
func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
