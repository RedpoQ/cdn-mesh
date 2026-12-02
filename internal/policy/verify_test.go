package policy

import (
	"testing"
	"time"

	"cdnmesh/internal/model"
	"cdnmesh/internal/storage"
)

// verifyEngine enables the confirm-before-publish gate, which the deployment
// layer turns on whenever a canary probe can actually be run.
func verifyEngine(t *testing.T, now *time.Time) *Engine {
	t.Helper()
	store, err := storage.New(t.TempDir(), 0)
	if err != nil {
		t.Fatal(err)
	}
	cfg := DefaultConfig()
	cfg.PromoteAfter = 2
	cfg.RollbackAfter = 2
	cfg.CooldownSeconds = 60
	cfg.Hysteresis = 0.2
	cfg.VerifyBeforePromote = true
	cfg.VerifyMaxAgeSeconds = 15 * 60
	return New(store, cfg, func() time.Time { return *now })
}

func confirm(e *Engine, ip string, tunnelMbps float64, at time.Time) (*model.PolicyDecision, error) {
	return e.ObserveQuality(model.QualityResult{
		NetworkID: "mobile-home", VPSID: "sj", CandidateIP: ip,
		Success: true, HandshakeMS: 20, TTFBMS: 40, ThroughputMbps: tunnelMbps, ObservedAt: at,
	})
}

// A fast measurement alone must not reach the subscription: nothing has proven
// the candidate can carry a request yet.
func TestPromotionIsHeldUntilAProbeConfirms(t *testing.T) {
	now := time.Now().UTC()
	e := verifyEngine(t, &now)
	for i := 0; i < 2; i++ {
		decision, err := e.Observe(measure("104.21.74.239", 9, true, now))
		if err != nil {
			t.Fatal(err)
		}
		if decision != nil {
			t.Fatalf("published without a real-path probe: %+v", decision)
		}
	}
	state, err := e.Status("mobile-home", "sj")
	if err != nil {
		t.Fatal(err)
	}
	if state.ActiveIP != "" {
		t.Fatalf("active ip set without confirmation: %q", state.ActiveIP)
	}
	if state.VerifyPending == nil || state.VerifyPending.IP != "104.21.74.239" {
		t.Fatalf("expected a held decision, got %+v", state.VerifyPending)
	}
	if state.VerifyPending.Action != "promote" {
		t.Fatalf("wrong held action: %q", state.VerifyPending.Action)
	}
}

// The confirmation probe is the release: a success publishes exactly what was
// waiting, and clears the record.
func TestConfirmedProbeReleasesTheHeldPromotion(t *testing.T) {
	now := time.Now().UTC()
	e := verifyEngine(t, &now)
	for i := 0; i < 2; i++ {
		if _, err := e.Observe(measure("104.21.74.239", 9, true, now)); err != nil {
			t.Fatal(err)
		}
	}
	now = now.Add(time.Second)
	decision, err := confirm(e, "104.21.74.239", 40, now)
	if err != nil {
		t.Fatal(err)
	}
	if decision == nil || decision.Action != "promote" || decision.SelectedIP != "104.21.74.239" {
		t.Fatalf("expected release on confirmation, got %+v", decision)
	}
	state, _ := e.Status("mobile-home", "sj")
	if state.ActiveIP != "104.21.74.239" {
		t.Fatalf("active ip not published: %q", state.ActiveIP)
	}
	if state.VerifyPending != nil {
		t.Fatalf("held decision not cleared: %+v", state.VerifyPending)
	}
}

