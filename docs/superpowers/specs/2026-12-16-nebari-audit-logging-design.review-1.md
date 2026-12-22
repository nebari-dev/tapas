# Review: Nebari audit logging

## Verdict

Not as written. The overall shape (a Loki of its own, synchronous export from a queue, one JWT-checked route) is sound. The biggest reason to stop is that goal 2 says a compromised application cannot read audit events already sent, and decision 4 plus Q19 give Tapas the means to do exactly that: it holds a stored offline token for each person who signs in and can mint an `audit` token for any auditor among them. The spec neither prevents this nor lists it as a limit. Four more findings block: ordinary Loki errors can be read as final refusals, invalid events are acknowledged and lost, local accounts export the username, and the source namespace can be forged if the collector is set up the usual way. F1 can be closed by changing the stated goal; the others need small contract changes, not a redesign.

## Findings

### F1: A compromised Tapas can read the whole audit store, which goal 2 says is impossible
**Severity:** critical
**Block:** yes
**Where:** Goal 2; decision 4; Q19; "What this does not protect against"; journey 6
**How it fails:** Tapas can get an `audit` token for any person who has signed in, auditors included, because decision 4 has it call the route as them. Someone in control of the Tapas gateway process has the same ability, so the route cannot tell them from an auditor. Journey 6 still passes, because it tests only direct connections from the pod to the audit Loki.
**Smallest fix:** Change goal 2 to "cannot change or delete", and add reading through a stored auditor token to "What this does not protect against", for the user to accept. To reduce the exposure, do not serve `audit` from the stored offline token: require a fresh, short-lived sign-in for the audit scope. Even then a compromised Tapas can read while an auditor is using the page, so the goal still needs the new wording.
**Basis:** observed in the agent-token broker's code

### F2: A passing Loki error can be taken as a final refusal, so good events are set aside
**Severity:** major
**Block:** yes
**Where:** "Tapas audit export" (`audit.ErrRefused` is "an OTLP non-retryable status"); Design Risks rows for Q45/Q49 and for the exporter; journey 7
**How it fails:** OTLP/HTTP treats only 429, 502, 503 and 504 as retryable. Loki answers a plain 500 for some temporary faults, such as no live ingester during a restart. The collector's exporter marks that 500 permanent and the receiver passes on a non-retryable status. Tapas then sends up to 200 events one at a time and sets each aside, then does the same with the next batch. An operator must retry them all by hand, and journey 7 ("every event appears afterwards") fails. A wrong URL (404) or a TLS or auth mistake (401, 403) has the same effect. The official Go exporter makes it worse: its retryable error type is unexported, and a final refusal is a plain `fmt.Errorf`, as are some connection errors, so `AuditSender` cannot tell them apart without reading error text.
**Smallest fix:** Define `ErrRefused` as HTTP 400 only; every other answer keeps the rows. Have `AuditSender` post the OTLP protobuf itself so that it sees the status code. Stop setting aside after a few refusals in a row and raise the failure signal instead. Add "Loki answers 500" to the first slice's test; the closed port and the too-old entry do not cover it.
**Basis:** observed for the Go exporter (`otlploghttp@v0.21.0/client.go:195-203`, `:265-275`, `:353`; the version matching otel v1.47.0 was not in the module cache) | inferred for the collector and Loki (put an HTTP stub that answers 500 behind the collector and read the status the sender gets; then restart Loki under load)

### F3: An event the collector finds invalid is acknowledged and then lost
**Severity:** major
**Block:** yes
**Where:** "Audit event format v1" ("The audit collector drops an event that fails any rule above") against "Tapas audit export" ("A 2xx means the audit Loki has the batch")
**How it fails:** A later Tapas release adds an action or field value the deployed collector's rules do not accept, or the two copies of the rules (Go and collector config) drift apart. The collector's filter drops the record and the request still succeeds. Tapas sees 2xx and deletes the outbox row. The event never reaches Loki, is not set aside, raises no metric, and the lag notice shows nothing. The set-aside design (Q49) exists for this case and never runs.
**Smallest fix:** Do not drop silently. Either store a record that fails a rule under a reserved `app` value such as `_invalid`, with only its ID and the stamped source, or count drops per source in a metric the alert covers. In Tapas, run `Event.Validate` before sending and set failures aside locally. Correct the "2xx means" sentence. Add a seam test that runs one shared set of events through both `Validate` and the real collector config; no listed seam proves they are "the same check".
**Basis:** inferred (send one invalid and one valid record through a collector with a filter processor; a non-2xx answer would falsify this). The contradiction between the two passages is observed.

