package policy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"cdnmesh/internal/model"
	"cdnmesh/internal/storage"
)

// The mode is one typed field. These tests cover the four values, the guard that
// reads them, and the pair an older release wrote.
func TestModeIsOneTypedValue(t *testing.T) {
	if model.Mode("").Frozen() {
		t.Fatal("an empty mode must read as automatic")
	}
	if model.ModeAuto.Frozen() {
		t.Fatal("auto is not frozen")
	}
	for _, mode := range []model.Mode{model.ModePaused, model.ModePinned, model.ModeManualRollback} {
		if !mode.Frozen() {
			t.Fatalf("%s must freeze automatic decisions", mode)
		}
	}
	if model.ParseMode("nonsense") != model.ModePinned {
		t.Fatal("an unknown mode must freeze rather than resume automation")
	}
}

// Each operator command lands in its own mode, and resume is the only way out.
func TestOperatorCommandsSetTheirMode(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	e := newQualityEngine(t, &now)
	for i := 0; i < 2; i++ {
		if _, err := e.Observe(qualityMeasure("104.21.74.239", 20, true, now)); err != nil {
			t.Fatal(err)
		}
		if _, err := e.Observe(qualityMeasure("172.66.196.31", 20, true, now)); err != nil {
			t.Fatal(err)
		}
	}

	steps := []struct {
		name string
		set  func() error
		want model.Mode
	}{
		{"pause", func() error { return e.Pause("mobile-home", "sj") }, model.ModePaused},
		{"resume from pause", func() error { return e.Resume("mobile-home", "sj") }, model.ModeAuto},
		{"pin", func() error {
			_, err := e.Pin("mobile-home", "sj", "104.21.74.239")
			return err
		}, model.ModePinned},
		{"resume from pin", func() error { return e.Resume("mobile-home", "sj") }, model.ModeAuto},
		{"manual rollback", func() error {
			return e.PrepareRollback("mobile-home", "sj", 1, "104.21.74.239")
		}, model.ModeManualRollback},
		{"resume from rollback", func() error { return e.Resume("mobile-home", "sj") }, model.ModeAuto},
	}
	for _, step := range steps {
		if err := step.set(); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		state, err := e.Status("mobile-home", "sj")
		if err != nil {
			t.Fatal(err)
		}
		if state.Mode != step.want {
			t.Fatalf("%s: mode %q, want %q", step.name, state.Mode, step.want)
		}
		if frozen := state.Mode.Frozen(); frozen != (step.want != model.ModeAuto) {
			t.Fatalf("%s: Frozen() disagrees with the mode", step.name)
		}
	}
}

// A state file from the release that stored a bool and a reason must land in the
// same mode, and an unrecognised reason must not resume automation.
func TestModeIsReadFromTheLegacyPair(t *testing.T) {
	cases := []struct {
		name   string
		legacy string
		want   model.Mode
	}{
		{"none", `{}`, model.ModeAuto},
		{"unfrozen with a stale reason", `{"manual_override":false,"override_reason":"pinned"}`, model.ModeAuto},
		{"paused", `{"manual_override":true,"override_reason":"paused"}`, model.ModePaused},
		{"pinned", `{"manual_override":true,"override_reason":"pinned"}`, model.ModePinned},
		{"manual rollback", `{"manual_override":true,"override_reason":"manual_rollback"}`, model.ModeManualRollback},
		{"half written", `{"manual_override":true}`, model.ModePinned},
		{"unknown reason", `{"manual_override":true,"override_reason":"hand edit"}`, model.ModePinned},
	}
	for _, c := range cases {
		store, err := storage.New(filepath.Join(t.TempDir(), "data"), 0)
		if err != nil {
			t.Fatal(err)
		}
		now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
		engine := New(store, DefaultConfig(), func() time.Time { return now })

		body := `{"network_id":"mobile-home","vps_id":"sj","active_ip":"104.21.74.239","decision_version":2,"candidates":{}}`
		var doc map[string]any
		if err := json.Unmarshal([]byte(body), &doc); err != nil {
			t.Fatal(err)
		}
		var extra map[string]any
		if err := json.Unmarshal([]byte(c.legacy), &extra); err != nil {
			t.Fatal(err)
		}
		for k, v := range extra {
			doc[k] = v
		}
		merged, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		path := store.StatePath("mobile-home", "sj")
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, merged, 0o600); err != nil {
			t.Fatal(err)
		}
		state, err := engine.Status("mobile-home", "sj")
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if state.Mode != c.want {
			t.Fatalf("%s: mode %q, want %q", c.name, state.Mode, c.want)
		}
	}
}

// Writing the state must store one field, never the old pair.
func TestSavedStateCarriesOnlyTheMode(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	e := newQualityEngine(t, &now)
	for i := 0; i < 2; i++ {
		if _, err := e.Observe(qualityMeasure("104.21.74.239", 20, true, now)); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.Pause("mobile-home", "sj"); err != nil {
		t.Fatal(err)
	}
	path := e.Store.StatePath("mobile-home", "sj")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if doc["mode"] != "paused" {
		t.Fatalf("saved mode is %v", doc["mode"])
	}
	if _, ok := doc["manual_override"]; ok {
		t.Fatal("the saved state still carries the old bool")
	}
	if _, ok := doc["override_reason"]; ok {
		t.Fatal("the saved state still carries the old reason")
	}
}
