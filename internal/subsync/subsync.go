// Package subsync turns a panel's own subscription output into the per-VPS
// template the projector renders. Panels disagree about formats, so it accepts
// whatever nodespec can parse and always writes Clash/Mihomo YAML.
package subsync

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"cdnmesh/internal/nodespec"
)

// Source describes where one VPS's nodes come from. Keep secrets in the URL or
// file itself, never in logs: neither is ever echoed by this package.
type Source struct {
	URL           string `json:"url,omitempty"`
	File          string `json:"file,omitempty"`
	Select        string `json:"select,omitempty"`
	Transport     string `json:"transport,omitempty"`
	IncludeDirect bool   `json:"include_direct,omitempty"`
	MaxBytes      int64  `json:"max_bytes,omitempty"`
}

// Result reports one sync. Candidates is only filled when selection failed and
// the caller needs to know what could be chosen.
type Result struct {
	VPSID      string   `json:"vps_id"`
	Format     string   `json:"format"`
	Selected   string   `json:"selected,omitempty"`
	Template   string   `json:"template"`
	Hash       string   `json:"hash,omitempty"`
	Changed    bool     `json:"changed"`
	Candidates []string `json:"candidates,omitempty"`
}

const defaultMaxBytes = 4 << 20

func (s Source) Validate() error {
	if (s.URL == "") == (s.File == "") {
		return errors.New("exactly one of url or file must be set")
	}
	switch strings.ToLower(strings.TrimSpace(s.Transport)) {
	case "", "any", "xhttp", "ws", "grpc":
		return nil
	default:
		return fmt.Errorf("unknown transport preference %q", s.Transport)
	}
}

// Fetch reads the subscription body. A local file is read directly; anything
// else is an HTTPS (or HTTP for a LAN panel) request with a hard size limit.
func Fetch(ctx context.Context, src Source, client *http.Client) ([]byte, error) {
	limit := src.MaxBytes
	if limit <= 0 {
		limit = defaultMaxBytes
	}
	if src.File != "" {
		data, err := os.ReadFile(filepath.Clean(src.File))
		if err != nil {
			return nil, err
		}
		if int64(len(data)) > limit {
			return nil, fmt.Errorf("source file exceeds %d bytes", limit)
		}
		return data, nil
	}
	if client == nil {
		return nil, errors.New("no HTTP client")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src.URL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "cdn-mesh/1")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("source returned %s", resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("source exceeds %d bytes", limit)
	}
	return data, nil
}

// Select picks the node this VPS should publish. An explicit id wins; otherwise
// the transport preference decides, and an ambiguous match is an error that
// lists the ids rather than a guess.
func Select(nodes []nodespec.NodeSpec, src Source) (nodespec.NodeSpec, error) {
	if src.Select != "" {
		for _, node := range nodes {
			if node.ID == src.Select {
				if node.Class != nodespec.CDNOK {
					return nodespec.NodeSpec{}, fmt.Errorf("node %s is %s, not CDN-capable", src.Select, node.Class)
				}
				return node, nil
			}
		}
		return nodespec.NodeSpec{}, fmt.Errorf("no node with id %s in the source", src.Select)
	}
	preference := strings.ToLower(strings.TrimSpace(src.Transport))
	if preference == "" || preference == "any" {
		preference = "xhttp"
	}
	for _, candidate := range preferences(preference) {
		var matches []nodespec.NodeSpec
		for _, node := range nodes {
			if node.Class != nodespec.CDNOK {
				continue
			}
			if candidate != "any" && !strings.EqualFold(node.Transport, candidate) {
				continue
			}
			matches = append(matches, node)
		}
		switch len(matches) {
		case 0:
			continue
		case 1:
			return matches[0], nil
		default:
			ids := make([]string, 0, len(matches))
			for _, node := range matches {
				ids = append(ids, node.ID)
			}
			sort.Strings(ids)
			return nodespec.NodeSpec{}, fmt.Errorf("several %s nodes match (%s): set select to one of them", candidate, strings.Join(ids, ", "))
		}
	}
	return nodespec.NodeSpec{}, errors.New("no CDN-capable node in the source")
}

// preferences widens the search only after the stricter levels found nothing, so
// a panel that publishes both XHTTP and WS nodes still gets its XHTTP entry.
func preferences(first string) []string {
	switch first {
	case "xhttp":
		return []string{"xhttp", "ws", "grpc", "any"}
	case "ws":
		return []string{"ws", "xhttp", "grpc", "any"}
	case "grpc":
		return []string{"grpc", "xhttp", "ws", "any"}
	default:
		return []string{"any"}
	}
}

// Sync fetches, selects, renders, and writes the template atomically. A template
// whose content did not change is left alone, so a periodic sync does not
// reshuffle the served subscription for no reason.
func Sync(ctx context.Context, vpsID string, src Source, templatesDir string, client *http.Client) (Result, error) {
	result := Result{VPSID: vpsID}
	if !validID(vpsID) {
		return result, fmt.Errorf("invalid vps id %q", vpsID)
	}
	if err := src.Validate(); err != nil {
		return result, err
	}
	data, err := Fetch(ctx, src, client)
	if err != nil {
		return result, err
	}
	format, nodes, err := nodespec.ParseNodes(data)
	if err != nil {
		return result, err
	}
	result.Format = format
	node, err := Select(nodes, src)
	if err != nil {
		for _, candidate := range nodes {
			if candidate.Class == nodespec.CDNOK {
				result.Candidates = append(result.Candidates, candidate.ID)
			}
		}
		sort.Strings(result.Candidates)
		return result, err
	}
	result.Selected = node.ID
	template, err := nodespec.EmitTemplate(data, []string{node.ID}, src.IncludeDirect)
	if err != nil {
		return result, err
	}
	sum := sha256.Sum256(template)
	result.Hash = hex.EncodeToString(sum[:])
	path := filepath.Join(templatesDir, vpsID+".yaml")
	result.Template = path
	result.Changed, err = writeIfChanged(path, template)
	return result, err
}

func writeIfChanged(path string, content []byte) (bool, error) {
	if existing, err := os.ReadFile(path); err == nil && equalBytes(existing, content) {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return false, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".template-")
	if err != nil {
		return false, err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return false, err
	}
	if _, err := tmp.Write(content); err != nil {
		tmp.Close()
		return false, err
	}
	if err := tmp.Close(); err != nil {
		return false, err
	}
	if err := os.Rename(name, path); err != nil {
		return false, err
	}
	return true, nil
}

func equalBytes(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func validID(value string) bool {
	if value == "" || len(value) > 64 {
		return false
	}
	for _, r := range value {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
		default:
			return false
		}
	}
	return true
}
