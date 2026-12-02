# Project status

## Complete

- Tag-triggered releases with the full Linux ARM64/AMD64 and Windows AMD64 binaries, ten router packages, per-asset checksums, and `SHA256SUMS`.
- Compact Linux router packages for ARM64, ARMv5/v6/v7, 32- and 64-bit MIPS in both byte orders, and x86/AMD64.
- OpenWrt one-shot router agent with cron operation.
- Architecture-aware CFST installation and SHA256 verification.
- Bounded `/24` candidate scanning with previous Top-N seeds.
- Top-N upload per network and VPS.
- Per-network + per-VPS policy state.
- Validation threshold, hysteresis, cooldown, and rollback.
- Bounded sample window with decayed ranking (no lifetime-peak lock-in).
- Explicit degradation-based demotion when the active candidate collapses.
- Expiring validation evidence and majority-of-window eligibility.
- Real-path VLESS/XHTTP throughput measurement with a bounded schedule and an optional promotion gate.
- Alternating two-IP comparison from the client network with success counts and medians.
- Concurrent state-machine locking.
- Persistent request-id replay rejection.
- Pending-action recovery after interrupted publication.
- Versioned subscription projection and manual rollback. Each subscription keeps its newest ten published versions next to `current.yaml`.
- Native VLESS/XHTTP canary with automatic rollback.
- Real-path quality probes (`/quality`, `cdn-mesh quality`) with automatic rollback.
- Proxy/TUN default-route guard.
- Human-readable `status`, `doctor`, and `explain`, with `doctor` linting tokens, templates, and subscription-token coverage.
- End-to-end upload preflight (`preflight --check-upload`) that distinguishes a bad token from a missing route.
- First-publication bootstrap: one confirmed sample is enough when nothing is being served and the tunnel probe passes.
- Pause, pin, resume, and republish controls.
- Clash/base64/URI/sing-box/Xray node discovery.
- Panel-backed templates: per-VPS subscription sources refresh the template and republish on change.
- Clash template rendering that preserves node fields.
- Deployment Agent Skill and systemd/cron/Tunnel templates.
- CLI-only operation (`status`, `explain --json`) with no web UI.

## Environment-specific or optional

- Telegram/email/webhook alerts.
- Full UID/fwmark isolation for routers that must run a local proxy/TUN.
- Multi-WAN interface binding.
- IPv6 candidates.
- Edge-location (`allowed_colos`) policy in ranking. Locations are collected and preserved, and the gate exists, but the ranking does not use them yet.
- Per-router credentials and mandatory HMAC.
- sing-box/base64/VLESS URI subscription output.
- Multi-user or multi-tenant administration.

## Current boundary


The core measurement, policy, projection, canary, rollback, and panel-sync loop is complete for a single-router Clash/Mihomo deployment over IPv4. Unattended alerting, proxy-router isolation, a second subscription output format, and IPv6 remain follow-up work.

Footprint numbers in the docs are measured on one ARM64 OpenWrt device and one VPS. Router peak RSS during a full CFST scan is not measured yet; only the dry-run and check paths are.
