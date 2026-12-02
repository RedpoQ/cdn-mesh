# CDN Mesh

**Automatically select a Cloudflare ingress IP for your existing VLESS/XHTTP node.** OpenWrt measures from your own connection. A VPS verifies candidates through the tunnel and publishes the selected one. Mihomo gets the new IP when it refreshes the same subscription URL.

[简体中文](README.md) · [Download](https://github.com/RedpoQ/cdn-mesh-openwrt/releases/latest) · [Setup](docs/setup.md) · [Operations](docs/operations.md)

## Requirements

- An OpenWrt router on the internet connection you want to measure.
- A Linux VPS and an existing VLESS/XHTTP node behind Cloudflare.
- A client with XHTTP support, such as [Mihomo v1.19.22 or later](https://github.com/MetaCubeX/mihomo/releases/tag/v1.19.22).

The first release measures IPv4 candidates, verifies VLESS/XHTTP tunnels, and serves Clash/Mihomo YAML. A result describes the ISP connection that measured it. The controller keeps decisions separate for each network and VPS.

## How it works

1. OpenWrt runs [CloudflareSpeedTest](https://github.com/XIU2/CloudflareSpeedTest) from cron under a download-test budget and reports its candidates over HTTPS.
2. The controller checks candidates through the real tunnel. With throughput probes enabled, a speed-based switch between healthy routes requires recent throughput evidence for both. The controller can fail over to a verified candidate and supports manual pinning and rollback.
3. The subscription publishes the selected entrance IP for the existing node. Credentials stay on the VPS. Use a local template or sync from a subscription source configured for that VPS.

The router executable is about **5.9 MiB** on a tested AArch64 OpenWrt device. Together with CFST, that installation uses about **13 MiB** of storage. [Measurement details and architecture matrix](docs/operations.md#router-footprint)

## Get started

1. Get the controller binary and the router archive for your architecture. Verify the checksums. On the VPS, fill in [the controller example](config.example.json), prepare a node template or configure a panel source, and expose the loopback controller through HTTPS.
2. On OpenWrt, fill in [the router configuration](router.example.json) and install CFST. Run `cdn-mesh preflight --config /etc/cdn-mesh/router.json --check-upload`, then `cdn-mesh router run --config /etc/cdn-mesh/router.json` to collect the first measurements.
3. Check `cdn-mesh status --config /etc/cdn-mesh/controller.json` on the VPS and add the generated subscription URL to Mihomo. Schedule later scans with the cron entries from `cdn-mesh router cron`.

[Full setup](docs/setup.md) · [Operations and rollback](docs/operations.md) · [Contribution guide](CONTRIBUTING.md) · [MIT license](LICENSE)
