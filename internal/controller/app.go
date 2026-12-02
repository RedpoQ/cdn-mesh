package controller

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"cdnmesh/internal/build"
	"cdnmesh/internal/canary"
	"cdnmesh/internal/config"
	"cdnmesh/internal/ingest"
	"cdnmesh/internal/model"
	"cdnmesh/internal/nodespec"
	"cdnmesh/internal/observer"
	"cdnmesh/internal/policy"
	"cdnmesh/internal/projection"
	"cdnmesh/internal/storage"
	"cdnmesh/internal/subsync"
)

type App struct {
	Config             config.ControllerConfig
	Store              *storage.Store
	Policy             *policy.Engine
	Projector          *projection.Projector
	Observer           *observer.Observer
	Ingest             *ingest.Service
	UploadToken        string
	ProbeToken         string
	UploadTokens       map[string]string
	ProbeTokens        map[string]string
	AdminToken         string
	StatusToken        string
	SubscriptionTokens map[string]string
	AllowedNetworks    map[string]bool
	AllowedVPSs        map[string]bool
	locksMu            sync.Mutex
	locks              map[string]*sync.Mutex
	nodeSpecs          atomic.Value
	CanaryDisabled     string
	templateSources    map[string]config.TemplateSource
	templateMu         sync.Mutex
	templateClient     *http.Client
	syncCancel         context.CancelFunc
	syncWG             sync.WaitGroup
	canaryTarget       canary.Target
	qualityTarget      canary.Target
	canaryCtx          context.Context
	canaryCancel       context.CancelFunc
	canaryMu           sync.Mutex
	canaryWG           sync.WaitGroup
	pendingRetried     atomic.Int64
	pendingFailed      atomic.Int64
	sweepProbed        atomic.Int64
	sweepSkipped       atomic.Int64
	verifyInFlight     sync.Map
	measure            func(context.Context, nodespec.NodeSpec, string, canary.Target, time.Duration, int64) canary.Result
}

