<p align="center">
  <img src="assets/logo.svg" width="96" alt="CDN Mesh">
</p>

<h1 align="center">CDN Mesh</h1>

<p align="center">
  <b>Pick a Cloudflare ingress for your existing VLESS/XHTTP node, from your own connection.</b><br>
  The router measures. The VPS verifies through the real tunnel. Mihomo refreshes the same URL and gets the new IP.
</p>

<p align="center">
  <a href="https://github.com/RedpoQ/cdn-mesh-router/actions/workflows/ci.yml"><img src="https://github.com/RedpoQ/cdn-mesh-router/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
  <a href="https://github.com/RedpoQ/cdn-mesh-router/releases/latest"><img src="https://img.shields.io/github/v/release/RedpoQ/cdn-mesh-router?display_name=tag" alt="Release"></a>
  <a href="https://github.com/RedpoQ/cdn-mesh-router/releases"><img src="https://img.shields.io/github/downloads/RedpoQ/cdn-mesh-router/total" alt="Downloads"></a>
  <img src="https://img.shields.io/badge/Go-1.24-00ADD8?logo=go" alt="Go 1.24">
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-blue" alt="MIT"></a>
</p>

<p align="center">
  <a href="README.md">简体中文</a> ·
  <a href="https://github.com/RedpoQ/cdn-mesh-router/releases/latest">Download</a> ·
  <a href="docs/setup.md">Setup</a> ·
  <a href="docs/operations.md">Operations</a> ·
  <a href="#faq">FAQ</a>
</p>

---

<p align="center">
  <img src="assets/demo.gif" width="820" alt="One run: scan on the gateway, the selected entrance on the VPS, one changed line in the subscription">
</p>

## Is this for you?

**Yes, if** you already run a VLESS/XHTTP node behind Cloudflare, own a Linux VPS, and have a gateway that runs Linux programs — OpenWrt, ImmortalWrt, iStoreOS, Padavan, Merlin, a Debian soft router, or a NAS — and you want the fastest entrance for *your* broadband to keep updating in Mihomo by itself.

