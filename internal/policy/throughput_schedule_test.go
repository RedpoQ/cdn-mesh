package policy

import (
	"slices"
	"testing"
	"time"

	"cdnmesh/internal/model"
)

func TestThroughputScheduleRespectsFreshnessAndCompetition(t *testing.T) {
	now := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	cfg := DefaultConfig()
	e := New(nil, cfg, func() time.Time { return now })
	const active, contender, weak = "104.21.74.239", "172.66.196.31", "104.18.0.18"
	candidate := func(ip string, speed float64) *model.CandidateState {
		return &model.CandidateState{IP: ip, LastSeen: &now, LastSpeedMbps: speed, Score: speed, Validated: true}
	}
	state := &model.PolicyState{ActiveIP: active, Mode: model.ModeAuto, Candidates: map[string]*model.CandidateState{
		active: candidate(active, 30), contender: candidate(contender, 45), weak: candidate(weak, 12),
	}}
	state.Candidates[active].RealSpeedMbps = 25
	state.Candidates[active].LastRealAt = &now
	interval := 30 * time.Minute
	check := func(want ...string) {
		t.Helper()
		if got := e.ThroughputCandidatesFrom(state, interval); !slices.Equal(got, want) {
			t.Fatalf("scheduled %v, want %v", got, want)
		}
	}
	check(contender)
	state.Candidates[contender].LastRealAt = &now
	state.Candidates[contender].RealSpeedMbps = 40
	check()
	almostExpired := now.Add(-time.Duration(cfg.RealTTLSeconds)*time.Second + interval/2)
	state.Candidates[active].LastRealAt = &almostExpired
	state.Candidates[contender].LastRealAt = nil
	check(active, contender)
	state.Candidates[contender].LastProbeAt = &now
	state.Candidates[contender].RealFailures = 1
	check(active)
	state.Mode = model.ModePaused
	check()
}