func New(cfg config.ControllerConfig) (*App, error) {
	if cfg.StaleAfterSeconds == 0 {
		cfg.StaleAfterSeconds = 26 * 3600
	}
	if cfg.Canary.IntervalSeconds == 0 {
		cfg.Canary.IntervalSeconds = 300
	}
	if cfg.Canary.TimeoutSeconds == 0 {
		cfg.Canary.TimeoutSeconds = 8
	}
	if cfg.Canary.Target == "" {
		cfg.Canary.Target = "1.1.1.1:80"
	}
	if cfg.Canary.TopK == 0 {
		cfg.Canary.TopK = 3
	}
	if cfg.Canary.QualityBytes == 0 && cfg.Canary.QualityTarget != "" {
		cfg.Canary.QualityBytes = 2 * 1024 * 1024
	}
	if cfg.Canary.QualityIntervalSeconds == 0 {
		cfg.Canary.QualityIntervalSeconds = 1800
	}
	if cfg.Canary.SweepConcurrency == 0 {
		cfg.Canary.SweepConcurrency = 2
	}
	if cfg.Canary.QualityConns == 0 {
		cfg.Canary.QualityConns = 1
	}
	if cfg.Canary.SweepBudgetSeconds == 0 {
		// Finish well inside the ticker so sweeps do not queue behind each other.
		cfg.Canary.SweepBudgetSeconds = cfg.Canary.IntervalSeconds * 2 / 3
		if cfg.Canary.SweepBudgetSeconds < 30 {
			cfg.Canary.SweepBudgetSeconds = 30
		}
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	store, err := storage.New(cfg.DataDir, 0)
	if err != nil {
		return nil, err
	}
	upload, err := config.ReadToken(cfg.UploadTokenFile)
	if err != nil {
		return nil, err
	}
	probe, err := config.ReadToken(cfg.ProbeTokenFile)
	if err != nil {
		return nil, err
	}
	uploadTokens, err := readTokenSet(cfg.UploadTokenFiles)
	if err != nil {
		return nil, err
	}
	probeTokens, err := readTokenSet(cfg.ProbeTokenFiles)
	if err != nil {
		return nil, err
	}
	admin, err := config.ReadToken(cfg.AdminTokenFile)
	if err != nil {
		return nil, err
	}
	status, err := config.ReadToken(cfg.StatusTokenFile)
	if err != nil {
		return nil, err
	}
	allowed := map[string]bool{}
	for _, network := range cfg.AllowedNetworks {
		allowed[network] = true
	}
	allowedVPS := map[string]bool{}
	for _, vpsID := range cfg.VPSIDs {
		allowedVPS[vpsID] = true
	}
	engine := policy.New(store, cfg.Policy, nil)
	engine.CompareTunnelThroughput = cfg.Canary.Enabled && cfg.Canary.QualityTarget != ""
	projector := projection.New(store, cfg.TemplatesDir, nil)
	// Panel-backed sources are written before the templates are validated, so a
	// fresh deployment does not need a hand-made template just to start.
	bootstrapClient := &http.Client{Timeout: 30 * time.Second}
	bootstrapChanged := map[string]bool{}
	if len(cfg.TemplateSources) > 0 {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		for vpsID, source := range cfg.TemplateSources {
			result, syncErr := subsync.Sync(ctx, vpsID, subsync.Source{
				URL: source.URL, File: source.File, Select: source.Select,
				Transport: source.Transport, IncludeDirect: source.IncludeDirect, MaxBytes: source.MaxBytes,
			}, cfg.TemplatesDir, bootstrapClient)
			if syncErr != nil {
				log.Printf("bootstrap template sync vps=%s failed: %v", vpsID, syncErr)
				continue
			}
			log.Printf("bootstrap template vps=%s format=%s changed=%v", vpsID, result.Format, result.Changed)
			bootstrapChanged[vpsID] = result.Changed
		}
		cancel()
	}
	if err := projector.ValidateTemplates(cfg.VPSIDs); err != nil {
		return nil, err
	}
	ingestService, err := ingest.New(store, 5*time.Minute)
	if err != nil {
		return nil, err
	}
	app := &App{
		Config: cfg, Store: store,
		Policy: engine, Projector: projector,
		Observer:    &observer.Observer{Store: store, Policy: engine, Version: build.Version, StaleAfter: time.Duration(cfg.StaleAfterSeconds) * time.Second},
		Ingest:      ingestService,
		UploadToken: upload, ProbeToken: probe, AdminToken: admin, StatusToken: status,
		UploadTokens: uploadTokens, ProbeTokens: probeTokens,
		SubscriptionTokens: cfg.SubscriptionTokens, AllowedNetworks: allowed, AllowedVPSs: allowedVPS,
		locks: map[string]*sync.Mutex{}, measure: canary.Measure,
	}
	if err := app.RecoverPending(); err != nil {
		return nil, err
	}
	if cfg.Canary.Enabled {
		target, err := canary.ParseTarget(cfg.Canary.Target)
		if err != nil {
			return nil, err
		}
		app.canaryTarget = target
		if cfg.Canary.QualityTarget != "" {
			qualityTarget, err := canary.ParseTarget(cfg.Canary.QualityTarget)
			if err != nil {
				return nil, err
			}
			app.qualityTarget = qualityTarget
		}
		nodes, err := app.loadCanaryNodes()
		if err != nil {
			// A template that does not expose exactly one VLESS XHTTP node cannot
			// support real-path probing. Refusing to start would brick otherwise
			// working installs, so degrade loudly instead - unless a real-path gate
			// was requested, in which case nothing could ever be promoted.
			if cfg.Policy.VerifyBeforePromote || cfg.Policy.MinRealSpeedMbps > 0 {
				return nil, fmt.Errorf("real-path verification needs a canary-capable template: %w", err)
			}
			log.Printf("real-path probing disabled: %v", err)
			app.CanaryDisabled = err.Error()
		} else {
			app.nodeSpecs.Store(nodes)
			app.startCanary()
		}
	}
	if len(cfg.TemplateSources) > 0 {
		app.templateSources = cfg.TemplateSources
		app.templateClient = bootstrapClient
		for vpsID, changed := range bootstrapChanged {
			if changed {
				if err := app.republishForVPS(vpsID); err != nil {
					log.Printf("republish after template change vps=%s failed: %v", vpsID, err)
				}
			}
		}
		app.startTemplateSync()
	}
	return app, nil
}

// canaryNodes returns the specs currently used for probing. They are replaced
// when a template is regenerated, so probes never use credentials a panel has
// already retired.
func (a *App) canaryNodes() map[string]nodespec.NodeSpec {
	value, _ := a.nodeSpecs.Load().(map[string]nodespec.NodeSpec)
	return value
}

// startTemplateSync keeps panel-backed templates fresh. Each source refreshes on
// its own cadence; the ticker only wakes the loop.
func (a *App) startTemplateSync() {
	ctx, cancel := context.WithCancel(context.Background())
	a.syncCancel = cancel
	a.syncWG.Add(1)
	go func() {
		defer a.syncWG.Done()
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		last := map[string]time.Time{}
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				due := ""
				for vpsID, source := range a.templateSources {
					interval := time.Duration(source.RefreshSeconds) * time.Second
					if interval <= 0 {
						interval = config.DefaultTemplateRefresh * time.Second
					}
					if now.Sub(last[vpsID]) >= interval {
						last[vpsID] = now
						due = vpsID
						break
					}
				}
				if due == "" {
					continue
				}
				if _, err := a.syncTemplates(ctx, due); err != nil {
					log.Printf("template sync vps=%s failed: %v", due, err)
				}
			}
		}
	}()
}

