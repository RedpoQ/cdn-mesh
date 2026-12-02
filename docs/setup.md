# Installation and operation

## Quick start

### 1. Get the binaries and inspect a node

Download the matching files from [Releases](https://github.com/RedpoQ/cdn-mesh-router/releases). Each release publishes the full VPS binary for Linux AMD64/ARM64 and Windows AMD64, plus a router package for every supported architecture, each with its own checksum, and a combined `SHA256SUMS`.

| Target | Asset |
| --- | --- |
| VPS (x86-64 / ARM64) | `cdn-mesh-vX.Y.Z-linux-amd64` / `-arm64` |
| OpenWrt / router | `cdn-mesh-router-linux-<arch>.tar.gz` |

Verify before installing: `sha256sum -c <asset>.sha256`.

To build from source instead, use Go 1.24 or later. A router build is smaller than the full binary.

```sh
sh scripts/build-router.sh arm64
mkdir -p bin
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags='-s -w' -o bin/cdn-mesh-linux-amd64 ./cmd/cdn-mesh
```

The router archive contains the `cdn-mesh` binary and comes with a SHA-256 checksum. See the [architecture matrix](../.agents/skills/cdn-mesh-deploy/references/openwrt.md#architecture-mapping) for older ARM, MIPS, and x86 gateways. The binary is static and expects Linux only; OpenWrt is the verified reference platform, and [Where it runs](../README.en.md#where-it-runs) lists other Linux gateways.

On a trusted machine, run discovery against a local subscription file. Copy the ID for your VLESS/XHTTP CDN node into the template command. The example uses `sj` as the VPS ID.

```sh
cdn-mesh discover --source-file subscription.yaml
mkdir -p templates
cdn-mesh template --source-file subscription.yaml --select '<node-id>' \
  --profile sj --include-direct --out templates/sj.yaml
```

Discovery also recognizes several other subscription formats. Template generation and subscription output use Clash/Mihomo YAML. The built-in tunnel probe requires one VLESS/XHTTP CDN node per VPS template. Keep the generated template on the VPS because it contains the node's credentials.

### 2. Set up the controller and the gateway job

1. On the VPS, start from [config.example.json](../config.example.json). Set the VPS IDs, network IDs, token paths, and template directory. Keep the controller bound to loopback. Use the [systemd unit](../deploy/systemd/cdn-mesh.service) and route HTTPS with the [Cloudflare Tunnel example](../deploy/cloudflared/ingress.fragment.yml) or an existing reverse proxy. The [deployment guide](../deploy/README.md) covers a parallel rollout alongside your current subscriptions.
2. On the gateway, start from [router.example.json](../router.example.json). Point `endpoint` at the controller's HTTPS `/measurements` endpoint and match the network, VPS IDs, and upload credentials. With `cdn-mesh` on the gateway, these commands install CFST, validate the setup, and print the cron entries to install.

   ```sh
   cdn-mesh router install-cfst --target /usr/bin/cfst
   cdn-mesh preflight --config /etc/cdn-mesh/router.json
   cdn-mesh preflight --config /etc/cdn-mesh/router.json --check-upload
   cdn-mesh router cron --config /etc/cdn-mesh/router.json
   ```

   `--check-upload` sends one deliberately invalid measurement: a rejection proves the endpoint, Tunnel route, and token work before you wait for a scan. On the VPS, `cdn-mesh doctor` checks the local tokens and templates and exits non-zero on a real problem.

   Run the scans from the WAN connection you want to optimize. The agent checks for common proxy or TUN default routes before scanning. On OpenWrt and other cron-only firmware, install the printed crontab lines. On systemd hosts, use the bundled [router timer](../deploy/systemd/cdn-mesh-router.timer) instead and pick one schedule, not both. See the [OpenWrt guide](../.agents/skills/cdn-mesh-deploy/references/openwrt.md) for firmware-specific details.

### 3. Subscribe and check the result

A deployment that has never published may publish from a single confirmed measurement, so the first IP can appear after one scan instead of waiting for a second cycle. After the controller selects an eligible candidate, add its URL to Clash/Mihomo. The example below uses placeholders.

```text
https://mesh.example.com/sub/mobile-home/sj/<subscription-token>
```

Refresh that same URL on the client after the controller publishes a new choice. `status` shows the current IP, and `explain` lists candidate measurements and the number of eligible candidates.

```sh
cdn-mesh status --config /etc/cdn-mesh/controller.json
cdn-mesh explain --config /etc/cdn-mesh/controller.json --network mobile-home --vps sj
```

Subscription URLs contain credentials. Keep them out of shared logs and screenshots.

### Panels stay the source of truth

If your nodes live in 3x-ui, s-ui, sing-box, Hiddify, Xray or any panel that publishes a subscription, point the controller at that subscription instead of maintaining a template by hand:

```json
"template_sources": {
  "sj": { "url": "https://panel.example.com/sub/<id>", "transport": "xhttp", "refresh_seconds": 21600 },
  "la": { "file": "/etc/cdn-mesh/sources/la.txt", "transport": "xhttp" }
}
```

Each source may be a URL or a local file. Supported inputs include Clash/Mihomo YAML and JSON, base64 URI lists, sing-box JSON, and Xray JSON. For Clash/Mihomo input, the controller preserves node fields and replaces the selected `server` with the preferred-IP placeholder. For the other inputs, it renders supported node settings into Clash YAML. With the built-in canary enabled, select a VLESS/XHTTP node. When several candidates match, set `select` to the ID shown by discovery or sync.

`cdn-mesh sync --config /etc/cdn-mesh/controller.json` runs the same refresh on demand. A panel that rotates a UUID therefore keeps working without touching the controller.

## How selection works

The router reports latency, loss, download speed, and available edge metadata. The controller keeps a window of recent observations, checks eligibility and data freshness, and applies a cooldown and a switching margin to reduce churn. When both throughput estimates are available, ranking uses the lower of the router estimate and the VPS tunnel estimate as a bottleneck heuristic. A latency ceiling, when configured, can rule out a candidate. A lower latency alone does not trigger a switch.

For an end-to-end comparison from your own broadband connection, use [`quality --against`](operations.md#compare-two-ips-from-the-client-network). It alternates two entrance IPs and reports the success count, median time to first byte, and median throughput per IP.

`nano`, `light`, `balanced`, and `full` tune the scan and probe budget. `balanced` is the default. Use `cdn-mesh profile list` for the estimates in your build and `cdn-mesh router check --dry-run --config /etc/cdn-mesh/router.json` to inspect scheduled path checks.

## 中文使用路径

1. 准备已有的 Cloudflare 前置 VLESS/XHTTP 节点、Linux VPS 和一台能跑 Linux 程序的网关（OpenWrt、ImmortalWrt、iStoreOS、Padavan、Merlin、Debian 软路由或 NAS 均可）。用 `discover` 确认节点能走 CDN，再用 `template` 生成对应 VPS 的订阅模板。
2. VPS 运行控制器，网关用 `router cron` 生成定时任务（systemd 系统改用 [router timer](../deploy/systemd/cdn-mesh-router.timer)）。候选来自哪条宽带，由网关的实际出网决定。
3. 用 `status` 确认已选出 IP，把 `/sub/<network>/<vps>/<token>` 加入 Clash/Mihomo。以后点「更新订阅」即可，地址保持固定。先保留已有订阅，确认新订阅能用后再切换。参见 [部署说明](../deploy/README.md)。

## Reference and development

- [Operations](operations.md) covers traffic budgets, probe settings, status checks, and rollback.
- [Project status](project-status.md) covers supported output formats and current limits.
- [Deployment skill](../.agents/skills/cdn-mesh-deploy/SKILL.md) covers OpenWrt, systemd, Cloudflare Tunnel, and verification.

<details>
<summary>HTTP API</summary>

| Method | Path | Authentication |
| --- | --- | --- |
| POST | `/measurements` | Upload bearer token |
| POST | `/probes`, `/quality` | Probe bearer token |
| GET | `/sub/{network}/{vps}/{token}` | Subscription path token |
| GET | `/status` | Status bearer token |
| POST | `/admin/{rollback,resume,republish,pause,pin,sync}` | Admin bearer token |
| GET | `/healthz` | None |

</details>

```sh
go test -race ./...
go vet ./...
sh verify/run.sh
```

When reporting an issue, include the client and router versions, the transport, and a sanitized `cdn-mesh explain --json` summary. Remove node credentials, subscription URLs, and private hostnames before sharing.
