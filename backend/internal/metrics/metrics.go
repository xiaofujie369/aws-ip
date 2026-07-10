package metrics

import "github.com/prometheus/client_golang/prometheus"

var (
	Instances        = prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "awsair_instance_health_state", Help: "Instance health state (1 for current state)."}, []string{"instance_id", "state"})
	ProbeRuns        = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "awsair_probe_runs_total", Help: "Probe executions."}, []string{"type", "result"})
	ProbeLatency     = prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "awsair_probe_latency_seconds", Help: "Probe latency.", Buckets: prometheus.DefBuckets}, []string{"type"})
	RecoveryJobs     = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "awsair_recovery_jobs_total", Help: "Recovery jobs processed."}, []string{"result"})
	RecoveryDuration = prometheus.NewHistogram(prometheus.HistogramOpts{Name: "awsair_recovery_duration_seconds", Help: "Recovery duration.", Buckets: []float64{60, 180, 300, 600, 900, 1800, 3600}})
	DNSUpdates       = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "awsair_dns_updates_total", Help: "DNS update attempts."}, []string{"result"})
	QueueDepth       = prometheus.NewGauge(prometheus.GaugeOpts{Name: "awsair_queue_depth", Help: "Approximate worker queue depth."})
	ProbeAgents      = prometheus.NewGauge(prometheus.GaugeOpts{Name: "awsair_probe_agents_online", Help: "Probe agents seen recently."})
)

func init() {
	prometheus.MustRegister(Instances, ProbeRuns, ProbeLatency, RecoveryJobs, RecoveryDuration, DNSUpdates, QueueDepth, ProbeAgents)
}
