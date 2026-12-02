# Contributing

Thanks for taking a look. This project touches a live network path, so the bar
for changes is "prove it still works", not "it compiles".

## Before you start

- Read `docs/project-status.md` for the current boundary, and
  `docs/operations.md` for how the parts fit together.
- For anything that changes publication, rollback, or the decision engine, read
  `.agents/skills/cdn-mesh-publication-verify/SKILL.md` first. It explains the
  invariants the subscription must never break.
- Open an issue before a large change. Small fixes and documentation can go
  straight to a pull request.

## Local checks

Every pull request must pass the same gates as CI:

```sh
gofmt -l . | tee /tmp/fmt && test ! -s /tmp/fmt
go vet ./...
go test -race ./...
sh verify/run.sh
```

`verify/run.sh` needs `java` 11 or newer plus `curl`, and checks the publication
protocol against a TLA+ model and against the real controller. A model change
without a matching code change, or the reverse, fails it on purpose.

`scripts/check-no-private-infra.sh` fails when a real hostname, server address or
provider name slips into a commit. This repository is developed in public, and a
fixture is as public as the README: use `sub.example.com` for hosts and
`192.0.2.x` for addresses that must not route anywhere.

To build what users download:

```sh
sh scripts/build-router.sh arm64   # router package, any arch from the matrix
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath \
  -ldflags="-s -w" -o cdn-mesh-linux-amd64 ./cmd/cdn-mesh
```

## What a good change looks like

- **Small and traceable.** One concern per commit; the message says what changed
  and why the old behaviour was wrong.
- **Tested where it can regress.** A bug fix needs a test that fails without it.
  Measurement, policy, and projection changes need coverage at the level that
  actually breaks.
- **Honest about cost.** Router CPU, memory, flash writes, and VPS traffic are
  documented numbers. If a change moves them, update the tables and the
  assertions that guard them.
- **No new secrets in the repository.** Tokens, UUIDs, subscription URLs, real
  hostnames and real server IPs stay out of code, tests, examples and issues.
  Use documentation ranges such as `192.0.2.0/24` or `203.0.113.0/24`.

## Reporting something that does not work

Include the versions (`cdn-mesh version` on both ends), the transport, and a
sanitized `cdn-mesh explain --json` summary. Remove node credentials,
subscription URLs and private hostnames before posting.

For a security problem, follow `SECURITY.md` instead of opening an issue.
