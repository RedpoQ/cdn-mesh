package policy

import (
	"testing"
	"time"

	"cdnmesh/internal/model"
)

// The full mode and event grid, as one table.
//
// Every cell states what the engine does when an event arrives in a given mode.
// Before the mode became one typed value this knowledge lived in two scattered
// guards, so adding an event meant remembering to add a third.
//
// Rules the grid encodes:
//   - a frozen route never produces an automatic decision, and stays frozen
//   - the three operator commands each set their own mode from any mode
//   - resume is the only way back to auto
//   - republish publishes what is being served without taking control
const (
	activeIP     = "104.21.74.239"
	challengerIP = "172.66.196.31"
)

// gridEvent applies one event and reports what changed.
type gridEvent struct {
	name  string
	apply func(e *Engine) int // returns decisions produced
}

func gridEvents() []gridEvent {
	return []gridEvent{
		{"measurement", func(e *Engine) int {
			n := 0
			// A challenger far better than the incumbent: in auto this promotes.
			for i := 0; i < 2; i++ {
				if d, err := e.Observe(qualityMeasure(challengerIP, 100, true, e.Now())); err == nil && d != nil {
					n++
				}
			}
			return n
		}},
		{"quality failure", func(e *Engine) int {
			n := 0
			for i := 0; i < 2; i++ {
				d, err := e.ObserveQuality(model.QualityResult{
					NetworkID: "mobile-home", VPSID: "sj", CandidateIP: activeIP,
					Success: false, ObservedAt: e.Now(), Stage: "tls",
				})
				if err == nil && d != nil {
					n++
				}
			}
			return n
		}},
		{"pin", func(e *Engine) int {
			if d, err := e.Pin("mobile-home", "sj", challengerIP); err == nil && d != nil {
				return 1
			}
			return 0
		}},
		{"pause", func(e *Engine) int {
			_ = e.Pause("mobile-home", "sj")
			return 0
		}},
		{"resume", func(e *Engine) int {
			_ = e.Resume("mobile-home", "sj")
			return 0
		}},
		{"rollback", func(e *Engine) int {
			_ = e.PrepareRollback("mobile-home", "sj", 1, activeIP)
			return 0
		}},
		{"republish", func(e *Engine) int {
			if d, err := e.Republish("mobile-home", "sj"); err == nil && d != nil {
				return 1
			}
			return 0
		}},
	}
}

// engineInMode seeds two healthy candidates, promotes one, then drives the engine
// into the requested mode with the public command so the setup cannot drift from
// the real transitions.
func engineInMode(t *testing.T, mode model.Mode) *Engine {
	t.Helper()
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	e := newQualityEngine(t, &now)
	e.Config.CooldownSeconds = 0

	for _, ip := range []string{activeIP, challengerIP} {
		for i := 0; i < 2; i++ {
			if _, err := e.Observe(qualityMeasure(ip, 20, true, now)); err != nil {
				t.Fatal(err)
			}
		}
	}
	state, err := e.Status("mobile-home", "sj")
	if err != nil {
		t.Fatal(err)
	}
	if state.ActiveIP != activeIP {
		t.Fatalf("setup promoted %q instead of %q", state.ActiveIP, activeIP)
	}
	// Start each cell from a clean obligation so the assertions below measure the
	// event, not the setup.
	if err := e.MarkPendingDone("mobile-home", "sj"); err != nil {
		t.Fatal(err)
	}

	switch mode {
	case model.ModeAuto:
	case model.ModePaused:
		if err := e.Pause("mobile-home", "sj"); err != nil {
			t.Fatal(err)
		}
	case model.ModePinned:
		if _, err := e.Pin("mobile-home", "sj", activeIP); err != nil {
			t.Fatal(err)
		}
		if err := e.MarkPendingDone("mobile-home", "sj"); err != nil {
			t.Fatal(err)
		}
	case model.ModeManualRollback:
		if err := e.PrepareRollback("mobile-home", "sj", 1, activeIP); err != nil {
			t.Fatal(err)
		}
		if err := e.MarkPendingDone("mobile-home", "sj"); err != nil {
			t.Fatal(err)
		}
	default:
		t.Fatalf("unknown mode %q", mode)
	}
	if state, _ := e.Status("mobile-home", "sj"); state.Mode != mode {
		t.Fatalf("setup landed in mode %q, want %q", state.Mode, mode)
	}
	return e
}

