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
// Two levels of evidence are kept, because the first version of this file
// learned the hard way that they are not the same thing:
//
//   - per address: which edge location it lands on and how fast it was. The same
//     /24 holds addresses in Hong Kong and in Seattle, so an address is the only
//     unit that can be re-measured with confidence.
//   - per /24 block: the best distance ever seen. A block that once contained a
//     nearby address is worth spending a sample on again, even if the address
//     drawn from it last time was far away.
const (
	poolVersion   = 2
	poolMaxBlocks = 256
	poolMaxIPs    = 64
	// Retention is generous because an edge location outlives a bad evening; the
	// short window is only for preferring evidence during a scan.
	poolRetention    = 14 * 24 * time.Hour
	poolPreferWindow = 7 * 24 * time.Hour
)

// blockStat is what one /24 block has taught us. BestRTTMS is the closest edge
// ever seen inside it, which is the signal that survives one far-away address.
type blockStat struct {
	Block     string    `json:"block"`
	BestRTTMS float64   `json:"best_rtt_ms,omitempty"`
	Nearby    int       `json:"nearby"`
	Samples   int       `json:"samples"`
	LastSeen  time.Time `json:"last_seen"`
}

// ipStat is one address we measured, and the only thing worth re-testing exactly.
type ipStat struct {
	IP        string    `json:"ip"`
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
	IPs     []ipStat    `json:"ips"`
}

func blockOf(ip string) (string, bool) {
	addr, err := netip.ParseAddr(strings.TrimSpace(ip))
	if err != nil || !addr.Is4() {
		return "", false
	}
	return netip.PrefixFrom(addr, 24).Masked().String(), true
}

func normaliseIP(ip string) (string, bool) {
	addr, err := netip.ParseAddr(strings.TrimSpace(ip))
	if err != nil || !addr.Is4() {
		return "", false
	}
	return addr.String(), true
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
	blocks := pool.Blocks[:0]
	for _, entry := range pool.Blocks {
		if _, err := netip.ParsePrefix(entry.Block); err == nil {
			blocks = append(blocks, entry)
		}
	}
	pool.Blocks = blocks
	ips := pool.IPs[:0]
	for _, entry := range pool.IPs {
		if ip, ok := normaliseIP(entry.IP); ok {
			entry.IP = ip
			ips = append(ips, entry)
		}
	}
	pool.IPs = ips
	// A file written by the /24-only version has no addresses in it; the block
	// evidence is still usable, so nothing is thrown away.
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
// below the speed floor. Speed and distance are best-seen per address so one bad
// evening cannot erase an edge that has been good; the block keeps the best
// distance it ever offered.
func updateBlockPool(pool *blockPool, candidates []Candidate, minSpeed float64, fastRTT float64, now time.Time) {
	blockIndex := make(map[string]int, len(pool.Blocks))
	for i, entry := range pool.Blocks {
		blockIndex[entry.Block] = i
	}
	ipIndex := make(map[string]int, len(pool.IPs))
	for i, entry := range pool.IPs {
		ipIndex[entry.IP] = i
	}
	for _, candidate := range candidates {
		ip, ok := normaliseIP(candidate.IP)
		if !ok {
			continue
		}
		block, _ := blockOf(ip)

		if fastRTT > 0 && candidate.LatencyMS > 0 {
			position, exists := blockIndex[block]
			if !exists {
				pool.Blocks = append(pool.Blocks, blockStat{Block: block})
				position = len(pool.Blocks) - 1
				blockIndex[block] = position
			}
			entry := &pool.Blocks[position]
			entry.Samples++
			if entry.BestRTTMS == 0 || candidate.LatencyMS < entry.BestRTTMS {
				entry.BestRTTMS = candidate.LatencyMS
			}
			if candidate.LatencyMS <= fastRTT {
				entry.Nearby++
			}
			entry.LastSeen = now
		}

		position, exists := ipIndex[ip]
		if !exists {
			pool.IPs = append(pool.IPs, ipStat{IP: ip})
			position = len(pool.IPs) - 1
			ipIndex[ip] = position
		}
		entry := &pool.IPs[position]
		if candidate.Colo != "" {
			entry.Colo = candidate.Colo
		}
		if candidate.LatencyMS > 0 && (entry.RTTMS == 0 || candidate.LatencyMS < entry.RTTMS) {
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
	blocks := pool.Blocks[:0]
	for _, entry := range pool.Blocks {
		if !entry.LastSeen.IsZero() && now.Sub(entry.LastSeen) > poolRetention {
			continue
		}
		blocks = append(blocks, entry)
	}
	sort.SliceStable(blocks, func(i, j int) bool {
		if blocks[i].Nearby != blocks[j].Nearby {
			return blocks[i].Nearby > blocks[j].Nearby
		}
		return blocks[i].BestRTTMS < blocks[j].BestRTTMS
	})
	if len(blocks) > poolMaxBlocks {
		blocks = blocks[:poolMaxBlocks]
	}
	pool.Blocks = blocks

	ips := pool.IPs[:0]
	for _, entry := range pool.IPs {
		if !entry.LastSeen.IsZero() && now.Sub(entry.LastSeen) > poolRetention {
			continue
		}
		ips = append(ips, entry)
	}
	sort.SliceStable(ips, func(i, j int) bool {
		if (ips[i].Fast > 0) != (ips[j].Fast > 0) {
			return ips[i].Fast > 0
		}
		if ips[i].SpeedMbps != ips[j].SpeedMbps {
			return ips[i].SpeedMbps > ips[j].SpeedMbps
		}
		return ips[i].LastSeen.After(ips[j].LastSeen)
	})
	if len(ips) > poolMaxIPs {
		ips = ips[:poolMaxIPs]
	}
	pool.IPs = ips
}

// preferredBlocks are blocks that have at some point offered a nearby edge. The
// download budget is small, so spending most of it on blocks already known to
// reach a ~45 ms edge instead of a ~185 ms one is the whole point. A block is
// ranked by how many nearby addresses it produced, not by its latest draw,
// because the address drawn from a /24 changes every scan.
func preferredBlocks(pool *blockPool, fastRTT float64, limit int, now time.Time) []string {
	if limit <= 0 || fastRTT <= 0 {
		return nil
	}
	type scored struct {
		block  string
		nearby int
		best   float64
	}
	var list []scored
	for _, entry := range pool.Blocks {
		if entry.BestRTTMS <= 0 || entry.BestRTTMS > fastRTT {
			continue
		}
		if entry.LastSeen.IsZero() || now.Sub(entry.LastSeen) > poolPreferWindow {
			continue
		}
		list = append(list, scored{block: entry.Block, nearby: entry.Nearby, best: entry.BestRTTMS})
	}
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].nearby != list[j].nearby {
			return list[i].nearby > list[j].nearby
		}
		if list[i].best != list[j].best {
			return list[i].best < list[j].best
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
// back into the next scan as exact hosts, so the edge that is actually serving is
// re-measured on every pass instead of being rediscovered by luck.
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
	for _, entry := range pool.IPs {
		if entry.Fast == 0 || entry.SpeedMbps < minSpeed {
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
