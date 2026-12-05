package circuit_test

import (
	"testing"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/platform/circuit"
)

func TestBreakers_OpenProbeAndClose(t *testing.T) {
	b := circuit.New[string](3, time.Minute)
	now := time.Now()

	for i := 0; i < 2; i++ {
		b.Record("xendit/qris", false, now)
	}
	if !b.Allow("xendit/qris", now) {
		t.Fatal("opened before the threshold")
	}
	b.Record("xendit/qris", false, now)
	if b.Allow("xendit/qris", now.Add(30*time.Second)) {
		t.Fatal("not open after 3 consecutive failures")
	}
	if !b.Allow("midtrans/qris", now) {
		t.Fatal("keys share a circuit")
	}
	if s := b.Snapshot(now); len(s) != 1 || s[0].State != circuit.Open || s[0].ConsecutiveFailures != 3 {
		t.Fatalf("snapshot = %+v", s)
	}

	// After the cooldown a probe is allowed; its failure reopens at once.
	probe := now.Add(time.Minute)
	if !b.Allow("xendit/qris", probe) || b.Snapshot(probe)[0].State != circuit.HalfOpen {
		t.Fatal("no probe after the cooldown")
	}
	b.Record("xendit/qris", false, probe)
	if b.Allow("xendit/qris", probe.Add(time.Second)) {
		t.Fatal("failed probe did not reopen the circuit")
	}

	// A successful probe closes it and forgets the failures.
	later := probe.Add(2 * time.Minute)
	b.Record("xendit/qris", true, later)
	if !b.Allow("xendit/qris", later) || len(b.Snapshot(later)) != 0 {
		t.Fatal("success did not close the circuit")
	}
}

func TestBreakers_SuccessResetsTheCount(t *testing.T) {
	b := circuit.New[string](2, time.Minute)
	now := time.Now()
	b.Record("k", false, now)
	b.Record("k", true, now)
	b.Record("k", false, now)
	if !b.Allow("k", now) {
		t.Fatal("failures separated by a success must not add up")
	}
}
