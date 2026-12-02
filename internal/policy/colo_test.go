package policy

import (
	"testing"
	"time"

	"cdnmesh/internal/model"
	"cdnmesh/internal/storage"
)

func coloEngine(t *testing.T, now *time.Time, allowed ...string) *Engine {
	t.Helper()
	store, err := storage.New(t.TempDir(), 0)
	if err != nil {
		t.Fatal(err)
	}
	cfg := DefaultConfig()
	cfg.PromoteAfter = 2
	cfg.AllowedColos = allowed
	return New(store, cfg, func() time.Time { return *now })
}

func withColo(m model.Measurement, colo string) model.Measurement {
	m.Colo = colo
	return m
}

// The same address measured through a nearer edge can carry twenty times more
// than through a distant one, so the edge location has to be able to veto a
// candidate the throughput numbers would happily promote.
func TestColoAllowListVetoesADistantEdge(t *testing.T) {
	now := time.Now().UTC()
	e := coloEngine(t, &now, "HKG")

	for i := 0; i < 3; i++ {
		if d, err := e.Observe(withColo(measure("104.24.208.9", 50, true, now), "LAX")); err != nil {
			t.Fatal(err)
		} else if d != nil {
			t.Fatalf("promoted a candidate from a disallowed edge: %+v", d)
		}
	}
	state, _ := e.Status("mobile-home", "sj")
	if state.ActiveIP != "" {
		t.Fatalf("active ip set from a disallowed edge: %q", state.ActiveIP)
	}
	if eligible, _ := e.Eligibility("mobile-home", "sj"); eligible != 0 {
		t.Fatalf("disallowed candidate reported eligible: %d", eligible)
	}

	for i := 0; i < 2; i++ {
		if _, err := e.Observe(withColo(measure("104.21.74.239", 5, true, now), "hkg")); err != nil {
			t.Fatal(err)
		}
	}
	state, _ = e.Status("mobile-home", "sj")
	if state.ActiveIP != "104.21.74.239" {
		t.Fatalf("allowed edge was not promoted: %q", state.ActiveIP)
	}
}

// A candidate whose location nobody reported must not pass a location gate:
// "unknown" is not "allowed".
func TestColoAllowListRejectsUnknownLocation(t *testing.T) {
	now := time.Now().UTC()
	e := coloEngine(t, &now, "HKG")
	for i := 0; i < 3; i++ {
		if d, err := e.Observe(withColo(measure("104.21.74.239", 50, true, now), "")); err != nil {
			t.Fatal(err)
		} else if d != nil {
			t.Fatalf("promoted a candidate with no reported edge: %+v", d)
		}
	}
}

func TestColoAllowListIsOptionalAndValidated(t *testing.T) {
	now := time.Now().UTC()
	e := coloEngine(t, &now)
	for i := 0; i < 2; i++ {
		if _, err := e.Observe(withColo(measure("104.24.208.9", 50, true, now), "LAX")); err != nil {
			t.Fatal(err)
		}
	}
	state, _ := e.Status("mobile-home", "sj")
	if state.ActiveIP != "104.24.208.9" {
		t.Fatalf("an empty allow list must not restrict candidates: %q", state.ActiveIP)
	}

	cfg := DefaultConfig()
	cfg.AllowedColos = []string{"HKG", "hkg"}
	if err := cfg.Validate(); err == nil {
		t.Fatal("duplicate allow-list entries must be rejected")
	}
	cfg.AllowedColos = []string{"TOO-LONG-CODE"}
	if err := cfg.Validate(); err == nil {
		t.Fatal("malformed allow-list entry must be rejected")
	}
}