func (a *App) loadCanaryNodes() (map[string]nodespec.NodeSpec, error) {
	result := map[string]nodespec.NodeSpec{}
	for _, vpsID := range a.Config.VPSIDs {
		data, err := os.ReadFile(filepath.Join(a.Config.TemplatesDir, vpsID+".yaml"))
		if err != nil {
			return nil, err
		}
		_, nodes, err := nodespec.ParseNodes(data)
		if err != nil {
			return nil, err
		}
		var matches []nodespec.NodeSpec
		for _, node := range nodes {
			if node.Class == nodespec.CDNOK && node.Protocol == "vless" && node.Transport == "xhttp" {
				matches = append(matches, node)
			}
		}
		if len(matches) != 1 {
			return nil, fmt.Errorf("canary requires exactly one VLESS XHTTP node for %s", vpsID)
		}
		result[vpsID] = matches[0]
	}
	return result, nil
}

func (a *App) startCanary() {
	ctx, cancel := context.WithCancel(context.Background())
	a.canaryCtx, a.canaryCancel = ctx, cancel
	a.canaryWG.Add(1)
	go func() {
		defer a.canaryWG.Done()
		a.runHealthSweep(ctx)
		if a.Config.Canary.QualityTarget != "" {
			a.runQualitySweep(ctx)
		}
		health := time.NewTicker(time.Duration(a.Config.Canary.IntervalSeconds) * time.Second)
		defer health.Stop()
		var quality *time.Ticker
		var qualityCh <-chan time.Time
		if a.Config.Canary.QualityTarget != "" {
			quality = time.NewTicker(time.Duration(a.Config.Canary.QualityIntervalSeconds) * time.Second)
			qualityCh = quality.C
			defer quality.Stop()
		}
		for {
			select {
			case <-ctx.Done():
				return
			case <-health.C:
				a.runHealthSweep(ctx)
			case <-qualityCh:
				a.runQualitySweep(ctx)
			}
		}
	}()
}

// runHealthSweep keeps the liveness signal fresh for failover: a real VLESS
// handshake per candidate, no bulk transfer.
func (a *App) runHealthSweep(ctx context.Context) {
	a.sweep(ctx, func() (canary.Target, int64) { return a.canaryTarget, 0 })
}

// runQualitySweep refreshes throughput when the active route or a competitive
// challenger is due for a sample. Liveness sweeps keep checking the shortlist.
func (a *App) runQualitySweep(ctx context.Context) {
	a.sweep(ctx, func() (canary.Target, int64) { return a.qualityTarget, a.Config.Canary.QualityBytes })
}

