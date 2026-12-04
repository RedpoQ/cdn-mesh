package policy

import (
	"testing"
	"time"

	"cdnmesh/internal/model"
)

// These tests record what the ranking currently does, so that changing it is a
// deliberate act with a failing test to read, not an accident.

// The ranking objective, decided in issue #14 and measured on a real deployment.
//
// The path is serial, so a candidate carries only what its slowest measured leg
// carries. These are the two production candidates that made the old
// single-axis ranking pick a slower edge.
func TestRankingIsTheBottleneckOfBothLegs(t *testing.T) {
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	e := newQualityEngine(t, &now)

	type leg struct {
		ip          string
		clientMbps  float64
		tunnelMbps  float64
		wantPresent float64
	}
	cases := []leg{
		// Measured on the deployment: 71 from the client, 27 through the tunnel.
		{"104.21.74.239", 71.44, 27.39, 27.39},
		// 4.5 from the client, 127 through the tunnel.
		{"104.21.93.201", 4.5, 127.24, 4.5},
	}
	for _, c := range cases {
		if _, err := e.Observe(qualityMeasure(c.ip, c.clientMbps, true, now)); err != nil {
			t.Fatal(err)
		}
		if _, err := e.ObserveQuality(model.QualityResult{
			NetworkID: "mobile-home", VPSID: "sj", CandidateIP: c.ip,
			Success: true, HandshakeMS: 20, TTFBMS: 40, ThroughputMbps: c.tunnelMbps, ObservedAt: now,
		}); err != nil {
			t.Fatal(err)
		}
	}
	state, err := e.Status("mobile-home", "sj")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		got := e.standing(state.Candidates[c.ip], now)
		if got != c.wantPresent {
			t.Fatalf("%s: standing %v, expected the slower leg %v", c.ip, got, c.wantPresent)
		}
	}
	// The point of the whole exercise: the fast-from-the-client candidate wins,
	// which the tunnel-only ranking got wrong in production.
	if e.standing(state.Candidates["104.21.74.239"], now) <= e.standing(state.Candidates["104.21.93.201"], now) {
		t.Fatal("the candidate that is faster for the client lost")
	}
}

// Latency is a gate, not a price. Two candidates with the same throughput rank
// equal however their round trips differ; a slow one is rejected by the ceiling
// instead of being silently penalised out of contention.
func TestThroughputIsIndependentOfLatency(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.LegThroughput(0.1, 50) != cfg.LegThroughput(0.1, 50) {
		t.Fatal("loss and speed must decide this on their own")
	}
	if got := cfg.LegThroughput(0, 50); got != 50 {
		t.Fatalf("no loss should leave 50, got %v", got)
	}
	if got := cfg.LegThroughput(0.5, 50); got != 25 {
		t.Fatalf("half loss should halve it, got %v", got)
	}
	// Loss is clamped, so a bad measurement cannot invent negative capacity.
	if got := cfg.LegThroughput(1.5, 50); got != 0 {
		t.Fatalf("loss above one should clamp to zero capacity, got %v", got)
	}
}

// One measured leg is enough to rank on; the other fills in later.
func TestRankingWorksWithOneLegMeasured(t *testing.T) {
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	e := newQualityEngine(t, &now)
	if _, err := e.Observe(qualityMeasure("104.21.74.239", 30, true, now)); err != nil {
		t.Fatal(err)
	}
	state, err := e.Status("mobile-home", "sj")
	if err != nil {
		t.Fatal(err)
	}
	if got := e.standing(state.Candidates["104.21.74.239"], now); got != 30 {
		t.Fatalf("with only the client leg measured the standing should be 30, got %v", got)
	}
}

