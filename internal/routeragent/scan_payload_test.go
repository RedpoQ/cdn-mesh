package routeragent

import (
	"strconv"
	"strings"
	"testing"
)

// CFST issues one request per candidate, so the payload has to be big enough that
// transfer time dominates the round trip. At 1 MiB on an 86 Mbps line it reported
// 4 MB/s; at 8 MiB it reported 12 MB/s against a 10 MB/s curl baseline.
func TestScanPayloadIsLargeEnoughToMeasureThroughput(t *testing.T) {
	const roundTrip = 0.05  // seconds, typical for the candidates this serves
	const slowestGood = 2e6 // bytes per second; below this a candidate is rejected anyway
	url := strings.TrimPrefix(scanDownloadURL, "https://speed.cloudflare.com/__down?bytes=")
	payload, err := strconv.Atoi(url)
	if err != nil {
		t.Fatalf("scan URL does not carry a byte count: %q", scanDownloadURL)
	}
	transfer := float64(payload) / slowestGood
	if transfer < 10*roundTrip {
		t.Fatalf("payload %d takes %.2fs, only %.0f round trips; TCP slow start would dominate the measurement", payload, transfer, transfer/roundTrip)
	}
	// An upper bound keeps a scan bounded: one slow candidate must not stall it.
	if payload > 32<<20 {
		t.Fatalf("payload %d is larger than a scan should pull per candidate", payload)
	}
}
