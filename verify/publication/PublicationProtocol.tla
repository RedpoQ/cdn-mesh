---------------------------- MODULE PublicationProtocol ----------------------------
\* Model of the controller's publication protocol: how a decision reaches the
\* subscription file, and what happens when a write fails, an operator overrides,
\* or the process stops between two steps.
\*
\* Each action names the Go function it stands for. The mapping, the bounds and
\* the out-of-scope list live in .agents/skills/cdn-mesh-publication-verify.
\*
\* Mode selects the implementation under test:
\*   "real"                     the shipped behaviour
\*   "clear-before-publish"     MarkPendingDone moved ahead of Publish
\*   "rollback-reuses-source"   Rollback writes the source version number
\*   "resume-clears-pending"    Resume drops an unfinished publication
EXTENDS Naturals, TLC

CONSTANTS IPs, MaxVersion, Mode

NO_IP == "none"

Publish(version, ip) ==
  [kind |-> "publish", version |-> version, ip |-> ip, source |-> 0]

Rollback(version, source) ==
  [kind |-> "rollback", version |-> version, ip |-> NO_IP, source |-> source]

NO_PENDING ==
  [kind |-> "none", version |-> 0, ip |-> NO_IP, source |-> 0]

\* who controls the route; mirrors model.Mode
AUTO == "auto"

VARIABLES activeIP, decisionVersion, decided, pending, publishedVersion, publishedIP, mode

vars == <<activeIP, decisionVersion, decided, pending, publishedVersion, publishedIP, mode>>

Frozen == mode # AUTO

Init ==
  /\ activeIP = NO_IP
  /\ decisionVersion = 0
  /\ decided = [v \in 1..MaxVersion |-> NO_IP]
  /\ pending = NO_PENDING
  /\ publishedVersion = 0
  /\ publishedIP = NO_IP
  /\ mode = AUTO

TypeOK ==
  /\ activeIP \in IPs \cup {NO_IP}
  /\ decisionVersion \in 0..MaxVersion
  /\ decided \in [1..MaxVersion -> IPs \cup {NO_IP}]
  /\ \/ pending.kind = "none"
     \/ (pending.kind = "publish" /\ pending.version \in 1..MaxVersion /\ pending.ip \in IPs)
     \/ (pending.kind = "rollback" /\ pending.version \in 1..MaxVersion /\ pending.source \in 1..MaxVersion)
  /\ publishedVersion \in 0..MaxVersion
  /\ publishedIP \in IPs \cup {NO_IP}
  /\ mode \in {"auto", "paused", "pinned", "manual_rollback"}

\* policy.go, Engine.Observe or Engine.ObserveQuality -> Engine.decide: one write
\* sets the new ActiveIP, bumps the decision version and records the obligation
\* to publish it. A frozen route takes no automatic decision. The eligibility
\* checks that precede this write are abstracted by the choice of i.
Measure(i) ==
  /\ i \in IPs
  /\ ~Frozen
  /\ decisionVersion < MaxVersion
  /\ LET next == decisionVersion + 1 IN
       /\ decisionVersion' = next
       /\ decided' = [decided EXCEPT ![next] = i]
       /\ activeIP' = i
       /\ pending' = Publish(next, i)
       /\ UNCHANGED <<publishedVersion, publishedIP, mode>>

\* policy.go, Engine.Pin: an operator decision. It takes control, so it applies in
\* any mode and leaves the route pinned.
Pin(i) ==
  /\ i \in IPs
  /\ decisionVersion < MaxVersion
  /\ LET next == decisionVersion + 1 IN
       /\ decisionVersion' = next
       /\ decided' = [decided EXCEPT ![next] = i]
       /\ activeIP' = i
       /\ pending' = Publish(next, i)
       /\ mode' = "pinned"
       /\ UNCHANGED <<publishedVersion, publishedIP>>

\* policy.go, Engine.Pause: freeze on whatever is being served, queue nothing.
Pause ==
  /\ mode' = "paused"
  /\ UNCHANGED <<activeIP, decisionVersion, decided, pending, publishedVersion, publishedIP>>

