package subsync

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"cdnmesh/internal/nodespec"
)

const (
	xhttpNode   = "vless://11111111-1111-1111-1111-111111111111@104.21.74.239:443?type=xhttp&security=tls&sni=cdn.example.com&host=cdn.example.com&path=%2Fxhttp#SJ-XHTTP"
	secondXHTTP = "vless://33333333-3333-3333-3333-333333333333@172.67.67.138:443?type=xhttp&security=tls&sni=cdn.example.com&host=cdn.example.com&path=%2Fother#SJ-XHTTP-2"
	realityNode = "vless://22222222-2222-2222-2222-222222222222@203.0.113.10:443?type=tcp&security=reality&sni=www.debian.org#SJ-REALITY"
)

func subscriptionURL(t *testing.T, body string) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") == "" {
			t.Error("request has no user agent")
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	return server.URL
}

func TestSyncSelectsTheXHTTPNodeAndWritesATemplate(t *testing.T) {
	encoded := base64.StdEncoding.EncodeToString([]byte(xhttpNode + "\n" + realityNode + "\n"))
	dir := t.TempDir()
	result, err := Sync(context.Background(), "sj", Source{URL: subscriptionURL(t, encoded)}, dir, http.DefaultClient)
	if err != nil {
		t.Fatal(err)
	}
	if result.Format != "base64-uri" || result.Selected == "" || !result.Changed {
		t.Fatalf("unexpected result: %+v", result)
	}
	data, err := os.ReadFile(filepath.Join(dir, "sj.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), nodespec.PreferredIP) {
		t.Fatalf("template has no placeholder:\n%s", data)
	}
	again, err := Sync(context.Background(), "sj", Source{URL: subscriptionURL(t, encoded)}, dir, http.DefaultClient)
	if err != nil {
		t.Fatal(err)
	}
	if again.Changed || again.Hash != result.Hash {
		t.Fatalf("an identical source rewrote the template: %+v", again)
	}
}

func TestSyncReportsAmbiguityInsteadOfGuessing(t *testing.T) {
	encoded := base64.StdEncoding.EncodeToString([]byte(xhttpNode + "\n" + secondXHTTP + "\n"))
	dir := t.TempDir()
	result, err := Sync(context.Background(), "sj", Source{URL: subscriptionURL(t, encoded)}, dir, http.DefaultClient)
	if err == nil || !strings.Contains(err.Error(), "several xhttp nodes") {
		t.Fatalf("expected an ambiguity error, got %v", err)
	}
	if len(result.Candidates) != 2 {
		t.Fatalf("expected both candidates to be offered: %+v", result)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "sj.yaml")); statErr == nil {
		t.Fatal("an ambiguous source must not write a template")
	}
	chosen := result.Candidates[0]
	ok, err := Sync(context.Background(), "sj", Source{URL: subscriptionURL(t, encoded), Select: chosen}, dir, http.DefaultClient)
	if err != nil || ok.Selected != chosen {
		t.Fatalf("explicit selection failed: %+v %v", ok, err)
	}
}

func TestSyncReadsALocalFile(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "panel.yaml")
	body := "proxies:\n- name: A\n  type: vless\n  server: 104.21.74.239\n  port: 443\n  uuid: 11111111-1111-1111-1111-111111111111\n  network: ws\n  tls: true\n  servername: cdn.example.com\n  ws-opts:\n    path: /ws\n    headers:\n      Host: cdn.example.com\n"
	if err := os.WriteFile(source, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	result, err := Sync(context.Background(), "sj", Source{File: source, Transport: "ws", IncludeDirect: true}, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.Format != "clash-yaml" || !result.Changed {
		t.Fatalf("unexpected result: %+v", result)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "sj.yaml"))
	if !strings.Contains(string(data), "server: "+nodespec.PreferredIP) {
		t.Fatalf("clash source was not rewritten:\n%s", data)
	}
}

func TestSyncRejectsABadSource(t *testing.T) {
	if _, err := Sync(context.Background(), "../evil", Source{URL: "https://example.com"}, t.TempDir(), http.DefaultClient); err == nil {
		t.Fatal("expected an invalid vps id to be rejected")
	}
	if _, err := Sync(context.Background(), "sj", Source{}, t.TempDir(), http.DefaultClient); err == nil {
		t.Fatal("expected an empty source to be rejected")
	}
	if _, err := Sync(context.Background(), "sj", Source{URL: "http://127.0.0.1:1/x"}, t.TempDir(), http.DefaultClient); err == nil {
		t.Fatal("expected an unreachable source to fail")
	}
}
