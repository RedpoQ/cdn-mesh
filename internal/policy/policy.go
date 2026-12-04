package policy

import (
	"encoding/json"
	"fmt"
	"math"
	"net"
	"os"
	"reflect"
	"sort"
	"strings"
	"time"

	"cdnmesh/internal/model"
	"cdnmesh/internal/storage"
)

type Config struct {
	MinSpeedMbps        float64 `json:"min_speed_mbps"`
	MaxLoss             float64 `json:"max_loss"`
	PromoteAfter        int     `json:"promote_after"`
	RollbackAfter       int     `json:"rollback_after"`
	CooldownSeconds     int     `json:"cooldown_seconds"`
	Hysteresis          float64 `json:"hysteresis"`
	MaxCandidates       int     `json:"max_candidates"`
	CandidateTTLSeconds int     `json:"candidate_ttl_seconds"`
	DegradeMargin       float64 `json:"degrade_margin"`
	ScoreHalfLifeSecs   int     `json:"score_half_life_seconds"`
	ValidationTTLSecs   int     `json:"validation_ttl_seconds"`
	SampleWindow        int     `json:"sample_window"`
	MinRealSpeedMbps    float64 `json:"min_real_speed_mbps"`
	RealTTLSeconds      int     `json:"real_ttl_seconds"`
	LatencyCeilingMS    float64 `json:"latency_ceiling_ms"`
	ProbeMinSamples     int     `json:"probe_min_samples"`
	ProbeTTLSeconds     int     `json:"probe_ttl_seconds"`
	// VerifyBeforePromote holds a promotion until a real-path probe has
	// confirmed the candidate. It is enabled by the deployment layer only when a
	// probe can be run (canary enabled with a quality target); a policy engine
	// with no way to open the tunnel would otherwise block every decision.
	VerifyBeforePromote bool `json:"verify_before_promote"`
	VerifyMaxAgeSeconds int  `json:"verify_max_age_seconds"`
	// AllowedColos restricts candidates to edge locations the operator trusts.
	// The same IP can be fast through one edge and slow through another; on a
	// congested uplink the edge location dominates the measurement, so this is a
	// dimension the ranking cannot infer on its own. Empty means no restriction.
	AllowedColos []string `json:"allowed_colos"`
	// ReentryHysteresis is the lead a candidate needs to take the route back from
	// the candidate it was just replaced by. Two edges of near-equal quality
	// otherwise trade the top spot once per cooldown, and every swap republishes
	// the subscription and makes the client reload its whole configuration. Zero
	// means twice Hysteresis.
	ReentryHysteresis float64 `json:"reentry_hysteresis"`
}

// probeWindow bounds how many liveness samples are retained per candidate.
const probeWindow = 6

func DefaultConfig() Config {
	return Config{
		MinSpeedMbps: 5, MaxLoss: 0.05, PromoteAfter: 2, RollbackAfter: 2,
		CooldownSeconds: 1800, Hysteresis: 0.15, ReentryHysteresis: 0.30,
		MaxCandidates: 32, CandidateTTLSeconds: 36 * 3600,
		DegradeMargin: 0.4, ScoreHalfLifeSecs: 6 * 3600, ValidationTTLSecs: 26 * 3600,
		SampleWindow: 8, MinRealSpeedMbps: 0, RealTTLSeconds: 2 * 3600,
		LatencyCeilingMS: 0, ProbeMinSamples: 3, ProbeTTLSeconds: 15 * 60,
		VerifyMaxAgeSeconds: 15 * 60,
	}
}

// withDefaults fills every unset field so a partial config does not silently
// disable quality controls.
// withDefaults only repairs structurally invalid values, so an explicit zero
// (for example max_loss: 0) is never silently replaced by a looser default.
// Threshold defaults come from the deployment profile instead.
func (c Config) withDefaults() Config {
	// A struct holding a slice is not comparable, so the "nothing was set" test is
	// by value instead of by ==.
	if reflect.DeepEqual(c, Config{}) {
		return DefaultConfig()
	}
	d := DefaultConfig()
	set := func(target *int, value int) {
		if *target == 0 {
			*target = value
		}
	}
	set(&c.PromoteAfter, d.PromoteAfter)
	set(&c.RollbackAfter, d.RollbackAfter)
	set(&c.MaxCandidates, d.MaxCandidates)
	set(&c.CandidateTTLSeconds, d.CandidateTTLSeconds)
	set(&c.SampleWindow, d.SampleWindow)
	set(&c.ScoreHalfLifeSecs, d.ScoreHalfLifeSecs)
	set(&c.ValidationTTLSecs, d.ValidationTTLSecs)
	set(&c.RealTTLSeconds, d.RealTTLSeconds)
	set(&c.ProbeMinSamples, d.ProbeMinSamples)
	set(&c.ProbeTTLSeconds, d.ProbeTTLSeconds)
	set(&c.VerifyMaxAgeSeconds, d.VerifyMaxAgeSeconds)
	if c.CooldownSeconds < 0 {
		c.CooldownSeconds = 0
	}
	if c.ReentryHysteresis <= 0 {
		c.ReentryHysteresis = 2 * c.Hysteresis
	}
	if c.ReentryHysteresis < c.Hysteresis {
		c.ReentryHysteresis = c.Hysteresis
	}
	return c
}

