package observer

import (
	"path/filepath"
	"testing"
	"time"

	"cdnmesh/internal/model"
	"cdnmesh/internal/policy"
	"cdnmesh/internal/storage"
)

// A frozen route that is failing must not look like a healthy operator choice.
func TestSnapshotReportsABlockedRoute(t *testing.T) {
	root := t.TempDir()
	store, err := storage.New(filepath.Join(root, "data"), 0)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	engine := policy.New(store, policy.DefaultConfig(), func() time.Time { return now })
	observer := &Observer{Store: store, Policy: engine, Version: "test", StaleAfter: 26 * time.Hour}

	feed := func(ip string, speed float64) {
		for i := 0; i < 2; i++ {
			if _, err := engine.Observe(model.Measurement{
				NetworkID: "mobile-home", VPSID: "sj", CandidateIP: ip,
				SpeedMbps: speed, LatencyMS: 40, ObservedAt: now, Validated: true,
			}); err != nil {
				t.Fatal(err)
			}
		}
	}
	feed("104.21.74.239", 20)
	feed("172.66.196.31", 20)
	if _, err := engine.Pin("mobile-home", "sj", "104.21.74.239"); err != nil {
		t.Fatal(err)
	}

	// Break the pinned candidate and confirm nothing is flagged yet.
	snapshot, err := observer.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if entry := firstEntry(t, snapshot); entry["waiting_candidate"] == true {
		t.Fatal("a healthy pinned route must not be reported as blocked")
	}

	for i := 0; i < 2; i++ {
		dead := model.Measurement{
			NetworkID: "mobile-home", VPSID: "sj", CandidateIP: "104.21.74.239",
			SpeedMbps: 0.1, LatencyMS: 40, Loss: 0.9, ObservedAt: now, Validated: false,
		}
		if _, err := engine.Observe(dead); err != nil {
			t.Fatal(err)
		}
	}

	snapshot, err = observer.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	entry := firstEntry(t, snapshot)
	if entry["mode"] != "pinned" {
		t.Fatalf("the route should still be frozen on the pinned candidate: %+v", entry)
	}
	if entry["waiting_candidate"] != true {
		t.Fatalf("a failing frozen route with a healthy alternative must be flagged: %+v", entry)
	}
}

func firstEntry(t *testing.T, snapshot map[string]any) map[string]any {
	t.Helper()
	entries, ok := snapshot["networks"].([]map[string]any)
	if ok && len(entries) > 0 {
		return entries[0]
	}
	raw, ok := snapshot["networks"].([]any)
	if !ok || len(raw) == 0 {
		t.Fatalf("snapshot has no entries: %+v", snapshot["networks"])
	}
	entry, ok := raw[0].(map[string]any)
	if !ok {
		t.Fatal("entry is not a map")
	}
	return entry
}
