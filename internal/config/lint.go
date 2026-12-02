package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Issue is one diagnostic finding. Level is "error" for something that stops
// publication or uploads, and "warn" for something that works but is fragile.
type Issue struct {
	Level string
	Text  string
}

// Lint checks the local files a controller needs before it talks to anyone. It
// never reads a token value into the result, so the output is safe to paste into
// an issue.
func Lint(c ControllerConfig) []Issue {
	var issues []Issue
	errorf := func(format string, args ...any) {
		issues = append(issues, Issue{Level: "error", Text: fmt.Sprintf(format, args...)})
	}
	warnf := func(format string, args ...any) {
		issues = append(issues, Issue{Level: "warn", Text: fmt.Sprintf(format, args...)})
	}
	checkToken := func(role, path string) {
		if path == "" {
			errorf("%s token file is not configured", role)
			return
		}
		info, err := os.Stat(path)
		if err != nil {
			errorf("%s token file %s is missing", role, path)
			return
		}
		data, err := os.ReadFile(path)
		if err != nil {
			errorf("%s token file %s cannot be read", role, path)
			return
		}
		value := strings.TrimSpace(string(data))
		if value == "" {
			errorf("%s token file %s is empty", role, path)
			return
		}
		if len(value) < 16 {
			warnf("%s token is shorter than 16 characters; generate one with openssl rand -hex 32", role)
		}
		// 0640 root:service-group is the documented setup, so only a
		// world-readable token is a finding.
		if info.Mode().Perm()&0o007 != 0 {
			warnf("%s token file %s is world-readable (mode %04o); use 0600 or 0640", role, path, info.Mode().Perm())
		}
	}
	checkToken("upload", c.UploadTokenFile)
	checkToken("probe", c.ProbeTokenFile)
	checkToken("admin", c.AdminTokenFile)
	checkToken("status", c.StatusTokenFile)
	for networkID, path := range c.UploadTokenFiles {
		checkToken("upload("+networkID+")", path)
	}
	for networkID, path := range c.ProbeTokenFiles {
		checkToken("probe("+networkID+")", path)
	}

	networks := c.AllowedNetworks
	if len(networks) == 0 {
		networks = []string{"*"}
	}
	for _, networkID := range networks {
		for _, vpsID := range c.VPSIDs {
			key := networkID + ":" + vpsID
			token, ok := c.SubscriptionTokens[key]
			if !ok || token == "" {
				errorf("subscription_tokens has no entry for %q; that target cannot be fetched", key)
				continue
			}
			if len(token) < 16 {
				warnf("subscription token for %q is shorter than 16 characters", key)
			}
		}
	}

	for _, vpsID := range c.VPSIDs {
		path := filepath.Join(c.TemplatesDir, vpsID+".yaml")
		data, err := os.ReadFile(path)
		if err != nil {
			errorf("template %s is missing; %s cannot publish", path, vpsID)
			continue
		}
		if !strings.Contains(string(data), "__PREFERRED_IP__") {
			errorf("template %s has no __PREFERRED_IP__ placeholder", path)
		}
	}

	if !c.Canary.Enabled && (c.Policy.MinRealSpeedMbps > 0) {
		errorf("policy.min_real_speed_mbps is set but canary is disabled, so no candidate can ever satisfy it")
	}
	if c.Canary.Enabled && c.Canary.QualityTarget != "" && c.Canary.QualityBytes <= 0 {
		warnf("canary.quality_target is set with quality_bytes=0; throughput will never be measured")
	}
	return issues
}
