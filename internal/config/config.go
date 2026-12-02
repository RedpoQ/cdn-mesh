package config

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"

	"cdnmesh/internal/canary"
	"cdnmesh/internal/model"
	"cdnmesh/internal/policy"
	"cdnmesh/internal/profile"
)

type CanaryConfig struct {
	Enabled         bool   `json:"enabled"`
	IntervalSeconds int    `json:"interval_seconds"`
	TimeoutSeconds  int    `json:"timeout_seconds"`
	Target          string `json:"target"`
	QualityTarget   string `json:"quality_target"`
	QualityBytes    int64  `json:"quality_bytes"`
	// QualityConns is how many tunnel sessions one throughput probe opens. A
	// single stream reports its congestion window, not the path: measured on one
	// candidate, one stream carried 60 Mbps where eight carried 179. It defaults
	// to 1 so a config written before this field existed keeps its cost.
	QualityConns           int `json:"quality_conns"`
	QualityIntervalSeconds int `json:"quality_interval_seconds"`
	TopK                   int `json:"top_k"`
	SweepConcurrency       int `json:"sweep_concurrency"`
	SweepBudgetSeconds     int `json:"sweep_budget_seconds"`
}

type ControllerConfig struct {
	Profile            string            `json:"profile"`
	Host               string            `json:"host"`
	Port               int               `json:"port"`
	DataDir            string            `json:"data_dir"`
	TemplatesDir       string            `json:"templates_dir"`
	UploadTokenFile    string            `json:"upload_token_file"`
	UploadTokenFiles   map[string]string `json:"upload_token_files"`
	ProbeTokenFiles    map[string]string `json:"probe_token_files"`
	ProbeTokenFile     string            `json:"probe_token_file"`
	AdminTokenFile     string            `json:"admin_token_file"`
	StatusTokenFile    string            `json:"status_token_file"`
	SubscriptionTokens map[string]string `json:"subscription_tokens"`
	VPSIDs             []string          `json:"vps_ids"`
	AllowedNetworks    []string          `json:"allowed_networks"`
	Policy             policy.Config     `json:"policy"`
	StaleAfterSeconds  int               `json:"stale_after_seconds"`
	Canary             CanaryConfig      `json:"canary"`
	// TemplateSources lets a panel stay the source of truth: the controller pulls
	// each VPS subscription and regenerates its template, so a node added or
	// rotated in 3x-ui, s-ui, sing-box or Hiddify keeps working without editing a
	// template by hand.
	TemplateSources map[string]TemplateSource `json:"template_sources,omitempty"`
}

// TemplateSource points at one VPS own subscription. Credentials stay in the URL
// or file, and only the server field is rewritten.
type TemplateSource struct {
	URL            string `json:"url,omitempty"`
	File           string `json:"file,omitempty"`
	Select         string `json:"select,omitempty"`
	Transport      string `json:"transport,omitempty"`
	IncludeDirect  bool   `json:"include_direct,omitempty"`
	MaxBytes       int64  `json:"max_bytes,omitempty"`
	RefreshSeconds int    `json:"refresh_seconds,omitempty"`
}

// DefaultTemplateRefresh is used when a source does not set its own cadence.
const DefaultTemplateRefresh = 6 * 3600

func LoadController(path string) (ControllerConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return ControllerConfig{}, err
	}
	var head struct {
		Profile string `json:"profile"`
	}
	if err := json.Unmarshal(data, &head); err != nil {
		return ControllerConfig{}, err
	}
	tier, err := profile.Resolve(head.Profile)
	if err != nil {
		return ControllerConfig{}, err
	}
	spec, err := profile.For(tier)
	if err != nil {
		return ControllerConfig{}, err
	}
	qualityTarget := ""
	if spec.Canary.QualityBytes > 0 {
		qualityTarget = "speed.cloudflare.com:80/__down?bytes=8388608"
	}
	// The tier pre-populates every cost-bearing field. Decoding the file on top
	// means an explicitly written value always wins, including an explicit zero.
	cfg := ControllerConfig{
		Profile: string(tier),
		Host:    "127.0.0.1", Port: 2098, StaleAfterSeconds: 26 * 3600,
		Policy: spec.Policy,
		Canary: CanaryConfig{
			Enabled: true, IntervalSeconds: spec.Canary.IntervalSeconds, TimeoutSeconds: 8,
			Target: "1.1.1.1:80", QualityTarget: qualityTarget,
			QualityBytes: spec.Canary.QualityBytes, QualityConns: spec.Canary.QualityConns,
			QualityIntervalSeconds: spec.Canary.QualityIntervalSeconds,
			TopK:                   spec.Canary.TopK, SweepConcurrency: spec.Canary.SweepConcurrency,
			SweepBudgetSeconds: spec.Canary.IntervalSeconds * 2 / 3,
		},
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return ControllerConfig{}, err
	}
	if cfg.Host == "" {
		cfg.Host = "127.0.0.1"
	}
	if cfg.Port == 0 {
		cfg.Port = 2098
	}
	if cfg.StaleAfterSeconds <= 0 {
		cfg.StaleAfterSeconds = 26 * 3600
	}
	// Liveness can confirm a tunnel independently of throughput measurement.
	cfg.Policy.VerifyBeforePromote = cfg.Canary.Enabled
	if err := cfg.Validate(); err != nil {
		return ControllerConfig{}, err
	}
	return cfg, nil
}

