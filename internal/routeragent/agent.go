package routeragent

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	mrand "math/rand"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"cdnmesh/internal/model"
	"cdnmesh/internal/storage"
)

type Candidate struct {
	IP        string
	Loss      float64
	LatencyMS float64
	SpeedMbps float64
	Colo      string
}

func Preflight(cfg Config) map[string]any {
	result := map[string]any{
		"os": runtime.GOOS, "arch": runtime.GOARCH,
		"cfst_asset": CFSTAsset(runtime.GOOS, runtime.GOARCH),
		"network_id": cfg.NetworkID, "vps_ids": cfg.VPSIDs, "max_candidates": cfg.MaxCandidates, "seed_file": cfg.SeedFile,
	}
	for name, path := range map[string]string{"cfst": cfg.CFSTBinary, "cidr_file": cfg.CIDRFile, "token_file": cfg.TokenFile} {
		info, err := os.Stat(path)
		if err != nil {
			result[name] = "missing"
		} else {
			result[name] = map[string]any{"path": path, "size": info.Size(), "mode": info.Mode().String()}
		}
	}
	if free, err := diskFree(filepath.Dir(cfg.ResultFile)); err == nil {
		result["free_mib"] = free / 1024 / 1024
	}
	if iface, gateway, err := defaultRoute(); err == nil {
		result["default_route"] = map[string]any{"interface": iface, "gateway": gateway, "proxy_route_risk": proxyRoute(iface)}
	}
	return result
}

func CFSTAsset(goos, goarch string) string {
	if goos != "linux" {
		return ""
	}
	switch goarch {
	case "amd64":
		return "cfst_linux_amd64.tar.gz"
	case "arm64":
		return "cfst_linux_arm64.tar.gz"
	case "arm":
		return "cfst_linux_armv7.tar.gz"
	case "mips":
		return "cfst_linux_mips.tar.gz"
	case "mipsle":
		return "cfst_linux_mipsle.tar.gz"
	case "mips64":
		return "cfst_linux_mips64.tar.gz"
	case "mips64le":
		return "cfst_linux_mips64le.tar.gz"
	default:
		return ""
	}
}

// bytesToBits converts the megabyte-per-second figure CFST prints into the
// megabit-per-second figure the model stores.
const bytesToBits = 8 * 1000 * 1000 // decimal megabytes, matching CFST's own column

func ParseCSV(path string, topN int) ([]Candidate, error) {
	candidates, _, err := readCandidateCSV(path, 0, max(1, topN))
	return candidates, err
}

func readCandidateCSV(path string, minSpeed float64, limit int) ([]Candidate, [][]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	reader := csv.NewReader(f)
	reader.FieldsPerRecord = -1
	records, err := reader.ReadAll()
	if err != nil || len(records) == 0 {
		return nil, nil, err
	}
	kept := records[:1]
	var result []Candidate
	for _, row := range records[1:] {
		if len(row) < 7 {
			continue
		}
		clean := func(v string) string { return strings.TrimSpace(v) }
		loss, err := strconv.ParseFloat(clean(row[3]), 64)
		if err != nil {
			continue
		}
		latency, err := strconv.ParseFloat(clean(row[4]), 64)
		if err != nil {
			continue
		}
		speed, err := strconv.ParseFloat(clean(row[5]), 64)
		if err != nil || (minSpeed > 0 && !(speed >= minSpeed)) {
			continue
		}
		// CFST reports this column in MB/s, its header says so, and the model field
		// is Mbps. Copying it across understated every speed by a factor of eight,
		// which put real candidates below any threshold above 4 Mbps.
		speedMbps := speed * bytesToBits / 1e6
		result = append(result, Candidate{IP: clean(row[0]), Loss: loss, LatencyMS: latency, SpeedMbps: speedMbps, Colo: clean(row[6])})
		kept = append(kept, row)
		if limit > 0 && len(result) == limit {
			break
		}
	}
	return result, kept, nil
}

