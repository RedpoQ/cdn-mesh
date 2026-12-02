---
name: cdn-mesh-publication-verify
description: Check that the controller still keeps the served subscription in step with the decided candidate. Use when editing the decision, publication, rollback or pending-recovery code in internal/policy, internal/projection or internal/controller, and when a subscription stops tracking the active candidate or a rollback reports the wrong version.
---

# Publication protocol verification

A model check of one property, plus a test that the same property still holds in
the real code. Run it before you finish any change to the functions listed under
**Coverage**.

## What is verified

**The subscription never disagrees with the decided candidate unless a queued
action will reconcile them.** If it breaks, phones keep dialing an IP the
controller has already abandoned and nothing is left to fix it, until an operator
notices and repins by hand.

Three invariants and one temporal property carry that:

| Property | Plain meaning |
|---|---|
| `NoSilentDivergence` | Serving a different IP than the decision means a pending action exists |
| `PendingIsNewest` | A queued action belongs to the latest decision, so a replay cannot resurrect an older one |
| `PublishedNotAhead` | The version on disk never runs ahead of the decision layer |
| `VersionNeverDecreases` | A published version number never goes backwards |

## Run it

```sh
sh verify/run.sh
```

Exit code 0 means both halves agree. It needs `java` 11 or newer (CI uses
Temurin 21), `curl`, `go`, and a POSIX shell. On Windows run it from WSL or Git
Bash; `wsl -d dev -- env PATH=/mnt/c/Users/$USER/go-sdk/go/bin:/usr/bin:/bin sh verify/run.sh`
works if the Go SDK sits in the Windows user profile as this repo's is.

The first run downloads `tla2tools` v1.7.4 into `verify/publication/.tools` and
verifies its SHA256. The whole check takes about ten seconds.

`verify/run.sh` does two things:

1. `verify/publication/run.sh` runs the model three times: once against the
   shipped behaviour, which must pass, and twice against deliberately broken
   variants, which must be caught. If a broken variant stops failing, the check
   exits non-zero: a checker that cannot fail proves nothing.
2. `go test ./verify/ ./internal/controller/ -run ...` asserts the same
   properties against the real `App`, plus the drift checks.

## Read a failure

**From the model.** The output names the violated property and prints the
shortest behaviour that reaches it as numbered states. Read it with the
`/statechart` skill, which turns those states into a path in plain words and
draws the shape of the protocol when everything passes. Do not copy its commands
here; they change between machines.

**From the Go tests.** The failure prints the event trace that led there, in this
repo's nouns:

```
silent divergence: serving 104.21.74.239, decided 172.66.196.31, nothing queued
```

**From the drift tests.** `verify/drift_test.go` names the declaration that moved
or the ordering that changed, for example:

```
publishDecision clears the obligation before publishing, so a failed write
leaves nothing to replay
```

## Real bug or modelling error

| Model | Go tests | Reading |
|---|---|---|
| violates | fails | Product bug. Report the counterexample, do not weaken the property. |
| passes | fails | The code broke something the model treats as one step, or the test's own setup is wrong. Check the trace first. |
| violates | passes | The model drifted from the code. Re-read the mapping table before touching either. |

Do not fix a product bug inside this verification. Report it with the
counterexample and let the owner decide; only the verification artifacts are
yours to change.

## Coverage

The check describes these declarations, confirmed at commit `3b18a74`:

| Model action | Code |
|---|---|
| `Measure` | `internal/policy/policy.go` `Engine.Observe` and `Engine.ObserveQuality`, through `Engine.decide` |
| `Pin` | `internal/policy/policy.go:766` `Engine.Pin` |
| `AdminRollback` | `internal/controller/app.go:619` `App.Rollback`, `internal/policy/policy.go:796` `Engine.PrepareRollback` |
| `PublishFiles` | `internal/projection/projection.go:58` `Projector.Publish` |
| `RollbackFiles` | `internal/projection/projection.go:121` `Projector.Rollback` (source and new version are separate) |
| `ClearPending` | `internal/policy/policy.go:814` `Engine.MarkPendingDone`, called from `internal/controller/app.go:568` `App.publishDecision` after the write |
| `Halt` | the process stopped between any two steps |
| `Pause` | `internal/policy/policy.go:754` `Engine.Pause` |
| `Resume` | `internal/policy/policy.go:826` `Engine.Resume`; it hands control back and must leave a queued publication alone |
| `finishPendingForKey` / `RecoverPending` | `internal/controller/app.go:442`, `:422` |

Bounds: at most three decision versions and two candidates per run. The model is
small on purpose; it explores every order within those bounds in under a second.

Out of scope, and not covered by a pass:

- the HTTP layer, token checks and request decoding (`internal/httpserver`)
- ingest validation, rate limiting and replay rejection (`internal/ingest`)
- atomic file replacement and its durability (`internal/storage`)
- template rendering and the `__PREFERRED_IP__` substitution
- the real network behaviour of a probe

## When a change is intended

1. Run `sh verify/run.sh` first, so you know whether it was already green.
2. If you changed the protocol, change the model with it:
   `verify/publication/PublicationProtocol.tla`. Each action names the Go
   function it stands for; keep that true.
3. If you changed the ordering of a step, decide which invariant moves. A new
   failure mode deserves a new variant config in `verify/publication/` with its
   own `.cfg` and an `expect_violation` line in `run.sh`.
4. Update `verify/drift_test.go` when a signature changes, and the **Coverage**
   table here.
5. Run `sh verify/run.sh` again. It must be green before you move the sync
   commit forward.

Move the sync commit above only after you have confirmed the mapping still
describes the code at the new commit. Nothing enforces that line; it is the one
place a reader can tell whether anyone checked.

## Known findings

- A rollback republishes the source file, so the template's own `version:`
  field keeps the source number while the endpoint and its `X-Subscription-Version`
  header report the new one. The invariant uses the publication version, which is
  authoritative; the embedded field is decoration. Fixing it would mean
  re-rendering the template on rollback instead of copying the source file.

## Files

```text
verify/run.sh                                  the one command
verify/publication/PublicationProtocol.tla     the model
verify/publication/real.cfg                    shipped behaviour, must pass
verify/publication/clear-before-publish.cfg    broken variant, must be caught
verify/publication/rollback-reuses-source.cfg  broken variant, must be caught
verify/publication/resume-clears-pending.cfg   broken variant, must be caught
verify/drift_test.go                           mapping and ordering alarms
internal/controller/protocol_test.go           the same properties on the real App
```
