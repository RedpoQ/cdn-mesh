package controller

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"cdnmesh/internal/canary"
	"cdnmesh/internal/nodespec"
)

// One stream measures its congestion window, not the path, so a quality probe
// opens several and reports their sum. The budget is split so the traffic per
// probe does not grow with the connection count.
func TestMeasureQualitySumsParallelSessions(t *testing.T) {
	cfg := testConfig(t, t.TempDir())
	cfg.Canary.QualityConns = 3
	app, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var budgets []int64
	app.measure = func(_ context.Context, _ nodespec.NodeSpec, _ string, _ canary.Target, _ time.Duration, budget int64) canary.Result {
		mu.Lock()
		budgets = append(budgets, budget)
		mu.Unlock()
		// Make the worst timing distinguishable so the aggregate can be checked.
		return canary.Result{Success: true, Stage: "complete", Bytes: budget, ThroughputMbps: 10, HandshakeMS: float64(budget / 1024), TTFBMS: 5}
	}

	const total = int64(3 * 1024 * 1024)
	result := app.measureQuality(context.Background(), nodespec.NodeSpec{}, "104.21.74.239", canary.Target{}, time.Second, total)
	if !result.Success {
		t.Fatalf("aggregate reported failure: %+v", result)
	}
	if len(budgets) != 3 {
		t.Fatalf("opened %d sessions, want 3", len(budgets))
	}
	var sum int64
	for _, budget := range budgets {
		sum += budget
		if budget != total/3 {
			t.Fatalf("session budget %d, want %d", budget, total/3)
		}
	}
	if sum != total {
		t.Fatalf("sessions share %d bytes, want %d", sum, total)
	}
	if result.ThroughputMbps != 30 {
		t.Fatalf("aggregate throughput %v, want the sum 30", result.ThroughputMbps)
	}
	if result.Bytes != total {
		t.Fatalf("aggregate bytes %d, want %d", result.Bytes, total)
	}
	// The slowest session is the one a client feels.
	if want := float64((total / 3) / 1024); result.HandshakeMS != want {
		t.Fatalf("aggregate handshake %v, want the worst %v", result.HandshakeMS, want)
	}
}

// One broken session is a broken path: summing the survivors would hide the
// failure a single-stream probe used to catch.
func TestMeasureQualityReportsAFailedSession(t *testing.T) {
	cfg := testConfig(t, t.TempDir())
	cfg.Canary.QualityConns = 2
	app, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int64
	app.measure = func(context.Context, nodespec.NodeSpec, string, canary.Target, time.Duration, int64) canary.Result {
		if calls.Add(1) == 1 {
			return canary.Result{Stage: "upload", Error: "tunnel refused"}
		}
		return canary.Result{Success: true, ThroughputMbps: 99}
	}
	result := app.measureQuality(context.Background(), nodespec.NodeSpec{}, "104.21.74.239", canary.Target{}, time.Second, 2*1024*1024)
	if result.Success {
		t.Fatalf("aggregate hid a failed session: %+v", result)
	}
	if result.Error == "" {
		t.Fatal("failed aggregate must carry the session error")
	}
}

// The liveness path keeps its single cheap session.
func TestMeasureQualitySingleSessionWhenBudgetIsZero(t *testing.T) {
	cfg := testConfig(t, t.TempDir())
	cfg.Canary.QualityConns = 4
	app, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	app.measure = func(context.Context, nodespec.NodeSpec, string, canary.Target, time.Duration, int64) canary.Result {
		calls++
		return canary.Result{Success: true}
	}
	if result := app.measureQuality(context.Background(), nodespec.NodeSpec{}, "104.21.74.239", canary.Target{}, time.Second, 0); !result.Success {
		t.Fatal("liveness probe failed")
	}
	if calls != 1 {
		t.Fatalf("liveness opened %d sessions, want 1", calls)
	}
}