### F4: Local accounts export the username as the subject ID
**Severity:** major
**Block:** yes
**Where:** Personal information rule 2; Q4; Q5 ("a person from another issuer exports that issuer's subject"); goal 5; journey 12
**How it fails:** For a local account the issuer is `local` and the subject is the username. `alice` signs in and creates an app, and the event carries `actor.subject: alice`. `account.put` and `account.delete` carry it as `object.id`. It passes the format's pattern, so nothing stops it, and it stays for a year in a store with deletion off. The marker test in journey 12 fails if it uses a local account, or misses the leak if it does not. The chart has local accounts on by default.
**Smallest fix:** Export the `people.id` UUID for people whose issuer is `local`, and export an empty object ID for `account` events. `Names.Person` takes only a subject while `BySubject` needs an issuer as well, so say how the two kinds of ID are told apart on lookup.
**Basis:** observed (`internal/auth/local/users.go:217-225`; `internal/cli/usercmd/user.go:87`; `internal/store/local_accounts.go:41`, `:79`; `deploy/helm/javo/values.yaml:501-502`)

### F5: How the collector learns the sender's namespace is unstated, and the usual way can be forged
**Severity:** major
**Block:** yes
**Where:** Q12; "lgtm-pack audit collector" ("`app` is set from the source's entry in `audit.sources`"); missing from Design Risks
**How it fails:** An OTLP request does not carry a trustworthy namespace. The common answer is the `k8sattributes` processor, and the collector chart's preset matches on the `k8s.pod.ip` resource attribute sent by the client before it looks at the connection. A compromised application in one listed namespace sends that attribute with another listed application's pod IP, and its event is stored under the other application's name. The spec promises that a compromised application can forge only "its own new events". Separately, a pod that has just started may not be in the processor's cache yet, so its events have no namespace and, with F3, can vanish.
**Smallest fix:** Give each `format: v1` source its own receiver port, with a NetworkPolicy rule admitting only that namespace to that port, and set `app` as a constant in that pipeline. This needs no Kubernetes lookup. If `k8sattributes` is kept, allow only `from: connection`, refuse retryably when there is no match, and add both cases to the first slice's tests.
**Basis:** observed for the preset order (opentelemetry-collector chart 0.162.0 `templates/_config.tpl:404-412`) | inferred that the implementer would use it (the spec names no mechanism)

