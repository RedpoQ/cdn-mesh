# Operations

## Normal operation

The system is designed to run unattended:

```text
Router every 12 hours
→ bounded CFST scan
→ TLS/HTTP validation
→ Top-N upload per VPS
→ Controller policy decision
→ versioned subscription publication
→ Clash/Mihomo subscription refresh
```

The VPS controller also runs VLESS/XHTTP canaries. The default balanced profile checks liveness every five minutes. It considers automatic failover after two consecutive real-path failures.

Who holds what:

| Data | Router | VPS |
| --- | --- | --- |
| Candidate IPs, loss, latency, speed, edge code | measured here | stored and ranked |
| Upload and probe tokens | yes | verifies them |
| Node credentials, XHTTP path, subscription template | **no** | yes |
| Selected IP and published subscription | **no** | yes |

The router cannot publish a node or read a subscription. It reports measurements over HTTPS; the controller decides and writes the subscription body.

## Router footprint

Measured on an ARM64 OpenWrt device (MT7981-class, 239 MB RAM, 62 MB overlay with
31 MiB free) that already ran the full binary:

| Item | Full build | Router package |
| --- | --- | --- |
| `cdn-mesh` binary | 9.4 MiB | **5.9 MiB** |
| Resident memory, `router check --dry-run` | 7.6–7.7 MiB | **5.7–5.9 MiB** |
| Commands | everything | `router`, `preflight`, `profile`, `version` |

CFST is a separate 7.2 MiB binary and is unchanged by either build. A complete
router install is therefore about **13 MiB of flash** instead of 16.6 MiB, and
about 5 MiB of RAM per cron job instead of 8 MiB. Peak memory during a full CFST
scan is not measured yet; the scan is the heaviest step.

Flash writes are small: the CIDR source is a few hundred bytes and the last
result CSV under a kilobyte, each rewritten twice a day. Candidate lists and CFST
logs live in `/tmp`. Keep `result_file` in `/etc` anyway: a device that reboots
between scans would otherwise lose the list `router check` needs.

The router package is a separate build, not a stripped runtime:

```sh
sh scripts/build-router.sh arm64   # or armv5/armv6/armv7/mips/mipsle/mips64/mips64le/386/amd64
```

CI builds every architecture and uploads an archive plus a SHA-256 file. A
verified archive was run on the ARM64 device: it read the existing
`router.json`, and `router check --dry-run` produced the same plan as the full
binary (10 probes).

## Candidate selection and verification

The router keeps previous Top-N seeds and randomly draws about one fifth of the remaining scan slots each round. Use the optional policy setting `allowed_colos` to restrict candidate edge locations. A missing edge location fails a configured allow list.

With the canary enabled, the controller requires a successful VLESS/XHTTP probe within `verify_max_age_seconds` for automatic promotion and failover. The current subscription continues to serve while `status` shows a candidate in `verify_pending`. Router HTTPS reports are logged and controller probes provide the tunnel evidence for the decision. A liveness probe reads a small target response. If `min_real_speed_mbps` sets a speed floor, the controller can schedule a throughput probe before publishing.

The router's own path reports (`/quality`, every two hours) are the only evidence taken from the network that actually uses the route. They never promote a candidate: reaching an edge from one uplink does not prove the tunnel behind it. They do demote it — `rollback_after` consecutive failures release the active route — which is the case the VPS-side canary cannot see, an edge that stopped working for one uplink while it still answers from the VPS. `explain` shows the count as `client-fail=`.

The `quality_conns` setting splits a candidate's byte budget across concurrent sessions. Each session skips a warm-up portion before timing payload delivery. The throughput estimate sums their individual rates.

## Compare two IPs from the client network

On a trusted computer using the same broadband connection as your OpenWrt router, use the full binary and a local, private Clash template containing one VLESS/XHTTP node. Route both tests through the WAN you are evaluating. The command keeps the template, target, payload size, and timeout fixed and alternates the order of the two entrance IPs. It does not upload results or change the subscription.

```sh
cdn-mesh quality --template templates/sj.yaml \
  --ip '<current-ip>' --against '<challenger-ip>' --rounds 3 \
  --target 'speed.cloudflare.com:80/__down?bytes=2097152' --bytes 2097152
```

This example reads up to 12 MiB of payload across six probes. Compare successful requests first, then median TTFB and median throughput of successful probes. Repeat at the time of day when your connection is usually slow.