// measureQuality opens the configured number of tunnel sessions through one
// candidate and reports their sum. A single stream is limited by its own
// congestion window rather than by the path: on a real candidate one stream
// carried 60 Mbps where eight carried 179, so ranking on one stream understates
// exactly the candidates worth promoting. The budget is split across sessions so
// the total traffic per probe does not grow with the connection count.
func (a *App) measureQuality(ctx context.Context, node nodespec.NodeSpec, ip string, target canary.Target, timeout time.Duration, budget int64) canary.Result {
	conns := min(a.Config.Canary.QualityConns, int(budget/(64*1024)))
	if conns <= 1 {
		return a.measure(ctx, node, ip, target, timeout, budget)
	}
	per, remainder := budget/int64(conns), budget%int64(conns)
	results := make([]canary.Result, conns)
	var wg sync.WaitGroup
	for i := 0; i < conns; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			share := per
			if int64(index) < remainder {
				share++
			}
			results[index] = a.measure(ctx, node, ip, target, timeout, share)
		}(i)
	}
	wg.Wait()
	combined := canary.Result{Success: true, Stage: "complete"}
	for _, result := range results {
		if !result.Success {
			// One broken session is a broken path. Reporting the sum of the others
			// would hide a failure the single-stream probe used to catch.
			return result
		}
		combined.Bytes += result.Bytes
		combined.ThroughputMbps += result.ThroughputMbps
		// Report the worst timing of the set, which is the one a client feels.
		combined.HandshakeMS = max(combined.HandshakeMS, result.HandshakeMS)
		combined.TTFBMS = max(combined.TTFBMS, result.TTFBMS)
		combined.LatencyMS = max(combined.LatencyMS, result.LatencyMS)
	}
	return combined
}

// sweepResult reports what one sweep managed to do. Probed + Skipped always
// equals the number of jobs the sweep planned.
type sweepResult struct {
	Probed  int
	Skipped int
	Failed  int
}

// sweep probes candidates in parallel under a wall-clock budget. Serial probing
// tied the sweep length to the number of targets, so a controller with many
// networks could never finish before its own ticker fired again.
func (a *App) sweep(ctx context.Context, plan func() (canary.Target, int64)) sweepResult {
	refs, err := a.Store.ListStates()
	if err != nil {
		log.Printf("canary state scan failed: %v", err)
		return sweepResult{}
	}
	timeout := time.Duration(a.Config.Canary.TimeoutSeconds) * time.Second
	target, budget := plan()

	type job struct {
		ref  storage.StateRef
		node nodespec.NodeSpec
		ip   string
	}
	var jobs []job
	for _, ref := range refs {
		node, ok := a.canaryNodes()[ref.VPSID]
		if !ok {
			continue
		}
		var candidates []string
		if budget > 0 {
			if state, err := a.Policy.Status(ref.NetworkID, ref.VPSID); err == nil {
				interval := time.Duration(a.Config.Canary.QualityIntervalSeconds) * time.Second
				candidates = a.Policy.ThroughputCandidatesFrom(state, interval)
			}
		} else {
			candidates = a.qualityCandidates(ref)
		}
		for _, candidateIP := range candidates {
			jobs = append(jobs, job{ref: ref, node: node, ip: candidateIP})
		}
	}
	if len(jobs) == 0 {
		return sweepResult{}
	}

	limit := a.Config.Canary.SweepBudgetSeconds
	if limit <= 0 {
		limit = a.Config.Canary.IntervalSeconds
	}
	runCtx, cancel := context.WithTimeout(ctx, time.Duration(limit)*time.Second)
	defer cancel()

	workers := max(a.Config.Canary.SweepConcurrency, 1)
	if budget > 0 {
		// Two competing downloads would measure the VPS bandwidth they split.
		workers = 1
	}
	workers = min(workers, len(jobs))
	var cursor atomic.Int64
	var probed, failed atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				position := int(cursor.Add(1)) - 1
				if position >= len(jobs) {
					return
				}
				if runCtx.Err() != nil {
					return
				}
				item := jobs[position]
				started := time.Now().UTC()
				result := a.measureQuality(runCtx, item.node, item.ip, target, timeout, budget)
				if runCtx.Err() != nil && !result.Success {
					// The budget cut this probe short. That is not evidence about
					// the candidate, so it must not become a failure sample.
					continue
				}
				a.reportQuality(item.ref, item.ip, result, budget > 0, started)
				probed.Add(1)
				if !result.Success {
					failed.Add(1)
				}
			}
		}()
	}
	wg.Wait()

	result := sweepResult{
		Probed: int(probed.Load()), Skipped: len(jobs) - int(probed.Load()), Failed: int(failed.Load()),
	}
	if result.Skipped > 0 {
		log.Printf("canary sweep budget exhausted: probed=%d skipped=%d failed=%d", result.Probed, result.Skipped, result.Failed)
	}
	a.sweepProbed.Add(int64(result.Probed))
	a.sweepSkipped.Add(int64(result.Skipped))
	return result
}

