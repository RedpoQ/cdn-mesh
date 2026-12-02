package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// The confirmation gate exists exactly when a probe exists. Loading a config
// that cannot probe must turn the gate off, or every promotion would wait for
// evidence that can never arrive and the subscription would never change.
func TestVerifyGateFollowsTheCanary(t *testing.T) {
	example := filepath.Join("..", "..", "config.example.json")
	raw, err := os.ReadFile(example)
	if err != nil {
		t.Fatal(err)
	}
	load := func(name string, mutate func(doc map[string]any)) ControllerConfig {
		t.Helper()
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		mutate(doc)
		path := filepath.Join(t.TempDir(), name)
		data, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadController(path)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return cfg
	}

	if cfg := load("default.json", func(map[string]any) {}); !cfg.Policy.VerifyBeforePromote {
		t.Fatal("a config with a canary and a quality target must confirm before publishing")
	}
	set := func(doc map[string]any, key string, value any) {
		canary, _ := doc["canary"].(map[string]any)
		if canary == nil {
			canary = map[string]any{}
			doc["canary"] = canary
		}
		canary[key] = value
	}
	if cfg := load("no-canary.json", func(doc map[string]any) { set(doc, "enabled", false) }); cfg.Policy.VerifyBeforePromote {
		t.Fatal("gate must be off when no probe can run")
	}
	if cfg := load("no-target.json", func(doc map[string]any) { set(doc, "quality_target", "") }); !cfg.Policy.VerifyBeforePromote {
		t.Fatal("liveness can confirm candidates without bulk throughput probes")
	}
	if cfg := load("nano.json", func(doc map[string]any) { doc["profile"] = "nano" }); !cfg.Policy.VerifyBeforePromote || cfg.Canary.QualityTarget != "" || cfg.Canary.QualityBytes != 0 {
		t.Fatal("nano should verify liveness without scheduling throughput")
	}
}