func (c ControllerConfig) Validate() error {
	if c.Host == "" || c.Port < 1 || c.Port > 65535 || c.DataDir == "" || c.TemplatesDir == "" || c.StaleAfterSeconds < 1 {
		return fmt.Errorf("invalid controller endpoint or storage paths")
	}
	if c.UploadTokenFile == "" || c.ProbeTokenFile == "" || c.AdminTokenFile == "" || c.StatusTokenFile == "" {
		return fmt.Errorf("token files are required")
	}
	if len(c.VPSIDs) == 0 {
		return fmt.Errorf("at least one vps_id is required")
	}
	seen := map[string]bool{}
	for _, id := range c.VPSIDs {
		if !model.ValidID(id) || seen[id] {
			return fmt.Errorf("invalid or duplicate vps_id")
		}
		seen[id] = true
	}
	for _, id := range c.AllowedNetworks {
		if !model.ValidID(id) {
			return fmt.Errorf("invalid allowed network")
		}
	}
	for name, files := range map[string]map[string]string{"upload_token_files": c.UploadTokenFiles, "probe_token_files": c.ProbeTokenFiles} {
		for networkID, path := range files {
			if !model.ValidID(networkID) || path == "" {
				return fmt.Errorf("invalid %s entry for %q", name, networkID)
			}
		}
	}
	for key, token := range c.SubscriptionTokens {
		parts := strings.Split(key, ":")
		if len(parts) != 2 || !model.ValidID(parts[0]) || !model.ValidID(parts[1]) || token == "" {
			return fmt.Errorf("invalid subscription token entry")
		}
	}
	for vpsID, source := range c.TemplateSources {
		if !model.ValidID(vpsID) {
			return fmt.Errorf("invalid template_sources key %q", vpsID)
		}
		if !contains(c.VPSIDs, vpsID) {
			return fmt.Errorf("template_sources has %q, which is not in vps_ids", vpsID)
		}
		if source.RefreshSeconds < 0 || (source.RefreshSeconds > 0 && source.RefreshSeconds < 300) {
			return fmt.Errorf("template_sources[%s].refresh_seconds must be 0 or at least 300", vpsID)
		}
		if (source.URL == "") == (source.File == "") {
			return fmt.Errorf("template_sources[%s] needs exactly one of url or file", vpsID)
		}
	}
	if math.IsNaN(c.Policy.MinSpeedMbps) || math.IsInf(c.Policy.MinSpeedMbps, 0) || math.IsNaN(c.Policy.Hysteresis) || math.IsInf(c.Policy.Hysteresis, 0) {
		return fmt.Errorf("invalid policy numbers")
	}
	if c.Canary.IntervalSeconds < 30 || c.Canary.TimeoutSeconds < 2 || c.Canary.TimeoutSeconds > 30 {
		return fmt.Errorf("invalid canary timing")
	}
	if c.Canary.TopK < 1 || c.Canary.TopK > 16 {
		return fmt.Errorf("canary top_k must be between 1 and 16")
	}
	if c.Canary.QualityBytes < 0 || c.Canary.QualityBytes > 64*1024*1024 || (c.Canary.QualityTarget != "" && c.Canary.QualityBytes < 64*1024) {
		return fmt.Errorf("canary quality_bytes must be between 64KiB and 64MiB")
	}
	if c.Canary.QualityConns < 1 || c.Canary.QualityConns > 8 {
		return fmt.Errorf("canary quality_conns must be between 1 and 8")
	}
	if c.Canary.QualityIntervalSeconds < c.Canary.IntervalSeconds || c.Canary.QualityIntervalSeconds > 86400 {
		return fmt.Errorf("canary quality_interval_seconds must be at least interval_seconds and at most 24h")
	}
	if c.Canary.SweepConcurrency < 1 || c.Canary.SweepConcurrency > 8 {
		return fmt.Errorf("canary sweep_concurrency must be between 1 and 8")
	}
	// A verification that expires before the next liveness probe would hold every
	// promotion forever and then release it on evidence nobody asked for.
	if c.Policy.VerifyBeforePromote && c.Policy.VerifyMaxAgeSeconds <= c.Canary.IntervalSeconds {
		return fmt.Errorf("policy verify_max_age_seconds must exceed canary interval_seconds")
	}
	if c.Canary.SweepBudgetSeconds < 1 || c.Canary.SweepBudgetSeconds > c.Canary.IntervalSeconds {
		return fmt.Errorf("canary sweep_budget_seconds must be at least 1 and at most interval_seconds")
	}
	if c.Canary.QualityTarget != "" {
		if _, err := canary.ParseTarget(c.Canary.QualityTarget); err != nil {
			return fmt.Errorf("invalid canary quality_target: %w", err)
		}
	}
	if c.Policy.MinRealSpeedMbps > 0 {
		if !c.Canary.Enabled {
			return fmt.Errorf("min_real_speed_mbps requires canary.enabled")
		}
		if c.Canary.QualityTarget == "" {
			return fmt.Errorf("min_real_speed_mbps requires canary.quality_target")
		}
	}
	return c.Policy.Validate()
}

func contains(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

func ReadToken(path string) (string, error) {
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return "", err
	}
	token := strings.TrimSpace(string(data))
	if token == "" {
		return "", os.ErrInvalid
	}
	return token, nil
}