## Panel-backed templates

`template_sources` makes a panel the source of truth for its VPS. Each entry needs exactly one of `url` or `file`, and any of:

| Field | Meaning |
| --- | --- |
| `transport` | Preferred CDN transport: `xhttp` (default), `ws`, `grpc`, or `any`. Falls back in that order before failing. |
| `select` | Node ID to use. Required when a panel publishes more than one candidate of the chosen transport. |
| `include_direct` | Keep non-CDN nodes in the generated template. |
| `refresh_seconds` | Refresh cadence, at least 300. Default 6 hours. |
| `max_bytes` | Response size cap. Default 4 MiB. |

Accepted formats: Clash/Mihomo YAML, Clash JSON, base64 URI lists (VLESS/VMess/Trojan), sing-box JSON, and Xray JSON. A Clash source is copied verbatim apart from `server`, so fields this code does not model survive. Other formats are rebuilt into Clash YAML, which means the CDN node must be one of VLESS, VMess or Trojan over TCP/WS/gRPC/XHTTP; an unsupported protocol is reported instead of silently dropped.

A sync that changes the template also republishes each network's subscription for that VPS, so a rotated UUID or a moved XHTTP path reaches the client without waiting for the next measurement. Probes are reloaded at the same time, so the canary never keeps using retired credentials.

Run it on demand:

```sh
cdn-mesh sync --config /etc/cdn-mesh/controller.json
cdn-mesh sync --config /etc/cdn-mesh/controller.json --vps sj
```

The response lists the detected format, the selected node id, whether the template changed, and the candidate ids when selection was ambiguous.

## Daily checks

No action is required when everything is healthy. For an occasional check:

```bash
cdn-mesh doctor --config /etc/cdn-mesh/controller.json
cdn-mesh status --config /etc/cdn-mesh/controller.json
cdn-mesh explain --config /etc/cdn-mesh/controller.json --network mobile-home --vps sj
```

Router:

```bash
cdn-mesh preflight --config /etc/cdn-mesh/router.json
tail -n 20 /var/log/cdn-mesh.log
```

## Subscription cutover

1. Deploy the Controller on a new loopback port.
2. Verify `/healthz`, `/status`, and both subscriptions.
3. Add Tunnel routes for `/sub/{network}/{vps}/{token}`.
4. Update Clash/Mihomo profile URLs.
5. Refresh subscriptions and compare content hashes.
6. Keep the previous service available until verification is complete.

Do not print subscription URLs or tokens in logs or chat.

## Manual controls

```bash
# Refresh the current template immediately
cdn-mesh republish --config controller.json --network mobile-home --vps sj

# Freeze automatic policy changes
cdn-mesh pause --config controller.json --network mobile-home --vps sj

# Pin a validated candidate
cdn-mesh pin --config controller.json --network mobile-home --vps sj --ip 104.21.74.239

# Resume automatic policy
cdn-mesh resume --config controller.json --network mobile-home --vps sj

# Republish a previous version as a new one (keeps the old record intact)
cdn-mesh rollback --config controller.json --network mobile-home --vps sj --version 2
```

A manual rollback stays pinned until `resume`. It publishes the old content under
a new version number and records `rollback_of`, so the source version keeps its
own metadata. The controller keeps the newest 10 versions per subscription.

## Profiles

`profile` in `controller.json` and `router.json` selects the deployment's cost
class. Anything written explicitly overrides the tier, so a single value can be
tuned without leaving the tier.

| Profile | Router scan | Router path check | Controller probes |
|---|---|---|---|
| `nano` | 12h, 2 download tests × 2s | off | liveness only, 15 min |
| `light` | 12h, 3×2s | every 4h, 3 IPs | + 2 MiB over 2 streams every 60 min |
| `balanced` | 12h, 4×3s | every 2h, 5 IPs | + 4 MiB over 2 streams every 30 min |
| `full` | 8h, 5×5s | every 1h, 6 IPs | + 4 MiB over 3 streams every 15 min |

`cdn-mesh profile list` prints the traffic estimate next to each tier and marks
the one this host suggests. `cdn-mesh router check --dry-run` prints exactly how
many probes and bytes the next path check will use, without sending anything.

Use `nano` when the router has 64 MiB of RAM or the uplink is metered; use
`light` for typical OpenWrt; `balanced` is the default; `full` assumes an
unrestricted VPS and a fast link.

