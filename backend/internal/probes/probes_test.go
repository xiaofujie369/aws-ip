package probes

import (
	"github.com/example/aws-auto-ip-recovery/backend/internal/domain"
	"testing"
)

func TestAggregateWeightedQuorum(t *testing.T) {
	p := domain.DefaultPolicy()
	p.MinimumFailedProbeSources = 2
	r := []domain.ProbeResult{{Success: false, Available: true, Weight: 2, Source: "agent:a"}, {Success: false, Available: true, Weight: 2, Source: "agent:b"}, {Success: true, Available: true, Weight: 1, Source: "controller"}, {Success: false, Available: false, Weight: 9, Source: "offline"}}
	d := Aggregate(r, p)
	if !d.Failed || d.FailureRatio != .8 {
		t.Fatalf("unexpected decision: %+v", d)
	}
	if d.UnavailableWeight != 9 {
		t.Fatal("unavailable probes must be excluded from quorum")
	}
}
func TestRequiredProbeFails(t *testing.T) {
	p := domain.DefaultPolicy()
	p.MinimumFailedProbeSources = 9
	r := []domain.ProbeResult{{Success: false, Available: true, Required: true, Weight: 1, Source: "controller"}, {Success: true, Available: true, Weight: 10, Source: "agent:a"}}
	if d := Aggregate(r, p); !d.Failed {
		t.Fatalf("required failure must fail: %+v", d)
	}
}
func TestUnavailableIsInconclusive(t *testing.T) {
	p := domain.DefaultPolicy()
	d := Aggregate([]domain.ProbeResult{{Available: false, Weight: 1}}, p)
	if d.Failed || d.Healthy {
		t.Fatalf("unavailable must be inconclusive: %+v", d)
	}
}