func (c Config) Validate() error {
	if c.MinSpeedMbps < 0 || c.MaxLoss < 0 || c.MaxLoss > 1 || c.Hysteresis < 0 || c.ReentryHysteresis < 0 {
		return fmt.Errorf("invalid policy thresholds")
	}
	if c.DegradeMargin < 0 || c.DegradeMargin > 1 || c.MinRealSpeedMbps < 0 {
		return fmt.Errorf("invalid degradation thresholds")
	}
	if c.PromoteAfter < 1 || c.RollbackAfter < 1 || c.MaxCandidates < 1 || c.CooldownSeconds < 0 || c.CandidateTTLSeconds < 1 {
		return fmt.Errorf("invalid policy counters")
	}
	if c.SampleWindow < c.PromoteAfter+1 || c.SampleWindow > 64 {
		return fmt.Errorf("sample_window must exceed promote_after and be at most 64")
	}
	if c.ScoreHalfLifeSecs < 60 || c.ValidationTTLSecs < 60 || c.RealTTLSeconds < 60 {
		return fmt.Errorf("invalid quality windows")
	}
	if c.LatencyCeilingMS < 0 {
		return fmt.Errorf("invalid probe thresholds")
	}
	if c.ProbeMinSamples < 1 || c.ProbeMinSamples > probeWindow {
		return fmt.Errorf("probe_min_samples must be between 1 and %d", probeWindow)
	}
	if c.ProbeTTLSeconds < 60 {
		return fmt.Errorf("invalid probe_ttl_seconds")
	}
	if c.VerifyMaxAgeSeconds < 60 {
		return fmt.Errorf("verify_max_age_seconds must be at least 60")
	}
	seen := map[string]bool{}
	for _, colo := range c.AllowedColos {
		name := normaliseColo(colo)
		if name == "" || len(name) > 8 {
			return fmt.Errorf("invalid allowed_colos entry %q", colo)
		}
		if seen[name] {
			return fmt.Errorf("duplicate allowed_colos entry %q", colo)
		}
		seen[name] = true
	}
	return nil
}

// LegThroughput is what one measured leg of the path can carry after loss.
//
// Latency used to divide this, which compared one ratio and nothing else: a
// fifty-fold throughput gap was cancelled exactly by a fifty-fold latency gap.
// Latency is a gate now (latency_ceiling_ms), not a multiplier, because a slow
// round trip is a reason to reject a candidate rather than a price worth paying
// for throughput.
func (c Config) LegThroughput(loss, speedMbps float64) float64 {
	if loss < 0 {
		loss = 0
	}
	if loss > 1 {
		loss = 1
	}
	return speedMbps * (1 - loss)
}

type Engine struct {
	Store  *storage.Store
	Config Config
	Now    func() time.Time

	// CompareTunnelThroughput requires fresh speed samples on both routes for
	// voluntary switches. The controller enables it when bulk probes are available.
	CompareTunnelThroughput bool
}

func New(store *storage.Store, config Config, now func() time.Time) *Engine {
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &Engine{Store: store, Config: config.withDefaults(), Now: now}
}

func (e *Engine) load(networkID, vpsID string) (*model.PolicyState, error) {
	if !model.ValidID(networkID) || !model.ValidID(vpsID) {
		return nil, fmt.Errorf("invalid network_id or vps_id")
	}
	fresh := &model.PolicyState{NetworkID: networkID, VPSID: vpsID, Mode: model.ModeAuto, Candidates: map[string]*model.CandidateState{}}
	raw, err := e.Store.ReadStateBytes(networkID, vpsID)
	if err != nil {
		if os.IsNotExist(err) {
			return fresh, nil
		}
		return nil, err
	}
	// Decode into a zero value, not into fresh: an absent mode must stay absent so
	// modeFromFile can tell "no mode in the file" from "the file says auto".
	state := &model.PolicyState{}
	if err := json.Unmarshal(raw, state); err != nil {
		return nil, err
	}
	state.NetworkID = networkID
	state.VPSID = vpsID
	state.Mode = modeFromFile(raw, state.Mode)
	if state.Candidates == nil {
		state.Candidates = map[string]*model.CandidateState{}
	}
	// Windows must be ordered by time, not by arrival. Ordering here repairs state
	// written before the ordering guard existed and keeps every reader simple.
	for _, candidate := range state.Candidates {
		sort.SliceStable(candidate.Samples, func(i, j int) bool {
			return candidate.Samples[i].ObservedAt.Before(candidate.Samples[j].ObservedAt)
		})
		sort.SliceStable(candidate.Probes, func(i, j int) bool {
			return candidate.Probes[i].ObservedAt.Before(candidate.Probes[j].ObservedAt)
		})
		e.recomputeRollups(candidate)
	}
	return state, nil
}

// modeFromFile resolves the control mode, reading the pair an older release wrote
// when the file has no mode yet.
//
// An unrecognised reason becomes pinned rather than automatic: a freeze nobody
// can classify must not resume automation by itself.
func modeFromFile(raw []byte, stored model.Mode) model.Mode {
	if stored != "" {
		return model.ParseMode(string(stored))
	}
	var legacy struct {
		ManualOverride bool   `json:"manual_override"`
		OverrideReason string `json:"override_reason"`
	}
	if err := json.Unmarshal(raw, &legacy); err != nil || !legacy.ManualOverride {
		return model.ModeAuto
	}
	switch legacy.OverrideReason {
	case "paused":
		return model.ModePaused
	case "manual_rollback":
		return model.ModeManualRollback
	default:
		return model.ModePinned
	}
}

// recomputeRollups rebuilds the stored aggregates from the samples.
//
// The throughput formula belongs to the code, not to the file on disk. A file
// written by a release that divided by latency would otherwise keep its inflated
// scores until the window rotated, which would weaken the degradation rule and
// mis-rank for days.
func (e *Engine) recomputeRollups(c *model.CandidateState) {
	if len(c.Samples) == 0 {
		// No window: leave the legacy last-measurement fields alone, they are what
		// eligible() falls back to.
		c.LastScore = e.Config.LegThroughput(c.LastLoss, c.LastSpeedMbps)
		c.Score = c.LastScore
		return
	}
	peak := 0.0
	for _, sample := range c.Samples {
		if throughput := e.Config.LegThroughput(sample.Loss, sample.SpeedMbps); throughput > peak {
			peak = throughput
		}
	}
	c.LastScore = e.Config.LegThroughput(c.LastLoss, c.LastSpeedMbps)
	c.Score = e.windowScore(c, 3)
	c.BestScore = peak
}

func (e *Engine) save(state *model.PolicyState) error {
	return e.Store.SaveState(state.NetworkID, state.VPSID, state)
}

// decayFactor shrinks a score by sample age so stale peaks cannot hold a route.
func (e *Engine) decayFactor(at time.Time, now time.Time) float64 {
	halfLife := float64(e.Config.ScoreHalfLifeSecs)
	if halfLife <= 0 {
		return 1
	}
	age := now.Sub(at).Seconds()
	if age <= 0 {
		return 1
	}
	return math.Pow(0.5, age/halfLife)
}

