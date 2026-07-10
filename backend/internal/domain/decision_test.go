package domain

import (
	"testing"
	"time"
)

func TestHealthHysteresis(t *testing.T) {
	p := DefaultPolicy()
	state, f, s := "healthy", 0, 0
	for n := 0; n < 2; n++ {
		state, f, s = NextHealth(state, f, s, true, false, p)
	}
	if state != "suspect" {
		t.Fatal(state)
	}
	state, f, s = NextHealth(state, f, s, true, false, p)
	if state != "unhealthy" {
		t.Fatal(state)
	}
	state, f, s = NextHealth(state, f, s, false, true, p)
	if state != "unhealthy" {
		t.Fatal("one success must not clear unhealthy")
	}
	state, _, _ = NextHealth(state, f, s, false, true, p)
	if state != "healthy" {
		t.Fatal("success threshold must clear unhealthy")
	}
}
func TestRecoveryGuard(t *testing.T) {
	now := time.Now()
	future := now.Add(time.Hour)
	g := RecoveryGuard{Enabled: true, Automatic: true, CooldownUntil: &future, MaxDaily: 5, MaxFailed: 2}
	if g.Rejection(now) != "cooldown" {
		t.Fatal("cooldown not enforced")
	}
	g.CooldownUntil = nil
	g.DailyCount = 6
	if g.Rejection(now) != "daily_limit" {
		t.Fatal("daily limit not enforced")
	}
	g.DailyCount = 1
	g.FailedCount = 2
	if g.Rejection(now) != "circuit_breaker" {
		t.Fatal("failure circuit not enforced")
	}
}
