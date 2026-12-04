//go:build !router_only

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"cdnmesh/internal/canary"
	"cdnmesh/internal/config"
	"cdnmesh/internal/controller"
	"cdnmesh/internal/httpserver"
	"cdnmesh/internal/model"
	"cdnmesh/internal/nodespec"
)

const usage = "usage: cdn-mesh <controller|preflight|discover|template|canary|quality|router|status|doctor|explain|republish|pause|pin|rollback|resume|version>"

func runOther(args []string) error {
	switch args[0] {
	case "controller":
		return controllerCmd(args[1:])
	case "discover":
		return discoverCmd(args[1:])
	case "template":
		return templateCmd(args[1:])
	case "canary":
		return canaryCmd(args[1:])
	case "quality":
		return qualityCmd(args[1:])
	case "status":
		return statusCmd(args[1:])
	case "doctor":
		return doctorCmd(args[1:])
	case "explain":
		return explainCmd(args[1:])
	case "republish":
		return adminTargetCmd("republish", args[1:], false)
	case "pause":
		return adminTargetCmd("pause", args[1:], false)
	case "pin":
		return adminTargetCmd("pin", args[1:], true)
	case "rollback":
		return rollbackCmd(args[1:])
	case "sync":
		return syncCmd(args[1:])
	case "resume":
		return resumeCmd(args[1:])
	default:
		return errors.New("unknown command")
	}
}

func controllerCmd(args []string) error {
	fs := flag.NewFlagSet("controller", flag.ContinueOnError)
	configPath := fs.String("config", "", "controller config JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := config.LoadController(*configPath)
	if err != nil {
		return err
	}
	app, err := controller.New(cfg)
	if err != nil {
		return err
	}
	defer app.Close()
	server := &http.Server{
		Addr: fmt.Sprintf("%s:%d", cfg.Host, cfg.Port), Handler: httpserver.New(app),
		ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second,
	}
	fmt.Printf("cdn-mesh controller listening on %s\n", server.Addr)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	errCh := make(chan error, 1)
	go func() { errCh <- server.ListenAndServe() }()
	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return server.Shutdown(shutdownCtx)
	}
}

func discoverCmd(args []string) error {
	fs := flag.NewFlagSet("discover", flag.ContinueOnError)
	sourceFile := fs.String("source-file", "", "subscription/template file")
	sourceStdin := fs.Bool("source-stdin", false, "read source from stdin")
	jsonOut := fs.Bool("json", true, "JSON output")
	selectIDs := fs.String("select", "", "comma-separated CDN node IDs")
	profile := fs.String("profile", "", "profile ID for selection file")
	out := fs.String("out", "", "selection output file")
	if err := fs.Parse(args); err != nil {
		return err
	}
	var data []byte
	var err error
	if *sourceStdin {
		data, err = io.ReadAll(io.LimitReader(os.Stdin, 4*1024*1024))
	} else {
		data, err = os.ReadFile(*sourceFile)
	}
	if err != nil {
		return err
	}
	result, err := nodespec.Parse(data)
	if err != nil {
		return err
	}
	if *selectIDs != "" {
		if *profile == "" || !model.ValidID(*profile) || *out == "" {
			return errors.New("--select requires --profile and --out")
		}
		selected, err := selectNodes(result, *selectIDs)
		if err != nil {
			return err
		}
		selection := map[string]any{"profile": *profile, "source_format": result.Format, "nodes": selected}
		if err := writeJSONFile(*out, selection); err != nil {
			return err
		}
		return printJSON(map[string]any{"selected": selected, "selection_file": *out}, *jsonOut)
	}
	if *jsonOut {
		return printJSON(result, true)
	}
	fmt.Printf("format: %s\n", result.Format)
	for _, node := range result.Nodes {
		fmt.Printf("%s  %-18s  %-24s  %s:%d  %s\n", node.ID, node.Class, node.Name, node.Server, node.Port, node.Reason)
	}
	return nil
}

