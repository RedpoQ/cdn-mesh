package routeragent

import (
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// The scan used to forget everything every night. CFST reports every candidate
// it downloaded, but only the ones that cleared min_speed reached the result
// file, so a peak-hour scan threw away the evidence it had just collected: four
// candidates measured below the floor disappeared, the next scan seeded from a
// one-line result file, and the pool of known-good edges shrank until one route
// was all that remained.
//
// This file keeps what the scan actually saw, per /24: which edge location the
// block lands on, how far away it is, and how it has performed. Addresses that
// are slow right now still tell us where their block sits, and that is the
// cheapest signal available for spending the next download budget on blocks
// worth downloading.

const (
	poolVersion   = 1
	poolMaxBlocks = 256
	// Retention is generous because a block's edge location outlives a bad
	// evening; the short window is only for preferring blocks during a scan.
	poolRetention    = 14 * 24 * time.Hour
	poolPreferWindow = 7 * 24 * time.Hour
)

// blockStat is what one /24 block looked like the last time it was measured.
type blockStat struct {
	Block     string    `json:"block"`
	IP        string    `json:"ip,omitempty"`
	Colo      string    `json:"colo,omitempty"`
	RTTMS     float64   `json:"rtt_ms,omitempty"`
	SpeedMbps float64   `json:"speed_mbps,omitempty"`
	Samples   int       `json:"samples"`
	Fast      int       `json:"fast"`
	LastSeen  time.Time `json:"last_seen"`
}

type blockPool struct {
	Version int         `json:"version"`
	Blocks  []blockStat `json:"blocks"`
}

func blockOf(ip string) (string, bool) {
	addr, err := netip.ParseAddr(strings.TrimSpace(ip))
	if err != nil || !addr.Is4() {
		return "", false
	}
	return netip.PrefixFrom(addr, 24).Masked().String(), true
}

// loadBlockPool never fails. A missing or damaged file means "no knowledge yet",
// which is exactly the behaviour of every earlier version.
func loadBlockPool(path string) *blockPool {
	pool := &blockPool{Version: poolVersion}
	if path == "" {
		return pool
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return pool
	}
	if err := json.Unmarshal(data, pool); err != nil {
		return &blockPool{Version: poolVersion}
	}
	cleaned := pool.Blocks[:0]
	for _, entry := range pool.Blocks {
		if block, ok := blockOf(entry.IP); ok {
			entry.Block = block
			cleaned = append(cleaned, entry)
			continue
		}
		if _, err := netip.ParsePrefix(entry.Block); err == nil {
			cleaned = append(cleaned, entry)
		}
	}
	pool.Blocks = cleaned
	pool.Version = poolVersion
	return pool
}

func saveBlockPool(path string, pool *blockPool) error {
	if path == "" {
		return nil
	}
	data, err := json.MarshalIndent(pool, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// updateBlockPool records every candidate CFST downloaded, including the ones
// below the speed floor. Speed is best-seen so a single slow evening cannot erase
// a block that has been good; RTT and colo follow the latest measurement because
// those describe the route as it is now.
func updateBlockPool(pool *blockPool, candidates []Candidate, minSpeed float64, now time.Time) {
	index := make(map[string]int, len(pool.Blocks))
	for i, entry := range pool.Blocks {
		index[entry.Block] = i
	}
	for _, candidate := range candidates {
		block, ok := blockOf(candidate.IP)
		if !ok {
			continue
		}
		position, exists := index[block]
		if !exists {
			pool.Blocks = append(pool.Blocks, blockStat{Block: block})
			position = len(pool.Blocks) - 1
			index[block] = position
		}
		entry := &pool.Blocks[position]
		entry.IP = candidate.IP
		if candidate.Colo != "" {
			entry.Colo = candidate.Colo
		}
		if candidate.LatencyMS > 0 {
			entry.RTTMS = candidate.LatencyMS
		}
		if candidate.SpeedMbps > entry.SpeedMbps {
			entry.SpeedMbps = candidate.SpeedMbps
		}
		entry.Samples++
		if minSpeed > 0 && candidate.SpeedMbps >= minSpeed {
			entry.Fast++
		}
		entry.LastSeen = now
	}
	pruneBlockPool(pool, now)
}

func pruneBlockPool(pool *blockPool, now time.Time) {
	kept := pool.Blocks[:0]
	for _, entry := range pool.Blocks {
		if !entry.LastSeen.IsZero() && now.Sub(entry.LastSeen) > poolRetention {
			continue
		}
		kept = append(kept, entry)
	}
	sort.SliceStable(kept, func(i, j int) bool {
		left, right := kept[i], kept[j]
		if (left.Fast > 0) != (right.Fast > 0) {
			return left.Fast > 0
		}
		if left.RTTMS != right.RTTMS && left.RTTMS > 0 && right.RTTMS > 0 {
			return left.RTTMS < right.RTTMS
		}
		return left.SpeedMbps > right.SpeedMbps
	})
	if len(kept) > poolMaxBlocks {
		kept = kept[:poolMaxBlocks]
	}
	pool.Blocks = kept
}

// preferredBlocks are blocks that recently landed on a nearby edge. The download
// budget is small, so spending most of it on blocks whose distance is already
// known to be ~43 ms instead of ~185 ms is the whole point.
func preferredBlocks(pool *blockPool, fastRTT float64, limit int, now time.Time) []string {
	if limit <= 0 || fastRTT <= 0 {
		return nil
	}
	type scored struct {
		block string
		rtt   float64
		fast  int
	}
	var list []scored
	for _, entry := range pool.Blocks {
		if entry.RTTMS <= 0 || entry.RTTMS > fastRTT {
			continue
		}
		if entry.LastSeen.IsZero() || now.Sub(entry.LastSeen) > poolPreferWindow {
			continue
		}
		list = append(list, scored{block: entry.Block, rtt: entry.RTTMS, fast: entry.Fast})
	}
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].fast != list[j].fast {
			return list[i].fast > list[j].fast
		}
		if list[i].rtt != list[j].rtt {
			return list[i].rtt < list[j].rtt
		}
		return list[i].block < list[j].block
	})
	if len(list) > limit {
		list = list[:limit]
	}
	blocks := make([]string, 0, len(list))
	for _, item := range list {
		blocks = append(blocks, item.block)
	}
	return blocks
}

