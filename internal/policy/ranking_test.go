package policy

import (
	"testing"
	"time"

	"cdnmesh/internal/model"
)

// A stale peak inside the sample window must not outrank the newest measurement.
// On a real deployment one candidate showed a 135 Mbps median while its latest
// sample was 9.7 Mbps, and the ranking kept it above the route that was serving.
func TestRankingIsCappedByTheNewestSample(t *testing.T) {
	now := time.Date(2026, time.December, 2, 12, 0, 0, 0, time.UTC)
	engine := New(nil, DefaultConfig(), func() time.Time { return now })

	candidate := func(speeds ...float64) *model.CandidateState {
		c := &model.CandidateState{IP: "104.16.18.28"}
		for _, speed := range speeds {
			// Same instant, so the age decay is exactly 1 and the assertion is
			// about the window rule rather than about elapsed time.
			at := now
			c.Samples = append(c.Samples, model.Sample{ObservedAt: at, SpeedMbps: speed, Validated: true})
			c.LastSeen = &at
		}
		return c
	}

	for _, test := range []struct {
		name   string
		speeds []float64
		want   float64
	}{
		// The newest sample is the fastest: the median still governs, so one
		// lucky measurement cannot promote the candidate on its own.
		{"newest is best", []float64{10, 10, 90}, 10},
		// The newest sample collapsed: the score follows it down instead of the
		// stale peak the median would report.
		{"newest collapsed", []float64{135, 134, 9.68}, 9.68},
		// No cap needed when the newest sample is the median.
		{"steady", []float64{40, 42, 41}, 41},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := engine.effectiveScore(candidate(test.speeds...), now); got != test.want {
				t.Fatalf("effective score %v, want %v", got, test.want)
			}
		})
	}
}

// State written before the sample window existed must keep working: the legacy
// last-measurement fields are still the only evidence available.
func TestRankingFallsBackToTheStoredScoreWithoutSamples(t *testing.T) {
	now := time.Date(2026, time.December, 2, 12, 0, 0, 0, time.UTC)
	engine := New(nil, DefaultConfig(), func() time.Time { return now })
	c := &model.CandidateState{IP: "104.21.74.239", Score: 42, LastSeen: &now}
	if got := engine.effectiveScore(c, now); got != 42 {
		t.Fatalf("effective score %v, want the stored 42", got)
	}
}
