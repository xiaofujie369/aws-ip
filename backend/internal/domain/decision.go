package domain

import "time"

func NextHealth(current string, failures, successes int, roundFailed, roundHealthy bool, policy Policy) (string, int, int) {
	if roundFailed {
		failures++
		successes = 0
		if failures >= policy.FailureThreshold {
			return "unhealthy", failures, successes
		}
		return "suspect", failures, successes
	}
	if roundHealthy {
		successes++
		failures = 0
		if (current == "unhealthy" || current == "suspect") && successes < policy.SuccessThreshold {
			return current, failures, successes
		}
		return "healthy", failures, successes
	}
	return current, failures, successes
}

type RecoveryGuard struct {
	Enabled, Maintenance, Automatic              bool
	CooldownUntil                                *time.Time
	DailyCount, MaxDaily, FailedCount, MaxFailed int
}

func (g RecoveryGuard) Rejection(now time.Time) string {
	if !g.Enabled {
		return "instance_disabled"
	}
	if g.Maintenance {
		return "maintenance"
	}
	if g.Automatic && g.CooldownUntil != nil && g.CooldownUntil.After(now) {
		return "cooldown"
	}
	if g.DailyCount > g.MaxDaily {
		return "daily_limit"
	}
	if g.Automatic && g.FailedCount >= g.MaxFailed {
		return "circuit_breaker"
	}
	return ""
}