func Scan(ctx context.Context, cfg Config) ([]Candidate, error) {
	if !cfg.AllowProxyRoute {
		if iface, _, err := defaultRoute(); err == nil && proxyRoute(iface) {
			return nil, fmt.Errorf("default route %s looks like a proxy/TUN; use direct WAN routing or set allow_proxy_route=true after verification", iface)
		}
	}
	release, err := acquireAgentLock("scan")
	if err != nil {
		return nil, err
	}
	defer release()
	tmp, err := os.MkdirTemp("", "cdn-mesh-scan-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	csvPath := filepath.Join(tmp, "result.csv")
	logPath := filepath.Join(os.TempDir(), "cdn-mesh-scan.log")
	log, err := os.Create(logPath)
	if err != nil {
		return nil, err
	}
	defer log.Close()
	cidrPath := filepath.Join(tmp, "cidr.txt")
	// Seed the exploration from the clock: every scan covers a slightly different
	// slice of Cloudflare's space, which is the only way a better /24 that was
	// never sampled can ever be discovered.
	rnd := mrand.New(mrand.NewSource(time.Now().UnixNano()))
	now := time.Now()
	pool := loadBlockPool(cfg.PoolFile)
	seeds := append(seedIPsFromCSV(cfg.SeedFile, cfg.TopN), knownGoodIPs(pool, cfg.Scan.MinSpeed, cfg.TopN, now)...)
	seeds = uniqueStrings(seeds)
	preferredLimit := int(float64(cfg.MaxCandidates) * cfg.Scan.PreferredShare)
	if preferredLimit > cfg.MaxCandidates-3 {
		preferredLimit = cfg.MaxCandidates - 3
	}
	preferred := preferredBlocks(pool, cfg.Scan.FastRTTMS, preferredLimit, now)
	if cfg.Logger != nil {
		cfg.Logger.Printf("sampling blocks=%d preferred=%d seeds=%d known_blocks=%d fast_rtt_ms=%.0f",
			cfg.MaxCandidates, len(preferred), len(seeds), len(pool.Blocks), cfg.Scan.FastRTTMS)
	}
	if err := writeBoundedCIDRs(cfg.CIDRFile, cidrPath, cfg.MaxCandidates, seeds, preferred, rnd); err != nil {
		return nil, err
	}
	args := []string{
		"-f", cidrPath, "-n", strconv.Itoa(cfg.Scan.Threads), "-t", strconv.Itoa(cfg.Scan.Pings),
		"-dn", strconv.Itoa(cfg.Scan.DownloadCount), "-dt", strconv.Itoa(cfg.Scan.DownloadSecs),
		"-tp", strconv.Itoa(cfg.Scan.Port), "-url", cfg.Scan.URL,
		"-tlr", strconv.FormatFloat(cfg.Scan.MaxLoss, 'f', -1, 64),
		// A positive -sl makes CFST keep downloading until -dn candidates pass.
		"-sl", "0",
		"-p", strconv.Itoa(cfg.TopN), "-o", csvPath,
	}
	scanCtx, cancel := context.WithTimeout(ctx, time.Duration(cfg.Scan.TimeoutSecs)*time.Second)
	defer cancel()
	cmd := exec.CommandContext(scanCtx, cfg.CFSTBinary, args...)
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("cfst failed: %w", err)
	}
	// Record what CFST actually measured before the speed floor removes anything.
	// A block that is slow tonight still reports where its edge sits, and that is
	// what decides whether it is worth downloading again tomorrow.
	if raw, _, rawErr := readCandidateCSV(csvPath, 0, 0); rawErr == nil && len(raw) > 0 {
		updateBlockPool(pool, raw, cfg.Scan.MinSpeed, cfg.Scan.FastRTTMS, now)
		if err := saveBlockPool(cfg.PoolFile, pool); err != nil && cfg.Logger != nil {
			cfg.Logger.Printf("pool save failed: %v", err)
		}
	}
	// CFST leaves no CSV when the latency phase finds no candidates. With -sl
	// disabled, its CSV can also contain untested rows with zero download speed.
	candidates, records, err := readCandidateCSV(csvPath, cfg.Scan.MinSpeed, 0)
	if os.IsNotExist(err) || (err == nil && len(candidates) == 0) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var filtered bytes.Buffer
	if err := csv.NewWriter(&filtered).WriteAll(records); err != nil {
		return nil, err
	}
	if err := os.WriteFile(csvPath, filtered.Bytes(), 0o600); err != nil {
		return nil, err
	}
	if err := storage.CopyFile(csvPath, cfg.ResultFile); err != nil {
		return nil, err
	}
	return candidates[:min(cfg.TopN, len(candidates))], nil
}

