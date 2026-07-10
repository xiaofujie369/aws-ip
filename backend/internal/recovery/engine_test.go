package recovery

import (
	"github.com/example/aws-auto-ip-recovery/backend/internal/providers"
	"testing"
)

func TestValidateIPChange(t *testing.T) {
	if ValidateIPChange("1.1.1.1", "1.1.1.1", true) == nil {
		t.Fatal("same IP must fail")
	}
	if e := ValidateIPChange("1.1.1.1", "8.8.8.8", true); e != nil {
		t.Fatal(e)
	}
	if ValidateIPChange("1.1.1.1", "not-an-ip", false) == nil {
		t.Fatal("invalid IP must fail")
	}
}
func TestDNSOutcome(t *testing.T) {
	partial, failed := DNSOutcome([]providers.DNSResult{{Success: true, Required: true}, {Success: false, Required: false}})
	if !partial || failed {
		t.Fatalf("optional failure should be partial: %v %v", partial, failed)
	}
	_, failed = DNSOutcome([]providers.DNSResult{{Success: false, Required: true}})
	if !failed {
		t.Fatal("required failure must fail")
	}
}
func TestStepOrdering(t *testing.T) {
	if stepIndex("waiting_for_boot") <= stepIndex("start_requested") {
		t.Fatal("invalid recovery ordering")
	}
}