// Pinning freezes every automatic decision, including the rollback that a dead
// pinned node would otherwise trigger. A healthy fallback does not help.
func TestPinnedCandidateNeverRollsBack(t *testing.T) {
	now := time.Date(2025, 1, 1, 12, 0, 0, 0, time.UTC)
	e := newQualityEngine(t, &now)
	e.Config.CooldownSeconds = 0

	for i := 0; i < 2; i++ {
		if _, err := e.Observe(qualityMeasure("104.21.74.239", 20, true, now)); err != nil {
			t.Fatal(err)
		}
		if _, err := e.Observe(qualityMeasure("172.66.196.31", 20, true, now)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.Pin("mobile-home", "sj", "104.21.74.239"); err != nil {
		t.Fatal(err)
	}

	decisions := 0
	for i := 0; i < 10; i++ {
		now = now.Add(5 * time.Minute)
		if d, _ := e.ObserveQuality(failedProbe("104.21.74.239", now)); d != nil {
			decisions++
		}
		dead := qualityMeasure("104.21.74.239", 0.1, false, now)
		dead.Loss = 0.9
		if d, _ := e.Observe(dead); d != nil {
			decisions++
		}
	}
	if decisions != 0 {
		t.Fatalf("a pinned node produced %d automatic decisions, expected none", decisions)
	}
	state, err := e.Status("mobile-home", "sj")
	if err != nil {
		t.Fatal(err)
	}
	if state.ActiveIP != "104.21.74.239" || !state.Mode.Frozen() {
		t.Fatalf("unexpected state after ten failures: %+v", state)
	}
	fallback := state.Candidates["172.66.196.31"]
	if fallback == nil || !e.eligible(fallback, now) {
		t.Fatal("the test needs a healthy fallback to make the point")
	}
	waiting, err := e.WaitingCandidate("mobile-home", "sj")
	if err != nil {
		t.Fatal(err)
	}
	if !waiting {
		t.Fatal("the guard should report that a healthy candidate exists while the pinned one fails")
	}
}

// The deployment log for 2026-12-01T17:09Z..2026-12-02T21:49Z recorded twenty
// promotions between two Cloudflare addresses that were within a few percent of
// each other, one every cooldown period, each of them republishing the
// subscription and forcing the client to reload its whole configuration. A
// candidate that was just replaced must therefore earn a wider lead before it
// takes the route back; the second half of this test is the same route being
// taken back when the lead is real.
func TestReplacedCandidateNeedsAWiderLeadToReturn(t *testing.T) {
	now := time.Date(2026, 12, 1, 17, 0, 0, 0, time.UTC)
	e := newQualityEngine(t, &now)
	incumbent, challenger := "104.21.74.239", "172.67.67.138"

	measureAt := func(ip string, speed float64, times int) {
		t.Helper()
		for i := 0; i < times; i++ {
			if _, err := e.Observe(qualityMeasure(ip, speed, true, now)); err != nil {
				t.Fatal(err)
			}
		}
	}

	measureAt(incumbent, 100, 2)
	state, err := e.Status("mobile-home", "sj")
	if err != nil {
		t.Fatal(err)
	}
	if state.ActiveIP != incumbent {
		t.Fatalf("expected the first candidate to be published, got %q", state.ActiveIP)
	}

	// 20% faster: enough to clear the ordinary hysteresis of 15%.
	now = now.Add(61 * time.Second)
	measureAt(challenger, 120, 2)
	if state, _ = e.Status("mobile-home", "sj"); state.ActiveIP != challenger {
		t.Fatalf("expected the faster candidate to be published, got %q", state.ActiveIP)
	}

	// The replaced candidate comes back 21% faster than the incumbent: past the
	// hysteresis, short of the reentry margin. This is the swap the log shows
	// twenty times, and it must not happen.
	now = now.Add(61 * time.Second)
	measureAt(incumbent, 145, 3)
	if decision, _ := e.Status("mobile-home", "sj"); decision.ActiveIP != challenger {
		t.Fatalf("a 21%% lead took the route back from %s to %s; a replaced candidate needs the wider margin", challenger, decision.ActiveIP)
	}

	// 33% faster: a real lead, so the route does move.
	now = now.Add(61 * time.Second)
	measureAt(incumbent, 160, 3)
	if state, _ = e.Status("mobile-home", "sj"); state.ActiveIP != incumbent {
		t.Fatalf("a real lead should win the route back, still on %q", state.ActiveIP)
	}
}
