package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// captureStdout runs fn with stdout redirected and returns what it wrote.
func captureStdout(t *testing.T, fn func() error) (string, error) {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	original := os.Stdout
	os.Stdout = writer
	done := make(chan string, 1)
	go func() {
		data, _ := io.ReadAll(reader)
		done <- string(data)
	}()
	callErr := fn()
	os.Stdout = original
	writer.Close()
	return <-done, callErr
}

// writeRouterConfig lays out a router config whose probes all fail fast and
// whose upload cannot reach a controller.
func writeRouterConfig(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	result := filepath.Join(root, "result.csv")
	rows := "IP,a,b,c,d,e,f\n127.0.0.1,4,4,0.0000,1.0,1.0,HKG\n"
	if err := os.WriteFile(result, []byte(rows), 0o600); err != nil {
		t.Fatal(err)
	}
	token := filepath.Join(root, "probe.token")
	if err := os.WriteFile(token, []byte("probe-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(root, "router.json")
	body := `{
		"profile": "light",
		"network_id": "mobile-home",
		"vps_ids": ["sj"],
		"endpoint": "https://127.0.0.1:1/measurements",
		"quality_endpoint": "https://127.0.0.1:1/quality",
		"token_file": "` + filepath.ToSlash(token) + `",
		"probe_token_file": "` + filepath.ToSlash(token) + `",
		"result_file": "` + filepath.ToSlash(result) + `",
		"check": {"enabled": true, "max_ips": 1, "concurrency": 1, "timeout_seconds": 3},
		"validate_hosts": {"sj": ["example.com"]}
	}`
	if err := os.WriteFile(config, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return config
}

// A failed upload must not discard the samples the router already paid for.
func TestCheckReportsSamplesEvenWhenUploadFails(t *testing.T) {
	config := writeRouterConfig(t)

	stdout, err := captureStdout(t, func() error {
		return run([]string{"router", "check", "--config", config})
	})
	if err == nil {
		t.Fatal("expected the upload failure to be reported to the caller")
	}
	if !strings.Contains(err.Error(), "not uploaded") {
		t.Fatalf("unexpected error: %v", err)
	}

	var result map[string]any
	if unmarshalErr := json.Unmarshal([]byte(stdout), &result); unmarshalErr != nil {
		t.Fatalf("stdout is not the summary JSON: %v\n%s", unmarshalErr, stdout)
	}
	if result["probes"].(float64) != 1 {
		t.Fatalf("summary lost the probe: %+v", result)
	}
	if _, ok := result["upload_error"]; !ok {
		t.Fatalf("the failure is not recorded in the summary: %+v", result)
	}
	if result["uploaded"].(float64) != 0 {
		t.Fatalf("nothing should have been uploaded: %+v", result)
	}
}

// A profile with the check disabled must not probe or fail.
func TestCheckSkippedWhenDisabled(t *testing.T) {
	config := writeRouterConfig(t)
	body, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	patched := strings.Replace(string(body), `"enabled": true`, `"enabled": false`, 1)
	if err := os.WriteFile(config, []byte(patched), 0o600); err != nil {
		t.Fatal(err)
	}

	stdout, err := captureStdout(t, func() error {
		return run([]string{"router", "check", "--config", config})
	})
	if err != nil {
		t.Fatalf("a disabled check should not fail: %v", err)
	}
	if !strings.Contains(stdout, "skipped") {
		t.Fatalf("expected a skipped notice, got %s", stdout)
	}
}

// --dry-run must send nothing and report the plan.
func TestCheckDryRunWritesNothing(t *testing.T) {
	config := writeRouterConfig(t)
	stdout, err := captureStdout(t, func() error {
		return run([]string{"router", "check", "--config", config, "--dry-run"})
	})
	if err != nil {
		t.Fatal(err)
	}
	var result map[string]any
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, stdout)
	}
	if result["writes_nothing"] != true {
		t.Fatalf("dry run did not say it writes nothing: %+v", result)
	}
	plan, ok := result["plan"].(map[string]any)
	if !ok {
		t.Fatalf("dry run has no plan: %+v", result)
	}
	if plan["probes"].(float64) != 1 {
		t.Fatalf("unexpected plan: %+v", plan)
	}
}

// The version command must print the build stamp, not a literal.
func TestVersionPrintsBuildStamp(t *testing.T) {
	stdout, err := captureStdout(t, func() error {
		return run([]string{"version"})
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(stdout, "cdn-mesh ") {
		t.Fatalf("unexpected version output: %q", stdout)
	}
	if strings.TrimSpace(stdout) == "cdn-mesh 0.1.0" {
		t.Fatal("version is still hardcoded")
	}
}
