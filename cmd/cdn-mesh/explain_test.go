package main

import (
	"strings"
	"testing"
	"time"
)

// explain must print the number the engine compared, not a nearby one. A
// candidate whose window is still high while its newest sample collapsed has to
// read as capped, otherwise the output contradicts the decision it explains.
func TestExplainLineLeadsWithTheComparedScore(t *testing.T) {
	now := time.Date(2026, time.December, 2, 12, 30, 0, 0, time.UTC)
	capped := map[string]any{
		"ip": "104.16.18.28", "status": "validated",
		"standing_mbps": 6.53, "window_mbps": 135.36, "speed_mbps": 9.68,
		"loss": 0.0, "latency_ms": 186.0, "colo": "LAX",
		"last_seen": now.Add(-30 * time.Minute).Format(time.RFC3339Nano),
	}
	line := explainLine(capped, now)
	for _, want := range []string{"standing=   6.53", "client=  9.68", "window 135.36 capped", "seen=30m", "LAX"} {
		if !strings.Contains(line, want) {
			t.Fatalf("line %q missing %q", line, want)
		}
	}

	healthy := map[string]any{
		"ip": "104.21.74.239", "status": "active",
		"standing_mbps": 74.92, "window_mbps": 76.24, "speed_mbps": 75.20,
		"real_speed_mbps": 313.49, "loss": 0.0, "latency_ms": 43.5, "colo": "HKG",
		"last_seen": now.Add(-2 * time.Hour).Format(time.RFC3339Nano),
	}
	line = explainLine(healthy, now)
	if strings.Contains(line, "capped") {
		t.Fatalf("healthy candidate reported as capped: %q", line)
	}
	for _, want := range []string{"standing=  74.92", "real=313.49", "seen=2h", "HKG"} {
		if !strings.Contains(line, want) {
			t.Fatalf("line %q missing %q", line, want)
		}
	}
}

func TestHumanAge(t *testing.T) {
	for _, test := range []struct {
		age  time.Duration
		want string
	}{
		{30 * time.Second, "now"},
		{12 * time.Minute, "12m"},
		{5 * time.Hour, "5h"},
		{3 * 24 * time.Hour, "3d"},
	} {
		if got := humanAge(test.age); got != test.want {
			t.Fatalf("humanAge(%v) = %q, want %q", test.age, got, test.want)
		}
	}
}
