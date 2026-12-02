package policy

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"cdnmesh/internal/storage"
)

// state-v0.json is the shape every release up to and including the one running in
// production wrote: no sample window, no probe window, no validation timestamp,
// and a field called successes instead of observations.
//
// Upgrading must not take a working deployment out of service. The first version
// that added the window made every candidate ineligible until the router uploaded
// twice, which is a day of no promotions and no rollback.
func TestStateFromThePreviousReleaseStaysUsable(t *testing.T) {
	root := t.TempDir()
	store, err := storage.New(filepath.Join(root, "data"), 0)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join("testdata", "state-v0.json"))
	if err != nil {
		t.Fatal(err)
	}
	path := store.StatePath("mobile-home", "sj")
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 11, 30, 7, 30, 0, 0, time.UTC)
	engine := New(store, DefaultConfig(), func() time.Time { return now })
	state, err := engine.Status("mobile-home", "sj")
	if err != nil {
		t.Fatal(err)
	}
	if state.ActiveIP != "104.21.74.239" {
		t.Fatalf("the old active IP was lost: %q", state.ActiveIP)
	}

	healthy := state.Candidates["104.21.74.239"]
	if healthy == nil || len(healthy.Samples) != 0 {
		t.Fatal("the fixture is supposed to have no sample window")
	}
	if !engine.eligible(healthy, now) {
		t.Fatal("an upgraded candidate with no window must still be eligible")
	}

	// The rejected candidate has to stay rejected: the fallback must not turn a
	// bad last measurement into a good one.
	bad := state.Candidates["104.21.93.201"]
	if bad == nil {
		t.Fatal("fixture is missing the rejected candidate")
	}
	if engine.eligible(bad, now) {
		t.Fatal("a legacy candidate below the loss floor must stay ineligible")
	}

	// Writing the state back must keep the authoritative fields and fill the
	// window, so the next decision works on fresh data.
	if _, err := engine.Observe(qualityMeasure("104.21.74.239", 31.92, true, now)); err != nil {
		t.Fatal(err)
	}
	after, err := engine.Status("mobile-home", "sj")
	if err != nil {
		t.Fatal(err)
	}
	if after.ActiveIP != "104.21.74.239" || after.DecisionVersion != 2 {
		t.Fatalf("an observation changed the active route: %+v", after)
	}
	if got := after.Candidates["104.21.74.239"]; len(got.Samples) != 1 {
		t.Fatalf("the window did not start filling: %d samples", len(got.Samples))
	}
	// Reload proves the new state is readable by the code that wrote it.
	reloaded, err := engine.Status("mobile-home", "sj")
	if err != nil {
		t.Fatal(err)
	}
	if len(reloaded.Candidates["104.21.74.239"].Samples) != 1 {
		t.Fatal("the sample window did not survive a save and load")
	}
}
