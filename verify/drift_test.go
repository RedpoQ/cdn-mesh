package verify

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The model and the two protocol tests only describe the code while the
// functions they name still exist with the shape they assume. This test is the
// alarm: rename or reshape one of them and it fails, pointing at the
// verification instead of letting it drift silently.
func TestVerificationTargetsStillExist(t *testing.T) {
	root := filepath.Join("..", "internal")

	// Every entry is a Go declaration the TLA+ model or the protocol tests stand
	// for. Keep this list in step with the mapping table in
	// .agents/skills/cdn-mesh-publication-verify/SKILL.md.
	targets := []struct{ file, decl string }{
		{"policy/policy.go", "func (e *Engine) decide("},
		{"policy/policy.go", "func (e *Engine) Observe(m model.Measurement)"},
		{"policy/policy.go", "func (e *Engine) Pin(networkID, vpsID, ip string)"},
		{"policy/policy.go", "func (e *Engine) PrepareRollback(networkID, vpsID string, version int, preferredIP string)"},
		{"policy/policy.go", "func (e *Engine) MarkPendingDone(networkID, vpsID string)"},
		{"projection/projection.go", "func (p *Projector) Publish(decision *model.PolicyDecision)"},
		// Four parameters: the source version and the version being published are
		// distinct. Collapsing them back into one is the bug the model catches.
		{"projection/projection.go", "func (p *Projector) Rollback(networkID, vpsID string, source, version int)"},
		{"controller/app.go", "func (a *App) publishDecision(decision *model.PolicyDecision, networkID, vpsID string)"},
		{"controller/app.go", "func (a *App) finishPendingForKey(networkID, vpsID string)"},
		{"controller/app.go", "func (a *App) RecoverPending()"},
		{"controller/app.go", "func (a *App) Rollback(token string, networkID, vpsID string, version int)"},
	}

	for _, target := range targets {
		body := readSource(t, filepath.Join(root, target.file))
		if !strings.Contains(body, target.decl) {
			t.Errorf("%s no longer declares %q.\nThe publication verification (verify/publication and the protocol tests in internal/controller) describes this shape. Update it together with the code.", target.file, target.decl)
		}
	}
}

// The obligation must be cleared only after the files were written. The model's
// NoSilentDivergence counterexample is exactly this ordering being reversed.
func TestPendingIsClearedAfterPublication(t *testing.T) {
	body := readSource(t, filepath.Join("..", "internal", "controller", "app.go"))
	start := strings.Index(body, "func (a *App) publishDecision(")
	if start < 0 {
		t.Fatal("publishDecision is missing")
	}
	end := strings.Index(body[start:], "\nfunc ")
	if end < 0 {
		t.Fatal("cannot find the end of publishDecision")
	}
	function := body[start : start+end]

	publish := strings.Index(function, "Projector.Publish(")
	clear := strings.Index(function, "MarkPendingDone(")
	if publish < 0 || clear < 0 {
		t.Fatalf("publishDecision no longer both publishes and clears the obligation:\n%s", function)
	}
	if clear < publish {
		t.Fatalf("publishDecision clears the obligation before publishing, so a failed write leaves nothing to replay:\n%s", function)
	}
}

func readSource(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
