package routeragent

import (
	mrand "math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The pool exists because a peak-hour scan used to erase its own evidence: the
// four candidates that fell below the speed floor never reached the result file,
// so the next scan seeded from a one-line file. A slow candidate still reports
// where its edge sits, and that is what must survive.
func TestSlowCandidateStillTeachesThePool(t *testing.T) {
	now := time.Date(2026, time.December, 2, 21, 0, 0, 0, time.UTC)
	pool := loadBlockPool("")
	updateBlockPool(pool, []Candidate{
		{IP: "104.21.74.239", Colo: "HKG", LatencyMS: 43.5, SpeedMbps: 76.2},
		{IP: "104.16.18.28", Colo: "LAX", LatencyMS: 186.0, SpeedMbps: 1.2},
	}, 5, 120, now)

	if len(pool.IPs) != 2 || len(pool.Blocks) != 2 {
		t.Fatalf("kept %d addresses and %d blocks, want 2 and 2", len(pool.IPs), len(pool.Blocks))
	}
	// The 43 ms block is the one worth spending download budget on.
	preferred := preferredBlocks(pool, 120, 4, now)
	if len(preferred) != 1 || preferred[0] != "104.21.74.0/24" {
		t.Fatalf("preferred blocks %v, want only the 104.21.74.0/24 block", preferred)
	}
	// The far block is remembered too, so it is not sampled again by accident.
	for _, block := range pool.Blocks {
		if block.Block == "104.16.18.0/24" && (block.Nearby != 0 || block.BestRTTMS != 186) {
			t.Fatalf("far block recorded incorrectly: %+v", block)
		}
	}
}

// The first version of the pool keyed distance by /24 and was wrong within one
// scan: 104.21.74.0/24 gave a 44 ms Hong Kong address and then a 201 ms Seattle
// one. Distance belongs to the address; a block only remembers the best it has
// ever offered, and that is what keeps it eligible.
func TestPoolKeepsBlockReputationWhenAnAddressIsFar(t *testing.T) {
	now := time.Date(2026, time.December, 2, 21, 0, 0, 0, time.UTC)
	pool := loadBlockPool("")
	updateBlockPool(pool, []Candidate{{IP: "104.21.74.239", Colo: "HKG", LatencyMS: 44, SpeedMbps: 76}}, 5, 120, now)
	updateBlockPool(pool, []Candidate{{IP: "104.21.74.240", Colo: "SEA", LatencyMS: 201, SpeedMbps: 0.3}}, 5, 120, now.Add(time.Hour))

	if len(pool.IPs) != 2 || len(pool.Blocks) != 1 {
		t.Fatalf("addresses=%d blocks=%d, want 2 and 1", len(pool.IPs), len(pool.Blocks))
	}
	block := pool.Blocks[0]
	if block.BestRTTMS != 44 || block.Nearby != 1 || block.Samples != 2 {
		t.Fatalf("block %+v, want best 44 ms, one nearby address, two samples", block)
	}
	if preferred := preferredBlocks(pool, 120, 4, now.Add(time.Hour)); len(preferred) != 1 {
		t.Fatalf("block lost its reputation: %v", preferred)
	}
	// Only the address that actually cleared the floor is worth re-measuring as
	// a host; the far draw from the same block is not.
	seeds := knownGoodIPs(pool, 5, 4, now.Add(time.Hour))
	if len(seeds) != 1 || seeds[0] != "104.21.74.239" {
		t.Fatalf("seeds %v, want only 104.21.74.239", seeds)
	}
}

func TestPoolPrunesStaleKnowledge(t *testing.T) {
	now := time.Date(2026, time.December, 2, 21, 0, 0, 0, time.UTC)
	pool := loadBlockPool("")
	updateBlockPool(pool, []Candidate{{IP: "104.16.18.28", Colo: "LAX", LatencyMS: 186, SpeedMbps: 2}}, 5, 120, now.Add(-30*24*time.Hour))
	updateBlockPool(pool, []Candidate{{IP: "104.21.74.239", Colo: "HKG", LatencyMS: 43, SpeedMbps: 76}}, 5, 120, now)
	if len(pool.Blocks) != 1 || pool.Blocks[0].Block != "104.21.74.0/24" {
		t.Fatalf("stale block survived: %+v", pool.Blocks)
	}
	if len(pool.IPs) != 1 || pool.IPs[0].IP != "104.21.74.239" {
		t.Fatalf("stale address survived: %+v", pool.IPs)
	}
}

func TestPoolFileRoundTripAndDamage(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "pool.json")
	now := time.Now().UTC()
	pool := loadBlockPool(path)
	updateBlockPool(pool, []Candidate{{IP: "104.21.74.239", Colo: "HKG", LatencyMS: 43.5, SpeedMbps: 76}}, 5, 120, now)
	if err := saveBlockPool(path, pool); err != nil {
		t.Fatal(err)
	}
	reloaded := loadBlockPool(path)
	if len(reloaded.Blocks) != 1 || len(reloaded.IPs) != 1 {
		t.Fatalf("reloaded %d blocks and %d addresses, want 1 and 1", len(reloaded.Blocks), len(reloaded.IPs))
	}
	// A truncated file must not stop a scan; it just means no knowledge yet.
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if damaged := loadBlockPool(path); len(damaged.Blocks) != 0 || len(damaged.IPs) != 0 {
		t.Fatalf("damaged pool kept %d blocks and %d addresses", len(damaged.Blocks), len(damaged.IPs))
	}
}

func TestDefaultPoolPathSitsBesideTheResultFile(t *testing.T) {
	if got := defaultPoolPath("/etc/cdn-mesh-result.csv"); got != "/etc/cdn-mesh-pool.json" {
		t.Fatalf("default pool path %q", got)
	}
	if got := defaultPoolPath(""); got != "" {
		t.Fatalf("empty result file gave %q", got)
	}
}

// Preferred blocks must reach the sample list inside the configured space, and
// they must not consume the whole budget: exploration is what discovers a better
// block that no scan has seen yet.
func TestSamplingUsesPreferredBlocksAndKeepsExploration(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "ip.txt")
	target := filepath.Join(root, "bounded.txt")
	if err := os.WriteFile(source, []byte("104.16.0.0/13\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	preferred := []string{"104.16.18.0/24", "104.20.7.0/24", "192.0.2.0/24"} // last one is outside the space
	rnd := mrand.New(mrand.NewSource(7))
	if err := writeBoundedCIDRs(source, target, 12, []string{"104.16.99.99"}, preferred, rnd); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(target)
	lines := strings.Fields(string(data))
	if len(lines) != 12 {
		t.Fatalf("got %d entries, want 12: %v", len(lines), lines)
	}
	found := map[string]bool{}
	for _, line := range lines {
		found[line] = true
	}
	for _, want := range []string{"104.16.99.99/32", "104.16.18.0/24", "104.20.7.0/24"} {
		if !found[want] {
			t.Fatalf("sample missing %s: %v", want, lines)
		}
	}
	if found["192.0.2.0/24"] {
		t.Fatal("sampled a block outside the configured Cloudflare space")
	}
}
