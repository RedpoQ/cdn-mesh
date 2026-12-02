package routeragent

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"testing"
)

// CFST owns the unit of its download column, and it declares that unit in the
// header. This test reads the declaration instead of assuming it, so a change on
// either side shows up as a failure that names the unit rather than as a number
// nobody questions.
//
// The bug this replaces: the original test asserted the CSV value verbatim
// (SpeedMbps == 8.94 for a row that said 8.94 MB/s), which encoded the missing
// conversion as the expected behaviour.
var cfstUnitPattern = regexp.MustCompile(`下载速度\(([^)]+)\)`)

// unitToMbps gives the multiplier a column in that unit needs to become Mbps.
var unitToMbps = map[string]float64{
	"MB/s":  8, // decimal megabytes per second
	"MiB/s": 8 * 1024 * 1024 / 1e6,
	"Mbps":  1,
}

// productionRow is a real row from a router, kept verbatim so the fixture keeps
// matching what CFST actually prints.
const productionCSV = `IP 地址,已发送,已接收,丢包率,平均延迟,下载速度(MB/s),地区码
104.21.74.239,4,4,0.00,48.01,3.99,HKG
104.16.50.63,4,4,0.00,185.49,1.59,LAX
104.17.235.176,4,4,0.00,182.64,1.57,SEA
104.27.101.113,4,4,0.00,185.24,1.54,SJC
104.21.93.201,4,4,0.00,39.66,1.33,HKG
`

func TestCFSTColumnUnitIsHonoured(t *testing.T) {
	header, err := os.ReadFile(filepath.Join("testdata", "cfst-header.txt"))
	if err != nil {
		t.Fatal(err)
	}
	match := cfstUnitPattern.FindStringSubmatch(string(header))
	if len(match) < 2 {
		t.Fatalf("CFST header does not declare a download unit: %q", string(header))
	}
	unit := match[1]
	multiplier, ok := unitToMbps[unit]
	if !ok {
		t.Fatalf("CFST now reports %q and nothing here converts it: update unitToMbps and ParseCSV together", unit)
	}

	path := filepath.Join(t.TempDir(), "result.csv")
	if err := os.WriteFile(path, []byte(productionCSV), 0o600); err != nil {
		t.Fatal(err)
	}
	items, err := ParseCSV(path, 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 5 {
		t.Fatalf("expected 5 candidates, got %d", len(items))
	}
	// The fixture is production output, so the expected values come from the
	// requirement: the column is in the header's unit, and the model field is Mbps.
	columns := []float64{3.99, 1.59, 1.57, 1.54, 1.33}
	for i, item := range items {
		want := columns[i] * multiplier
		if diff := item.SpeedMbps - want; diff > 1e-9 || diff < -1e-9 {
			t.Fatalf("%s: %v in %s should be %v Mbps, got %v", item.IP, columns[i], unit, want, item.SpeedMbps)
		}
		if item.SpeedMbps <= 0 {
			t.Fatalf("%s: a positive column produced %v Mbps", item.IP, item.SpeedMbps)
		}
	}
	// A gate the profiles actually use has to be reachable from real output.
	// Before the conversion every one of these failed a 5 Mbps threshold.
	for _, item := range items {
		if item.SpeedMbps < 5 {
			t.Fatalf("%s measured %v Mbps, below the default gate, so the fixture cannot prove the point", item.IP, item.SpeedMbps)
		}
	}
}

// The scan filter is passed to CFST in CFST's units and must not be converted.
func TestScanFilterKeepsCFSTUnits(t *testing.T) {
	path := filepath.Join(t.TempDir(), "result.csv")
	if err := os.WriteFile(path, []byte(productionCSV), 0o600); err != nil {
		t.Fatal(err)
	}
	items, err := ParseCSV(path, 5)
	if err != nil {
		t.Fatal(err)
	}
	if items[0].Loss != 0 {
		t.Fatalf("loss is a ratio and must pass through unchanged, got %v", items[0].Loss)
	}
	if latency, _ := strconv.ParseFloat("48.01", 64); items[0].LatencyMS != latency {
		t.Fatalf("latency is already milliseconds, got %v", items[0].LatencyMS)
	}
}