// A failed probe is an answer, not a retry hint: the candidate is dropped and
// nothing is published.
func TestFailedProbeDropsTheHeldPromotion(t *testing.T) {
	now := time.Now().UTC()
	e := verifyEngine(t, &now)
	for i := 0; i < 2; i++ {
		if _, err := e.Observe(measure("104.21.74.239", 9, true, now)); err != nil {
			t.Fatal(err)
		}
	}
	now = now.Add(time.Second)
	failed, err := e.ObserveQuality(model.QualityResult{
		NetworkID: "mobile-home", VPSID: "sj", CandidateIP: "104.21.74.239",
		Success: false, Stage: "upload", Error: "tunnel refused", ObservedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if failed != nil {
		t.Fatalf("published a candidate the probe rejected: %+v", failed)
	}
	state, _ := e.Status("mobile-home", "sj")
	if state.ActiveIP != "" {
		t.Fatalf("active ip published anyway: %q", state.ActiveIP)
	}
	if state.VerifyPending != nil {
		t.Fatalf("held decision survived a failed probe: %+v", state.VerifyPending)
	}
	// A later measurement must not reuse the failed candidate either.
	now = now.Add(2 * time.Second)
	if d, _ := e.Observe(measure("104.21.74.239", 9, true, now)); d != nil {
		t.Fatalf("promoted a candidate whose probe failed: %+v", d)
	}
}

// Evidence has a shelf life: a confirmation from an hour ago cannot publish a
// route now, or the check would only ever run once.
func TestStaleConfirmationIsNotReused(t *testing.T) {
	now := time.Now().UTC()
	e := verifyEngine(t, &now)
	for i := 0; i < 2; i++ {
		if _, err := e.Observe(measure("104.21.74.239", 9, true, now)); err != nil {
			t.Fatal(err)
		}
	}
	if d, err := confirm(e, "104.21.74.239", 40, now); err != nil || d == nil {
		t.Fatalf("first confirmation should release: %+v %v", d, err)
	}

	const challenger = "172.66.196.31"
	if d, err := confirm(e, challenger, 40, now); err != nil || d != nil {
		t.Fatalf("probe without scan evidence: %+v %v", d, err)
	}
	// The challenger gains enough scan evidence after its own proof expires.
	now = now.Add(16 * time.Minute)
	for i := 0; i < 2; i++ {
		if _, err := e.Observe(measure(challenger, 20, true, now)); err != nil {
			t.Fatal(err)
		}
	}
	state, _ := e.Status("mobile-home", "sj")
	if state.VerifyPending == nil || state.VerifyPending.IP != "172.66.196.31" {
		t.Fatalf("expected the challenger to wait for its own probe, got %+v", state.VerifyPending)
	}
	if state.ActiveIP != "104.21.74.239" {
		t.Fatalf("route changed without confirmation: %q", state.ActiveIP)
	}
}

func TestVoluntaryPromotionRequiresComparableThroughput(t *testing.T) {
	now := time.Now().UTC()
	e := verifyEngine(t, &now)
	e.CompareTunnelThroughput = true
	const active, challenger = "104.21.74.239", "172.66.196.31"
	for i := 0; i < 2; i++ {
		if _, err := e.Observe(measure(active, 80, true, now)); err != nil {
			t.Fatal(err)
		}
	}
	if d, err := confirm(e, active, 35, now); err != nil || d == nil {
		t.Fatalf("initial confirmation: %+v %v", d, err)
	}
	now = now.Add(2 * time.Minute)
	for i := 0; i < 2; i++ {
		if d, err := e.Observe(measure(challenger, 100, true, now)); err != nil || d != nil {
			t.Fatalf("challenger reported without tunnel evidence: %+v %v", d, err)
		}
	}
	state, err := e.Status("mobile-home", "sj")
	if err != nil {
		t.Fatal(err)
	}
	if targets := e.ThroughputCandidatesFrom(state, 30*time.Minute); len(targets) != 1 || targets[0] != challenger {
		t.Fatalf("scheduled %v instead of the competitive challenger", targets)
	}
	for _, speed := range []float64{0, 5} {
		now = now.Add(time.Second)
		if d, err := confirm(e, challenger, speed, now); err != nil || d != nil {
			t.Fatalf("challenger with %.0f Mbps should not replace active: %+v %v", speed, d, err)
		}
	}
	// Even with a configured floor, age alone does not make the active route a
	// fault case. Refresh it before deciding which route is faster.
	e.Config.MinRealSpeedMbps = 10
	now = now.Add(time.Duration(e.Config.RealTTLSeconds+1) * time.Second)
	if d, err := confirm(e, challenger, 70, now); err != nil || d != nil {
		t.Fatalf("switched before the active speed was refreshed: %+v %v", d, err)
	}
	if d, err := confirm(e, active, 35, now); err != nil || d == nil || d.SelectedIP != challenger {
		t.Fatalf("the faster verified candidate should take over: %+v %v", d, err)
	}
}

func TestAutomaticRollbackRequiresAProbe(t *testing.T) {
	now := time.Now().UTC()
	e := verifyEngine(t, &now)
	e.CompareTunnelThroughput = true
	for i := 0; i < 2; i++ {
		if _, err := e.Observe(measure("104.21.74.239", 9, true, now)); err != nil {
			t.Fatal(err)
		}
	}
	if d, err := confirm(e, "104.21.74.239", 40, now); err != nil || d == nil {
		t.Fatal("expected initial release")
	}
	now = now.Add(30 * time.Second)
	// The fallback has enough scan samples and still needs a tunnel probe.
	for i := 0; i < 2; i++ {
		if _, err := e.Observe(measure("172.66.196.31", 8, true, now)); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 2; i++ {
		now = now.Add(time.Second)
		if d, err := e.ObserveQuality(failedProbe("104.21.74.239", now)); err != nil || d != nil {
			t.Fatalf("unverified fallback was published: %+v %v", d, err)
		}
	}
	state, _ := e.Status("mobile-home", "sj")
	if state.ActiveIP != "104.21.74.239" || state.VerifyPending == nil || state.VerifyPending.Action != "rollback" {
		t.Fatalf("unverified fallback should wait: %+v", state)
	}
	d, err := confirm(e, "172.66.196.31", 0, now)
	if err != nil || d == nil || d.Action != "rollback" || d.SelectedIP != "172.66.196.31" {
		t.Fatalf("verified fallback should take over: %+v %v", d, err)
	}
}

func TestInFlightVerificationRespectsPause(t *testing.T) {
	now := time.Now().UTC()
	e := verifyEngine(t, &now)
	const active, challenger = "104.21.74.239", "172.66.196.31"
	for i := 0; i < 2; i++ {
		if _, err := e.Observe(measure(active, 9, true, now)); err != nil {
			t.Fatal(err)
		}
	}
	if d, err := confirm(e, active, 40, now); err != nil || d == nil {
		t.Fatalf("initial confirmation: %+v %v", d, err)
	}
	now = now.Add(2 * time.Minute)
	for i := 0; i < 2; i++ {
		if _, err := e.Observe(measure(challenger, 30, true, now)); err != nil {
			t.Fatal(err)
		}
	}
	state, err := e.Status("mobile-home", "sj")
	if err != nil || state.VerifyPending == nil || state.VerifyPending.IP != challenger {
		t.Fatalf("challenger should be waiting: %+v %v", state, err)
	}
	if err := e.Pause("mobile-home", "sj"); err != nil {
		t.Fatal(err)
	}
	if d, err := confirm(e, challenger, 40, now); err != nil || d != nil {
		t.Fatalf("late confirmation changed the route: %+v %v", d, err)
	}
	state, err = e.Status("mobile-home", "sj")
	if err != nil || state.Mode != model.ModePaused || state.ActiveIP != active || state.VerifyPending != nil {
		t.Fatalf("paused subscription changed: %+v %v", state, err)
	}
}

func TestMinimumThroughputAcquiresItsFirstSample(t *testing.T) {
	now := time.Now().UTC()
	e := verifyEngine(t, &now)
	e.Config.MinRealSpeedMbps = 10
	const ip = "104.21.74.239"
	for i := 0; i < 2; i++ {
		if d, err := e.Observe(measure(ip, 25, true, now)); err != nil || d != nil {
			t.Fatalf("published before measurement: %+v %v", d, err)
		}
	}
	state, err := e.Status("mobile-home", "sj")
	if err != nil || state.VerifyPending == nil || state.VerifyPending.IP != ip {
		t.Fatalf("candidate without a speed measurement was never queued: %+v %v", state, err)
	}
	for _, speed := range []float64{0, 9} {
		now = now.Add(time.Second)
		if d, err := confirm(e, ip, speed, now); err != nil || d != nil {
			t.Fatalf("published below the speed floor: %+v %v", d, err)
		}
	}
	now = now.Add(time.Second)
	if d, err := confirm(e, ip, 12, now); err != nil || d == nil || d.SelectedIP != ip {
		t.Fatalf("fresh throughput should publish without another scan: %+v %v", d, err)
	}
}

// With the gate off the engine behaves exactly as before, which is what a
// deployment without a canary needs.
func TestGateOffPublishesWithoutAProbe(t *testing.T) {
	now := time.Now().UTC()
	e := testEngine(t, &now)
	for i := 0; i < 2; i++ {
		if _, err := e.Observe(measure("104.21.74.239", 9, true, now)); err != nil {
			t.Fatal(err)
		}
	}
	state, _ := e.Status("mobile-home", "sj")
	if state.ActiveIP != "104.21.74.239" || state.VerifyPending != nil {
		t.Fatalf("gate off should promote directly: active=%q pending=%+v", state.ActiveIP, state.VerifyPending)
	}
}