// acquireAgentLock keeps the one-shot network jobs from measuring through each
// other. A CFST scan saturates the link, and a path check running alongside it
// distorts both the scan's throughput figures and the check's latency. The lock
// is a directory so creation is the atomic test, and a stale lock older than
// thirty minutes is taken over rather than blocking the schedule forever.
func acquireAgentLock(kind string) (func(), error) {
	path := filepath.Join(os.TempDir(), "cdn-mesh-agent.lock")
	if err := os.Mkdir(path, 0o700); err != nil {
		if info, statErr := os.Stat(path); statErr == nil && time.Since(info.ModTime()) > 30*time.Minute {
			_ = os.RemoveAll(path)
			if err := os.Mkdir(path, 0o700); err != nil {
				return nil, err
			}
		} else {
			return nil, fmt.Errorf("%s already running", kind)
		}
	}
	return func() { _ = os.RemoveAll(path) }, nil
}

func proxyRoute(iface string) bool {
	iface = strings.ToLower(iface)
	for _, prefix := range []string{"tun", "utun", "wg", "tailscale", "cni", "flannel"} {
		if strings.HasPrefix(iface, prefix) {
			return true
		}
	}
	return false
}

// exploreShare is the fraction of candidate slots that stays on the same /24
// blocks between scans. The remainder is drawn at random on every scan, because
// a fixed stride re-measures the same blocks forever: a better block that was
// never sampled can never appear in the Top-N, no matter how many scans run.
const exploreShare = 0.8

