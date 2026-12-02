# OpenWrt deployment reference

## Architecture mapping

| Router CPU / installed Linux ABI | Package suffix |
| --- | --- |
| AArch64 | `arm64` |
| x86-64 / x86 32-bit | `amd64` / `386` |
| ARMv7 / ARMv6 / ARMv5 | `armv7` / `armv6` / `armv5` |
| MIPS 32-bit, big / little endian | `mips` / `mipsle` |
| MIPS 64-bit, big / little endian | `mips64` / `mips64le` |

Check `uname -m` and the OpenWrt package architecture (`opkg print-architecture` or `apk --print-arch`). MIPS devices can report the same kernel machine name on different userspace ABIs. Use the installed ABI to choose word size and endianness.

Run `sh scripts/build-router.sh <suffix>` from the repository root or download the matching CI artifact. Check the archive with `sha256sum -c` using its companion checksum file. The archive is a standalone executable for manual installation. It keeps `router`, `preflight`, `profile`, and `version`. Use the full binary on the VPS and for interactive XHTTP measurements on a trusted workstation.

The build matrix verifies compilation and package checksums. Before enabling cron on a new device, run `cdn-mesh version`, install the matching CFST binary, and run `cdn-mesh preflight`. The CFST installer uses the Go build's ARM level automatically. For an older full binary built without detectable settings, supply `--arch armv5`, `--arch armv6`, or `--arch armv7`.

## What the router does and does not hold

The router measures candidate entrance IPs and uploads them. It never receives a
node UUID, an XHTTP path, or a subscription template, and it cannot read a
subscription. Credentials and templates stay on the VPS. A compromise of the
router yields its upload token, which can report measurements but not publish a
node.

```text
OpenWrt cron ── HTTPS /measurements ──▶ VPS controller
                                          │ policy + tunnel probe
                                          ▼
                                     /var/lib/cdn-mesh/subscriptions/<network>/<vps>/current.yaml
                                          │ served at /sub/<network>/<vps>/<token>
                                          ▼
                                    Clash / Mihomo (refresh)
```

## Install and footprint

```sh
# on the router, in a scratch directory
cd /tmp
# copy the archive and its .sha256 file here, then:
sha256sum -c cdn-mesh-router-linux-arm64.tar.gz.sha256
tar -xzf cdn-mesh-router-linux-arm64.tar.gz
install -m 0755 cdn-mesh /usr/bin/cdn-mesh
rm -f cdn-mesh
cdn-mesh version
cdn-mesh preflight --config /etc/cdn-mesh/router.json
```

Measured on an ARM64 OpenWrt device with 239 MB RAM and 31 MiB free overlay:

| Item | Full build | Router package |
| --- | --- | --- |
| `cdn-mesh` | 9.4 MiB | 5.9 MiB |
| RSS while running `check --dry-run` | 7.6–7.7 MiB | 5.7–5.9 MiB |
| Resident service | none (one-shot cron) | none (one-shot cron) |

Keep CFST (about 7.2 MiB) on the device. Together the two binaries need roughly
13 MiB of flash. The router package omits the controller, projector, and local
probe commands, so it is not usable as a VPS controller.

Flash writes per scan are a few hundred bytes for the CIDR source plus under a
kilobyte for the result CSV. Candidate lists and CFST logs are written to `/tmp`.
Do not move `result_file` to `/tmp` unless the device never reboots between
scans: `router check` reads that file.

## Uninstall

```sh
crontab -l | grep -v 'cdn-mesh router' | crontab -
rm -f /usr/bin/cdn-mesh
# keep /usr/bin/cfst and /etc/cdn-mesh unless you are removing the whole stack
```

## Dependencies

The Go binary is static and needs no runtime. CFST is an external static binary.

Check package manager:

```sh
command -v apk || command -v opkg
```

Required tools for deployment and operation:

- `ca-bundle`
- `curl` only for deployment verification
- `flock` only for legacy wrappers
- `ip`/`nft` only if measurement isolation is later enabled

## Paths

Recommended:

```text
/usr/bin/cdn-mesh
/usr/bin/cfst
/etc/cdn-mesh/router.json
/etc/cdn-mesh/upload.token
/etc/cdn-mesh/probe.token
/etc/cfst-ip.txt
/etc/cfst-result.csv        # default; the deployed example uses /etc/cdn-mesh-result.csv
/var/log/cdn-mesh.log
```

Config and token files must be root-only:

```sh
chmod 600 /etc/cdn-mesh/router.json /etc/cdn-mesh/upload.token /etc/cdn-mesh/probe.token
```

## Cron

The router agent is one-shot. Use cron, not a resident service. Generate the
exact lines for the deployed tier instead of hand-editing them:

```sh
cdn-mesh router cron --config /etc/cdn-mesh/router.json
```

For `balanced` that prints:

```cron
37 */12 * * * /usr/bin/cdn-mesh router run --config /etc/cdn-mesh/router.json --log /var/log/cdn-mesh.log --max-log-mib 1
13 */2 * * * /usr/bin/cdn-mesh router check --config /etc/cdn-mesh/router.json --log /var/log/cdn-mesh.log --max-log-mib 1
```

`router run` scans and uploads; `router check` performs one handshake per
candidate in the last scan result and reports path latency. Check the cost before
enabling it:

```sh
cdn-mesh router check --config /etc/cdn-mesh/router.json --dry-run
```

`nano` has no check line at all. Pick a minute that does not overlap the existing
CFST job during migration. `router run` rotates its log at 1 MiB and retries
transient upload failures three times with the same idempotency key.

## Preflight

```sh
cdn-mesh preflight --config /etc/cdn-mesh/router.json
```

Check:

- Correct architecture.
- The profile matches the hardware (`cdn-mesh profile detect` suggests one).
- CFST exists and is executable.
- CIDR file exists.
- Token file exists and is not empty.
- Probe token exists when the profile enables the periodic check.
- Enough free overlay for result/log files.

## Proxy isolation warning

If Mihomo, PassWall, OpenClash, or another TUN/proxy is active, CFST may measure through the proxy. The agent detects common TUN/WG default routes and refuses to scan unless `allow_proxy_route=true` is explicitly set after direct-WAN routing is verified. Full UID/fwmark isolation is still environment-specific; do not claim direct-WAN measurement when the guard is bypassed.

## Multi-WAN

The current agent uses the default route. If the router has multiple WANs, bind/select the intended WAN before production use. Interface binding is not yet implemented for the CFST child process.