// qualityCandidates is the active IP plus the strongest current candidates. It
// deliberately ignores eligibility: before the first real-path sample exists no
// candidate is eligible, so an eligibility filter would never bootstrap.
func (a *App) qualityCandidates(ref storage.StateRef) []string {
	state, err := a.Policy.Status(ref.NetworkID, ref.VPSID)
	if err != nil {
		return nil
	}
	ranked := a.Policy.TopCandidatesFrom(state, a.Config.Canary.TopK)
	seen := map[string]bool{}
	result := make([]string, 0, len(ranked)+1)
	if state.ActiveIP != "" {
		result = append(result, state.ActiveIP)
		seen[state.ActiveIP] = true
	}
	if pending := state.VerifyPending; pending != nil && !state.Mode.Frozen() && !seen[pending.IP] {
		result = append(result, pending.IP)
		seen[pending.IP] = true
	}
	for _, candidate := range ranked {
		if len(result) >= a.Config.Canary.TopK+1 {
			break
		}
		if seen[candidate.IP] {
			continue
		}
		result = append(result, candidate.IP)
		seen[candidate.IP] = true
	}
	return result
}

func (a *App) reportQuality(ref storage.StateRef, candidateIP string, result canary.Result, withThroughput bool, observedAt time.Time) {
	requestID, err := newProbeRequestID()
	if err != nil {
		return
	}
	throughput := 0.0
	if withThroughput {
		throughput = result.ThroughputMbps
	}
	payload := model.QualityResult{
		NetworkID: ref.NetworkID, VPSID: ref.VPSID, CandidateIP: candidateIP,
		Success: result.Success, HandshakeMS: result.HandshakeMS, TTFBMS: result.TTFBMS,
		ThroughputMbps: throughput, Bytes: result.Bytes, Stage: result.Stage, Error: result.Error,
		ObservedAt: observedAt, RequestID: requestID,
	}
	if _, err := a.recordQuality(payload, true); err != nil {
		log.Printf("quality report failed: %v", err)
	}
}

func (a *App) Close() {
	a.canaryMu.Lock()
	if a.canaryCancel != nil {
		a.canaryCancel()
	}
	a.canaryMu.Unlock()
	a.canaryWG.Wait()
	if a.syncCancel != nil {
		a.syncCancel()
	}
	a.syncWG.Wait()
}

func newProbeRequestID() (string, error) {
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	return "canary-" + hex.EncodeToString(random[:]), nil
}

func (a *App) lockFor(networkID, vpsID string) *sync.Mutex {
	key := networkID + ":" + vpsID
	a.locksMu.Lock()
	defer a.locksMu.Unlock()
	lock := a.locks[key]
	if lock == nil {
		lock = &sync.Mutex{}
		a.locks[key] = lock
	}
	return lock
}

func (a *App) RecoverPending() error {
	pending, err := a.Policy.Pending()
	if err != nil {
		return err
	}
	for _, state := range pending {
		lock := a.lockFor(state.NetworkID, state.VPSID)
		lock.Lock()
		err := a.finishPending(state)
		lock.Unlock()
		if err != nil {
			return err
		}
	}
	return nil
}

// finishPendingForKey replays a leftover publication before new work touches the
// same key. Without it a failed projection leaves the state claiming one active
// IP while the published subscription still serves another, until a restart.
func (a *App) finishPendingForKey(networkID, vpsID string) error {
	state, err := a.Policy.Status(networkID, vpsID)
	if err != nil {
		return err
	}
	if state.Pending == nil {
		return nil
	}
	if err := a.finishPending(state); err != nil {
		a.pendingFailed.Add(1)
		return fmt.Errorf("replay pending %s: %w", state.Pending.Type, err)
	}
	a.pendingRetried.Add(1)
	return nil
}

func (a *App) finishPending(state *model.PolicyState) error {
	switch state.Pending.Type {
	case "publish":
		if _, err := a.Projector.Publish(state.Pending.Decision); err != nil {
			return err
		}
	case "rollback":
		// The decision version was incremented before the publish was attempted, so
		// it is the version this replay should produce.
		if _, err := a.Projector.Rollback(state.NetworkID, state.VPSID, state.Pending.Version, state.DecisionVersion); err != nil {
			return err
		}
	default:
		return errors.New("unknown pending action")
	}
	return a.Policy.MarkPendingDone(state.NetworkID, state.VPSID)
}