// effectiveScore is the candidate's current standing: a robust median of the
// recent window, decayed by age.
//
// The median is capped by the newest sample. A stale peak inside the window
// otherwise outranks reality: one candidate showed 135 Mbps from the median of
// three samples while its latest measurement was 9.7 Mbps, so the ranking kept
// treating a route that had just collapsed as a fast one. Upward moves still
// need the median, so a single lucky measurement cannot promote a candidate.
func (e *Engine) effectiveScore(c *model.CandidateState, now time.Time) float64 {
	score := e.windowScore(c, 3)
	if score == 0 {
		score = c.Score
	}
	if latest := e.latestSampleScore(c); latest > 0 && score > latest {
		score = latest
	}
	if c.LastSeen == nil {
		return 0
	}
	return score * e.decayFactor(*c.LastSeen, now)
}

// latestSampleScore is the newest sample on the same scale as windowScore, or 0
// when the state predates the sample window.
func (e *Engine) latestSampleScore(c *model.CandidateState) float64 {
	if len(c.Samples) == 0 {
		return 0
	}
	newest := c.Samples[len(c.Samples)-1]
	return e.Config.LegThroughput(newest.Loss, newest.SpeedMbps)
}

// referenceScore is the same decayed scale applied to the historical peak, so
// "degraded" compares like with like regardless of how old the samples are.
func (e *Engine) referenceScore(c *model.CandidateState, now time.Time) float64 {
	if c.LastSeen == nil || c.BestScore == 0 {
		return 0
	}
	return c.BestScore * e.decayFactor(*c.LastSeen, now)
}

// windowScore is the median of the newest n samples, which resists a single
// lucky measurement driving the ranking.
func (e *Engine) windowScore(c *model.CandidateState, n int) float64 {
	samples := c.Samples
	if len(samples) == 0 {
		return 0
	}
	if len(samples) > n {
		samples = samples[len(samples)-n:]
	}
	values := make([]float64, len(samples))
	for i, sample := range samples {
		values[i] = e.Config.LegThroughput(sample.Loss, sample.SpeedMbps)
	}
	sort.Float64s(values)
	mid := len(values) / 2
	if len(values)%2 == 1 {
		return values[mid]
	}
	return (values[mid-1] + values[mid]) / 2
}

func (e *Engine) healthy(sample model.Sample) bool {
	return sample.Loss <= e.Config.MaxLoss && sample.SpeedMbps >= e.Config.MinSpeedMbps
}

// qualified is a healthy sample that was also confirmed through the real path.
func (e *Engine) qualified(sample model.Sample) bool {
	return sample.Validated && e.healthy(sample)
}

// eligible answers "may this candidate carry traffic right now". It uses only
// recent evidence: a majority of the newest window must be good, validation
// must be fresh, and real-path quality must pass when it is enabled.
func (e *Engine) eligible(c *model.CandidateState, now time.Time) bool {
	return e.qualifiedForProbe(c, now) && e.realPathOK(c, now)
}

func (e *Engine) qualifiedForProbe(c *model.CandidateState, now time.Time) bool {
	return e.qualifiedForProbeWith(c, now, e.Config.PromoteAfter)
}

func (e *Engine) qualifiedForProbeWith(c *model.CandidateState, now time.Time, required int) bool {
	if required < 1 {
		required = 1
	}
	if c == nil || !c.Validated || c.LastSeen == nil {
		return false
	}
	if len(e.Config.AllowedColos) > 0 && !e.coloAllowed(c.LastColo) {
		return false
	}
	if now.Sub(*c.LastSeen) > time.Duration(e.Config.CandidateTTLSeconds)*time.Second {
		return false
	}
	if c.LastLoss > e.Config.MaxLoss || c.LastSpeedMbps < e.Config.MinSpeedMbps {
		return false
	}
	validatedAt := c.LastValidatedAt
	if validatedAt == nil {
		validatedAt = c.LastSeen
	}
	if now.Sub(*validatedAt) > time.Duration(e.Config.ValidationTTLSecs)*time.Second {
		return false
	}
	if len(c.Samples) == 0 {
		// State written before the sample window existed. Judge it on the last
		// measurement, the way every earlier version did, so upgrading does not
		// leave a deployment with no eligible candidate until the window fills.
		legacy := model.Sample{ObservedAt: *c.LastSeen, Loss: c.LastLoss, SpeedMbps: c.LastSpeedMbps, Validated: c.Validated}
		return e.qualified(legacy)
	}
	n := required + 1
	if len(c.Samples) < required {
		return false
	}
	if len(c.Samples) < n {
		n = len(c.Samples)
	}
	qualified := 0
	for _, sample := range c.Samples[len(c.Samples)-n:] {
		if e.qualified(sample) {
			qualified++
		}
	}
	if qualified < required {
		return false
	}
	if e.Config.LatencyCeilingMS > 0 && (!e.Config.VerifyBeforePromote || c.LastTunnelAt != nil) {
		if latency, ok := e.probeLatency(c, now); ok && latency > e.Config.LatencyCeilingMS {
			return false
		}
	}
	return true
}

func (e *Engine) realPathOK(c *model.CandidateState, now time.Time) bool {
	if e.Config.MinRealSpeedMbps <= 0 {
		return true
	}
	return e.speedFresh(c, now) && c.RealSpeedMbps >= e.Config.MinRealSpeedMbps
}

func (e *Engine) speedFresh(c *model.CandidateState, now time.Time) bool {
	return (!e.Config.VerifyBeforePromote || c.LastTunnelAt != nil) && fresh(c.LastRealAt, now, e.Config.RealTTLSeconds)
}

func (e *Engine) hasFreshSpeed(c *model.CandidateState, now time.Time) bool {
	return c.RealSpeedMbps > 0 && e.speedFresh(c, now)
}

func fresh(at *time.Time, now time.Time, maxAgeSeconds int) bool {
	return at != nil && !at.After(now) && now.Sub(*at) <= time.Duration(maxAgeSeconds)*time.Second
}

