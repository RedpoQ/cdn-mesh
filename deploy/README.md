# Deployment assets

Templates used by the deployment guide in [the Agent Skill](../.agents/skills/cdn-mesh-deploy/SKILL.md).

## Files

- `systemd/cdn-mesh.service`: hardened VPS controller unit.
- `systemd/cdn-mesh-router.service` + `.service.timer`: gateway scan on systemd-based hosts (Debian soft routers, NAS, x86 boxes).
- `cron/cdn-mesh.cron`: the same schedule as crontab entries, for OpenWrt, Padavan, Merlin, and other cron-only systems.
- `cloudflared/ingress.fragment.yml`: shadow ingress entry to merge, not overwrite.

## Configuration

Use the repository-root examples:

- `config.example.json`
- `router.example.json`

Replace all example hostnames, paths, network IDs, VPS IDs, and tokens. Never commit real tokens or private subscription URLs.

## Gateway schedule

Pick one, not both.

- **cron** (OpenWrt and most firmware): install the lines printed by `cdn-mesh router cron --config /etc/cdn-mesh/router.json`. The bundled `cron/cdn-mesh.cron` shows the balanced tier.
- **systemd timer** (Debian/Ubuntu, NAS, x86): copy `systemd/cdn-mesh-router.service` and `systemd/cdn-mesh-router.timer` to `/etc/systemd/system/`, then `systemctl enable --now cdn-mesh-router.timer`.

On systemd hosts, consider moving `result_file` to `/var/lib/cdn-mesh/router-result.csv` so the one-shot job does not need to write under `/etc`.

## Deployment order

1. `plan`
2. Back up existing files.
3. Install the shadow VPS controller on a new loopback port.
4. Merge and validate Tunnel ingress.
5. Install the gateway binary, config, and schedule without removing the legacy job.
6. `verify`
7. Cut over only after explicit approval.
8. Keep rollback backups until verification is complete.