func templateCmd(args []string) error {
	fs := flag.NewFlagSet("template", flag.ContinueOnError)
	sourceFile := fs.String("source-file", "", "Clash subscription/template file")
	selectIDs := fs.String("select", "", "comma-separated CDN node IDs")
	profile := fs.String("profile", "", "profile ID")
	out := fs.String("out", "", "output template path")
	includeDirect := fs.Bool("include-direct", false, "preserve direct-only nodes")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *selectIDs == "" || *profile == "" || !model.ValidID(*profile) || *out == "" {
		return errors.New("--select, --profile, and --out are required")
	}
	data, err := os.ReadFile(*sourceFile)
	if err != nil {
		return err
	}
	ids := strings.Split(*selectIDs, ",")
	for i := range ids {
		ids[i] = strings.TrimSpace(ids[i])
	}
	rendered, err := nodespec.RenderClash(data, ids, *includeDirect)
	if err != nil {
		return err
	}
	if err := writePrivateFile(*out, rendered); err != nil {
		return err
	}
	return printJSON(map[string]any{"profile": *profile, "template_file": *out, "include_direct": *includeDirect}, true)
}

func selectNodes(result nodespec.Result, raw string) ([]nodespec.PublicNode, error) {
	wanted := map[string]bool{}
	for _, id := range strings.Split(raw, ",") {
		id = strings.TrimSpace(id)
		if id != "" {
			wanted[id] = true
		}
	}
	var selected []nodespec.PublicNode
	for _, node := range result.Nodes {
		if wanted[node.ID] {
			if node.Class != nodespec.CDNOK {
				return nil, fmt.Errorf("node %s is not CDN compatible", node.ID)
			}
			selected = append(selected, node)
			delete(wanted, node.ID)
		}
	}
	if len(wanted) > 0 {
		return nil, fmt.Errorf("unknown node selection")
	}
	return selected, nil
}

func writeJSONFile(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return writePrivateFile(path, data)
}

func writePrivateFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".selection-")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(name, 0o600); err != nil {
		return err
	}
	return os.Rename(name, path)
}

func canaryCmd(args []string) error {
	fs := flag.NewFlagSet("canary", flag.ContinueOnError)
	templatePath := fs.String("template", "", "VPS-side Clash template")
	ip := fs.String("ip", "", "candidate Cloudflare IP")
	target := fs.String("target", "1.1.1.1:80", "TCP target through the proxy")
	timeout := fs.Int("timeout", 8, "timeout seconds")
	mode := fs.String("mode", "", "override XHTTP mode")
	http1 := fs.Bool("http1", false, "force HTTP/1.1")
	if err := fs.Parse(args); err != nil {
		return err
	}
	selected, err := canaryNode(*templatePath, *mode, *http1)
	if err != nil {
		return err
	}
	result := canary.Probe(context.Background(), selected, *ip, *target, time.Duration(*timeout)*time.Second)
	return printJSON(canaryResult(result), true)
}

func canaryResult(result canary.Result) map[string]any {
	return map[string]any{
		"success": result.Success, "latency_ms": result.LatencyMS,
		"handshake_ms": result.HandshakeMS, "ttfb_ms": result.TTFBMS,
		"throughput_mbps": result.ThroughputMbps, "bytes": result.Bytes,
		"stage": result.Stage, "error": result.Error,
	}
}

// qualityCmd pulls real traffic through a candidate's tunnel so you can see the
// throughput the node actually delivers, not just whether it answers.
func qualityCmd(args []string) error {
	fs := flag.NewFlagSet("quality", flag.ContinueOnError)
	templatePath := fs.String("template", "", "VPS-side Clash template")
	ip := fs.String("ip", "", "candidate Cloudflare IP")
	target := fs.String("target", "speed.cloudflare.com:80/__down?bytes=1048576", "endpoint reached through the tunnel")
	bytes := fs.Int64("bytes", 1048576, "payload bytes pulled through the tunnel")
	against := fs.String("against", "", "compare with a second candidate IP from this network")
	rounds := fs.Int("rounds", 3, "alternating comparison rounds per IP")
	timeout := fs.Int("timeout", 20, "timeout seconds")
	mode := fs.String("mode", "", "override XHTTP mode")
	http1 := fs.Bool("http1", false, "force HTTP/1.1")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *ip == "" {
		return errors.New("--ip is required")
	}
	parsed, err := canary.ParseTarget(*target)
	if err != nil {
		return err
	}
	selected, err := canaryNode(*templatePath, *mode, *http1)
	if err != nil {
		return err
	}
	measure := func(candidate string) canary.Result {
		return canary.Measure(context.Background(), selected, candidate, parsed, time.Duration(*timeout)*time.Second, *bytes)
	}
	if *against == "" {
		return printJSON(canaryResult(measure(*ip)), true)
	}
	first, firstErr := netip.ParseAddr(*ip)
	second, secondErr := netip.ParseAddr(*against)
	if firstErr != nil || secondErr != nil || !first.Is4() || !second.Is4() || first == second {
		return errors.New("comparison requires two distinct IPv4 candidates")
	}
	if *rounds < 2 || *rounds > 9 || *bytes < 64*1024 || *bytes > 8*1024*1024 || *timeout < 1 || *timeout > 30 {
		return errors.New("comparison requires 2–9 rounds, 64 KiB–8 MiB per probe, and a 1–30 second timeout")
	}
	return printJSON(map[string]any{
		"rounds_per_ip": *rounds, "max_payload_bytes": *bytes * int64(*rounds) * 2,
		"candidates": compareQuality([2]string{*ip, *against}, *rounds, measure),
	}, true)
}

