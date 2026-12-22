# Review: Nebari audit logging

## Verdict
Not as written, but it is close: one finding blocks. The read contract and the Loki entry shape let a compromised application replace what an auditor sees of an event it already sent, which is what goal 2 says cannot happen (F1). The fix is small, but it changes format v1 and the read client, so it belongs before the first slice. The other findings are gaps in recovery (F2, F3), reading back a year (F4) and what some events say (F5, F6). None of them argues for a different architecture.

## Findings

### F1: A source can shadow an event it already sent by sending it again with the same ID and time
**Severity:** critical
**Block:** yes
**Where:** Format v1 ("The body is the ID"); `GET /api/audit/events` ("an event is listed once by `(app, id)`"); Design Risks rows on identical entries and on a row translated again ("the read client's dedupe by `(app, id)` must cover it"); goal 2; "What this does not protect against"
**How it fails:** Tapas sends event X: person A, `secret.delete`, allowed. Later Tapas is compromised. The attacker knows X's ID and time from `audit_events` and posts another record to Tapas's own port with the same ID and time, but with person B as actor or another action. It passes every format rule. The Loki line is only the ID, so the two entries differ only in structured metadata. Either Loki treats them as duplicates and returns one of them, or it returns both and the read client drops one by `(app, id)`. The spec does not say which copy wins, and nothing reports that two versions exist. After Tapas is cleaned up, the auditor can still be shown the forged version. The original is still stored, but an auditor who sees only the other one has been given a changed event. The spec promises that a compromised application "cannot change the ones already sent".
**Smallest fix:** Make the body depend on the content: the ID plus a digest of all the fields, or the canonical JSON. Two versions are then always two entries, and an exact resend is still one. The read client drops only exact repeats. Two different entries with one `(app, id)` are both listed and marked as conflicting. The rare honest case (a person's record changed between sends) then shows as a visible conflict, which is acceptable. Add both cases to the `lokiread` tests and to journey 6.
**Basis:** observed (the spec text above; nothing in the collector's rules rejects a repeated ID) | inferred for which copy Loki returns (push one timestamp and body twice with different metadata, once before and once after the chunk is flushed, then query)

### F2: The stop after 3 refusals can block export for good, and the operator command cannot clear the cause
**Severity:** major
**Block:** no
**Where:** "Tapas audit export" (stop after 3 in a row, "goes on by itself when one is accepted"); `Retry` and `Discard`; Design Risks rows on Q54 and Q62
**How it fails:** There are two ways in.
1. An install runs with export off for more than a year after the migration, then turns it on. Suppose 3,000 waiting rows are older than the old-sample limit. Three are set aside and the loop halts on the fourth, which can never be accepted. `discard --all` acts only on set-aside rows and resets the count, so the next three are set aside and the loop halts again. Clearing the backlog takes about 1,000 rounds. The risk table's idea of a runbook step to "discard older rows before turning export on" cannot be done: `Discard` answers `ErrNotFound` for a waiting row.
2. Four or more events were set aside over time. The operator fixes the cause and runs `retry --all`. Retried rows go first. If they are now too far behind the newest entry in the single `app` stream, three are refused and the fourth halts the loop. Every new event waits behind them, because the operator followed the runbook.
**Smallest fix:** Let `discard` act on waiting rows with a cutoff, for example `javo audit discard --before <time>`, audited as one event. On halt, try the newest waiting row as a probe: if it is accepted, the pipeline is healthy and the old rows can be set aside without counting. Set the audit Loki's out-of-order window explicitly; the spec raises only the old-sample age and the query length.
**Basis:** observed (the halt rule, the ordering by `(at, id)`, and `Discard`'s `ErrNotFound` are all in the spec) | inferred for Loki's window, which I believe defaults to about an hour (push an entry a day older than the stream's newest to Loki 3.6.5 with the planned config)

### F3: The Keycloak pipeline drops events on a 500 or a 400, whatever its retry limit is
**Severity:** major
**Block:** no
**Where:** "lgtm-pack audit collector" ("a send that fails is retried with no time limit"); test seam "Collector to Loki" (a stand-in that answers 500, then 400, then accepts; "lines printed while the stand-in refuses are all stored")
**How it fails:** The collector's `otlphttp` exporter retries only 429, 502, 503 and 504. It marks every other status as permanent, and the retry sender returns a permanent error at once, whatever `max_elapsed_time` says. The spec's own test stand-in answers 500 and then 400, so lines sent in those phases are dropped and the seam cannot pass. In production, any 500 on the path, or a 400 because one node's Keycloak lines are behind the shared `app="keycloak"` stream, loses a sign-in or a change to who is in `/auditors`. Tapas sets such an event aside and raises an alert. Keycloak events have no equivalent.
**Smallest fix:** State the rule as "no answer, 429, 502, 503 and 504 are retried with no limit; anything else is dropped and counted", and alert on the collector's failed-send metric for that pipeline. If a 500 must also be retried, name the mechanism, since retry settings cannot do it. Correct the seam to match. This can wait for the Keycloak slice.
**Basis:** observed (opentelemetry-collector v0.136.0 source in the Go module cache: `exporter/otlphttpexporter/otlp.go`, `isRetryableStatusCode` and `export`; `exporter/exporterhelper/internal/retry_sender.go`, "Immediately drop data on permanent errors") | inferred that the version the pack pins behaves the same, that the log reader adds no retry of permanent errors, and how often Loki's OTLP endpoint answers 500 rather than 503 (read each at its pinned version)

### F4: Nothing tests a sparse filter over a year, and a slow query looks like an outage
**Severity:** major
**Block:** no
**Where:** Q14 (`app` is the only label); journey 2; Design Risks row on Q44; `notice: route_unavailable`
**How it fails:** An auditor filters by a person who acted twice, ten months ago. Every field except `app` is structured metadata, so Loki must read every chunk back to that date. The request passes through a single-binary Loki and an Envoy route for which the spec sets no timeout. When it times out, an auditor who is not an admin gets 502 `AuditRouteFailed`, which says the audit store cannot be reached. A Tapas admin silently gets the local Tapas list with `route_unavailable`. Repeating the query fails the same way, so the event cannot be found. The planned checks cover a 366 day range on a nearly empty Loki and a seeded SQLite store, and neither would show this.
**Smallest fix:** Have `lokiread` search in bounded time windows from newest to oldest, and return what it found with a `next` cursor even when a page is short or empty. Set the route's timeout explicitly and give a timeout its own answer, separate from an unavailable route. In the first slice, load a realistic year of events and time the sparse filter.
**Basis:** observed (the spec sets no timeout, window or volume) | inferred for the time taken (load a year at a real deployment's rate of `audit_events` rows and run the filter through the route)

### F5: Events about local accounts do not say which account, although the store can resolve it
**Severity:** minor
**Block:** no
**Where:** "Tapas's translation" ("An event of object kind `account` exports no `object.id`, since the only identifier it has is the username")
**How it fails:** Someone resets a local admin's password, or creates a local account to keep access. The auditor sees `account.put` by `system:cli` on an unnamed account. Two such events cannot be told apart, and the page cannot look up a name because there is no ID. The stated reason is not quite right: `local_accounts` has a `person_id`, and a local person's row has issuer `local` and the username as subject, which is how the actor is already resolved to `people.id`.
**Smallest fix:** Resolve the account's username to `people.id` as is done for the actor, and leave `object.id` empty only when no `people` row exists yet.
**Basis:** observed (`internal/store/local_accounts.go`, `Put` writes `PersonID` and audits only the username; `internal/cli/usercmd/user.go:87` finds the person by `local.Issuer` and the name)

### F6: A connector call is exported without the tool that was called
**Severity:** minor
**Block:** no
**Where:** Q2 and Q3; personal information rule 4 (excludes tool arguments and results, not the tool's name)
**How it fails:** An agent uses a mail connector to delete messages. The exported event says `connector.call`, outcome `ok`, object = the connector. Listing messages gives the same event. The tool name is in the row's `detail`, which is never exported, so an auditor cannot tell a read from a delete and has to ask a Tapas admin. Goal 1 is to show who did what.
**Smallest fix:** Ask the user whether to add a typed `operation` field, held to the same pattern as `action` and filled from the connector's tool name. If not, list this under Accepted costs.
**Basis:** observed (`internal/connectors/broker/record.go`, `auditRow`: the tool is only in `callDetail`; the spec's `Event` has no field for it)

### F7: Events the audit Loki loses after accepting them cannot be sent again
**Severity:** minor
**Block:** no
**Where:** `export_state` 2 (sent); `javo audit set-aside`; Rollout, `audit.enabled`
**How it fails:** The audit Loki answers 2xx, then loses its volume before recent chunks reach S3, or its bucket is recreated. Tapas still has the rows, marked sent. `retry` accepts only set-aside rows, and no other command or state change makes a sent row wait again. The auditor's view has a gap that the lag notice reports as zero pending.
**Smallest fix:** Add a command that makes sent rows in a time range wait again, audited as `retry` is. Resending is already meant to be idempotent. At least require a persistent volume for the audit Loki's write-ahead log in the values.
**Basis:** observed (the state transitions in the spec; its audit Loki section names storage and retention but not the log's volume) | inferred for the loss window (push an event, delete the pod and its volume before a flush, then query)

### F8: The export lease can run out in the middle of a batch, and the writes that follow do not check it
**Severity:** minor
**Block:** no
**Where:** `AuditExport.Lease`, `Sent`, `SetAside`; export loop call stack
**How it fails:** A batch of 200 gets a 400, so the loop sends up to 200 events one at a time. The spec gives neither the lease's length nor a renewal. With a slow collector the lease ends and a second replica starts on the same rows. Both get a 400 for the same bad event and both call `SetAside`, so one event counts twice toward the limit of 3 and export halts early. A late `Sent` from the first replica can also mark as sent a row the second has set aside, which clears the alert.
**Smallest fix:** State the lease length and renew it between single sends. Make `SetAside` and `Sent` change only rows that are still waiting, and add to the count only when a row changed.
**Basis:** observed (the spec's signatures take no holder, and its call stack takes the lease once per flush) | inferred for the timing (two exporters on one store with a sender slower than the lease)

### F9: The OpenTelemetry log exporter does not fit the sender's contract, which can be settled now
**Severity:** minor
**Block:** no
**Where:** Design Risks row on the OTLP logs exporter; `telemetry.NewAuditSender`; F12 of the earlier review
**How it fails:** The exporter returns the HTTP status only inside an error string, so "400 and only 400" would mean matching text. It also reads `OTEL_EXPORTER_OTLP_HEADERS`, the timeout and the certificates from the environment, separately from the endpoint. An install that sets that header to a vendor's API token would send the token to the audit collector, which breaks "reads no `OTEL_*` variable". The planned test checks only the address, so it would pass.
**Smallest fix:** Decide now that the sender builds and posts the OTLP request itself, the fallback the spec already names. Extend the wire test to set the `OTEL_*` header and certificate variables and expect no effect.
**Basis:** observed (`otlploghttp` v0.21.0 in the module cache: `client.go`, the non-retryable branch of `uploadLogs`; `config.go:50-78`, `:129`) | inferred for the release that matches otel v1.47.0, which is not in the cache (read the same two files there)

## What holds up
- **Tapas cannot use its Kubernetes rights to reach the audit Loki.** The controller may create RoleBindings cluster-wide when the namespace mode is not `shared`, which looked like a way to add a NetworkPolicy or a pod in `monitoring`. `deploy/helm/javo/templates/admission.yaml` limits those bindings to namespaces Tapas manages, and the default mode is `shared`.
- **The 400 rule works with the collector.** In v0.136.0 the exporter carries the upstream status through and the OTLP receiver turns `InvalidArgument` into 400, unknown failures into 503 and other permanent ones into 500. A Loki 5xx should not reach Tapas as a 400.
- **Export state on `audit_events`.** `InsertAudit` has two callers, `recordAudit` and `Audit.Append`, so the column default covers every writer, including `javo` commands and older replicas. The audit row still commits with the change.
- **One port per source with `app` as a constant.** It needs no Kubernetes lookup and ignores anything the sender claims. The `Verified by` commands I ran also return the consumers the spec lists.