func writeBoundedCIDRs(source, target string, max int, seeds []string, preferred []string, rnd *mrand.Rand) error {
	data, err := os.ReadFile(source)
	if err != nil {
		return err
	}
	var prefixes []netip.Prefix
	total := 0
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(strings.SplitN(line, "#", 2)[0])
		if line == "" {
			continue
		}
		prefix, err := netip.ParsePrefix(line)
		if err != nil || !prefix.Addr().Is4() {
			continue
		}
		prefix = prefix.Masked()
		prefixes = append(prefixes, prefix)
		if prefix.Bits() >= 24 {
			total++
		} else {
			total += 1 << (24 - prefix.Bits())
		}
	}
	if total == 0 {
		return errors.New("no IPv4 CIDRs found")
	}
	// Exact hosts come first: a /32 is measured as written, so the edge that is
	// serving today is re-tested on every scan without spending a block on it.
	seedPrefixes := make([]string, 0, len(seeds))
	for _, seed := range seeds {
		addr, err := netip.ParseAddr(strings.TrimSpace(seed))
		if err == nil && addr.Is4() {
			seedPrefixes = append(seedPrefixes, netip.PrefixFrom(addr, 32).String())
		}
	}
	// Preferred blocks are only usable if they fall inside the configured space;
	// a stale block from a list that no longer contains it would make CFST fail on
	// an address it was told to scan.
	var preferredPrefixes []string
	for _, block := range preferred {
		prefix, err := netip.ParsePrefix(block)
		if err != nil || !prefix.Addr().Is4() {
			continue
		}
		for _, allowed := range prefixes {
			if allowed.Contains(prefix.Addr()) {
				preferredPrefixes = append(preferredPrefixes, prefix.Masked().String())
				break
			}
		}
	}
	exploreMax := max - len(seedPrefixes) - len(preferredPrefixes)
	if exploreMax < 0 {
		exploreMax = 0
	}
	// Keep a stable core so a known-good block is re-measured on the same cadence
	// as before, and spend the rest on exploration. A nil rnd means "no
	// exploration", which is what tests and repeatable runs want.
	stable := exploreMax
	if rnd != nil && exploreMax > 1 {
		stable = int(float64(exploreMax) * exploreShare)
		if stable >= exploreMax {
			stable = exploreMax - 1
		}
	}
	selectedIndexes := map[int]bool{}
	if exploreMax == 0 {
		// Seed-only scan.
	} else if total <= stable {
		for i := 0; i < total; i++ {
			selectedIndexes[i] = true
		}
	} else {
		for i := 0; i < stable; i++ {
			selectedIndexes[i*total/stable] = true
		}
	}
	if rnd != nil {
		if missing := exploreMax - len(selectedIndexes); missing > 0 {
			pool := make([]int, 0, total-len(selectedIndexes))
			for i := 0; i < total; i++ {
				if !selectedIndexes[i] {
					pool = append(pool, i)
				}
			}
			rnd.Shuffle(len(pool), func(a, b int) { pool[a], pool[b] = pool[b], pool[a] })
			for i := 0; i < missing && i < len(pool); i++ {
				selectedIndexes[pool[i]] = true
			}
		}
	}
	selected := make([]string, 0, max)
	selected = append(selected, seedPrefixes...)
	selected = append(selected, preferredPrefixes...)
	index := 0
	for _, prefix := range prefixes {
		if prefix.Bits() >= 24 {
			if selectedIndexes[index] {
				selected = append(selected, prefix.String())
			}
			index++
			continue
		}
		addr := prefix.Addr()
		for {
			if selectedIndexes[index] {
				selected = append(selected, netip.PrefixFrom(addr, 24).String())
			}
			index++
			next := nextIPv4Subnet(addr)
			if !next.IsValid() || !prefix.Contains(next) {
				break
			}
			addr = next
		}
	}
	seen := map[string]bool{}
	unique := make([]string, 0, len(selected))
	for _, item := range selected {
		if !seen[item] {
			seen[item] = true
			unique = append(unique, item)
		}
	}
	return os.WriteFile(target, []byte(strings.Join(unique, "\n")+"\n"), 0o600)
}

func nextIPv4Subnet(addr netip.Addr) netip.Addr {
	bytes := addr.As4()
	bytes[2]++
	if bytes[2] == 0 {
		bytes[1]++
		if bytes[1] == 0 {
			bytes[0]++
		}
	}
	return netip.AddrFrom4(bytes)
}

func ValidateCandidate(ctx context.Context, ip string, hosts []string) bool {
	for _, host := range hosts {
		for i := 0; i < 3; i++ {
			if !validateOnce(ctx, ip, host) {
				return false
			}
		}
	}
	return true
}

func validateOnce(ctx context.Context, ip, host string) bool {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	transport := &http.Transport{
		Proxy:             nil,
		TLSClientConfig:   &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12},
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, net.JoinHostPort(ip, "443"))
		},
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 6 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+host+"/", nil)
	if err != nil {
		return false
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 8192))
	// Any answer from the edge below 5xx means the TLS/HTTP path through this
	// candidate works. Requiring a specific status would misclassify healthy
	// IPs as invalid whenever the fronted site answers differently.
	return resp.StatusCode < 500
}