\* policy.go, Engine.Resume: hand control back. A queued publication survives,
\* because dropping it leaves the state claiming one candidate while the file
\* still lists another. The broken variant does drop it.
Resume ==
  /\ mode' = AUTO
  /\ (IF Mode = "resume-clears-pending" THEN pending' = NO_PENDING ELSE UNCHANGED pending)
  /\ UNCHANGED <<activeIP, decisionVersion, decided, publishedVersion, publishedIP>>

\* projection.go, Projector.Publish: writes the version file and current.
PublishFiles ==
  /\ pending.kind = "publish"
  /\ publishedVersion' = pending.version
  /\ publishedIP' = pending.ip
  /\ UNCHANGED <<activeIP, decisionVersion, decided, pending, mode>>

\* projection.go, Projector.Rollback: republishes the source content under the
\* new decision version, leaving the source file alone.
RollbackFiles ==
  /\ pending.kind = "rollback"
  /\ publishedVersion' = IF Mode = "rollback-reuses-source"
                          THEN pending.source
                          ELSE pending.version
  /\ publishedIP' = decided[pending.source]
  /\ UNCHANGED <<activeIP, decisionVersion, decided, pending, mode>>

\* policy.go, Engine.MarkPendingDone: clears the obligation once the files for
\* that decision are on disk.
ClearPending ==
  /\ pending.kind = "publish"
  /\ publishedVersion = pending.version
  /\ pending' = NO_PENDING
  /\ UNCHANGED <<activeIP, decisionVersion, decided, publishedVersion, publishedIP, mode>>

\* Variant only: clearing the obligation before the files were written.
ClearPendingEarly ==
  /\ Mode = "clear-before-publish"
  /\ pending.kind = "publish"
  /\ pending' = NO_PENDING
  /\ UNCHANGED <<activeIP, decisionVersion, decided, publishedVersion, publishedIP, mode>>

\* Projector.Publish returned an error: nothing is written, nothing is cleared.
PublishFails ==
  /\ pending.kind = "publish"
  /\ UNCHANGED vars

\* The process stopped: no further step runs until someone starts it again.
Halt ==
  UNCHANGED vars

\* app.go, App.Rollback -> Engine.PrepareRollback: picks an older version and
\* records a rollback obligation under a new decision version. Takes control, so
\* it applies in any mode.
AdminRollback(src) ==
  /\ src \in 1..decisionVersion
  /\ decided[src] # NO_IP
  /\ decisionVersion < MaxVersion
  /\ LET next == decisionVersion + 1 IN
       /\ decisionVersion' = next
       /\ activeIP' = decided[src]
       /\ pending' = Rollback(next, src)
       /\ mode' = "manual_rollback"
       /\ UNCHANGED <<decided, publishedVersion, publishedIP>>

Next ==
  \/ \E i \in IPs : Measure(i)
  \/ \E i \in IPs : Pin(i)
  \/ Pause
  \/ Resume
  \/ PublishFiles
  \/ RollbackFiles
  \/ ClearPending
  \/ ClearPendingEarly
  \/ PublishFails
  \/ Halt
  \/ \E src \in 1..MaxVersion : AdminRollback(src)

Spec == Init /\ [][Next]_vars

\* ---- Properties under check -------------------------------------------------

\* The subscription never disagrees with the decision it is meant to serve unless
\* something is still queued to reconcile them.
NoSilentDivergence ==
  (publishedIP # activeIP) => (pending.kind # "none")

\* A queued action always belongs to the newest decision, so a replay cannot bring
\* back an older one.
PendingIsNewest ==
  (pending.kind = "none") \/ (pending.version = decisionVersion)

\* The files on disk never claim a version the decision layer has not reached.
PublishedNotAhead ==
  publishedVersion <= decisionVersion

\* A published version number never goes backwards.
VersionNeverDecreases ==
  [][publishedVersion' >= publishedVersion]_vars

=============================================================================