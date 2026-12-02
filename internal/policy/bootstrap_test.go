package policy

import (
	"testing"
	"time"
)

// A deployment that has never published should not wait for a second scan cycle
// when the tunnel probe already confirms the candidate.
func TestFirstActivationPublishesFromOneSampleAfterProbe(t *testing.T) {
	now := time.Now().UTC()
	e := verifyEngine(t, &now)
	const ip = "104.21.74.239"
	if d, err := e.Observe(measure(ip, 9, true, now)); err != nil || d != nil {
		t.Fatalf("single sample must stay pending until probed: %+v %v", d, err)
	}
	state, _ := e.Status("mobile-home", "sj")
	if state.VerifyPending == nil || state.VerifyPending.IP != ip {
		t.Fatalf("expected the candidate to be queued for a probe: %+v", state.VerifyPending)
	}
	now = now.Add(time.Second)
	d, err := confirm(e, ip, 40, now)
	if err != nil || d == nil || d.SelectedIP != ip {
		t.Fatalf("confirmed first sample should publish: %+v %v", d, err)
	}
	state, _ = e.Status("mobile-home", "sj")
	if state.ActiveIP != ip || firstActivation(state) {
		t.Fatalf("unexpected state after first publish: %+v", state)
	}
}

// Without tunnel confirmation the normal two-sample rule still applies, because
// a single measurement is exactly the fluke the threshold exists for.
func TestFirstActivationStillNeedsTwoSamplesWithoutProbeGate(t *testing.T) {
	now := time.Now().UTC()
	e := testEngine(t, &now)
	const ip = "104.21.74.239"
	if d, _ := e.Observe(measure(ip, 9, true, now)); d != nil {
		t.Fatalf("promoted from one unconfirmed sample: %+v", d)
	}
	if d, _ := e.Observe(measure(ip, 9, true, now)); d == nil || d.SelectedIP != ip {
		t.Fatal("second sample should promote when no probe gate is configured")
	}
}

// Once a route exists, the bootstrap exception is gone: a challenger needs the
// configured number of samples again.
func TestBootstrapExceptionDoesNotApplyAfterPublication(t *testing.T) {
	now := time.Now().UTC()
	e := verifyEngine(t, &now)
	const active, challenger = "104.21.74.239", "172.66.196.31"
	if _, err := e.Observe(measure(active, 9, true, now)); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Second)
	if d, err := confirm(e, active, 40, now); err != nil || d == nil {
		t.Fatalf("initial publish: %+v %v", d, err)
	}
	now = now.Add(2 * time.Minute)
	if d, _ := e.Observe(measure(challenger, 40, true, now)); d != nil {
		t.Fatalf("challenger promoted from one sample after publication: %+v", d)
	}
}