// normaliseColo folds an edge location code so "hkg", "HKG" and "Hkg" are one
// value. An unknown reporter may omit it entirely, which stays empty and fails
// an allow-list: a candidate whose location nobody reported must not silently
// pass a location gate.
func normaliseColo(colo string) string {
	return strings.ToUpper(strings.TrimSpace(colo))
}

func (e *Engine) coloAllowed(colo string) bool {
	name := normaliseColo(colo)
	for _, allowed := range e.Config.AllowedColos {
		if normaliseColo(allowed) == name {
			return true
		}
	}
	return false
}

func (e *Engine) verifyFresh(c *model.CandidateState, now time.Time) bool {
	return !e.Config.VerifyBeforePromote || (c.RealFailures == 0 && fresh(c.LastTunnelAt, now, e.Config.VerifyMaxAgeSeconds))
}

func (e *Engine) verifiedOrDefer(state *model.PolicyState, action string, c *model.CandidateState, reason string, now time.Time) (*model.PolicyDecision, error) {
	if e.verifyFresh(c, now) && e.realPathOK(c, now) {
		return e.decide(state, action, c, reason)
	}
	if pending := state.VerifyPending; pending == nil || pending.IP != c.IP || pending.Action != action || pending.Reason != reason {
		state.VerifyPending = &model.PendingVerify{IP: c.IP, Action: action, Reason: reason, Since: now}
	}
	return nil, nil
}

// probeLatency returns the median real-path latency (handshake + TTFB) from
// recent successful liveness samples, or ok=false when the evidence is too old
// or too thin to act on.
func (e *Engine) probeLatency(c *model.CandidateState, now time.Time) (float64, bool) {
	if c.ProbeLatencyMS <= 0 || c.ProbeLatencyAt == nil {
		return 0, false
	}
	if now.Sub(*c.ProbeLatencyAt) > time.Duration(e.Config.ProbeTTLSeconds)*time.Second {
		return 0, false
	}
	successes := 0
	for _, probe := range c.Probes {
		if probe.Success && probe.LatencyMS > 0 {
			if now.Sub(probe.ObservedAt) <= time.Duration(e.Config.ProbeTTLSeconds)*time.Second {
				successes++
			}
		}
	}
	if successes < e.Config.ProbeMinSamples {
		return 0, false
	}
	return c.ProbeLatencyMS, true
}

// observeProbe appends a liveness sample and refreshes the median latency.
func (e *Engine) observeProbe(c *model.CandidateState, probe model.ProbeSample) {
	c.Probes = append(c.Probes, probe)
	if len(c.Probes) > probeWindow {
		c.Probes = append([]model.ProbeSample(nil), c.Probes[len(c.Probes)-probeWindow:]...)
	}
	var values []float64
	var newest *time.Time
	cutoff := probe.ObservedAt.Add(-time.Duration(e.Config.ProbeTTLSeconds) * time.Second)
	for _, item := range c.Probes {
		if !item.Success || item.LatencyMS <= 0 || item.ObservedAt.Before(cutoff) {
			continue
		}
		values = append(values, item.LatencyMS)
		if newest == nil || item.ObservedAt.After(*newest) {
			at := item.ObservedAt
			newest = &at
		}
	}
	if len(values) == 0 {
		c.ProbeLatencyMS = 0
		c.ProbeLatencyAt = nil
		return
	}
	sort.Float64s(values)
	mid := len(values) / 2
	if len(values)%2 == 1 {
		c.ProbeLatencyMS = values[mid]
	} else {
		c.ProbeLatencyMS = (values[mid-1] + values[mid]) / 2
	}
	c.ProbeLatencyAt = newest
}

// standing returns the value used to compare two candidates, plus whether that
// value came from the real path. Throughput delivered through the tunnel is the
// honest axis; the CFST window score is the fallback when it is unavailable.
// standing is the throughput the candidate can be expected to deliver to a client.
//
// The path is serial: client to edge, then edge to origin. It carries only what
// its slowest measured leg carries, so this takes the minimum rather than
// preferring one axis. Measured on a real deployment, one candidate had 71 Mbps
// from the client and 27 Mbps through the tunnel while another had 4.5 and 127;
// whichever leg a ranking ignored, it picked the candidate that would have been
// slower for the user.
func (e *Engine) standing(c *model.CandidateState, now time.Time) float64 {
	client := e.effectiveScore(c, now)
	real := 0.0
	if e.hasFreshSpeed(c, now) {
		real = c.RealSpeedMbps
	}
	switch {
	case client > 0 && real > 0:
		return math.Min(client, real)
	case client > 0:
		return client
	default:
		return real
	}
}

// referenceStanding is the same bottleneck shape over the peaks, so the
// degradation rule compares like with like.
func (e *Engine) referenceStanding(c *model.CandidateState, now time.Time) float64 {
	client := e.referenceScore(c, now)
	real := 0.0
	if c.RealBestMbps > 0 && e.speedFresh(c, now) {
		real = c.RealBestMbps
	}
	switch {
	case client > 0 && real > 0:
		return math.Min(client, real)
	case client > 0:
		return client
	default:
		return real
	}
}

// StandingFor exposes the number the ranking decides on, so an operator reading
// /status or explain sees the same value the engine compared rather than a
// different one that happens to be stored nearby.
func (e *Engine) StandingFor(c *model.CandidateState) float64 {
	return e.standing(c, e.Now())
}

func (e *Engine) best(state *model.PolicyState, exclude string, now time.Time) *model.CandidateState {
	return e.bestMatching(state, exclude, now, func(c *model.CandidateState) bool { return e.eligible(c, now) })
}

func (e *Engine) bestMatching(state *model.PolicyState, exclude string, now time.Time, accept func(*model.CandidateState) bool) *model.CandidateState {
	var list []*model.CandidateState
	for ip, c := range state.Candidates {
		if ip != exclude && accept(c) {
			list = append(list, c)
		}
	}
	if len(list) == 0 {
		return nil
	}
	sort.Slice(list, func(i, j int) bool {
		left, right := list[i], list[j]
		if lv, rv := e.standing(left, now), e.standing(right, now); lv != rv {
			return lv > rv
		}
		// Same standing: prefer the candidate with the lower real-path latency.
		llat, lok := e.probeLatency(left, now)
		rlat, rok := e.probeLatency(right, now)
		if lok && rok && llat != rlat {
			return llat < rlat
		}
		return left.IP < right.IP
	})
	return list[0]
}