// knownGoodIPs are addresses that cleared the speed floor recently. They are fed
// back into the next scan as exact hosts, so the edge that is actually serving
// is re-measured on every pass instead of being rediscovered by luck.
func knownGoodIPs(pool *blockPool, minSpeed float64, limit int, now time.Time) []string {
	if limit <= 0 {
		return nil
	}
	type scored struct {
		ip     string
		speed  float64
		recent time.Duration
	}
	var list []scored
	for _, entry := range pool.Blocks {
		if entry.IP == "" || entry.Fast == 0 || entry.SpeedMbps < minSpeed {
			continue
		}
		if entry.LastSeen.IsZero() || now.Sub(entry.LastSeen) > poolPreferWindow {
			continue
		}
		list = append(list, scored{ip: entry.IP, speed: entry.SpeedMbps, recent: now.Sub(entry.LastSeen)})
	}
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].speed != list[j].speed {
			return list[i].speed > list[j].speed
		}
		return list[i].recent < list[j].recent
	})
	if len(list) > limit {
		list = list[:limit]
	}
	ips := make([]string, 0, len(list))
	for _, item := range list {
		ips = append(ips, item.ip)
	}
	return ips
}

// seedIPsFromCSV re-reads the previous result file as exact hosts to measure
// again. It is only the beginning of the seed list now: the pool adds addresses
// that cleared the floor on a night the result file no longer remembers.
func seedIPsFromCSV(path string, limit int) []string {
	if path == "" || limit <= 0 {
		return nil
	}
	candidates, err := ParseCSV(path, limit)
	if err != nil {
		return nil
	}
	ips := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		ips = append(ips, candidate.IP)
	}
	return ips
}

func uniqueStrings(values []string) []string {
	seen := make(map[string]bool, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}

// defaultPoolPath sits next to the result file, so an operator who has already
// configured result_file gets their history without extra configuration.
func defaultPoolPath(resultFile string) string {
	if resultFile == "" {
		return ""
	}
	dir := filepath.Dir(resultFile)
	if dir == "." {
		return "cdn-mesh-pool.json"
	}
	return filepath.Join(dir, "cdn-mesh-pool.json")
}
