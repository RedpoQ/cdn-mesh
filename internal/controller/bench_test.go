package controller

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"cdnmesh/internal/config"
	"cdnmesh/internal/model"
	"cdnmesh/internal/policy"
	"cdnmesh/internal/storage"
)

// The probe scheduler asks for the active IP and the ranking of the same target.
// Loading the state twice per sweep doubled this cost on the five-minute path.
func benchQualityCandidates(b *testing.B, twoLoads bool) {
	cfg := benchConfig(b)
	app, err := New(cfg)
	if err != nil {
		b.Fatal(err)
	}
	// Fill through the engine: the ingest rate limiter would reject a bulk warmup.
	stamp := time.Now().UTC()
	for round := 0; round < 8; round++ {
		for i := 0; i < 32; i++ {
			ip := "104." + itoa(16+i/8) + "." + itoa(i%8) + ".1"
			if _, err := app.Policy.Observe(model.Measurement{
				NetworkID: "mobile-home", VPSID: "sj", CandidateIP: ip,
				SpeedMbps: float64(10 + i), LatencyMS: 60,
				ObservedAt: stamp.Add(time.Duration(round) * time.Millisecond), Validated: true,
			}); err != nil {
				b.Fatal(err)
			}
		}
	}
	ref := storage.StateRef{NetworkID: "mobile-home", VPSID: "sj"}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if twoLoads {
			// The shape the scheduler used to have: the state was loaded once for
			// the active IP and again for the ranking.
			if _, err := app.Policy.Status(ref.NetworkID, ref.VPSID); err != nil {
				b.Fatal(err)
			}
		}
		if len(app.qualityCandidates(ref)) == 0 {
			b.Fatal("no candidates")
		}
	}
}

// benchConfig mirrors testConfig for benchmarks.
func benchConfig(b *testing.B) config.ControllerConfig {
	b.Helper()
	root := b.TempDir()
	templates := filepath.Join(root, "templates")
	if err := os.MkdirAll(templates, 0o750); err != nil {
		b.Fatal(err)
	}
	for _, vps := range []string{"sj", "la"} {
		if err := os.WriteFile(filepath.Join(templates, vps+".yaml"), []byte("server: __PREFERRED_IP__\nversion: __VERSION__\n"), 0o600); err != nil {
			b.Fatal(err)
		}
	}
	files := map[string]string{}
	for _, name := range []string{"upload", "probe", "admin", "status"} {
		path := filepath.Join(root, name+".token")
		if err := os.WriteFile(path, []byte(name+"-secret"), 0o600); err != nil {
			b.Fatal(err)
		}
		files[name] = path
	}
	cfg := config.ControllerConfig{
		Host: "127.0.0.1", Port: 2098, DataDir: filepath.Join(root, "data"), TemplatesDir: templates,
		UploadTokenFile: files["upload"], ProbeTokenFile: files["probe"],
		AdminTokenFile: files["admin"], StatusTokenFile: files["status"],
		SubscriptionTokens: map[string]string{"mobile-home:sj": "sj-sub"},
		VPSIDs:             []string{"sj", "la"}, AllowedNetworks: []string{"mobile-home"},
		Policy: policy.DefaultConfig(),
	}
	cfg.Policy.CooldownSeconds = 0
	return cfg
}

func BenchmarkQualityCandidatesSingleLoad(b *testing.B) { benchQualityCandidates(b, false) }
func BenchmarkQualityCandidatesTwoLoads(b *testing.B)   { benchQualityCandidates(b, true) }

func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	var out []byte
	for v > 0 {
		out = append([]byte{byte('0' + v%10)}, out...)
		v /= 10
	}
	return string(out)
}