func (e *Engine) decide(state *model.PolicyState, action string, selected *model.CandidateState, reason string) (*model.PolicyDecision, error) {
	now := e.Now()
	previous := state.ActiveIP
	state.PreviousIP = previous
	state.ActiveIP = selected.IP
	state.Mode = model.ModeAuto
	state.VerifyPending = nil
	state.DecisionVersion++
	state.LastDecisionAt = &now

	decision := &model.PolicyDecision{
		NetworkID: state.NetworkID, VPSID: state.VPSID, Action: action, PreviousIP: previous,
		SelectedIP: selected.IP, Version: state.DecisionVersion, Reason: reason, CreatedAt: now,
	}
	state.Pending = &model.PendingAction{Type: "publish", Decision: decision}
	if err := e.Store.AppendJSONL("decisions", decision); err != nil {
		return nil, err
	}
	return decision, nil
}

func (e *Engine) Observe(m model.Measurement) (*model.PolicyDecision, error) {
	state, err := e.load(m.NetworkID, m.VPSID)
	if err != nil {
		return nil, err
	}
	c := state.Candidates[m.CandidateIP]
	if c == nil {
		if len(state.Candidates) >= e.Config.MaxCandidates {
			oldestIP := ""
			var oldest time.Time
			for ip, candidate := range state.Candidates {
				if ip == state.ActiveIP {
					continue
				}
				seen := time.Time{}
				if candidate.LastSeen != nil {
					seen = *candidate.LastSeen
				}
				if oldest.IsZero() || seen.Before(oldest) {
					oldest, oldestIP = seen, ip
				}
			}
			if oldestIP != "" {
				delete(state.Candidates, oldestIP)
			}
		}
		c = &model.CandidateState{IP: m.CandidateIP, LastLoss: 1}
		state.Candidates[c.IP] = c
	}
	seen := m.ObservedAt
	if c.LastSeen != nil && seen.Before(*c.LastSeen) {
		// Older than what we already hold. Retries and two reporters sharing a
		// network_id produce these; letting them in would move LastSeen backwards
		// and make "the newest three samples" mean "the last three arrivals".
		return nil, nil
	}
	c.LastSeen = &seen
	c.LastLoss = m.Loss
	c.LastSpeedMbps = m.SpeedMbps
	c.LastLatencyMS = m.LatencyMS
	c.LastColo = m.Colo
	throughput := e.Config.LegThroughput(m.Loss, m.SpeedMbps)
	c.LastScore = throughput
	if throughput > c.BestScore {
		c.BestScore = throughput
	}
	sample := model.Sample{ObservedAt: seen, Loss: m.Loss, LatencyMS: m.LatencyMS, SpeedMbps: m.SpeedMbps, Validated: m.Validated}
	c.Samples = append(c.Samples, sample)
	if window := e.Config.SampleWindow; len(c.Samples) > window {
		c.Samples = append([]model.Sample(nil), c.Samples[len(c.Samples)-window:]...)
	}
	c.Score = e.windowScore(c, 3)
	if m.Validated {
		c.Validated = true
		if c.LastValidatedAt == nil || seen.After(*c.LastValidatedAt) {
			validatedAt := seen
			c.LastValidatedAt = &validatedAt
		}
	}
	sampleGood := e.healthy(sample)
	if sampleGood {
		c.ConsecutiveFailures = 0
		if c.Validated {
			c.Observations++
		}
	} else {
		c.Failures++
		c.ConsecutiveFailures++
	}

	decision, err := e.decideAutomatic(state, e.Now())
	if err != nil {
		return nil, err
	}
	if err := e.save(state); err != nil {
		return nil, fmt.Errorf("save policy state: %w", err)
	}
	return decision, nil
}

func (e *Engine) decideAutomatic(state *model.PolicyState, now time.Time) (*model.PolicyDecision, error) {
	candidate, action, reason := e.automaticChoice(state, now)
	if candidate == nil {
		state.VerifyPending = nil
		return nil, nil
	}
	return e.verifiedOrDefer(state, action, candidate, reason, now)
}

// automaticChoice ranks candidates using the latest evidence. A probe result
// starts a new evaluation, since the route may have changed while it ran.
func (e *Engine) automaticChoice(state *model.PolicyState, now time.Time) (*model.CandidateState, string, string) {
	if state.Mode.Frozen() {
		return nil, "", ""
	}
	active := state.Candidates[state.ActiveIP]
	if active != nil {
		var reason string
		switch {
		case active.ConsecutiveFailures >= e.Config.RollbackAfter:
			reason = "active candidate failed threshold"
		case e.Config.VerifyBeforePromote && active.LastTunnelAt != nil && active.RealFailures >= e.Config.RollbackAfter:
			reason = "active candidate failed real-path probe"
		case active.ClientPathFailures >= e.Config.RollbackAfter:
			// The network that uses this route could not complete a request through
			// it, repeatedly. The canary may still reach the edge from the VPS; that
			// does not help the client sitting behind this uplink.
			reason = "active candidate failed the client path probe"
		}
		if reason != "" {
			fallback := e.bestMatching(state, state.ActiveIP, now, func(c *model.CandidateState) bool {
				return e.eligible(c, now) && e.verifyFresh(c, now)
			})
			if fallback == nil {
				fallback = e.bestForVerification(state, now, false)
			}
			return fallback, "rollback", reason
		}
	}
	if state.ActiveIP == "" {
		return e.bestForVerification(state, now, false), "promote", "initial eligible candidate"
	}
	if active == nil || (state.LastDecisionAt != nil && now.Sub(*state.LastDecisionAt) < time.Duration(e.Config.CooldownSeconds)*time.Second) {
		return nil, "", ""
	}
	compareThroughput := e.Config.VerifyBeforePromote && e.CompareTunnelThroughput
	if compareThroughput && !e.hasFreshSpeed(active, now) && e.qualifiedForProbe(active, now) {
		// The active route can keep serving while the scheduled sweep refreshes
		// its throughput. Expired speed evidence alone does not signal failure.
		return nil, "", ""
	}
	challenger := e.bestForVerification(state, now, compareThroughput)
	if challenger == nil {
		return nil, "", ""
	}
	activeScore := e.standing(active, now)
	challengerScore := e.standing(challenger, now)
	reference := e.referenceStanding(active, now)
	margin := e.reentryMargin(state, challenger)
	if !e.eligible(active, now) {
		// The incumbent is out of specification but is still carrying traffic.
		// An explicit limit the operator set is enforced at once; a sample window
		// that merely looks weaker than a challenger's is not, so a single bad
		// measurement cannot hand the route over on its own.
		if e.outOfSpec(active, now) || challengerScore > activeScore*(1+margin) {
			return challenger, "promote", "active candidate no longer eligible"
		}
		return nil, "", ""
	}
	switch {
	case reference > 0 && activeScore < reference*(1-e.Config.DegradeMargin) && challengerScore > activeScore*(1+margin):
		return challenger, "promote", "active candidate degraded below its recent peak"
	case challengerScore > activeScore*(1+margin):
		return challenger, "promote", "challenger exceeded hysteresis threshold"
	default:
		return nil, "", ""
	}
}

