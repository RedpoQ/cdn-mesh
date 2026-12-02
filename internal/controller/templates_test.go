package controller

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"cdnmesh/internal/config"
)

func panelYAML(name, path string) string {
	return fmt.Sprintf("proxies:\n- name: %s\n  type: vless\n  server: 104.21.74.239\n  port: 443\n  uuid: 11111111-1111-1111-1111-111111111111\n  network: xhttp\n  tls: true\n  servername: cdn.example.com\n  xhttp-opts:\n    path: %s\n    host: cdn.example.com\n", name, path)
}

// A panel stays the source of truth: regenerating its template must move the
// served subscription without waiting for the next measurement cycle.
func TestTemplateSyncRepublishesTheSubscription(t *testing.T) {
	root := t.TempDir()
	cfg := testConfig(t, root)
	sourcePath := filepath.Join(root, "panel-sj.yaml")
	if err := os.WriteFile(sourcePath, []byte(panelYAML("SJ-XHTTP", "/old")), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg.TemplateSources = map[string]config.TemplateSource{
		"sj": {File: sourcePath},
	}
	app, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)

	template, err := os.ReadFile(filepath.Join(cfg.TemplatesDir, "sj.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(template), "__PREFERRED_IP__") || !strings.Contains(string(template), "/old") {
		t.Fatalf("startup sync did not regenerate the template:\n%s", template)
	}

	for seq := 0; seq < 2; seq++ {
		if _, err := app.Measurement(measurement(seq, "sj", "104.21.74.239", 10)); err != nil {
			t.Fatal(err)
		}
	}
	before, _, err := app.Subscription("mobile-home", "sj", "sj-sub")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(before), "server: 104.21.74.239") || !strings.Contains(string(before), "/old") {
		t.Fatalf("unexpected served subscription:\n%s", before)
	}

	if err := os.WriteFile(sourcePath, []byte(panelYAML("SJ-XHTTP", "/new")), 0o600); err != nil {
		t.Fatal(err)
	}
	results, err := app.syncTemplates(t.Context(), "sj")
	if err != nil {
		t.Fatalf("sync: %v", err)
	}
	if !results["sj"].Changed {
		t.Fatalf("expected a changed template: %+v", results["sj"])
	}
	after, meta, err := app.Subscription("mobile-home", "sj", "sj-sub")
	if err != nil {
		t.Fatal(err)
	}
	if meta.PreferredIP != "104.21.74.239" {
		t.Fatalf("republish changed the selected IP: %+v", meta)
	}
	if !strings.Contains(string(after), "/new") || strings.Contains(string(after), "/old") {
		t.Fatalf("subscription did not follow the panel:\n%s", after)
	}
}

// A fresh install may rely entirely on panel sources: with no template on disk,
// startup must still succeed because the bootstrap sync writes one first.
func TestFreshDeploymentCanStartFromAPanelSource(t *testing.T) {
	root := t.TempDir()
	cfg := testConfig(t, root)
	if err := os.RemoveAll(cfg.TemplatesDir); err != nil {
		t.Fatal(err)
	}
	sourcePath := filepath.Join(root, "panel-la.yaml")
	if err := os.WriteFile(sourcePath, []byte(panelYAML("LA-XHTTP", "/boot")), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg.TemplateSources = map[string]config.TemplateSource{"la": {File: sourcePath}}
	cfg.VPSIDs = []string{"la"}
	cfg.SubscriptionTokens = map[string]string{"mobile-home:la": "la-sub"}
	app, err := New(cfg)
	if err != nil {
		t.Fatalf("startup with only a panel source: %v", err)
	}
	t.Cleanup(app.Close)
	data, err := os.ReadFile(filepath.Join(cfg.TemplatesDir, "la.yaml"))
	if err != nil || !strings.Contains(string(data), "__PREFERRED_IP__") {
		t.Fatalf("bootstrap template missing: %v %s", err, data)
	}
}
