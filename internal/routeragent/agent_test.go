package routeragent

import (
	"context"
	mrand "math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The scan and the path check write one log file and used to rotate it two
// different ways. This covers the single implementation both now use.
func TestOpenLogRotatesAtTheLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cdn-mesh.log")
	if err := os.WriteFile(path, []byte("1234567890"), 0o600); err != nil {
		t.Fatal(err)
	}
	file, err := OpenLog(path, 5)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString("new"); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	old, err := os.ReadFile(path + ".1")
	if err != nil || string(old) != "1234567890" {
		t.Fatalf("rotation failed: %q %v", old, err)
	}
	kept, err := os.ReadFile(path)
	if err != nil || string(kept) != "new" {
		t.Fatalf("the new run should start a fresh file, got %q %v", kept, err)
	}
}

// Below the limit the log keeps growing instead of rotating.
func TestOpenLogAppendsBelowTheLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cdn-mesh.log")
	if err := os.WriteFile(path, []byte("abc"), 0o600); err != nil {
		t.Fatal(err)
	}
	file, err := OpenLog(path, 1024)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString("def"); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path + ".1"); err == nil {
		t.Fatal("rotated below the limit")
	}
	kept, err := os.ReadFile(path)
	if err != nil || string(kept) != "abcdef" {
		t.Fatalf("append failed: %q %v", kept, err)
	}
}

// The one-line writer leaves exactly one line per call and closes its handle.
func TestAppendLogWritesOneLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cdn-mesh.log")
	for i := 0; i < 2; i++ {
		if err := AppendLog(path, 1024, "check probes=10 ok=10"); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 lines, got %d: %q", len(lines), data)
	}
	for _, line := range lines {
		if !strings.HasSuffix(line, " check probes=10 ok=10") {
			t.Fatalf("unexpected line format: %q", line)
		}
	}
	// A closed handle can be renamed, which a leaked one on the rotation branch
	// used to prevent.
	if err := AppendLog(path, 1, "rotate now"); err != nil {
		t.Fatalf("rotation after a previous append failed: %v", err)
	}
}

func TestUploadRetryAndReplay(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(`{"accepted":true}`))
	}))
	defer server.Close()
	if err := postJSON(context.Background(), server.Client(), server.URL, "token", []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("got %d attempts, want 2", calls)
	}
	replay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusConflict) }))
	defer replay.Close()
	if err := postJSON(context.Background(), replay.Client(), replay.URL, "token", []byte(`{}`)); err != nil {
		t.Fatalf("replay should be treated as accepted: %v", err)
	}
}

// One upload path, so these cases apply to both kinds of report. The last one is
// the strict rule the measurement path always had and the path check did not: a
// 200 that does not confirm acceptance is a failure, not a delivery.
func TestPostJSONRetryRules(t *testing.T) {
	cases := []struct {
		name      string
		status    int
		body      string
		wantCalls int
		wantErr   bool
	}{
		{"accepted", http.StatusOK, `{"accepted":true}`, 1, false},
		{"replayed request", http.StatusConflict, ``, 1, false},
		// A 200 with an error page is not retried: the endpoint answered, and only
		// 429 and 5xx are treated as worth another attempt.
		{"200 without confirmation", http.StatusOK, `<html>error</html>`, 1, true},
		{"rate limited then accepted", http.StatusTooManyRequests, ``, 3, true},
		{"client error is not retried", http.StatusBadRequest, `{"error":"bad"}`, 1, true},
		{"server error is retried", http.StatusInternalServerError, ``, 3, true},
	}
	for _, c := range cases {
		c := c
		t.Run(c.name, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				w.WriteHeader(c.status)
				_, _ = w.Write([]byte(c.body))
			}))
			defer server.Close()

			err := postJSON(context.Background(), server.Client(), server.URL, "token", []byte(`{}`))
			if (err != nil) != c.wantErr {
				t.Fatalf("error %v, wantErr %v", err, c.wantErr)
			}
			if calls != c.wantCalls {
				t.Fatalf("%d attempts, want %d", calls, c.wantCalls)
			}
		})
	}
}

func TestWriteBoundedCIDRs(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "ip.txt")
	target := filepath.Join(root, "bounded.txt")
	_ = os.WriteFile(source, []byte("104.16.0.0/12\n172.64.0.0/24\n"), 0o600)
	if err := writeBoundedCIDRs(source, target, 8, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(target)
	lines := strings.Fields(string(data))
	if len(lines) != 8 {
		t.Fatalf("got %d candidates, want 8", len(lines))
	}
	for _, line := range lines {
		if !strings.HasSuffix(line, "/24") {
			t.Fatalf("candidate is not bounded to /24: %s", line)
		}
	}
}

// A fixed stride re-measures the same blocks on every scan, so a better block
// that was never sampled cannot appear no matter how many scans run. Each scan
// must therefore differ, while still spending most of its budget on the same
// known blocks.
func TestScanExploresNewBlocks(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "ip.txt")
	_ = os.WriteFile(source, []byte("104.16.0.0/13\n"), 0o600)

	scan := func(seed int64) []string {
		target := filepath.Join(root, "bounded.txt")
		rnd := mrand.New(mrand.NewSource(seed))
		if err := writeBoundedCIDRs(source, target, 16, nil, nil, rnd); err != nil {
			t.Fatal(err)
		}
		data, _ := os.ReadFile(target)
		return strings.Fields(string(data))
	}

	first, second := scan(1), scan(2)
	if len(first) != 16 || len(second) != 16 {
		t.Fatalf("candidate count changed: %d and %d", len(first), len(second))
	}
	seen := map[string]bool{}
	for _, item := range first {
		seen[item] = true
	}
	shared := 0
	for _, item := range second {
		if seen[item] {
			shared++
		}
	}
	if shared == len(first) {
		t.Fatal("two scans sampled exactly the same blocks: nothing is being explored")
	}
	if shared < len(first)*3/4 {
		t.Fatalf("only %d of %d blocks are stable; the scan lost its known-good core", shared, len(first))
	}
}

