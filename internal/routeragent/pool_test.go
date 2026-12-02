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
	}, 5, now)

	if len(pool.Blocks) != 2 {
		t.Fatalf("kept %d blocks, want 2", len(pool.Blocks))
	}
	// The 45 ms block is the one worth spending download budget on.
	preferred := preferredBlocks(pool, 120, 4, now)
	if len(preferred) != 1 || preferred[0] != "104.21.74.0/24" {
		t.Fatalf("preferred blocks %v, want only the 104.21.74.0/24 block", preferred)
	}
	// The slow block is not preferred, but it is remembered, so it is not sampled
	// again by accident.
	if pool.Blocks[1].Block != "104.16.18.0/24" || pool.Blocks[1].Fast != 0 {
		t.Fatalf("slow block not recorded correctly: %+v", pool.Blocks[1])
	}
}

// A block that was good yesterday must not be promoted by one bad evening, and a
// block that has never cleared the floor must not become a seed.
func TestPoolKeepsBestSpeedAndSeedsOnlyFastAddresses(t *testing.T) {
	now := time.Date(2026, time.December, 2, 21, 0, 0, 0, time.UTC)
	pool := loadBlockPool("")
	updateBlockPool(pool, []Candidate{{IP: "104.21.74.239", Colo: "HKG", LatencyMS: 44, SpeedMbps: 76}}, 5, now)
	updateBlockPool(pool, []Candidate{{IP: "104.21.74.240", Colo: "HKG", LatencyMS: 46, SpeedMbps: 0.3}}, 5, now.Add(time.Hour))

	if len(pool.Blocks) != 1 {
		t.Fatalf("same block recorded twice: %+v", pool.Blocks)
	}
	entry := pool.Blocks[0]
	if entry.SpeedMbps != 76 || entry.Fast != 1 || entry.RTTMS != 46 {
		t.Fatalf("block %+v, want best speed kept, fast count 1, latest RTT 46", entry)
	}
	seeds := knownGoodIPs(pool, 5, 3, now.Add(time.Hour))
	if len(seeds) != 1 || seeds[0] != "104.21.74.240" {
		t.Fatalf("seeds %v, want the newest address in the fast block", seeds)
	}
}

func TestPoolPrunesStaleBlocks(t *testing.T) {
	now := time.Date(2026, time.December, 2, 21, 0, 0, 0, time.UTC)
	pool := loadBlockPool("")
	updateBlockPool(pool, []Candidate{{IP: "104.16.18.28", Colo: "LAX", LatencyMS: 186, SpeedMbps: 2}}, 5, now.Add(-30*24*time.Hour))
	updateBlockPool(pool, []Candidate{{IP: "104.21.74.239", Colo: "HKG", LatencyMS: 43, SpeedMbps: 76}}, 5, now)
	if len(pool.Blocks) != 1 || pool.Blocks[0].Block != "104.21.74.0/24" {
		t.Fatalf("stale block survived: %+v", pool.Blocks)
	}
}

func TestPoolFileRoundTripAndDamage(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "pool.json")
	now := time.Now().UTC()
	pool := loadBlockPool(path)
	updateBlockPool(pool, []Candidate{{IP: "104.21.74.239", Colo: "HKG", LatencyMS: 43.5, SpeedMbps: 76}}, 5, now)
	if err := saveBlockPool(path, pool); err != nil {
		t.Fatal(err)
	}
	if reloaded := loadBlockPool(path); len(reloaded.Blocks) != 1 {
		t.Fatalf("reloaded %d blocks, want 1", len(reloaded.Blocks))
	}
	// A truncated file must not stop a scan; it just means no knowledge yet.
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if damaged := loadBlockPool(path); len(damaged.Blocks) != 0 {
		t.Fatalf("damaged pool kept %d blocks", len(damaged.Blocks))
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
	preferred := []string{"104.16.18.0/24", "104.20.7.0/24", "10.0.0.0/24"} // last one is outside the space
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
	if found["10.0.0.0/24"] {
		t.Fatal("sampled a block outside the configured Cloudflare space")
	}
}
