package controller

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"cdnmesh/internal/model"
)

// The exclusions this test checks are the ones the TLA+ model in
// verify/publication proves for every interleaving:
//
//	NoSilentDivergence  what the subscription serves differs from the decided IP
//	                    only while an action is queued to reconcile them
//	PublishedNotAhead   the served version never runs ahead of the decision layer
//
// The model covers every order within its bounds. This test covers the real
// implementation on pseudo-random orders, which is what catches a change that
// only breaks the code and not the model.
var (
	servedIPPattern      = regexp.MustCompile(`server:\s*(\S+)`)
	servedVersionPattern = regexp.MustCompile(`version:\s*(\d+)`)
)

type protocolRun struct {
	app         *App
	template    string
	trace       []string
	now         time.Time
	faulty      bool
	lastVersion int
}

func newProtocolRun(t *testing.T) *protocolRun {
	t.Helper()
	cfg := testConfig(t, t.TempDir())
	app, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	template := filepath.Join(cfg.TemplatesDir, "sj.yaml")
	body := "proxies:\n- name: XHTTP\n  server: __PREFERRED_IP__\n  version: __VERSION__\n"
	if err := os.WriteFile(template, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return &protocolRun{app: app, template: template, now: time.Now().UTC()}
}

// check asserts the invariants that the model proves hold at every step.
func (r *protocolRun) check(t *testing.T) {
	t.Helper()
	state, err := r.app.Policy.Status("mobile-home", "sj")
	if err != nil {
		t.Fatal(err)
	}
	content, meta, subErr := r.app.Subscription("mobile-home", "sj", "sj-sub")
	published := subErr == nil

	var servedIP string
	servedVersion := 0
	if published {
		match := servedIPPattern.FindStringSubmatch(string(content))
		if len(match) < 2 {
			t.Fatalf("subscription has no server field: %s", content)
		}
		servedIP = match[1]
		if vm := servedVersionPattern.FindStringSubmatch(string(content)); len(vm) >= 2 {
			servedVersion, _ = strconv.Atoi(vm[1])
		}
	}

	// NoSilentDivergence
	if published && servedIP != state.ActiveIP && state.Pending == nil {
		t.Fatalf("silent divergence: serving %s, decided %s, nothing queued\ntrace:\n%s",
			servedIP, state.ActiveIP, strings.Join(r.trace, "\n"))
	}
	// PublishedNotAhead uses the publication version, which is what the headers
	// and meta report. The template's own `version:` field is decoration: a
	// rollback republishes the source file, so that field keeps the source number.
	if published && meta.Version > state.DecisionVersion {
		t.Fatalf("served version %d ahead of decision version %d\ntrace:\n%s",
			meta.Version, state.DecisionVersion, strings.Join(r.trace, "\n"))
	}
	if published && servedVersion > meta.Version {
		t.Fatalf("content claims version %d, published as %d\ntrace:\n%s",
			servedVersion, meta.Version, strings.Join(r.trace, "\n"))
	}
	// VersionNeverDecreases: a published version number never goes backwards.
	if published {
		if meta.Version < r.lastVersion {
			t.Fatalf("published version fell from %d to %d\ntrace:\n%s",
				r.lastVersion, meta.Version, strings.Join(r.trace, "\n"))
		}
		r.lastVersion = meta.Version
	}
	// PendingIsNewest: a queued publish belongs to the newest decision.
	if state.Pending != nil && state.Pending.Decision != nil {
		if state.Pending.Decision.Version != state.DecisionVersion {
			t.Fatalf("queued publication is version %d, decision is %d\ntrace:\n%s",
				state.Pending.Decision.Version, state.DecisionVersion, strings.Join(r.trace, "\n"))
		}
	}
}

func (r *protocolRun) measure(t *testing.T, ip string, speed float64, seq int) {
	r.now = r.now.Add(time.Millisecond)
	_, err := r.app.Measurement(model.Measurement{
		NetworkID: "mobile-home", VPSID: "sj", CandidateIP: ip,
		SpeedMbps: speed, LatencyMS: 60, ObservedAt: r.now, Validated: true,
		RequestID: fmt.Sprintf("protocol-step-%04d", seq),
	})
	// While the injected fault is active the request is expected to fail; the
	// invariants still have to hold, which is the point of running it.
	if err != nil && !r.faulty && !strings.Contains(err.Error(), "rate limit") {
		t.Fatal(err)
	}
}

func (r *protocolRun) step(t *testing.T, rng *rand.Rand, seq int) {
	ips := []string{"104.21.74.239", "172.66.196.31", "104.24.1.1"}
	state, err := r.app.Policy.Status("mobile-home", "sj")
	if err != nil {
		t.Fatal(err)
	}
	switch rng.Intn(7) {
	case 0, 1, 2:
		ip := ips[rng.Intn(len(ips))]
		r.trace = append(r.trace, "Measure "+ip)
		r.measure(t, ip, 20, seq)
	case 3:
		ip := ips[rng.Intn(len(ips))]
		r.trace = append(r.trace, "Pin "+ip)
		_, _ = r.app.Pin("admin-secret", "mobile-home", "sj", ip)
	case 4:
		version := 1 + rng.Intn(state.DecisionVersion+1)
		r.trace = append(r.trace, fmt.Sprintf("Rollback v%d", version))
		_, _ = r.app.Rollback("admin-secret", "mobile-home", "sj", version)
	case 5:
		r.trace = append(r.trace, "Republish")
		_, _ = r.app.Republish("admin-secret", "mobile-home", "sj")
	case 6:
		if rng.Intn(2) == 0 {
			r.trace = append(r.trace, "BreakPublish")
			_ = os.Remove(r.template)
			r.faulty = true
			return
		}
		r.trace = append(r.trace, "RepairPublish")
		r.faulty = false
		_ = os.WriteFile(r.template, []byte("proxies:\n- name: XHTTP\n  server: __PREFERRED_IP__\n  version: __VERSION__\n"), 0o600)
	}
}

// A decision whose publication fails must leave the obligation in place. This is
// the directed twin of the model's first counterexample.
func TestPublishFailureKeepsTheObligation(t *testing.T) {
	run := newProtocolRun(t)
	run.measure(t, "104.21.74.239", 5, 1)
	run.measure(t, "104.21.74.239", 5, 2)
	run.check(t)

	run.trace = append(run.trace, "BreakPublish")
	if err := os.Remove(run.template); err != nil {
		t.Fatal(err)
	}
	run.faulty = true
	// A faster challenger forces a decision while publication is broken.
	run.measure(t, "172.66.196.31", 40, 3)
	run.measure(t, "172.66.196.31", 40, 4)
	run.check(t)

	state, err := run.app.Policy.Status("mobile-home", "sj")
	if err != nil {
		t.Fatal(err)
	}
	if state.Pending == nil {
		t.Fatalf("failed publication left no obligation\ntrace:\n%s", strings.Join(run.trace, "\n"))
	}

	run.trace = append(run.trace, "RepairPublish")
	if err := os.WriteFile(run.template, []byte("proxies:\n- name: XHTTP\n  server: __PREFERRED_IP__\n  version: __VERSION__\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run.faulty = false
	run.measure(t, "172.66.196.31", 40, 5)
	run.check(t)
	if state, _ := run.app.Policy.Status("mobile-home", "sj"); state.Pending != nil {
		t.Fatalf("obligation survived a successful replay\ntrace:\n%s", strings.Join(run.trace, "\n"))
	}
}

// A rollback must publish a new version, never rewind the published number.
func TestRollbackNeverRewindsThePublishedVersion(t *testing.T) {
	run := newProtocolRun(t)
	run.trace = append(run.trace, "Measure 104.21.74.239 twice")
	run.measure(t, "104.21.74.239", 20, 1)
	run.measure(t, "104.21.74.239", 20, 2)
	run.check(t)

	run.trace = append(run.trace, "Measure 172.66.196.31 twice")
	run.measure(t, "172.66.196.31", 60, 3)
	run.measure(t, "172.66.196.31", 60, 4)
	run.check(t)

	run.trace = append(run.trace, "Rollback v1")
	if _, err := run.app.Rollback("admin-secret", "mobile-home", "sj", 1); err != nil {
		t.Fatal(err)
	}
	run.check(t)

	content, meta, err := run.app.Subscription("mobile-home", "sj", "sj-sub")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(content), "104.21.74.239") {
		t.Fatalf("rollback did not restore the old content: %s", content)
	}
	if meta.Version < 3 {
		t.Fatalf("rollback published version %d, expected a new one", meta.Version)
	}
	if meta.RollbackOf == nil || *meta.RollbackOf != 1 {
		t.Fatalf("rollback did not record its source: %v", meta.RollbackOf)
	}
}

// Random orders, to reach overlaps the directed tests do not name.
func TestPublicationProtocolInvariants(t *testing.T) {
	for seed := int64(1); seed <= 5; seed++ {
		run := newProtocolRun(t)
		rng := rand.New(rand.NewSource(seed))
		for step := 0; step < 40; step++ {
			run.step(t, rng, step)
			run.check(t)
		}
	}
}
