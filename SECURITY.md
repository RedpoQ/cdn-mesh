# Security policy

## Reporting a vulnerability

Do not open a public issue. Use the repository's **Security → Report a
vulnerability** page to open a private advisory, which lets us discuss and fix
before anything is public.

Please include:

- the affected version (`cdn-mesh version`) and platform,
- which component: router agent, controller, subscription endpoint, template
  sync, or the XHTTP prober,
- a reproduction that does not contain working credentials. Replace tokens,
  UUIDs and hostnames with placeholders.

If a report involves a secret that may already be exposed, rotate it first:
the subscription token, upload/probe/admin tokens, and the node credentials in
your templates are all independent of this code base.

## Supported versions

Only the newest tagged release is supported. Fixes land as a new tag rather
than a backport.

## What this project assumes

- The controller binds to loopback. Exposing it directly to the internet is not
  a supported configuration; put it behind Cloudflare Tunnel or a reverse proxy
  with TLS.
- Subscription URLs are bearer credentials. Treat them like passwords: keep them
  out of logs, screenshots, browser history shared with others, and access logs
  at the proxy in front of the controller.
- Token files should be `0600` or `0640` with a dedicated service group. `doctor`
  reports world-readable ones.
- The router holds candidate IPs and one upload token, never node credentials or
  subscription templates.
- `cdn-mesh` never writes to Cloudflare. It only measures, decides, and serves a
  subscription body.

## Out of scope

- Weak or reused panel credentials on your VPS.
- Bypassing a provider's terms of service, or using this to operate a public
  proxy service for others.
- Vulnerabilities in Cloudflare, OpenWrt, Xray/sing-box, or the panels it reads
  from. Report those upstream.