func Upload(ctx context.Context, cfg Config, candidates []Candidate) error {
	tokenData, err := os.ReadFile(cfg.TokenFile)
	if err != nil {
		return err
	}
	token := strings.TrimSpace(string(tokenData))
	if token == "" {
		return errors.New("empty upload token")
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	transport := &http.Transport{
		Proxy:             nil,
		TLSClientConfig:   &tls.Config{MinVersion: tls.VersionTLS12},
		DisableKeepAlives: true,
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 20 * time.Second}
	observed := time.Now().UTC()
	for _, candidate := range candidates {
		for _, vpsID := range cfg.VPSIDs {
			requestID, err := newRequestID()
			if err != nil {
				return err
			}
			measurement := model.Measurement{
				NetworkID: cfg.NetworkID, VPSID: vpsID, CandidateIP: candidate.IP, Loss: candidate.Loss,
				LatencyMS: candidate.LatencyMS, SpeedMbps: candidate.SpeedMbps, Colo: candidate.Colo,
				ObservedAt: observed, Source: "cfst", Validated: ValidateCandidate(ctx, candidate.IP, cfg.ValidateHosts[vpsID]),
				RequestID: requestID,
			}
			body, _ := json.Marshal(measurement)
			if err := postJSON(ctx, client, cfg.Endpoint, token, body); err != nil {
				return fmt.Errorf("upload %s/%s: %w", candidate.IP, vpsID, err)
			}
		}
	}
	return nil
}

// postJSON is the one upload path: measurements and path samples use it, so a
// retry rule can only be wrong in one place.
//
// A 200 without "accepted":true is a failure on purpose. A proxy or the Tunnel can
// answer 200 with an error page, and treating that as delivered would drop the
// samples silently.
func postJSON(ctx context.Context, client *http.Client, endpoint, token string, body []byte) error {
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := client.Do(req)
		if err == nil {
			data, _ := io.ReadAll(io.LimitReader(resp.Body, 65536))
			resp.Body.Close()
			// 409 is the Controller rejecting a repeated request_id: the sample is
			// already stored, so this attempt succeeded.
			if resp.StatusCode == http.StatusConflict {
				return nil
			}
			if resp.StatusCode == http.StatusOK && bytes.Contains(data, []byte(`"accepted":true`)) {
				return nil
			}
			lastErr = fmt.Errorf("post %s failed: %s %s", endpoint, resp.Status, strings.TrimSpace(string(data)))
			if resp.StatusCode != http.StatusTooManyRequests && resp.StatusCode < 500 {
				return lastErr
			}
		} else {
			lastErr = err
		}
		if attempt < 2 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(attempt+1) * 2 * time.Second):
			}
		}
	}
	return lastErr
}

func Run(ctx context.Context, cfg Config, logPath string, maxLogBytes int64) error {
	file, err := OpenLog(logPath, maxLogBytes)
	if err != nil {
		return err
	}
	defer file.Close()
	logger := log.New(file, "", log.LstdFlags)
	logger.Printf("start network=%s vps=%v max_candidates=%d", cfg.NetworkID, cfg.VPSIDs, cfg.MaxCandidates)
	cfg.Logger = logger
	candidates, err := Scan(ctx, cfg)
	if err != nil {
		logger.Printf("scan failed: %v", err)
		return err
	}
	if len(candidates) == 0 {
		logger.Printf("completed candidates=0; kept previous scan results")
		return nil
	}
	if err := Upload(ctx, cfg, candidates); err != nil {
		logger.Printf("upload failed: %v", err)
		return err
	}
	logger.Printf("completed candidates=%d", len(candidates))
	return nil
}

// OpenLog prepares the cron log for one run: it creates the directory, rotates the
// file aside once it reaches maxBytes, and opens it for appending. One
// implementation, because the scan and the path check write the same file and
// used to rotate it two different ways.
func OpenLog(path string, maxBytes int64) (*os.File, error) {
	if maxBytes <= 0 {
		maxBytes = 1024 * 1024
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return nil, err
	}
	if info, err := os.Stat(path); err == nil && info.Size() >= maxBytes {
		if err := os.Remove(path + ".1"); err != nil && !os.IsNotExist(err) {
			return nil, err
		}
		if err := os.Rename(path, path+".1"); err != nil {
			return nil, err
		}
	}
	return os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
}

// AppendLog writes one timestamped line to the cron log, rotating first when the
// file has reached its limit.
func AppendLog(path string, maxBytes int64, line string) error {
	file, err := OpenLog(path, maxBytes)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(file, "%s %s\n", time.Now().Format("2006/01/02 15:04:05"), line); err != nil {
		file.Close()
		return err
	}
	return file.Close()
}

func newRequestID() (string, error) {
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	return fmt.Sprintf("cfst-%x", random[:]), nil
}