// readTokenSet loads per-network token files. Networks without an entry fall
// back to the single token, so existing single-tenant configs keep working.
func readTokenSet(files map[string]string) (map[string]string, error) {
	tokens := map[string]string{}
	for networkID, path := range files {
		token, err := config.ReadToken(path)
		if err != nil {
			return nil, fmt.Errorf("read token for %s: %w", networkID, err)
		}
		tokens[networkID] = token
	}
	return tokens, nil
}

// AuthorizeUpload reports whether this token may report for this network. A
// shared token lets any reporter write to any allowed network, so a deployment
// with more than one operator must bind tokens per network.
func (a *App) AuthorizeUpload(networkID, token string) bool {
	return a.authorize(a.UploadTokens, a.UploadToken, networkID, token)
}

// AuthorizeProbe is the same check for real-path samples.
func (a *App) AuthorizeProbe(networkID, token string) bool {
	return a.authorize(a.ProbeTokens, a.ProbeToken, networkID, token)
}

func (a *App) authorize(perNetwork map[string]string, fallback, networkID, token string) bool {
	if token == "" {
		return false
	}
	if expected, ok := perNetwork[networkID]; ok {
		return TokenEqual(token, expected)
	}
	return TokenEqual(token, fallback)
}
func TokenEqual(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func (a *App) Measurement(raw model.Measurement) (map[string]any, error) {
	if len(a.AllowedNetworks) > 0 && !a.AllowedNetworks[raw.NetworkID] {
		return nil, errors.New("network not allowed")
	}
	if len(a.AllowedVPSs) > 0 && !a.AllowedVPSs[raw.VPSID] {
		return nil, errors.New("vps not allowed")
	}
	lock := a.lockFor(raw.NetworkID, raw.VPSID)
	lock.Lock()
	defer lock.Unlock()
	if err := a.finishPendingForKey(raw.NetworkID, raw.VPSID); err != nil {
		return nil, err
	}
	measurement, err := a.Ingest.Measurement(raw)
	if err != nil {
		return nil, err
	}
	decision, err := a.Policy.Observe(measurement)
	if err != nil {
		return nil, err
	}
	result, err := a.publishDecision(decision, measurement.NetworkID, measurement.VPSID)
	if err != nil {
		return nil, err
	}
	// A promotion is held back when no real-path probe has confirmed the
	// candidate yet. Probe that one IP now instead of waiting for the next sweep:
	// until this resolves the subscription still serves the previous route.
	a.verifyPendingNow(measurement.NetworkID, measurement.VPSID)
	return result, nil
}

// verifyPendingNow runs the confirmation probe a held-back decision is waiting
// for. It is deliberately fire-and-forget: the decision path must return to the
// reporter immediately, and the probe reports back through the same Quality
// entry point the sweeps use, so there is exactly one writer for that state.
func (a *App) verifyPendingNow(networkID, vpsID string) {
	if !a.Config.Policy.VerifyBeforePromote || a.canaryCtx == nil {
		return
	}
	state, err := a.Policy.Status(networkID, vpsID)
	if err != nil || state == nil || state.VerifyPending == nil || state.Mode.Frozen() {
		return
	}
	ip := state.VerifyPending.IP
	node, ok := a.canaryNodes()[vpsID]
	if !ok {
		return
	}
	a.canaryMu.Lock()
	defer a.canaryMu.Unlock()
	if a.canaryCtx.Err() != nil {
		return
	}
	key := networkID + ":" + vpsID + ":" + ip
	if _, busy := a.verifyInFlight.LoadOrStore(key, true); busy {
		return
	}
	a.canaryWG.Add(1)
	go func() {
		defer a.canaryWG.Done()
		defer a.verifyInFlight.Delete(key)
		timeout := time.Duration(a.Config.Canary.TimeoutSeconds) * time.Second
		started := time.Now().UTC()
		target, budget := a.canaryTarget, int64(0)
		if a.Config.Policy.MinRealSpeedMbps > 0 {
			target, budget = a.qualityTarget, a.Config.Canary.QualityBytes
		}
		result := a.measureQuality(a.canaryCtx, node, ip, target, timeout, budget)
		if a.canaryCtx.Err() != nil && !result.Success {
			return
		}
		a.reportQuality(storage.StateRef{NetworkID: networkID, VPSID: vpsID}, ip, result, budget > 0, started)
		log.Printf("verify-before-promote network=%s vps=%s ip=%s success=%v stage=%s (%s)",
			networkID, vpsID, ip, result.Success, result.Stage, time.Since(started).Round(time.Millisecond))
	}()
}

// Quality accepts reports from the router's HTTPS path check.
func (a *App) Quality(raw model.QualityResult) (map[string]any, error) {
	return a.recordQuality(raw, false)
}

func (a *App) recordQuality(raw model.QualityResult, tunnelProbe bool) (map[string]any, error) {
	if len(a.AllowedNetworks) > 0 && !a.AllowedNetworks[raw.NetworkID] {
		return nil, errors.New("network not allowed")
	}
	if len(a.AllowedVPSs) > 0 && !a.AllowedVPSs[raw.VPSID] {
		return nil, errors.New("vps not allowed")
	}
	lock := a.lockFor(raw.NetworkID, raw.VPSID)
	lock.Lock()
	defer lock.Unlock()
	if err := a.finishPendingForKey(raw.NetworkID, raw.VPSID); err != nil {
		return nil, err
	}
	quality, err := a.Ingest.Quality(raw)
	if err != nil {
		return nil, err
	}
	var decision *model.PolicyDecision
	if tunnelProbe {
		decision, err = a.Policy.ObserveQuality(quality)
	} else {
		decision, err = a.Policy.ObservePath(quality)
	}
	if err != nil {
		return nil, err
	}
	result, err := a.publishDecision(decision, quality.NetworkID, quality.VPSID)
	if err != nil {
		return nil, err
	}
	if tunnelProbe {
		a.verifyPendingNow(quality.NetworkID, quality.VPSID)
	}
	return result, nil
}

func (a *App) publishDecision(decision *model.PolicyDecision, networkID, vpsID string) (map[string]any, error) {
	var subscriptions []model.SubscriptionMeta
	var decisionObj any
	if decision != nil {
		decisionObj = decision
		meta, err := a.Projector.Publish(decision)
		if err != nil {
			return nil, err
		}
		if err := a.Policy.MarkPendingDone(networkID, vpsID); err != nil {
			return nil, err
		}
		subscriptions = append(subscriptions, meta)
	}
	return map[string]any{"accepted": true, "decision": decisionObj, "subscriptions": subscriptions}, nil
}

func (a *App) Subscription(networkID, vpsID, token string) ([]byte, model.SubscriptionMeta, error) {
	if !model.ValidID(networkID) || !model.ValidID(vpsID) {
		return nil, model.SubscriptionMeta{}, errors.New("invalid subscription")
	}
	expected := a.SubscriptionTokens[networkID+":"+vpsID]
	if expected == "" || !TokenEqual(token, expected) {
		return nil, model.SubscriptionMeta{}, errors.New("invalid subscription token")
	}
	return a.Projector.Current(networkID, vpsID)
}

func (a *App) Status(token string) (map[string]any, error) {
	if !TokenEqual(token, a.StatusToken) {
		return nil, errors.New("invalid status token")
	}
	snapshot, err := a.Observer.Snapshot()
	if err != nil {
		return nil, err
	}
	snapshot["profile"] = a.Config.Profile
	snapshot["canary"] = map[string]any{
		"enabled": a.Config.Canary.Enabled, "active": len(a.canaryNodes()) > 0,
		"disabled_reason": a.CanaryDisabled,
	}
	snapshot["pending_recovery"] = map[string]any{
		"retried": a.pendingRetried.Load(), "failed": a.pendingFailed.Load(),
	}
	snapshot["sweeps"] = map[string]any{
		"probed": a.sweepProbed.Load(), "skipped": a.sweepSkipped.Load(),
		"concurrency": a.Config.Canary.SweepConcurrency, "budget_seconds": a.Config.Canary.SweepBudgetSeconds,
	}
	return snapshot, nil
}

func (a *App) Rollback(token string, networkID, vpsID string, version int) (model.SubscriptionMeta, error) {
	if !TokenEqual(token, a.AdminToken) {
		return model.SubscriptionMeta{}, errors.New("invalid admin token")
	}
	if !model.ValidID(networkID) || !model.ValidID(vpsID) {
		return model.SubscriptionMeta{}, errors.New("invalid rollback target")
	}
	lock := a.lockFor(networkID, vpsID)
	lock.Lock()
	defer lock.Unlock()
	if err := a.finishPendingForKey(networkID, vpsID); err != nil {
		return model.SubscriptionMeta{}, err
	}
	target, err := a.Projector.VersionMeta(networkID, vpsID, version)
	if err != nil {
		return model.SubscriptionMeta{}, err
	}
	if err := a.Policy.PrepareRollback(networkID, vpsID, version, target.PreferredIP); err != nil {
		return model.SubscriptionMeta{}, err
	}
	state, err := a.Policy.Status(networkID, vpsID)
	if err != nil {
		return model.SubscriptionMeta{}, err
	}
	meta, err := a.Projector.Rollback(networkID, vpsID, version, state.DecisionVersion)
	if err != nil {
		return model.SubscriptionMeta{}, err
	}
	if err := a.Policy.MarkPendingDone(networkID, vpsID); err != nil {
		return model.SubscriptionMeta{}, err
	}
	return meta, nil
}

func (a *App) Republish(token string, networkID, vpsID string) (model.SubscriptionMeta, error) {
	if !TokenEqual(token, a.AdminToken) {
		return model.SubscriptionMeta{}, errors.New("invalid admin token")
	}
	if err := a.validateTarget(networkID, vpsID); err != nil {
		return model.SubscriptionMeta{}, err
	}
	lock := a.lockFor(networkID, vpsID)
	lock.Lock()
	defer lock.Unlock()
	if err := a.finishPendingForKey(networkID, vpsID); err != nil {
		return model.SubscriptionMeta{}, err
	}
	decision, err := a.Policy.Republish(networkID, vpsID)
	if err != nil {
		return model.SubscriptionMeta{}, err
	}
	meta, err := a.Projector.Publish(decision)
	if err != nil {
		return model.SubscriptionMeta{}, err
	}
	if err := a.Policy.MarkPendingDone(networkID, vpsID); err != nil {
		return model.SubscriptionMeta{}, err
	}
	return meta, nil
}

func (a *App) Pause(token string, networkID, vpsID string) error {
	if !TokenEqual(token, a.AdminToken) {
		return errors.New("invalid admin token")
	}
	if err := a.validateTarget(networkID, vpsID); err != nil {
		return err
	}
	lock := a.lockFor(networkID, vpsID)
	lock.Lock()
	defer lock.Unlock()
	return a.Policy.Pause(networkID, vpsID)
}

func (a *App) Pin(token string, networkID, vpsID, ip string) (model.SubscriptionMeta, error) {
	if !TokenEqual(token, a.AdminToken) {
		return model.SubscriptionMeta{}, errors.New("invalid admin token")
	}
	if err := a.validateTarget(networkID, vpsID); err != nil {
		return model.SubscriptionMeta{}, err
	}
	lock := a.lockFor(networkID, vpsID)
	lock.Lock()
	defer lock.Unlock()
	if err := a.finishPendingForKey(networkID, vpsID); err != nil {
		return model.SubscriptionMeta{}, err
	}
	decision, err := a.Policy.Pin(networkID, vpsID, ip)
	if err != nil {
		return model.SubscriptionMeta{}, err
	}
	meta, err := a.Projector.Publish(decision)
	if err != nil {
		return model.SubscriptionMeta{}, err
	}
	if err := a.Policy.MarkPendingDone(networkID, vpsID); err != nil {
		return model.SubscriptionMeta{}, err
	}
	return meta, nil
}

func (a *App) validateTarget(networkID, vpsID string) error {
	if !model.ValidID(networkID) || !model.ValidID(vpsID) {
		return errors.New("invalid target")
	}
	if len(a.AllowedNetworks) > 0 && !a.AllowedNetworks[networkID] {
		return errors.New("network not allowed")
	}
	if len(a.AllowedVPSs) > 0 && !a.AllowedVPSs[vpsID] {
		return errors.New("vps not allowed")
	}
	return nil
}

func (a *App) Resume(token string, networkID, vpsID string) error {
	if !TokenEqual(token, a.AdminToken) {
		return errors.New("invalid admin token")
	}
	if err := a.validateTarget(networkID, vpsID); err != nil {
		return err
	}
	lock := a.lockFor(networkID, vpsID)
	lock.Lock()
	defer lock.Unlock()
	return a.Policy.Resume(networkID, vpsID)
}
