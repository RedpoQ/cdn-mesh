package controller

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"cdnmesh/internal/subsync"
)

// SyncTemplates refreshes the templates from their panels. With an empty vpsID
// every configured source is refreshed.
func (a *App) SyncTemplates(token, vpsID string) (map[string]subsync.Result, error) {
	if !TokenEqual(token, a.AdminToken) {
		return nil, errors.New("invalid admin token")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	return a.syncTemplates(ctx, vpsID)
}

// syncTemplates pulls each source, regenerates the template, and republishes so
// the served subscription follows the panel instead of a stale copy.
func (a *App) syncTemplates(ctx context.Context, onlyVPS string) (map[string]subsync.Result, error) {
	if len(a.templateSources) == 0 {
		return nil, errors.New("no template_sources configured")
	}
	a.templateMu.Lock()
	defer a.templateMu.Unlock()
	results := map[string]subsync.Result{}
	var firstErr error
	for vpsID, source := range a.templateSources {
		if onlyVPS != "" && vpsID != onlyVPS {
			continue
		}
		result, err := subsync.Sync(ctx, vpsID, subsync.Source{
			URL: source.URL, File: source.File, Select: source.Select,
			Transport: source.Transport, IncludeDirect: source.IncludeDirect,
			MaxBytes: source.MaxBytes,
		}, a.Config.TemplatesDir, a.templateClient)
		results[vpsID] = result
		if err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("sync %s: %w", vpsID, err)
			}
			log.Printf("template sync vps=%s failed: %v", vpsID, err)
			continue
		}
		if !result.Changed {
			continue
		}
		log.Printf("template synced vps=%s format=%s node=%s", vpsID, result.Format, result.Selected)
		if err := a.reloadCanaryNodes(); err != nil {
			log.Printf("template reload vps=%s failed: %v", vpsID, err)
		}
		if err := a.republishForVPS(vpsID); err != nil && firstErr == nil {
			firstErr = fmt.Errorf("republish %s: %w", vpsID, err)
		}
	}
	if onlyVPS != "" {
		if _, ok := results[onlyVPS]; !ok {
			return results, fmt.Errorf("no template source configured for %q", onlyVPS)
		}
	}
	return results, firstErr
}

// reloadCanaryNodes re-reads the templates so probes use the current node after
// a panel rotates its credentials. A deployment without a canary keeps whatever
// it had; there is nothing to probe with.
func (a *App) reloadCanaryNodes() error {
	if a.CanaryDisabled != "" || !a.Config.Canary.Enabled {
		return nil
	}
	nodes, err := a.loadCanaryNodes()
	if err != nil {
		return err
	}
	a.nodeSpecs.Store(nodes)
	return nil
}

// republishForVPS rewrites the served subscription after a template change, so a
// rotated node does not wait for the next measurement cycle to appear.
func (a *App) republishForVPS(vpsID string) error {
	refs, err := a.Store.ListStates()
	if err != nil {
		return err
	}
	var firstErr error
	for _, ref := range refs {
		if ref.VPSID != vpsID {
			continue
		}
		lock := a.lockFor(ref.NetworkID, ref.VPSID)
		lock.Lock()
		if err := a.finishPendingForKey(ref.NetworkID, ref.VPSID); err != nil {
			lock.Unlock()
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		state, err := a.Policy.Status(ref.NetworkID, ref.VPSID)
		if err != nil {
			lock.Unlock()
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if state.ActiveIP == "" {
			// Nothing is published yet; the first measurement will use the new
			// template anyway.
			lock.Unlock()
			continue
		}
		decision, err := a.Policy.Republish(ref.NetworkID, ref.VPSID)
		if err == nil {
			_, err = a.publishDecision(decision, ref.NetworkID, ref.VPSID)
		}
		lock.Unlock()
		if err != nil && firstErr == nil {
			firstErr = fmt.Errorf("%s/%s: %w", ref.NetworkID, ref.VPSID, err)
		}
	}
	return firstErr
}