**No, if** you are starting from nothing, only want to change nodes on the router itself, want preferred IPs written into DNS, or use a v2rayN/sing-box client. Better tools exist for those (see [how it compares](#how-it-compares)).

Requirements: a gateway on arm64/amd64/armv5-7/mips/386 with about 15 MiB free, cron or a systemd timer, a direct WAN default route, and a client core with XHTTP support ([Mihomo v1.19.22+](https://github.com/MetaCubeX/mihomo/releases/tag/v1.19.22)).

## Where it runs

The router side is a static Go binary. It needs Linux, `/proc`, and a scheduler; there is no OpenWrt-specific call in it.

| Platform | Status |
|---|---|
| OpenWrt, ImmortalWrt, iStoreOS, GL.iNet firmware | **Verified** (arm64 device, cron) |
| Padavan, AsusWRT/Merlin, FreshTomato, DD-WRT | Works: Linux plus crond; install CFST by hand |
| Debian/Ubuntu soft routers, x86 boxes, NAS (Unraid, OMV, DSM) | Works: use a systemd timer or cron |
| EdgeOS / VyOS | Works: Debian-based, the static binary runs directly |
| MikroTik RouterOS | Not supported: it cannot run an external Linux binary |
| pfSense / OPNsense | Not yet: FreeBSD, and there is no build for it |

## What actually changes

One field, everything else preserved:

```diff
  - name: Tokyo
    type: vless
    port: 443
-   server: 104.16.x.x
+   server: 104.21.74.239
    uuid: <unchanged>
    servername: <unchanged>
    network: xhttp
    xhttp-opts:
      path: <unchanged>
```

The node is not recreated, the subscription URL does not change, and the client keeps its configuration. Refresh the subscription once and you are on the new entrance.

## The problem

The Cloudflare IP a home connection is handed is often not its best one: the same hostname can be tens of milliseconds slower or more than ten times slower at peak on a different IP. And entrances change — the IP that was fast today may not be next week.

Measuring once solves it once. Doing it properly long-term needs three things:

1. **Measure where it matters.** Only your own connection can measure your own connection.
2. **Trust the right evidence.** The router can prove "this edge is fast from here". Only the origin side can prove "this entrance carries my XHTTP node".
3. **Survive a bad switch.** An automatic switch that replaces a working route is worse than no switch.

CDN Mesh closes that loop: measure on the router, decide and verify on the VPS, deliver through a stable subscription, and keep versions so a bad choice can be undone.

## How it compares

| Approach | How far it goes | What you still need | Best for |
|---|---|---|---|
| [CloudflareSpeedTest](https://github.com/XIU2/CloudflareSpeedTest) | Latency, loss, download speed into a CSV | Paste the IP into your config, repeat later | Measuring by hand |
| [luci-app-cloudflare-ip](https://github.com/hello-yunshu/luci-app-cloudflare-ip) and similar | Measures on the router, edits local PassWall/OpenClash | Other devices need their own setup | Making the router's own node faster |
| [openwrt-cf-auto](https://github.com/ChEnLeo-7/openwrt-cf-auto) | Measures on the router, publishes to a Gist | An EdgeTunnel-style deployment | EdgeTunnel users |
| [Worker-Vless2sub](https://github.com/cmliu/WorkerVless2sub) / [CFPilot](https://github.com/xmwengxing/CFPilot) | Generates preferred-IP subscriptions / all-in-one panel | Building from scratch, or wanting a UI | Starting a new setup |
| **CDN Mesh** | Measure → **verify through the tunnel** → stable subscription → rollback | Existing XHTTP node, VPS, a Linux gateway with cron | Keeping an existing node's entrance current |

What it deliberately does **not** do: edit panel nodes, write Cloudflare DNS, change your cloudflared config, carry traffic, or ship a web UI. The controller binds to loopback and is exposed through your existing Tunnel or reverse proxy.

## What it does

| Area | Detail |
|---|---|
| Measure | Scheduled CFST scans with a bounded number of download tests; previous results seed the next run (80% stable, 20% exploration); a proxy/TUN default route refuses to scan |
| Decide | Recent-sample window with time decay, hysteresis, cooldown, and degradation rules; state kept per `network × vps` |
| Verify | A real VLESS/XHTTP tunnel before publishing; optional throughput probes; a speed-based switch between healthy routes needs recent measurements for both |
| Deliver | Atomic writes, versioned subscriptions, ETag 304, only `server` rewritten, ten versions kept |
| Recover | Two failed real probes can roll back to a verified fallback; `pause`, `pin`, `resume`, `rollback` |
| Operate | `status`, `doctor`, `explain`, and `preflight --check-upload`; CLI only |
| Panels | Read a per-VPS panel subscription (Clash/Mihomo YAML or JSON, base64 URI lists, sing-box, Xray) and republish as soon as the template changes |

The router side is a one-shot cron process: about **5.9 MiB** plus CFST's **7.2 MiB**, roughly **13 MiB** of storage and no resident service.

## Quick start

```sh
# 1) Router: install CFST, then prove endpoint + token end to end
cdn-mesh router install-cfst --target /usr/bin/cfst
cdn-mesh preflight --config /etc/cdn-mesh/router.json --check-upload

# 2) Router: one real scan, reported to the controller
cdn-mesh router run --config /etc/cdn-mesh/router.json

# 3) VPS: confirm an entrance was selected
cdn-mesh status --config /etc/cdn-mesh/controller.json

# 4) VPS: add the subscription to Mihomo, then schedule later scans
cdn-mesh router cron --config /etc/cdn-mesh/router.json
```

`--check-upload` sends one deliberately invalid measurement, so a rejection is the proof that routing and the token both work. The first publication can use a single sample, but it still has to pass the tunnel probe, so one scan can already produce a result.

Full steps — systemd, Tunnel ingress, template generation, panel sync: **[docs/setup.md](docs/setup.md)**.

## Supported

| Layer | Supported | Not supported (reported, never silently dropped) |
|---|---|---|
| Template source | Clash/Mihomo YAML and JSON, base64 URI lists, sing-box JSON, Xray JSON (URL or file) | Direct panel API access |
| Protocol and transport | VLESS / VMess / Trojan over TCP / WS / gRPC / XHTTP | Shadowsocks, Hysteria2, TUIC, WireGuard, REALITY — no CDN entrance to choose |
| Tunnel verification | VLESS + XHTTP + TLS, one node per VPS template | WS / gRPC nodes can be published but not tunnel-verified |
| Subscription output | Clash / Mihomo YAML | base64, URI, sing-box output |
| Candidates | IPv4 | IPv6 |

## FAQ

**Do I need XHTTP?**
For verified publication, yes. WS/gRPC nodes can still be published, but without tunnel verification.

**How often does it switch?**
Not on a timer. Switches need margin and cooldown, and a speed-based switch between healthy routes needs recent throughput for both sides. A bad switch can be rolled back.

**What does it cost?**
Download tests per scan are bounded, VPS throughput probes are metered by `quality_bytes`, and the router has no resident process. Numbers are in [router footprint](docs/operations.md#router-footprint).

**Can it break my existing node?**
No. It rewrites `server` in the template and leaves every other field untouched; publication is atomic and a failed write keeps the previous version.

**Can several devices use it?**
Yes, the same subscription URL can be refreshed by several devices.

**v2rayN or sing-box clients?**
Not yet — output is Clash/Mihomo YAML.

## Roadmap

- [ ] Webhook / Telegram alerts when every entrance is failing
- [ ] base64 / URI subscription output for v2rayN and sing-box clients
- [ ] IPv6 candidates
- [ ] Direct panel API access

Open an issue with your scenario; real use cases get priority. Pull requests are welcome — see [CONTRIBUTING.md](CONTRIBUTING.md).

## Documentation

- [Setup and first verification](docs/setup.md)
- [Operations: status, tuning, rollback, diagnosis](docs/operations.md)
- [Current scope and known gaps](docs/project-status.md)
- [Deployment assets](deploy/README.md)
- [Security policy](SECURITY.md) · [Contributing](CONTRIBUTING.md)

## Acknowledgements

The measurement engine is [CloudflareSpeedTest](https://github.com/XIU2/CloudflareSpeedTest); subscription formats and XHTTP behaviour follow [Mihomo](https://github.com/MetaCubeX/mihomo). Neither of those projects exists here without them.

## License

[MIT](LICENSE)

---

If this saves you from measuring by hand and editing nodes again, a **Star** helps the next person maintaining a self-hosted node find it.