// clientPathFailed reports a candidate the network that uses the route has
// recently failed to reach. The canary cannot see the uplink, so without this a
// route released for that reason would be published again as soon as the
// VPS-side score liked it, and the network would be handed back the edge it just
// lost. A failure ages out with real_ttl_seconds, which matches the router's
// report interval: it blocks a return while it is current, not forever.
func (e *Engine) clientPathFailed(c *model.CandidateState, now time.Time) bool {
	return c.ClientPathFailures >= e.Config.RollbackAfter && fresh(c.LastClientPathAt, now, e.Config.RealTTLSeconds)
}

// outOfSpec reports an incumbent that breaks a limit the operator wrote down:
// an allowed-edge list, a real-path speed floor, or a latency ceiling. Those are
// rules rather than preferences, so they are enforced without waiting for a
// challenger to outscore the route they disqualify.
func (e *Engine) outOfSpec(c *model.CandidateState, now time.Time) bool {
	if c == nil {
		return false
	}
	if len(e.Config.AllowedColos) > 0 && !e.coloAllowed(c.LastColo) {
		return true
	}
	if e.Config.MinRealSpeedMbps > 0 && e.hasFreshSpeed(c, now) && c.RealSpeedMbps < e.Config.MinRealSpeedMbps {
		return true
	}
	if e.Config.LatencyCeilingMS > 0 && (!e.Config.VerifyBeforePromote || c.LastTunnelAt != nil) {
		if latency, ok := e.probeLatency(c, now); ok && latency > e.Config.LatencyCeilingMS {
			return true
		}
	}
	return false
}

// reentryMargin is the lead a challenger needs to take the route. A candidate
// that was just replaced needs a wider one: the deployment log recorded twenty
// promotions in thirty hours between two Cloudflare addresses within a few
// percent of each other, and every one of them republished the subscription and
// forced the client to reload its whole configuration.
func (e *Engine) reentryMargin(state *model.PolicyState, challenger *model.CandidateState) float64 {
	if challenger != nil && state.PreviousIP != "" && challenger.IP == state.PreviousIP {
		return math.Max(e.Config.Hysteresis, e.Config.ReentryHysteresis)
	}
	return e.Config.Hysteresis
}

func (e *Engine) bestForVerification(state *model.PolicyState, now time.Time, requireSpeed bool) *model.CandidateState {
	if !e.Config.VerifyBeforePromote {
		return e.best(state, state.ActiveIP, now)
	}
	// Nothing has ever been published, so there is no route to protect and no
	// second cycle to wait for. One sample is enough here only because the probe
	// below still has to confirm it before anything is served.
	required := e.Config.PromoteAfter
	if firstActivation(state) {
		required = 1
	}
	return e.bestMatching(state, state.ActiveIP, now, func(c *model.CandidateState) bool {
		if !e.qualifiedForProbeWith(c, now, required) || (c.RealFailures > 0 && fresh(c.LastTunnelAt, now, e.Config.VerifyMaxAgeSeconds)) {
			return false
		}
		if e.clientPathFailed(c, now) {
			return false
		}
		if requireSpeed {
			return e.hasFreshSpeed(c, now) && e.realPathOK(c, now)
		}
		// For a first publication or recovery, a candidate can still acquire the
		// probe it needs. Recent speed evidence below the floor rules it out.
		return !e.hasFreshSpeed(c, now) || e.realPathOK(c, now)
	})
}

// ObserveQuality records a probe run by the controller through the tunnel.
func (e *Engine) ObserveQuality(q model.QualityResult) (*model.PolicyDecision, error) {
	return e.observeQuality(q, true)
}

// ObservePath handles reports from the router: a real request through the
// tunnel, made from the network that actually uses the proxy.
//
// A path report cannot confirm a tunnel, so it is never allowed to promote. When
// the confirm-before-publish gate is on it used to be dropped entirely, which
// left the controller with no view of what the reporting network can reach: the
// canary measures the edge from the VPS, and an edge that is unreachable from
// the router's uplink stays invisible until the next scan. It is kept as
// demotion evidence instead.
func (e *Engine) ObservePath(q model.QualityResult) (*model.PolicyDecision, error) {
	if e.Config.VerifyBeforePromote || e.Config.MinRealSpeedMbps > 0 {
		return e.observeClientPath(q)
	}
	return e.observeQuality(q, false)
}