func TestModeEventGrid(t *testing.T) {
	type cell struct {
		mode          model.Mode
		event         string
		wantMode      model.Mode
		wantDecisions int
		wantPending   bool
	}
	cases := []cell{
		// auto: the engine decides.
		{model.ModeAuto, "measurement", model.ModeAuto, 1, true},
		{model.ModeAuto, "quality failure", model.ModeAuto, 1, true},
		{model.ModeAuto, "pin", model.ModePinned, 1, true},
		{model.ModeAuto, "pause", model.ModePaused, 0, false},
		{model.ModeAuto, "resume", model.ModeAuto, 0, false},
		{model.ModeAuto, "rollback", model.ModeManualRollback, 0, true},
		{model.ModeAuto, "republish", model.ModeAuto, 1, true},

		// paused: nothing automatic, the operator commands still work.
		{model.ModePaused, "measurement", model.ModePaused, 0, false},
		{model.ModePaused, "quality failure", model.ModePaused, 0, false},
		{model.ModePaused, "pin", model.ModePinned, 1, true},
		{model.ModePaused, "pause", model.ModePaused, 0, false},
		{model.ModePaused, "resume", model.ModeAuto, 0, false},
		{model.ModePaused, "rollback", model.ModeManualRollback, 0, true},
		{model.ModePaused, "republish", model.ModePaused, 1, true},

		// pinned.
		{model.ModePinned, "measurement", model.ModePinned, 0, false},
		{model.ModePinned, "quality failure", model.ModePinned, 0, false},
		{model.ModePinned, "pin", model.ModePinned, 1, true},
		{model.ModePinned, "pause", model.ModePaused, 0, false},
		{model.ModePinned, "resume", model.ModeAuto, 0, false},
		{model.ModePinned, "rollback", model.ModeManualRollback, 0, true},
		{model.ModePinned, "republish", model.ModePinned, 1, true},

		// manual rollback.
		{model.ModeManualRollback, "measurement", model.ModeManualRollback, 0, false},
		{model.ModeManualRollback, "quality failure", model.ModeManualRollback, 0, false},
		{model.ModeManualRollback, "pin", model.ModePinned, 1, true},
		{model.ModeManualRollback, "pause", model.ModePaused, 0, false},
		{model.ModeManualRollback, "resume", model.ModeAuto, 0, false},
		{model.ModeManualRollback, "rollback", model.ModeManualRollback, 0, true},
		{model.ModeManualRollback, "republish", model.ModeManualRollback, 1, true},
	}

	events := map[string]func(*Engine) int{}
	for _, event := range gridEvents() {
		events[event.name] = event.apply
	}

	for _, c := range cases {
		c := c
		t.Run(string(c.mode)+"/"+c.event, func(t *testing.T) {
			apply, ok := events[c.event]
			if !ok {
				t.Fatalf("no such event %q", c.event)
			}
			e := engineInMode(t, c.mode)
			decisions := apply(e)
			state, err := e.Status("mobile-home", "sj")
			if err != nil {
				t.Fatal(err)
			}
			if state.Mode != c.wantMode {
				t.Fatalf("mode %q, want %q", state.Mode, c.wantMode)
			}
			if decisions != c.wantDecisions {
				t.Fatalf("%d decisions, want %d", decisions, c.wantDecisions)
			}
			if got := state.Pending != nil; got != c.wantPending {
				t.Fatalf("pending %v, want %v", got, c.wantPending)
			}
			// The invariant that holds in every cell: automatic decisions happen
			// only in auto.
			if c.mode != model.ModeAuto && c.event != "pin" && c.event != "rollback" && c.event != "republish" && decisions != 0 {
				t.Fatalf("%s produced %d decisions while frozen", c.event, decisions)
			}
		})
	}
}

// A publication that failed leaves an obligation. Handing control back must not
// throw it away: the state would then claim one candidate while the served
// subscription still lists another, with nothing queued to reconcile them.
func TestResumeKeepsAnUnfinishedPublication(t *testing.T) {
	e := engineInMode(t, model.ModePinned)
	state, err := e.Status("mobile-home", "sj")
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a publication that failed: the obligation is queued, the files are
	// not written.
	now := e.Now()
	state.Pending = &model.PendingAction{
		Type: "publish",
		Decision: &model.PolicyDecision{
			NetworkID: "mobile-home", VPSID: "sj", Action: "pin",
			SelectedIP: activeIP, Version: state.DecisionVersion, CreatedAt: now,
		},
	}
	if err := e.save(state); err != nil {
		t.Fatal(err)
	}

	if err := e.Resume("mobile-home", "sj"); err != nil {
		t.Fatal(err)
	}
	after, err := e.Status("mobile-home", "sj")
	if err != nil {
		t.Fatal(err)
	}
	if after.Mode != model.ModeAuto {
		t.Fatalf("resume should hand control back, mode is %q", after.Mode)
	}
	if after.Pending == nil {
		t.Fatal("resume discarded an unfinished publication, so nothing will reconcile the subscription")
	}
}
