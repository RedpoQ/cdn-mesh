package routeragent

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A scan and a path check must not measure through each other. The lock is the
// only thing preventing it, and nothing tested it before.
func TestAgentLockExcludesTheOtherJob(t *testing.T) {
	path := filepath.Join(os.TempDir(), "cdn-mesh-agent.lock")
	_ = os.RemoveAll(path)
	t.Cleanup(func() { _ = os.RemoveAll(path) })

	release, err := acquireAgentLock("scan")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := acquireAgentLock("check"); err == nil {
		t.Fatal("a path check was allowed to run alongside a scan")
	}
	release()
	again, err := acquireAgentLock("check")
	if err != nil {
		t.Fatalf("the lock did not return: %v", err)
	}
	again()
}

// A crashed run leaves the lock behind. The schedule has to recover without an
// operator.
func TestAgentLockTakesOverAStaleLock(t *testing.T) {
	path := filepath.Join(os.TempDir(), "cdn-mesh-agent.lock")
	_ = os.RemoveAll(path)
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-31 * time.Minute)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(path) })

	release, err := acquireAgentLock("scan")
	if err != nil {
		t.Fatalf("a stale lock blocked the schedule: %v", err)
	}
	release()
}

// A fresh lock from another process is respected.
func TestAgentLockRespectsAFreshLock(t *testing.T) {
	path := filepath.Join(os.TempDir(), "cdn-mesh-agent.lock")
	_ = os.RemoveAll(path)
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(path) })

	if _, err := acquireAgentLock("scan"); err == nil {
		t.Fatal("a fresh lock was stolen")
	}
}