// observeClientPath records what the reporting network's own request did, and
// stops there. Only the failure count moves: the tunnel evidence, the probe
// window, and the throughput numbers stay exactly as the canary left them, so no
// path report can promote a candidate or stand in for a missing probe.
func (e *Engine) observeClientPath(q model.QualityResult) (*model.PolicyDecision, error) {
	state, err := e.load(q.NetworkID, q.VPSID)
	if err != nil {
		return nil, err
	}
	c := state.Candidates[q.CandidateIP]
	if c == nil {
		// Nothing to demote, and this report is not evidence that a candidate
		// exists: the ranking only learns candidates from measurements.
		return nil, nil
	}
	seen := q.ObservedAt
	if c.LastClientPathAt != nil && seen.Before(*c.LastClientPathAt) {
		return nil, nil
	}
	c.LastClientPathAt = &seen
	if q.Success {
		c.ClientPathFailures = 0
	} else {
		c.ClientPathFailures++
	}
	decision, err := e.decideAutomatic(state, e.Now())
	if err != nil {
		return nil, err
	}
	if err := e.save(state); err != nil {
		return nil, fmt.Errorf("save client path policy state: %w", err)
	}
	return decision, nil
}

func (e *Engine) observeQuality(q model.QualityResult, tunnelProbe bool) (*model.PolicyDecision, error) {
	state, err := e.load(q.NetworkID, q.VPSID)
	if err != nil {
		return nil, err
	}
	c := state.Candidates[q.CandidateIP]
	if c == nil {
		c = &model.CandidateState{IP: q.CandidateIP, LastLoss: 1}
		state.Candidates[c.IP] = c
	}
	seen := q.ObservedAt
	if e.Config.VerifyBeforePromote && c.LastTunnelAt == nil {
		// Older state mixed HTTPS checks with tunnel probes. Require new tunnel
		// evidence and start a clean failure count and latency window.
		c.RealFailures = 0
		c.RealSpeedMbps, c.RealBestMbps, c.RealScore = 0, 0, 0
		c.LastProbeAt, c.LastRealAt = nil, nil
		c.Probes = nil
	}
	if c.LastProbeAt != nil && seen.Before(*c.LastProbeAt) {
		return nil, nil
	}
	c.LastProbeAt = &seen
	if tunnelProbe {
		c.LastTunnelAt = &seen
	} else {
		// Legacy path reports update shared fields. Any stored tunnel proof must
		// be acquired again if the operator later enables verification.
		c.LastTunnelAt = nil
	}
	probeLatency := 0.0
	if q.Success {
		probeLatency = q.HandshakeMS + q.TTFBMS
	}
	e.observeProbe(c, model.ProbeSample{
		ObservedAt: seen, HandshakeMS: q.HandshakeMS, TTFBMS: q.TTFBMS,
		LatencyMS: probeLatency, Success: q.Success,
	})
	if q.Success {
		c.RealFailures = 0
		c.RealHandshakeMS = q.HandshakeMS
		c.RealTTFBMS = q.TTFBMS
		// A latency-only sample (no throughput request) must not erase the last
		// measured throughput, or frequent cheap checks would starve the gate.
		if q.ThroughputMbps > 0 {
			c.LastRealAt = &seen
			c.RealSpeedMbps = q.ThroughputMbps
			if q.ThroughputMbps > c.RealBestMbps {
				c.RealBestMbps = q.ThroughputMbps
			}
			if q.HandshakeMS > 0 {
				c.RealScore = q.ThroughputMbps * 100 / math.Max(q.HandshakeMS, 10)
			}
		}
	} else {
		c.RealFailures++
		c.RealSpeedMbps = 0
		c.LastRealAt = nil
	}
	var decision *model.PolicyDecision
	if e.Config.VerifyBeforePromote {
		decision, err = e.decideAutomatic(state, e.Now())
	} else if !state.Mode.Frozen() && state.ActiveIP == q.CandidateIP && c.RealFailures >= e.Config.RollbackAfter {
		fallback := e.best(state, state.ActiveIP, e.Now())
		if fallback != nil {
			decision, err = e.decide(state, "rollback", fallback, "active candidate failed real-path probe")
		}
	}
	if err != nil {
		return nil, err
	}

	if err := e.save(state); err != nil {
		return nil, fmt.Errorf("save quality policy state: %w", err)
	}
	return decision, nil
}

// WaitingCandidate answers a question the frozen flag alone cannot: while
// automatic control is frozen, is the route we are serving failing, and is there
// a healthy candidate that could take over? doctor and status use it to warn
// about a pinned node that has gone dead, which otherwise looks like a normal
// operator choice.
func (e *Engine) WaitingCandidate(networkID, vpsID string) (bool, error) {
	state, err := e.load(networkID, vpsID)
	if err != nil {
		return false, err
	}
	now := e.Now()
	active := state.Candidates[state.ActiveIP]
	failing := active == nil ||
		active.ConsecutiveFailures >= e.Config.RollbackAfter ||
		active.RealFailures >= e.Config.RollbackAfter
	if !failing {
		return false, nil
	}
	return e.best(state, state.ActiveIP, now) != nil, nil
}
func (e *Engine) Republish(networkID, vpsID string) (*model.PolicyDecision, error) {
	state, err := e.load(networkID, vpsID)
	if err != nil {
		return nil, err
	}
	if state.ActiveIP == "" {
		return nil, fmt.Errorf("no active candidate")
	}
	now := e.Now()
	state.DecisionVersion++
	state.LastDecisionAt = &now
	decision := &model.PolicyDecision{
		NetworkID: networkID, VPSID: vpsID, Action: "republish", PreviousIP: state.ActiveIP,
		SelectedIP: state.ActiveIP, Version: state.DecisionVersion, Reason: "manual template refresh", CreatedAt: now,
	}
	state.Pending = &model.PendingAction{Type: "publish", Decision: decision}
	if err := e.Store.AppendJSONL("decisions", decision); err != nil {
		return nil, err
	}
	if err := e.save(state); err != nil {
		return nil, err
	}
	return decision, nil
}

func (e *Engine) Pause(networkID, vpsID string) error {
	state, err := e.load(networkID, vpsID)
	if err != nil {
		return err
	}
	if state.ActiveIP == "" {
		return fmt.Errorf("no active candidate")
	}
	state.Mode = model.ModePaused
	state.VerifyPending = nil
	return e.save(state)
}