type qualityComparison struct {
	IP                   string  `json:"ip"`
	Successes            int     `json:"successes"`
	Failures             int     `json:"failures"`
	MedianTTFBMS         float64 `json:"median_ttfb_ms,omitempty"`
	MedianThroughputMbps float64 `json:"median_throughput_mbps,omitempty"`
}

func compareQuality(ips [2]string, rounds int, measure func(string) canary.Result) [2]qualityComparison {
	reports := [2]qualityComparison{{IP: ips[0]}, {IP: ips[1]}}
	var latencies, speeds [2][]float64
	for round := 0; round < rounds; round++ {
		// Alternate which candidate goes first so a short change in link load
		// is less likely to consistently favour one of them.
		for offset := 0; offset < len(ips); offset++ {
			i := (round + offset) % len(ips)
			result := measure(ips[i])
			if !result.Success {
				reports[i].Failures++
				continue
			}
			reports[i].Successes++
			latencies[i] = append(latencies[i], result.TTFBMS)
			speeds[i] = append(speeds[i], result.ThroughputMbps)
		}
	}
	for i := range reports {
		reports[i].MedianTTFBMS = comparisonMedian(latencies[i])
		reports[i].MedianThroughputMbps = comparisonMedian(speeds[i])
	}
	return reports
}

func comparisonMedian(samples []float64) float64 {
	if len(samples) == 0 {
		return 0
	}
	slices.Sort(samples)
	return (samples[(len(samples)-1)/2] + samples[len(samples)/2]) / 2
}

func canaryNode(templatePath, mode string, http1 bool) (nodespec.NodeSpec, error) {
	if templatePath == "" {
		return nodespec.NodeSpec{}, errors.New("--template is required")
	}
	data, err := os.ReadFile(templatePath)
	if err != nil {
		return nodespec.NodeSpec{}, err
	}
	_, nodes, err := nodespec.ParseNodes(data)
	if err != nil {
		return nodespec.NodeSpec{}, err
	}
	var selected []nodespec.NodeSpec
	for _, node := range nodes {
		if node.Class == nodespec.CDNOK && node.Protocol == "vless" && node.Transport == "xhttp" {
			selected = append(selected, node)
		}
	}
	if len(selected) != 1 {
		return nodespec.NodeSpec{}, errors.New("template must contain exactly one VLESS XHTTP node")
	}
	if mode != "" {
		selected[0].Mode = mode
	}
	if http1 {
		selected[0].ALPN = []string{"http/1.1"}
	}
	return selected[0], nil
}

func statusCmd(args []string) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	configPath := fs.String("config", "", "controller config JSON")
	jsonOut := fs.Bool("json", false, "JSON output")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := config.LoadController(*configPath)
	if err != nil {
		return err
	}
	token, err := config.ReadToken(cfg.StatusTokenFile)
	if err != nil {
		return err
	}
	body, err := adminRequest(cfg, "/status", http.MethodGet, token, nil)
	if err != nil {
		return err
	}
	if *jsonOut {
		return printJSON(body, true)
	}
	return printStatusHuman(body)
}

func printLint(cfg config.ControllerConfig) int {
	failures := 0
	for _, issue := range config.Lint(cfg) {
		label := "[WARN]"
		if issue.Level == "error" {
			label = "[ERROR]"
			failures++
		}
		fmt.Printf("%s %s\n", label, issue.Text)
	}
	if failures == 0 {
		fmt.Printf("[OK] local configuration files\n")
	}
	return failures
}