### F6: A second Loki added only as an alias collides with, or is mixed into, the shared Loki
**Severity:** major
**Block:** no
**Where:** Program layout ("second Loki as an aliased dependency"); decision 8; "a second single-binary Loki that holds only audit events"
**How it fails:** The Loki chart does not use the alias in its names. With the alias alone, 13 objects are rendered twice, including the StatefulSet and Service `lgtm-pack-loki`. The obvious repair, `fullnameOverride`, still leaves seven duplicates and gives both Lokis the same pod labels. The shared Service `lgtm-pack-loki` then selects both pods, so ordinary logs and Grafana queries are directed at the audit pod, and a NetworkPolicy written on those labels also covers the shared Loki. The chart also runs `loki-canary` by default with `push: true`, which would try to write its own lines to the audit Loki.
**Smallest fix:** Require `nameOverride` (for example `audit-loki`), and turn off the canary and the chart test for that instance. Have `assert-rendering.sh` check that no kind and name pair repeats and that no Service of one Loki selects the other's pods.
**Basis:** observed (rendered loki 6.53.0 twice in one chart with the pack's single-binary values: alias only gave 13 duplicates, `fullnameOverride` gave 7 and identical selectors, `nameOverride` gave none)

### F7: A mark on `audit_events` would replace most of the outbox machinery
**Severity:** major
**Block:** no
**Where:** Q5, Q6, Q53, Q56; tables `audit_outbox` and `audit_export_state`; the per-write switch read
**How it fails:** Q5 builds the payload at write time so that "a later `javo user remove` changes nothing already written". That command never deletes the `people` row, and no production query does, so names still resolve later. The design pays for this premise with a second copy of every event, a switch stored in the database, an extra read in every audited write, and the stale-switch behaviour Q56 had to accept. A concrete cost: an operator turns export on, and a `javo` command run before the gateway restarts queues nothing, so that change never reaches the auditors although its `audit_events` row exists.
**Smallest fix:** Add export columns to `audit_events` (state, failed-at, failure) with a partial index on rows that wait, and mark existing rows as not for export in the migration. The gateway's loop translates rows as it sends them. CLI and controller writes are then exported with no switch, and a gap can be filled later. Keep the lease. The one thing lost is the app ID of a trusted agent whose app row is purged before the send; record that ID on the row if it matters.
**Basis:** observed (`internal/cli/usercmd/remove.go:169-290` has no person delete; no `DELETE FROM people` in `internal/store/queries`; only the test helper `internal/gateway/apitest/people.go:63` removes a person; `apps.sql:81` does purge apps)

### F8: Keycloak events have no stated delivery guarantee during an outage or a collector restart
**Severity:** major
**Block:** no
**Where:** "lgtm-pack audit collector" (no sending queue); journey 7 covers only Tapas events
**How it fails:** The audit Loki is down for an hour. Someone is added to `/auditors` and several people sign in. Tapas's events wait in its queue, but the log reader has no sender to hold the data: unless its own retry is on, with no short time limit, failed lines are dropped. If the collector restarts without a stored read position, lines written meanwhile are skipped. The change to who may read the audit log, which Q13 added admin events to capture, is missing, and nothing reports it.
**Smallest fix:** For the Keycloak pipeline, require retry on failure with no time limit and a read position kept on the node, and state the remaining limit (log rotation during a long outage). Extend journey 7 or add a check for Keycloak events. This can wait for the slice that adds the Keycloak source.
**Basis:** inferred (run the log reader with the exporter pointed at a closed port, write lines, restore it, count what arrives; repeat with a collector restart). The spec's silence is observed.

### F9: An auditor who is not a Tapas admin loses the page with no explanation
**Severity:** minor
**Block:** no
**Where:** `GET /api/audit/events` ("anyone else gets 403"); `GET /api/audit/access` (no token or a failure is `show: false`)
**How it fails:** An auditor's stored token has ended, or an admin has blocked their agent access, or the route fails briefly. Settings hides the Audit entry, for 5 minutes on that replica even after a brief failure. Opening the page directly gives 403 `AuditNotAllowed`, the answer given to someone who is not an auditor. Only Tapas admins are told `sign_in_again` or `route_unavailable`.
**Smallest fix:** Return distinct errors for "sign in again" and "route unavailable" to everyone; neither reveals who is an auditor. Do not cache a failed check as `false`.
**Basis:** observed (spec text; `agenttoken.go:445-470` returns `ErrSignInAgain` for a missing, old or unreadable row)

### F10: The exported format has nowhere to say which system component acted
**Severity:** minor
**Block:** no
**Where:** `audit.Event` against `audit.Row.System`; journey 3
**How it fails:** An operator runs `javo user remove`, and separately the controller makes a change. Both arrive as `actor.kind: system`, `via.kind: system`, with no defined field for `system:cli`, `system:controller` or `system:gateway`. An auditor cannot tell a person at a command line from automatic work, which decision 13 exports CLI changes to show. `Row` carries the component, but the format never says where it goes.
**Smallest fix:** Define `actor.subject` as the component name when `actor.kind` is `system`, or add an `actor.component` field with a fixed set of values.
**Basis:** observed (spec, format v1 and the `Event` struct; `internal/model/actor.go:3-11`; `internal/store/write.go`, `ActorStrings`)

### F11: Turning export off, or rolling back, leaves a gap that auditors cannot see
**Severity:** minor
**Block:** no
**Where:** Rollout, `audit.export.enabled`; Q23 lag notice
**How it fails:** Export is off for a day, or the gateway is rolled back to a release that does not know the outbox. Events from that day are written only to `audit_events` and are never exported. Afterwards the auditor's view shows a quiet day with no lag, because the outbox is empty. A Tapas admin can see the events and an auditor cannot.
**Smallest fix:** Write an audited event when the stored switch changes, sent before export stops, so the gap has a visible edge. With F7's change the missing rows could also be sent later.
**Basis:** observed (spec: "Events written while it was off are never exported" and "`SetAuditExport` ... not audited")

### F12: The standard logs endpoint variable is taken over for audit events only
**Severity:** minor
**Block:** no
**Where:** "Tapas audit export"; chart value `telemetry.auditLogsEndpoint`, rendered as `OTEL_EXPORTER_OTLP_LOGS_ENDPOINT`
**How it fails:** Once Promtail is replaced, someone wants Tapas's ordinary logs over OTLP and sets the standard variable to NIC's collector. With export on, audit events go there too, NIC's collector accepts them, and Tapas deletes the outbox rows. The events are now in the shared Loki, where any Grafana Viewer can read them and the normal retention removes them.
**Smallest fix:** Put the address in config as `audit.export.url`, beside `audit.read.url`, and leave the standard variable for ordinary logs. Standard `OTEL_*` variables can still configure the health metrics.
**Basis:** inferred (it depends on a later operator change). The variable's meaning and the delete on 2xx are observed in the spec.

## What holds up

- **Tapas cannot reach the audit Loki by widening its own network rights.** I checked whether the controller's cluster-wide RoleBinding permission could be used to add a NetworkPolicy in `monitoring`. The chart ships admission policies written to keep those rights to Tapas's own namespaces (`deploy/helm/javo/templates/admission.yaml`). In shared mode the controller's app rights are a Role in the apps namespace only.
- **The queue row commits with the audit row, and deletion waits for the store's answer.** `recordAudit` and `Audit.Append` are the only callers of `InsertAudit`, so the two hook points the spec names cover every audited write.
- **A separate Loki instead of a tenant.** It avoids changing Promtail, NIC's collector and Grafana's data source, and takes Grafana Admins out of the trust boundary.
- **The `Verified by` commands reproduce.** Each one I ran returned the consumers the spec lists. "5 `Append` callers" counts files: there are six direct calls, two of them in `vault.go`.