func TestParseCSVTopN(t *testing.T) {
	path := filepath.Join(t.TempDir(), "result.csv")
	data := "IP 地址,已发送,已接收,丢包率,平均延迟,下载速度(MB/s),地区码\n104.21.74.239,4,4,0.00,47.00,2.84,HKG\n172.66.196.31,4,4,0.00,50.53,8.94,HKG\n104.25.242.186,4,4,0.00,40.25,1.07,HKG\n"
	_ = os.WriteFile(path, []byte(data), 0o600)
	items, err := ParseCSV(path, 2)
	if err != nil {
		t.Fatal(err)
	}
	// CFST prints MB/s. 8.94 MB/s is 71.52 Mbps, and storing 8.94 made every
	// candidate look eight times slower than it is.
	if len(items) != 2 || items[0].IP != "104.21.74.239" || items[1].SpeedMbps != 71.52 {
		t.Fatalf("unexpected parse: %+v", items)
	}
	if items[0].SpeedMbps != 22.72 {
		t.Fatalf("2.84 MB/s should be 22.72 Mbps, got %v", items[0].SpeedMbps)
	}
}

func TestScanCapsDownloadsAndKeepsUsableResults(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the CFST fixture is a POSIX shell script")
	}
	cfg, err := LoadConfig(filepath.Join("..", "..", "router.example.json"))
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	cfg.CIDRFile = filepath.Join(root, "cidr.txt")
	cfg.CFSTBinary = filepath.Join(root, "cfst")
	cfg.ResultFile = filepath.Join(root, "result.csv")
	cfg.SeedFile = cfg.ResultFile
	cfg.AllowProxyRoute = true
	cfg.TopN = 1
	if err := os.WriteFile(cfg.CIDRFile, []byte("104.16.0.0/13\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	const fakeCFST = `#!/bin/sh
set -eu
while [ "$#" -gt 0 ]; do
    case "$1" in
        -sl) test "$2" = 0; capped=yes ;;
        -dn) test "$2" = 4; count=yes ;;
        -o) output=$2 ;;
    esac
    shift 2
done
test "$capped" = yes && test "$count" = yes
if [ "${CDN_MESH_TEST_NO_CSV:-}" = 1 ]; then exit 0; fi
cat > "$output" <<'CSV'
IP,Sent,Received,Loss,Latency,Speed,Colo
104.16.0.1,4,4,0,30,2.00,TEST
104.16.0.2,4,4,0,35,1.00,TEST
104.16.0.3,4,4,0,20,0.50,TEST
104.16.0.4,4,4,0,22,0.00,
CSV
`
	if err := os.WriteFile(cfg.CFSTBinary, []byte(fakeCFST), 0o700); err != nil {
		t.Fatal(err)
	}
	got, err := Scan(context.Background(), cfg)
	if err != nil || len(got) != 1 || got[0].IP != "104.16.0.1" {
		t.Fatalf("scan returned %+v, %v", got, err)
	}
	persisted, err := ParseCSV(cfg.ResultFile, 10)
	if err != nil || len(persisted) != 2 || persisted[1].IP != "104.16.0.2" {
		t.Fatalf("persisted results were %+v, %v", persisted, err)
	}
	previous, err := os.ReadFile(cfg.ResultFile)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Scan.MinSpeed = 3
	for _, noCSV := range []string{"0", "1"} {
		t.Setenv("CDN_MESH_TEST_NO_CSV", noCSV)
		if got, err := Scan(context.Background(), cfg); err != nil || len(got) != 0 {
			t.Fatalf("empty scan returned %+v, %v", got, err)
		}
		after, err := os.ReadFile(cfg.ResultFile)
		if err != nil || string(after) != string(previous) {
			t.Fatalf("empty scan changed previous results: %v", err)
		}
	}
}

func TestExampleRouterConfigLoads(t *testing.T) {
	cfg, err := LoadConfig(filepath.Join("..", "..", "router.example.json"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.TopN < 1 || len(cfg.ValidateHosts) == 0 {
		t.Fatal("example router config is incomplete")
	}
}

func TestRouterProfilePopulatesCosts(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "router.json")
	body := `{
		"profile": "light",
		"network_id": "mobile-home",
		"vps_ids": ["sj"],
		"endpoint": "https://sub.example.com/measurements",
		"token_file": "/etc/cdn-mesh/upload.token",
		"probe_token_file": "/etc/cdn-mesh/probe.token",
		"validate_hosts": {"sj": ["sub.example.com"]}
	}`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Profile != "light" || cfg.TopN != 4 || !cfg.Check.Enabled || cfg.Check.IntervalMinutes != 240 {
		t.Fatalf("profile not applied: %+v %+v", cfg, cfg.Check)
	}
	if cfg.QualityEndpoint != "https://sub.example.com/quality" {
		t.Fatalf("unexpected derived quality endpoint %q", cfg.QualityEndpoint)
	}
	// The scan filter must stay looser than the policy gate: it only decides what
	// is worth reporting.
	if cfg.Scan.MaxLoss < 0.2 {
		t.Fatalf("scan filter drifted tighter: %v", cfg.Scan.MaxLoss)
	}
}
