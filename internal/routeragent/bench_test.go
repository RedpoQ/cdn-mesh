package routeragent

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

// benchProbe measures one real probe: TCP connect, TLS handshake with a real
// certificate chain, one request, headers only. This is the honest cost of the
// happy path, not of a failed connect.
func benchProbe(b *testing.B, ips int, vps int) {
	restore := probeTLSConfig
	probeTLSConfig = func(string) *tls.Config {
		return &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12}
	}
	b.Cleanup(func() { probeTLSConfig = restore })

	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(strings.Repeat("x", 512)))
	}))
	b.Cleanup(server.Close)
	_, portText, err := net.SplitHostPort(strings.TrimPrefix(server.URL, "https://"))
	if err != nil {
		b.Fatal(err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		b.Fatal(err)
	}

	cfg, err := LoadConfig("../../router.example.json")
	if err != nil {
		b.Fatal(err)
	}
	vpsIDs := make([]string, vps)
	hosts := map[string]string{}
	for i := range vpsIDs {
		vpsIDs[i] = "sj"
		hosts["sj"] = "example.com"
	}
	plan := PathPlan{
		Hosts: hosts, IPs: make([]string, ips), VPSIDs: vpsIDs,
		Port: port, Probes: ips * vps, Concurrency: 2, TimeoutSeconds: 5,
	}
	for i := range plan.IPs {
		plan.IPs[i] = "127.0.0.1"
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		samples := CheckPath(context.Background(), cfg, plan)
		if len(samples) != plan.Probes {
			b.Fatalf("got %d samples", len(samples))
		}
		ok := 0
		for _, s := range samples {
			if s.OK {
				ok++
			}
		}
		if ok != plan.Probes {
			b.Fatalf("only %d/%d probes succeeded", ok, plan.Probes)
		}
	}
}

func BenchmarkProbe1x1(b *testing.B) { benchProbe(b, 1, 1) }
func BenchmarkProbe5x2(b *testing.B) { benchProbe(b, 5, 2) }
