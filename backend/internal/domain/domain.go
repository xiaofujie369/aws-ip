package domain

import "time"

type Policy struct {
	CheckIntervalSeconds           int     `json:"check_interval_seconds"`
	FailureThreshold               int     `json:"failure_threshold"`
	SuccessThreshold               int     `json:"success_threshold"`
	MinimumFailedProbeSources      int     `json:"minimum_failed_probe_sources"`
	MinimumFailureRatio            float64 `json:"minimum_failure_ratio"`
	StopTimeoutSeconds             int     `json:"stop_timeout_seconds"`
	StopHoldSeconds                int     `json:"stop_hold_seconds"`
	StartTimeoutSeconds            int     `json:"start_timeout_seconds"`
	BootWaitSeconds                int     `json:"boot_wait_seconds"`
	IPChangeTimeoutSeconds         int     `json:"ip_change_timeout_seconds"`
	DNSPropagationWaitSeconds      int     `json:"dns_propagation_wait_seconds"`
	VerificationAttempts           int     `json:"verification_attempts"`
	VerificationIntervalSeconds    int     `json:"verification_interval_seconds"`
	CooldownSeconds                int     `json:"cooldown_seconds"`
	MinimumRecoveryGapSeconds      int     `json:"minimum_recovery_gap_seconds"`
	MaxRecoveriesPerDay            int     `json:"max_recoveries_per_day"`
	MaxConsecutiveFailedRecoveries int     `json:"max_consecutive_failed_recoveries"`
	RequireIPChange                bool    `json:"require_ip_change"`
	AllowForceStop                 bool    `json:"allow_force_stop"`
}

func DefaultPolicy() Policy {
	return Policy{300, 3, 2, 2, .5, 300, 300, 300, 90, 180, 30, 6, 20, 1800, 1800, 5, 2, true, false}
}
func (p *Policy) Normalize() {
	d := DefaultPolicy()
	if p.CheckIntervalSeconds < 15 {
		p.CheckIntervalSeconds = d.CheckIntervalSeconds
	}
	if p.FailureThreshold < 1 {
		p.FailureThreshold = d.FailureThreshold
	}
	if p.SuccessThreshold < 1 {
		p.SuccessThreshold = d.SuccessThreshold
	}
	if p.MinimumFailedProbeSources < 1 {
		p.MinimumFailedProbeSources = 1
	}
	if p.MinimumFailureRatio <= 0 || p.MinimumFailureRatio > 1 {
		p.MinimumFailureRatio = d.MinimumFailureRatio
	}
	if p.StopTimeoutSeconds < 30 {
		p.StopTimeoutSeconds = d.StopTimeoutSeconds
	}
	if p.StopHoldSeconds < 0 {
		p.StopHoldSeconds = d.StopHoldSeconds
	}
	if p.StartTimeoutSeconds < 30 {
		p.StartTimeoutSeconds = d.StartTimeoutSeconds
	}
	if p.BootWaitSeconds < 0 {
		p.BootWaitSeconds = d.BootWaitSeconds
	}
	if p.IPChangeTimeoutSeconds < 15 {
		p.IPChangeTimeoutSeconds = d.IPChangeTimeoutSeconds
	}
	if p.VerificationAttempts < 1 {
		p.VerificationAttempts = d.VerificationAttempts
	}
	if p.VerificationIntervalSeconds < 1 {
		p.VerificationIntervalSeconds = d.VerificationIntervalSeconds
	}
	if p.CooldownSeconds < 60 {
		p.CooldownSeconds = d.CooldownSeconds
	}
	if p.MaxRecoveriesPerDay < 1 {
		p.MaxRecoveriesPerDay = d.MaxRecoveriesPerDay
	}
	if p.MaxConsecutiveFailedRecoveries < 1 {
		p.MaxConsecutiveFailedRecoveries = d.MaxConsecutiveFailedRecoveries
	}
}

type Instance struct {
	ID, Name, Provider, AWSAccountID, Region, AWSIdentifier, EligibilityStatus, EligibilityError, AWSState, HealthState, CurrentIP, PreviousIP string
	Enabled, MonitoringEnabled, AutoRecoveryEnabled, MaintenanceMode                                                                           bool
	ConsecutiveFailures, ConsecutiveSuccesses                                                                                                  int
	LastCheckedAt, LastRecoveryAt, CooldownUntil                                                                                               *time.Time
	Policy                                                                                                                                     Policy
}
type ProbeDefinition struct {
	ID, InstanceID, Name, Type, SourceType, SourceRef string
	Enabled, Required                                 bool
	Weight                                            float64
	Config                                            map[string]any
}
type ProbeResult struct {
	ProbeID, Source              string
	Success, Available, Required bool
	Weight                       float64
	LatencyMS                    int64
	ResolvedIP                   string
	HTTPStatus                   int
	ErrorCategory, ErrorMessage  string
	CheckedAt                    time.Time
}
type Decision struct {
	Healthy, Failed                                               bool
	SuccessWeight, FailureWeight, UnavailableWeight, FailureRatio float64
	FailedSources                                                 int
	RequiredFailed                                                bool
	Reason                                                        string
}
type RecoveryJob struct {
	ID, InstanceID, TriggerType, Reason, Status, CurrentStep, OldIP, NewIP, ErrorCategory, ErrorMessage string
	StartedAt                                                                                           time.Time
}

var ActiveRecoverySteps = map[string]bool{"created": true, "lock_acquired": true, "preflight_started": true, "preflight_passed": true, "stop_requested": true, "waiting_for_stopped": true, "stopped": true, "holding_stopped": true, "start_requested": true, "waiting_for_running": true, "running": true, "waiting_for_boot": true, "fetching_new_ip": true, "new_ip_obtained": true, "syncing_dns": true, "waiting_for_dns": true, "verifying": true}
