package policy

import (
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	"cdnmesh/internal/model"
	"cdnmesh/internal/storage"
)

// benchObserve measures one measurement round-trip at a realistic candidate
// count. Every Observe loads the whole state file, mutates it and writes it
// back, so this is the per-measurement cost that grows with the window size.
func benchObserve(b *testing.B, candidates int) {
	store, err := storage.New(b.TempDir(), 0)
	if err != nil {
		b.Fatal(err)
	}
	cfg := DefaultConfig()
	// The ceiling the config allows, not the default cap.
	cfg.MaxCandidates = 512
	engine := New(store, cfg, nil)
	now := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	engine.Now = func() time.Time { return now }

	ips := make([]string, candidates)
	for i := range ips {
		ips[i] = fmt.Sprintf("104.%d.%d.1", 16+(i/250), i%250)
	}
	// Warm every candidate to a full sample window, which is the steady state.
	for round := 0; round < engine.Config.SampleWindow+2; round++ {
		for _, ip := range ips {
			now = now.Add(time.Millisecond)
			if _, err := engine.Observe(model.Measurement{
				NetworkID: "mobile-home", VPSID: "sj", CandidateIP: ip,
				SpeedMbps: 20, LatencyMS: 60, ObservedAt: now, Validated: true,
			}); err != nil {
				b.Fatal(err)
			}
			if _, err := engine.ObserveQuality(model.QualityResult{
				NetworkID: "mobile-home", VPSID: "sj", CandidateIP: ip,
				Success: true, HandshakeMS: 30, TTFBMS: 40, ObservedAt: now,
			}); err != nil {
				b.Fatal(err)
			}
		}
	}

	info, err := os.Stat(store.StatePath("mobile-home", "sj"))
	if err != nil {
		b.Fatal(err)
	}
	var state model.PolicyState
	if err := store.LoadState("mobile-home", "sj", &state); err != nil {
		b.Fatal(err)
	}
	raw, _ := json.MarshalIndent(state, "", "  ")

	b.Run(fmt.Sprintf("candidates=%d", candidates), func(b *testing.B) {
		b.ReportMetric(float64(info.Size()), "state_bytes")
		b.ReportMetric(float64(len(raw)), "json_bytes")
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			now = now.Add(time.Millisecond)
			if _, err := engine.Observe(model.Measurement{
				NetworkID: "mobile-home", VPSID: "sj", CandidateIP: ips[i%len(ips)],
				SpeedMbps: 20, LatencyMS: 60, ObservedAt: now, Validated: true,
			}); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkObserve4(b *testing.B)   { benchObserve(b, 4) }
func BenchmarkObserve128(b *testing.B) { benchObserve(b, 128) }
func BenchmarkObserve256(b *testing.B) { benchObserve(b, 256) }
func BenchmarkObserve32(b *testing.B)  { benchObserve(b, 32) }