## Per-network tokens

A single upload token lets any reporter write for any allowed network, because
`network_id` comes from the request body. One operator with one network is fine.
More than one reporter, or more than one operator, is not: bind a token per
network.

```json
"upload_token_files": {
  "mobile-home": "/etc/cdn-mesh/upload.mobile-home.token",
  "office": "/etc/cdn-mesh/upload.office.token"
},
"probe_token_files": {
  "mobile-home": "/etc/cdn-mesh/probe.mobile-home.token"
}
```

A network without an entry still falls back to `upload_token_file` /
`probe_token_file`, so this can be rolled out one network at a time. Reported
values are bounded (`speed_mbps` 10000, latencies 600000 ms): the score is
linear in speed, so one absurd sample would otherwise dominate every honest
candidate.
## Canary

Two loops run when `canary.enabled` is true:

- Liveness every `interval_seconds`: real TLS/HTTP2 + VLESS/XHTTP handshake per
  candidate (active IP + `top_k` strongest). Two consecutive real-path failures
  roll the active candidate back.
- The liveness sweep runs `sweep_concurrency` probes in parallel under a
  `sweep_budget_seconds` wall-clock budget. The default budget is two thirds of
  the liveness interval. A probe cut short by the budget is counted as skipped.
  Scheduled throughput probes use the same budget and run one candidate at a
  time so downloads do not compete for bandwidth.
- At each `quality_interval_seconds` tick, the controller checks whether the active candidate or a competitive challenger needs a new throughput sample. It measures at most two IPs and skips candidates with fresh enough throughput or a recent failed probe. Each measurement uses up to `quality_bytes` of payload. Liveness and a configured `min_real_speed_mbps` threshold also inform publication.

With `canary.quality_target` configured, replacing a healthy route for speed
requires recent tunnel throughput for both routes. The scheduled throughput
sweep collects missing samples. First publication and recovery from a failed
route can use a liveness result when `min_real_speed_mbps` is zero. A
liveness-only profile compares router scan scores and confirms reachability
through the tunnel.

The liveness loop is what makes the system react in minutes: each result also
feeds a bounded path-latency window that `latency_ceiling_ms` gates on,
so congestion is caught long before the router's next twelve-hour upload. It adds
no load to the router: the Controller measures from data it already collects.

Manual one-shot check through the real tunnel:

```bash
cdn-mesh canary \
  --template /etc/cdn-mesh/templates/sj.yaml \
  --ip 104.21.74.239 \
  --target 1.1.1.1:80 \
  --timeout 8
```

The canary performs a real TLS/HTTP2 + VLESS/XHTTP handshake. It requires exactly one VLESS XHTTP node in the template. Credentials remain VPS-side.

`cdn-mesh quality` uses the same handshake but also pulls bytes through the
tunnel, so it reports what the node actually delivers:

```bash
cdn-mesh quality --template /etc/cdn-mesh/templates/sj.yaml --ip 104.21.74.239 \
  --target 'speed.cloudflare.com:80/__down?bytes=8388608' --bytes 4194304
```

## Tuning selection quality

| Setting | Effect |
|---|---|
| `min_speed_mbps` | Hard floor on the latest sample. Raise until marginal IPs are rejected. |
| `max_loss` | Hard ceiling on loss. Above ~5% a proxy entrance is unusable. |
| `hysteresis` | How much more end-to-end throughput a challenger must deliver to take over. |
| `reentry_hysteresis` | How much more it must deliver to take the route back from the candidate that just replaced it. Defaults to twice `hysteresis`; without it two near-equal edges trade the top spot every cooldown. |
| `degrade_margin` | How far the incumbent must fall below its own reference before it is replaced. |
| `score_half_life_seconds` | How fast an old sample stops counting. |
| `validation_ttl_seconds` | How long a validation is trusted. Keep it above the router upload interval. |
| `min_real_speed_mbps` | Requires measured tunnel throughput before promotion. Needs `canary.quality_target`. |
| `real_ttl_seconds` | How long a real-path sample stays usable. |
| `latency_ceiling_ms` | Rejects a candidate whose median path latency exceeds it, so latency can block a route but never promote one. |
| `probe_min_samples` | Successful liveness samples needed before latency is trusted (bounded window of 6). |
| `probe_ttl_seconds` | How long a liveness sample may drive decisions; keep it at least 3× `interval_seconds`. |
| `canary.sweep_concurrency` | Probes in flight per sweep, 1–8. Higher shortens a sweep, costs more VPS CPU. |
| `canary.sweep_budget_seconds` | Wall-clock ceiling per sweep; must not exceed `interval_seconds`. |