func doctorCmd(args []string) error {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	configPath := fs.String("config", "", "controller config JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := config.LoadController(*configPath)
	if err != nil {
		return err
	}
	_, err = adminRequest(cfg, "/healthz", http.MethodGet, "", nil)
	if err != nil {
		return fmt.Errorf("controller health: %w", err)
	}
	fmt.Println("[OK] controller health")
	token, err := config.ReadToken(cfg.StatusTokenFile)
	if err != nil {
		return err
	}
	status, err := adminRequest(cfg, "/status", http.MethodGet, token, nil)
	if err != nil {
		return fmt.Errorf("controller status: %w", err)
	}
	localFailures := printLint(cfg)
	stale, pending, overridden, starved, blocked := 0, 0, 0, 0, 0
	if root, ok := status.(map[string]any); ok {
		if storage, ok := root["storage"].(map[string]any); ok {
			fmt.Printf("[OK] storage networks=%v subscriptions=%v\n", storage["networks"], storage["subscriptions"])
		}
		if entries, ok := root["networks"].([]any); ok {
			for _, item := range entries {
				entry, _ := item.(map[string]any)
				if entry["stale"] == true {
					stale++
				}
				if entry["pending"] != nil {
					pending++
				}
				if mode, _ := entry["mode"].(string); mode != "" && mode != "auto" {
					overridden++
				}
				if eligible, ok := entry["eligible"].(float64); ok && eligible == 0 && entry["active_ip"] == nil {
					starved++
				}
				if entry["waiting_candidate"] == true {
					blocked++
				}
			}
			fmt.Printf("[OK] policy entries=%d\n", len(entries))
		}
	}
	if starved > 0 {
		fmt.Printf("[WARN] %d target(s) have no eligible candidate: check min_speed_mbps, max_loss and validation\n", starved)
	}
	if blocked > 0 {
		fmt.Printf("[WARN] %d target(s) are serving a failing candidate while a healthy one is available: pause or pin froze the route, use resume to hand control back\n", blocked)
	}
	if stale > 0 {
		fmt.Printf("[WARN] stale measurements=%d\n", stale)
	} else {
		fmt.Println("[OK] measurements fresh")
	}
	if pending > 0 {
		fmt.Printf("[WARN] pending actions=%d\n", pending)
	}
	if overridden > 0 {
		fmt.Printf("[WARN] %d target(s) frozen by an operator (pause, pin or manual rollback); use resume to hand control back\n", overridden)
	}
	if localFailures > 0 {
		return fmt.Errorf("%d configuration problem(s) must be fixed before publication works", localFailures)
	}
	return nil
}

func explainCmd(args []string) error {
	fs := flag.NewFlagSet("explain", flag.ContinueOnError)
	configPath := fs.String("config", "", "controller config JSON")
	network := fs.String("network", "", "network ID")
	vps := fs.String("vps", "", "VPS ID")
	jsonOut := fs.Bool("json", false, "JSON output")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := config.LoadController(*configPath)
	if err != nil {
		return err
	}
	token, err := config.ReadToken(cfg.StatusTokenFile)
	if err != nil {
		return err
	}
	body, err := adminRequest(cfg, "/status", http.MethodGet, token, nil)
	if err != nil {
		return err
	}
	entry, err := findStatusEntry(body, *network, *vps)
	if err != nil {
		return err
	}
	if *jsonOut {
		return printJSON(entry, true)
	}
	fmt.Printf("network=%s vps=%s active=%s version=%v\n", entry["network_id"], entry["vps_id"], entry["active_ip"], entry["decision_version"])
	if mode, _ := entry["mode"].(string); mode != "" && mode != "auto" {
		fmt.Printf("mode: %s\n", mode)
	}
	if held, ok := entry["verify_pending"].(map[string]any); ok && held != nil {
		fmt.Printf("held for real-path confirmation: ip=%v reason=%v since=%v\n", held["ip"], held["reason"], held["since"])
	}
	fmt.Println("candidates:")
	if candidates, ok := entry["candidates"].([]any); ok {
		for _, item := range candidates {
			candidate, _ := item.(map[string]any)
			fmt.Println(explainLine(candidate, time.Now()))
		}
	}
	if eligible, ok := entry["eligible"].(float64); ok {
		fmt.Printf("eligible candidates: %d of %v\n", int(eligible), entry["candidate_count"])
	}
	return nil
}

// explainLine renders one candidate the way the engine saw it. The number that
// decides a route is the standing, so it leads; the raw window and the newest
// sample follow so a capped score reads as capped instead of looking wrong.
func explainLine(candidate map[string]any, now time.Time) string {
	number := func(key string) float64 {
		value, _ := candidate[key].(float64)
		return value
	}
	client := number("speed_mbps")
	window := number("window_mbps")
	standing := number("standing_mbps")

	clientText := fmt.Sprintf("client=%6.2f", client)
	// Only call it capped when the window would have changed the outcome; a one
	// percent difference is noise, not a story about a collapsed sample.
	if window > client*1.15 {
		clientText = fmt.Sprintf("client=%6.2f (window %6.2f capped)", client, window)
	}
	realText := "real=     -"
	if speed := number("real_speed_mbps"); speed > 0 {
		realText = fmt.Sprintf("real=%6.2f", speed)
	}
	pathText := ""
	if latency := number("probe_latency_ms"); latency > 0 {
		pathText = fmt.Sprintf(" path=%5.1fms", latency)
	}
	if failures := number("client_path_failures"); failures > 0 {
		pathText += fmt.Sprintf(" client-fail=%d", int(failures))
	}
	ageText := ""
	if stamp, ok := candidate["last_seen"].(string); ok && stamp != "" {
		if at, err := time.Parse(time.RFC3339Nano, stamp); err == nil {
			ageText = " seen=" + humanAge(now.Sub(at))
		}
	}
	return fmt.Sprintf("  %-16s %-9s standing=%7.2f  %s  %s loss=%4.2f %5.1fms%s%s%s",
		candidate["ip"], candidate["status"], standing, clientText, realText,
		number("loss"), number("latency_ms"), pathText, ageText, coloText(candidate))
}

func coloText(candidate map[string]any) string {
	colo, _ := candidate["colo"].(string)
	if colo == "" {
		return ""
	}
	return " " + colo
}

func humanAge(age time.Duration) string {
	switch {
	case age < time.Minute:
		return "now"
	case age < time.Hour:
		return fmt.Sprintf("%dm", int(age.Minutes()))
	case age < 48*time.Hour:
		return fmt.Sprintf("%dh", int(age.Hours()))
	default:
		return fmt.Sprintf("%dd", int(age.Hours()/24))
	}
}

func adminTargetCmd(action string, args []string, withIP bool) error {
	fs := flag.NewFlagSet(action, flag.ContinueOnError)
	configPath := fs.String("config", "", "controller config JSON")
	network := fs.String("network", "", "network ID")
	vps := fs.String("vps", "", "VPS ID")
	ip := fs.String("ip", "", "candidate IP to pin")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *network == "" || *vps == "" || (withIP && *ip == "") {
		return errors.New("--network and --vps are required")
	}
	cfg, err := config.LoadController(*configPath)
	if err != nil {
		return err
	}
	token, err := config.ReadToken(cfg.AdminTokenFile)
	if err != nil {
		return err
	}
	payloadMap := map[string]any{"network_id": *network, "vps_id": *vps}
	if withIP {
		payloadMap["ip"] = *ip
	}
	payload, _ := json.Marshal(payloadMap)
	body, err := adminRequest(cfg, "/admin/"+action, http.MethodPost, token, payload)
	if err != nil {
		return err
	}
	return printJSON(body, true)
}

func printStatusHuman(body any) error {
	root, ok := body.(map[string]any)
	if !ok {
		return errors.New("invalid status response")
	}
	entries, _ := root["networks"].([]any)
	if len(entries) == 0 {
		fmt.Println("no policy states yet")
		return nil
	}
	fmt.Printf("%-16s %-6s %-18s %-6s %-14s %-12s %s\n", "NETWORK", "VPS", "ACTIVE IP", "VER", "LAST SEEN", "STATE", "OVERRIDE")
	for _, item := range entries {
		entry, _ := item.(map[string]any)
		state := "ok"
		if entry["stale"] == true {
			state = "STALE"
		}
		if entry["pending"] != nil {
			state = "PENDING"
		}
		override := ""
		if mode, _ := entry["mode"].(string); mode != "" && mode != "auto" {
			override = mode
		}
		fmt.Printf("%-16s %-6s %-18v %-6v %-14s %-12s %s\n", entry["network_id"], entry["vps_id"], entry["active_ip"], entry["decision_version"], formatAgo(entry["last_measurement_at"]), state, override)
	}
	return nil
}

func findStatusEntry(body any, networkID, vpsID string) (map[string]any, error) {
	root, ok := body.(map[string]any)
	if !ok {
		return nil, errors.New("invalid status response")
	}
	entries, _ := root["networks"].([]any)
	var matched []map[string]any
	for _, item := range entries {
		entry, _ := item.(map[string]any)
		if networkID != "" && entry["network_id"] != networkID {
			continue
		}
		if vpsID != "" && entry["vps_id"] != vpsID {
			continue
		}
		matched = append(matched, entry)
	}
	if len(matched) != 1 {
		return nil, errors.New("status entry not found or ambiguous")
	}
	return matched[0], nil
}

func formatAgo(value any) string {
	text, _ := value.(string)
	if text == "" {
		return "never"
	}
	parsed, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		return "unknown"
	}
	delta := time.Since(parsed)
	if delta < time.Minute {
		return "just now"
	}
	if delta < time.Hour {
		return fmt.Sprintf("%dm ago", int(delta.Minutes()))
	}
	return fmt.Sprintf("%dh ago", int(delta.Hours()))
}

