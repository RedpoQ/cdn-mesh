package nodespec

import (
	"encoding/base64"
	"strings"
	"testing"
)

const (
	uriXHTTP   = "vless://11111111-1111-1111-1111-111111111111@104.21.74.239:443?type=xhttp&security=tls&sni=cdn.example.com&host=cdn.example.com&path=%2Fxhttp&mode=packet-up#SJ-XHTTP"
	uriReality = "vless://22222222-2222-2222-2222-222222222222@203.0.113.10:443?type=tcp&security=reality&sni=www.debian.org#SJ-REALITY"
)

func TestEmitTemplateFromURIList(t *testing.T) {
	source := []byte(base64.StdEncoding.EncodeToString([]byte(uriXHTTP + "\n" + uriReality + "\n")))
	_, nodes, err := ParseNodes(source)
	if err != nil {
		t.Fatal(err)
	}
	var selected string
	for _, node := range nodes {
		if node.Transport == "xhttp" {
			selected = node.ID
		}
	}
	if selected == "" {
		t.Fatal("fixture lost its xhttp node")
	}
	template, err := EmitTemplate(source, []string{selected}, true)
	if err != nil {
		t.Fatal(err)
	}
	text := string(template)
	if strings.Count(text, PreferredIP) != 1 {
		t.Fatalf("expected exactly one placeholder:\n%s", text)
	}
	if !strings.Contains(text, "server: 203.0.113.10") {
		t.Fatalf("direct node lost its real server:\n%s", text)
	}
	for _, want := range []string{"uuid: 11111111-1111-1111-1111-111111111111", "servername: cdn.example.com", "path: /xhttp", "host: cdn.example.com", "type: vless", "network: xhttp"} {
		if !strings.Contains(text, want) {
			t.Fatalf("template lost %q:\n%s", want, text)
		}
	}
	_, round, err := ParseNodes(template)
	if err != nil {
		t.Fatalf("emitted template does not parse: %v", err)
	}
	if len(round) != 2 {
		t.Fatalf("expected two proxies, got %d", len(round))
	}
}

func TestEmitTemplateRejectsUnsupportedProtocols(t *testing.T) {
	source := []byte("{\"outbounds\":[{\"type\":\"hysteria2\",\"tag\":\"hy2\",\"server\":\"1.2.3.4\",\"server_port\":8443,\"password\":\"x\"}]}")
	_, nodes, err := ParseNodes(source)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := EmitTemplate(source, []string{nodes[0].ID}, false); err == nil {
		t.Fatal("expected an error for a protocol the emitter cannot express")
	}
}