Router-side knobs (`router.json`, normally set by the profile):

| Setting | Effect |
|---|---|
| `check.enabled` | Whether the cheap path check runs between scans. |
| `check.interval_minutes` | Check cadence; drives the daily probe count. |
| `check.max_ips` | Candidates checked per VPS; drives bytes per round. |
| `check.concurrency` | 1–4. Keep low on single-core routers. |
| `check.timeout_seconds` | Per-probe budget; a slow edge fails fast. |
| `scan.download_count` / `scan.download_secs` | Maximum download attempts and seconds per attempt. CFST selects the download candidates by latency. |
| `scan.min_speed` | Minimum reported CFST download speed (MB/s as shown in its CSV). The router filters results after downloading. If none qualify, it keeps the previous result file and uploads no new measurements. |
| `pool_file` | Where the router remembers what each /24 block looked like. Defaults to `cdn-mesh-pool.json` beside `result_file`. Delete it to forget everything and fall back to the old fixed-stride sampling. |
| `scan.fast_rtt_ms` | A block whose last latency is at or under this counts as nearby. 120 ms separates a ~45 ms Hong Kong edge from a ~185 ms Los Angeles one without naming either. |
| `scan.preferred_share` | Fraction of sampled blocks that the pool may fill with nearby blocks. 0.5 keeps half the budget for exploration, which is the only way an unvisited block can ever be found. |

Sanity check after changing them:

```bash
cdn-mesh doctor --config /etc/cdn-mesh/controller.json   # warns about zero eligible candidates
cdn-mesh explain --config /etc/cdn-mesh/controller.json --network mobile-home --vps sj
```

`explain` shows `score` (last sample), `window` (recent median used for ranking),
`peak` (historical reference only) and the real-path columns when available.

## Router safety

- CFST candidates are capped and seeded from previous Top-N results.
- Logs rotate at 1 MiB by default.
- Upload retries transient failures three times with the same idempotency key.
- The router refuses to scan when the default route looks like TUN/WG unless explicitly overridden after direct-WAN routing is verified.

## Rollback

Use the deployment Agent Skill or restore the backed-up cron, systemd, Tunnel, and profile configuration. Keep `/var/lib/cdn-mesh` unless deletion is explicitly approved.

## Known unattended gap

The system can detect stale measurements, expired validation, and failed real-path
probes, but it does not yet push notifications. Add Telegram, email, or webhook
alerts before relying on it without periodic manual checks.

## First activation

A deployment that has never published anything may publish from a **single
measurement sample**, but only when the tunnel probe confirms it. There is no
route to protect yet, and the probe still has to open a real VLESS/XHTTP session
before the subscription changes.

Once a route exists the normal rules apply: `promote_after` samples per
candidate. Without the probe gate (canary disabled) the first publication also
needs `promote_after` samples, because a single measurement is exactly the fluke
that threshold exists for.

## Diagnosing a fresh deployment

Check the router's files, then prove the upload path end to end:

```sh
cdn-mesh preflight --config /etc/cdn-mesh/router.json
cdn-mesh preflight --config /etc/cdn-mesh/router.json --check-upload
```

`--check-upload` sends one measurement with the reserved address
`192.0.2.1`. A working controller rejects it, and that rejection is the
success signal: endpoint, Tunnel route, and token all work. The command names
what failed instead of leaving you with a timeout:

| Result | Meaning |
| --- | --- |
| rejected with "not a Cloudflare address" | path and token are correct |
| "token rejected for network" | token file does not match the controller |
| "not routed to the controller" | Tunnel or reverse-proxy path is missing |
| "cannot reach" | DNS, TLS, or the tunnel itself is down |
| "accepted an invalid measurement" | the ingest endpoint lost its candidate validation |

On the controller, `doctor` checks local files before any network call:
token files exist, are not empty, and are not group- or world-readable;
subscription tokens exist for every network and VPS; templates exist and contain
`__PREFERRED_IP__`; and a throughput floor is not configured with the
canary disabled. It exits non-zero when an error-level problem is found, so it
can gate automation.
