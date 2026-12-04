package policy

import (
	"testing"
	"time"

	"cdnmesh/internal/model"
)

// pathReport is what the router uploads after walking the tunnel itself: a real
// request made from the network that uses the route.
func pathReport(ip string, ok bool, at time.Time) model.QualityResult {
	stage := "complete"
	if !ok {
		stage = "path"
	}
	return model.QualityResult{
		NetworkID: "mobile-home", VPSID: "sj", CandidateIP: ip, Success: ok,
		HandshakeMS: 40, TTFBMS: 60, Bytes: 7300, Stage: stage, ObservedAt: at,
	}
}

// The canary measures the edge from the VPS. An edge that stops working for the
// uplink it was selected for is invisible to it, and the report that does see it
// comes from the router. With the confirm-before-publish gate on, that report
// used to be dropped entirely, so nothing could ever demote a route the client
// network had lost.
func TestClientPathFailureRollsBackTheActiveRoute(t *testing.T) {
	now := time.Date(2026, 12, 4, 2, 0, 0, 0, time.UTC)
	e := verifyEngine(t, &now)
	active, spare := "104.21.74.239", "172.67.67.138"

	for _, ip := range []string{active, spare} {
		for i := 0; i < 2; i++ {
			if _, err := e.Observe(measure(ip, 70, true, now)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := confirm(e, active, 0, now); err != nil {
		t.Fatal(err)
	}
	state, err := e.Status("mobile-home", "sj")
	if err != nil {
		t.Fatal(err)
	}
	if state.ActiveIP != active {
		t.Fatalf("expected %s to be published, got %q", active, state.ActiveIP)
	}

	// A failure for a candidate that is not carrying traffic changes nothing.
	if decision, _ := e.ObservePath(pathReport(spare, false, now)); decision != nil {
		t.Fatalf("a path failure on an idle candidate produced a decision: %+v", decision)
	}

	var last *model.PolicyDecision
	for round := 0; round < 2; round++ {
		now = now.Add(2 * time.Hour)
		// The canary keeps probing, so the spare is verifiable when it is needed.
		if _, err := confirm(e, spare, 0, now); err != nil {
			t.Fatal(err)
		}
		last, err = e.ObservePath(pathReport(active, false, now))
		if err != nil {
			t.Fatal(err)
		}
	}
	if last == nil || last.Action != "rollback" || last.SelectedIP != spare {
		t.Fatalf("two path failures did not release the route: %+v", last)
	}
}

// The reverse must never happen: a network that can reach an edge must not be
// able to publish it, because reaching an edge is not the same as the tunnel
// behind it working.
func TestClientPathSuccessNeverPromotes(t *testing.T) {
	now := time.Date(2026, 12, 4, 2, 0, 0, 0, time.UTC)
	e := verifyEngine(t, &now)
	slow, fast := "104.21.74.239", "172.67.67.138"

	for i := 0; i < 2; i++ {
		if _, err := e.Observe(measure(slow, 20, true, now)); err != nil {
			t.Fatal(err)
		}
		if _, err := e.Observe(measure(fast, 90, true, now)); err != nil {
			t.Fatal(err)
		}
	}
	for round := 0; round < 4; round++ {
		now = now.Add(20 * time.Minute)
		decision, err := e.ObservePath(pathReport(fast, true, now))
		if err != nil {
			t.Fatal(err)
		}
		if decision != nil {
			t.Fatalf("a client path report promoted a route: %+v", decision)
		}
	}
	state, err := e.Status("mobile-home", "sj")
	if err != nil {
		t.Fatal(err)
	}
	if state.ActiveIP != "" {
		t.Fatalf("nothing may be published without a tunnel probe, got %q", state.ActiveIP)
	}
}

// A route released because the network could not reach it must stay out of the
// subscription while that failure is current. The canary sees only the VPS side,
// so without this the rollback is undone as soon as the edge is fast again from
// there — and the client is handed back the edge it just lost.
func TestClientPathFailureKeepsTheRouteOut(t *testing.T) {
	now := time.Date(2026, 12, 4, 2, 0, 0, 0, time.UTC)
	e := verifyEngine(t, &now)
	failed, current := "104.21.74.239", "172.67.67.138"

	for _, ip := range []string{failed, current} {
		for i := 0; i < 2; i++ {
			if _, err := e.Observe(measure(ip, 70, true, now)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := confirm(e, failed, 0, now); err != nil {
		t.Fatal(err)
	}
	for round := 0; round < 2; round++ {
		now = now.Add(2 * time.Hour)
		if _, err := confirm(e, current, 0, now); err != nil {
			t.Fatal(err)
		}
		if _, err := e.ObservePath(pathReport(failed, false, now)); err != nil {
			t.Fatal(err)
		}
	}
	if state, _ := e.Status("mobile-home", "sj"); state.ActiveIP != current {
		t.Fatalf("expected the path failure to release the route, got %q", state.ActiveIP)
	}

	// The edge is fast again from the VPS, which is all the canary can see.
	now = now.Add(10 * time.Minute)
	if _, err := confirm(e, failed, 0, now); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := e.Observe(measure(failed, 300, true, now)); err != nil {
			t.Fatal(err)
		}
	}
	if state, _ := e.Status("mobile-home", "sj"); state.ActiveIP != current {
		t.Fatalf("an edge the client just failed was published again: %q", state.ActiveIP)
	}

	// Once the failure ages out, a real lead does win the route back.
	now = now.Add(3 * time.Hour)
	if _, err := confirm(e, failed, 0, now); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := e.Observe(measure(failed, 300, true, now)); err != nil {
			t.Fatal(err)
		}
	}
	if state, _ := e.Status("mobile-home", "sj"); state.ActiveIP != failed {
		t.Fatalf("an aged-out failure should not block a real lead, still %q", state.ActiveIP)
	}
}
