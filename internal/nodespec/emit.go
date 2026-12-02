package nodespec

import (
	"errors"
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"
)

// PreferredIP is the placeholder the controller replaces with the selected
// entrance IP. It lives here so the emitters and the projector cannot disagree.
const PreferredIP = "__PREFERRED_IP__"

// EmitTemplate renders a Clash/Mihomo template for one VPS. Selected CDN nodes
// get the preferred-IP placeholder; other nodes keep their real server when
// includeDirect asks for them. Clash sources are copied verbatim so fields the
// parser does not model (reality keys, extra headers, congestion control) are
// never lost; other formats are rebuilt from the parsed node.
func EmitTemplate(data []byte, selectedIDs []string, includeDirect bool) ([]byte, error) {
	format, nodes, err := ParseNodes(data)
	if err != nil {
		return nil, err
	}
	if format == "clash-yaml" || format == "clash-json" {
		return RenderClash(data, selectedIDs, includeDirect)
	}
	wanted := map[string]bool{}
	for _, id := range selectedIDs {
		wanted[strings.TrimSpace(id)] = true
	}
	if len(wanted) == 0 {
		return nil, errors.New("no node selected")
	}
	proxies := make([]any, 0, len(nodes))
	matched := 0
	names := map[string]bool{}
	for index, node := range nodes {
		if wanted[node.ID] {
			matched++
			proxy, err := proxyMap(node, PreferredIP, index, names)
			if err != nil {
				return nil, err
			}
			proxies = append(proxies, proxy)
			continue
		}
		if includeDirect && node.Class != CDNOK {
			proxy, err := proxyMap(node, node.Server, index, names)
			if err != nil {
				return nil, err
			}
			proxies = append(proxies, proxy)
		}
	}
	if matched != len(wanted) {
		return nil, fmt.Errorf("selected %d of %d nodes", matched, len(wanted))
	}
	if len(proxies) == 0 {
		return nil, errors.New("template would be empty")
	}
	return yaml.Marshal(map[string]any{"proxies": proxies})
}

func proxyMap(n NodeSpec, server string, index int, used map[string]bool) (map[string]any, error) {
	protocol := strings.ToLower(n.Protocol)
	switch protocol {
	case "vless", "vmess", "trojan":
	case "ss", "shadowsocks", "hysteria2", "tuic", "wireguard":
		return nil, fmt.Errorf("node %q uses %s, which this template emitter cannot express; use a Clash source for it", n.Name, protocol)
	default:
		return nil, fmt.Errorf("node %q uses unsupported protocol %q", n.Name, n.Protocol)
	}
	if n.Port < 1 || n.Port > 65535 {
		return nil, fmt.Errorf("node %q has no usable port", n.Name)
	}
	proxy := map[string]any{
		"name":   uniqueName(n, index, used),
		"type":   protocol,
		"server": server,
		"port":   n.Port,
	}
	switch protocol {
	case "trojan":
		if n.Password == "" {
			return nil, fmt.Errorf("node %q has no password", n.Name)
		}
		proxy["password"] = n.Password
	default:
		if n.UUID == "" {
			return nil, fmt.Errorf("node %q has no uuid", n.Name)
		}
		proxy["uuid"] = n.UUID
	}
	if protocol == "vmess" {
		proxy["alterId"] = 0
		proxy["cipher"] = "auto"
	}
	if n.TLS {
		proxy["tls"] = true
		if n.SNI != "" {
			proxy["servername"] = n.SNI
		}
		if len(n.ALPN) > 0 {
			proxy["alpn"] = n.ALPN
		}
	}
	if protocol != "trojan" {
		proxy["udp"] = true
	}
	transport := strings.ToLower(n.Transport)
	switch transport {
	case "", "tcp":
	case "ws":
		proxy["network"] = "ws"
		opts := map[string]any{}
		if n.Path != "" {
			opts["path"] = n.Path
		}
		if n.Host != "" {
			opts["headers"] = map[string]any{"Host": n.Host}
		}
		if len(opts) > 0 {
			proxy["ws-opts"] = opts
		}
	case "grpc":
		proxy["network"] = "grpc"
		if n.ServiceName != "" {
			proxy["grpc-opts"] = map[string]any{"grpc-service-name": n.ServiceName}
		}
	case "xhttp", "splithttp":
		proxy["network"] = "xhttp"
		opts := map[string]any{}
		if n.Path != "" {
			opts["path"] = n.Path
		}
		if n.Host != "" {
			opts["host"] = n.Host
		}
		if n.Mode != "" && n.Mode != "auto" {
			opts["mode"] = n.Mode
		}
		if len(opts) > 0 {
			proxy["xhttp-opts"] = opts
		}
	default:
		return nil, fmt.Errorf("node %q uses transport %q, which this template emitter cannot express", n.Name, n.Transport)
	}
	return proxy, nil
}

func uniqueName(n NodeSpec, index int, used map[string]bool) string {
	base := strings.TrimSpace(n.Name)
	if base == "" {
		base = fmt.Sprintf("%s-%s-%d", strings.ToUpper(n.Protocol), strings.ToUpper(defaultString(n.Transport, "tcp")), index+1)
	}
	name := base
	for suffix := 2; used[name]; suffix++ {
		name = fmt.Sprintf("%s #%d", base, suffix)
	}
	used[name] = true
	return name
}

func defaultString(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}