func rollbackCmd(args []string) error {
	fs := flag.NewFlagSet("rollback", flag.ContinueOnError)
	configPath := fs.String("config", "", "controller config JSON")
	network := fs.String("network", "", "network ID")
	vps := fs.String("vps", "", "VPS ID")
	version := fs.Int("version", 0, "subscription version")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := config.LoadController(*configPath)
	if err != nil {
		return err
	}
	token, err := config.ReadToken(cfg.AdminTokenFile)
	if err != nil {
		return err
	}
	payload, _ := json.Marshal(map[string]any{"network_id": *network, "vps_id": *vps, "version": *version})
	body, err := adminRequest(cfg, "/admin/rollback", http.MethodPost, token, payload)
	if err != nil {
		return err
	}
	return printJSON(body, true)
}

// syncCmd asks the controller to pull its template sources now.
func syncCmd(args []string) error {
	fs := flag.NewFlagSet("sync", flag.ContinueOnError)
	configPath := fs.String("config", "", "controller config JSON")
	vpsID := fs.String("vps", "", "only this VPS")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := config.LoadController(*configPath)
	if err != nil {
		return err
	}
	token, err := config.ReadToken(cfg.AdminTokenFile)
	if err != nil {
		return err
	}
	payloadMap := map[string]any{}
	if *vpsID != "" {
		payloadMap["vps_id"] = *vpsID
	}
	payload, _ := json.Marshal(payloadMap)
	body, err := adminRequest(cfg, "/admin/sync", http.MethodPost, token, payload)
	if err != nil {
		return err
	}
	return printJSON(body, true)
}

func resumeCmd(args []string) error {
	fs := flag.NewFlagSet("resume", flag.ContinueOnError)
	configPath := fs.String("config", "", "controller config JSON")
	network := fs.String("network", "", "network ID")
	vps := fs.String("vps", "", "VPS ID")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := config.LoadController(*configPath)
	if err != nil {
		return err
	}
	token, err := config.ReadToken(cfg.AdminTokenFile)
	if err != nil {
		return err
	}
	payload, _ := json.Marshal(map[string]any{"network_id": *network, "vps_id": *vps})
	_, err = adminRequest(cfg, "/admin/resume", http.MethodPost, token, payload)
	return err
}

func adminRequest(cfg config.ControllerConfig, path, method, token string, payload []byte) (any, error) {
	host := cfg.Host
	if host == "0.0.0.0" || host == "" {
		host = "127.0.0.1"
	}
	req, err := http.NewRequest(method, fmt.Sprintf("http://%s:%d%s", host, cfg.Port, path), bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1024*1024))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		return nil, errors.New(strings.TrimSpace(string(data)))
	}
	var result any
	if err := json.Unmarshal(data, &result); err != nil {
		return nil, err
	}
	return result, nil
}
