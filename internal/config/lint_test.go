package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func lintFixture(t *testing.T) ControllerConfig {
	t.Helper()
	root := t.TempDir()
	templates := filepath.Join(root, "templates")
	if err := os.MkdirAll(templates, 0o750); err != nil {
		t.Fatal(err)
	}
	write := func(path, body string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
	for _, vps := range []string{"sj", "la"} {
		write(filepath.Join(templates, vps+".yaml"), "server: __PREFERRED_IP__\n", 0o600)
	}
	cfg := ControllerConfig{
		DataDir: root + "/data", TemplatesDir: templates, VPSIDs: []string{"sj", "la"},
		AllowedNetworks: []string{"mobile-home"},
		SubscriptionTokens: map[string]string{
			"mobile-home:sj": strings.Repeat("a", 32),
			"mobile-home:la": strings.Repeat("b", 32),
		},
		Canary: CanaryConfig{Enabled: true},
	}
	for _, name := range []string{"upload", "probe", "admin", "status"} {
		path := filepath.Join(root, name+".token")
		write(path, strings.Repeat("c", 32), 0o600)
		switch name {
		case "upload":
			cfg.UploadTokenFile = path
		case "probe":
			cfg.ProbeTokenFile = path
		case "admin":
			cfg.AdminTokenFile = path
		case "status":
			cfg.StatusTokenFile = path
		}
	}
	return cfg
}

func TestLintAcceptsACompleteDeployment(t *testing.T) {
	if issues := Lint(lintFixture(t)); len(issues) != 0 {
		t.Fatalf("clean fixture reported issues: %+v", issues)
	}
}

func TestLintFindsTheProblemsUsersHit(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*ControllerConfig)
		level  string
		text   string
	}{
		{"missing token", func(c *ControllerConfig) {
			c.AdminTokenFile = c.TemplatesDir + "/nope.token"
		}, "error", "admin token file"},
		{"empty token", func(c *ControllerConfig) {
			_ = os.WriteFile(c.StatusTokenFile, []byte("  \n"), 0o600)
		}, "error", "status token file"},
		{"world readable", func(c *ControllerConfig) {
			_ = os.Chmod(c.UploadTokenFile, 0o644)
		}, "warn", "world-readable"},
		{"service group readable", func(c *ControllerConfig) {
			_ = os.Chmod(c.UploadTokenFile, 0o640)
		}, "", ""},
		{"short subscription token", func(c *ControllerConfig) {
			c.SubscriptionTokens["mobile-home:sj"] = "short"
		}, "warn", "shorter than 16 characters"},
		{"missing subscription token", func(c *ControllerConfig) {
			delete(c.SubscriptionTokens, "mobile-home:la")
		}, "error", "no entry for \"mobile-home:la\""},
		{"missing template", func(c *ControllerConfig) {
			_ = os.Remove(filepath.Join(c.TemplatesDir, "la.yaml"))
		}, "error", "la.yaml is missing"},
		{"template without placeholder", func(c *ControllerConfig) {
			_ = os.WriteFile(filepath.Join(c.TemplatesDir, "sj.yaml"), []byte("server: 1.1.1.1\n"), 0o600)
		}, "error", "__PREFERRED_IP__"},
		{"speed floor without canary", func(c *ControllerConfig) {
			c.Canary.Enabled = false
			c.Policy.MinRealSpeedMbps = 5
		}, "error", "min_real_speed_mbps"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := lintFixture(t)
			tc.mutate(&cfg)
			if tc.level == "" {
				if issues := Lint(cfg); len(issues) != 0 {
					t.Fatalf("0640 token files are supported but reported: %+v", issues)
				}
				return
			}
			for _, issue := range Lint(cfg) {
				if issue.Level == tc.level && strings.Contains(issue.Text, tc.text) {
					return
				}
			}
			t.Fatalf("no %s issue mentioning %q in %+v", tc.level, tc.text, Lint(cfg))
		})
	}
}