func (e *Engine) Pin(networkID, vpsID, ip string) (*model.PolicyDecision, error) {
	state, err := e.load(networkID, vpsID)
	if err != nil {
		return nil, err
	}
	candidate := state.Candidates[ip]
	if candidate == nil || !candidate.Validated {
		return nil, fmt.Errorf("candidate is not validated")
	}
	now := e.Now()
	previous := state.ActiveIP
	state.PreviousIP = previous
	state.ActiveIP = ip
	state.Mode = model.ModePinned
	state.VerifyPending = nil
	state.DecisionVersion++
	state.LastDecisionAt = &now
	decision := &model.PolicyDecision{
		NetworkID: networkID, VPSID: vpsID, Action: "pin", PreviousIP: previous,
		SelectedIP: ip, Version: state.DecisionVersion, Reason: "manual pin", CreatedAt: now,
	}
	state.Pending = &model.PendingAction{Type: "publish", Decision: decision}
	if err := e.Store.AppendJSONL("decisions", decision); err != nil {
		return nil, err
	}
	if err := e.save(state); err != nil {
		return nil, err
	}
	return decision, nil
}

func (e *Engine) PrepareRollback(networkID, vpsID string, version int, preferredIP string) error {
	if !model.ValidID(networkID) || !model.ValidID(vpsID) || version < 1 || !netParseIPv4(preferredIP) {
		return fmt.Errorf("invalid rollback target")
	}
	state, err := e.load(networkID, vpsID)
	if err != nil {
		return err
	}
	now := e.Now()
	state.PreviousIP = state.ActiveIP
	state.ActiveIP = preferredIP
	state.Mode = model.ModeManualRollback
	state.VerifyPending = nil
	state.DecisionVersion++
	state.LastDecisionAt = &now
	state.Pending = &model.PendingAction{Type: "rollback", Version: version, PreferredIP: preferredIP}
	return e.save(state)
}

func (e *Engine) MarkPendingDone(networkID, vpsID string) error {
	state, err := e.load(networkID, vpsID)
	if err != nil {
		return err
	}
	state.Pending = nil
	return e.save(state)
}

// Resume hands control back to the engine. It deliberately keeps a queued
// publication: dropping one would leave the state claiming a candidate while the
// served subscription still lists another, with nothing left to reconcile them.
func (e *Engine) Resume(networkID, vpsID string) error {
	state, err := e.load(networkID, vpsID)
	if err != nil {
		return err
	}
	state.Mode = model.ModeAuto
	state.VerifyPending = nil
	return e.save(state)
}

func (e *Engine) Pending() ([]*model.PolicyState, error) {
	refs, err := e.Store.ListStates()
	if err != nil {
		return nil, err
	}
	var result []*model.PolicyState
	for _, ref := range refs {
		state, err := e.load(ref.NetworkID, ref.VPSID)
		if err != nil {
			return nil, err
		}
		if state.Pending != nil {
			result = append(result, state)
		}
	}
	return result, nil
}

// Eligibility counts candidates that may carry traffic right now.
func (e *Engine) Eligibility(networkID, vpsID string) (int, error) {
	state, err := e.load(networkID, vpsID)
	if err != nil {
		return 0, err
	}
	now := e.Now()
	count := 0
	for _, candidate := range state.Candidates {
		if e.eligible(candidate, now) {
			count++
		}
	}
	return count, nil
}

func (e *Engine) Status(networkID, vpsID string) (*model.PolicyState, error) {
	return e.load(networkID, vpsID)
}

func (e *Engine) TopCandidatesFrom(state *model.PolicyState, limit int) []*model.CandidateState {
	now := e.Now()
	list := make([]*model.CandidateState, 0, len(state.Candidates))
	for _, candidate := range state.Candidates {
		if candidate.LastSeen == nil {
			continue
		}
		list = append(list, candidate)
	}
	sort.Slice(list, func(i, j int) bool {
		li, ri := e.effectiveScore(list[i], now), e.effectiveScore(list[j], now)
		if li != ri {
			return li > ri
		}
		return list[i].IP < list[j].IP
	})
	if limit > 0 && len(list) > limit {
		list = list[:limit]
	}
	return list
}

// ThroughputCandidatesFrom budgets one active route and one challenger per tick.
// Recent throughput can continue to inform ranking until it needs renewal.
func (e *Engine) ThroughputCandidatesFrom(state *model.PolicyState, interval time.Duration) []string {
	if state.Mode.Frozen() {
		return nil
	}
	now := e.Now()
	lead := min(interval, time.Duration(e.Config.RealTTLSeconds)*time.Second/2)
	due := func(c *model.CandidateState) bool {
		recentFailure := c.RealFailures > 0 && fresh(c.LastProbeAt, now, e.Config.ProbeTTLSeconds)
		return !recentFailure && (c.RealSpeedMbps <= 0 || !e.speedFresh(c, now.Add(lead)))
	}
	active := state.Candidates[state.ActiveIP]
	var targets []string
	minimum := 0.0
	if active != nil {
		if due(active) {
			targets = append(targets, active.IP)
		}
		if active.ConsecutiveFailures < e.Config.RollbackAfter && active.RealFailures == 0 &&
			e.eligible(active, now) && active.RealSpeedMbps > 0 && e.speedFresh(active, now) {
			standing := e.standing(active, now)
			minimum = standing
			if standing >= e.referenceStanding(active, now)*(1-e.Config.DegradeMargin) {
				minimum *= 1 + e.Config.Hysteresis
			}
		}
	}
	for _, c := range e.TopCandidatesFrom(state, 0) {
		// The router's score bounds the candidate's standing even if its
		// tunnel turns out to be faster than the router's connection.
		if c.IP != state.ActiveIP && e.effectiveScore(c, now) > minimum && e.qualifiedForProbe(c, now) && due(c) {
			targets = append(targets, c.IP)
			break
		}
	}
	return targets
}

// firstActivation is a deployment that has never published a route, so waiting
// for a second scan cycle would serve nothing in the meantime.
func firstActivation(state *model.PolicyState) bool {
	return state.ActiveIP == "" && state.DecisionVersion == 0
}

func netParseIPv4(value string) bool {
	parsed := net.ParseIP(value)
	return parsed != nil && parsed.To4() != nil
}
