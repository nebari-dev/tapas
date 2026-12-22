# Nebari audit logging

**Date:** 2026-12-16
**Issue:** nebari-dev/tapas#351 (first sub-issue: #350, the Audit page for platform admins; split from #293)
**Model routing:** on
**Status:** approved 2026-12-17
**Primary repo:** nebari-dev/tapas
**Other repos:** nebari-dev/lgtm-pack, and the GitOps repo of the Nebari deployment that turns this on ("the deployment repo" below). nebari-dev/nebari-infrastructure-core is affected only through nebari-infrastructure-core#819, which logs Keycloak events; its collector does not change.

## Intent

Nebari is several applications that should work as one platform. Today there is no one place to see who did what across them. Tapas is becoming the platform's one UI: the other applications keep their own boundaries and make what they have available through APIs whose access is controlled by RBAC. Audit logging should follow that, without any application reading another's data.

Audit events are exported to the observability system instead of being kept by each application. An application that stores its own audit log can rewrite it when it is compromised. Exporting also means one audit endpoint to expose and protect, not one per application.

## Current state

Observed on 2026-12-16 in the repos, not on a cluster, unless a line says otherwise. What is true of one deployment only is kept out of this spec; the plan has its operator check it.

- Tapas writes audit rows to `audit_events` (`internal/store/migrations/00002_core.sql`). Writes made through the store commit their row in the same transaction (`internal/store/write.go`, `mutate`); others use `Audit.Append` (`internal/store/audit.go`).
- The only reader is `GET /api/admin/audit` (`internal/gateway/admin/audit.go`): the newest 1000 rows at most, no filters, no paging. No UI page uses it. The table's only index is on `at`. Rows are never deleted.
- Only connector calls are recorded as refused. A person refused at an app or an admin route leaves no row.
- Rows hold personal information: the actor is an identity name built from the username (`internal/auth/local/users.go`, `naming.IdentityName`), file saves and creates record the full path in the person's home (`internal/gateway/storage/files.go`), and apps, jobs, secrets, tokens and folders are recorded by names people typed. Chat uploads leave out the file's name (`internal/gateway/chat/uploads.go`).
- Tapas logs JSON lines with slog and exports traces and metrics over OTLP, configured by the standard `OTEL_*` variables. It exports no logs over OTLP (`internal/telemetry/telemetry.go`).
- Tapas already calls another application's admin API with the person's own token: its limits admin routes forward to the key manager, which checks its own admin groups (`internal/ai/packapi/packapi.go`).
- lgtm-pack 0.3.1 deploys Loki chart 6.53.0 (Loki 3.6.5) with `auth_enabled: false`; Slice 25 moves it to `grafana-community/loki` 22.6.0 (Loki 3.7.11), with the same settings (lgtm-pack `chart/Chart.yaml`, `chart/values.yaml`). Loki's documented default for `deletion_mode` is `filter-and-delete`, so a deployment that turns retention on has to turn the delete API off itself.
- Whether NetworkPolicy is enforced depends on the cluster.
- Logs reach Loki two ways: Promtail reads container stdout, and the NIC OpenTelemetry collector exports its logs pipeline to Loki's OTLP endpoint (lgtm-pack `chart/templates/otel-collector-config-patch.yaml`).
- Promtail reached end of life on 2026-03-02 (Grafana docs, send-data/promtail). nebari-infrastructure-core#807 (open) would have NIC's collector read container logs in its place.
- Grafana OSS has no per-data-source permissions, so anyone with the Viewer role can query Loki through the API (nebari-dev/lgtm-pack#40).
- nebari-dev/lgtm-pack#40 plans to log successful Keycloak events to Loki (nebari-infrastructure-core#819) and to restrict who can sign in to Grafana (lgtm-pack#41).
- The design is written against Envoy Gateway v1.9.1. Its `SecurityPolicy` can authorize a request on JWT claims (Envoy Gateway docs, "JWT Claim-Based Authorization", read at `latest`, not at v1.9.1).
- Loki has no authentication of its own; its docs say to put an authenticating reverse proxy in front.

## Goals

1. An auditor reads audit events from every connected Nebari application in one place, in Tapas.
2. An application cannot change or delete audit events it has already sent, even when it is compromised. (Reading was dropped from this goal after review, F1.)
3. Who may read audit events is decided by an auditor group in Keycloak, checked in front of the store with the person's own token.
4. A new application becomes a source by following a written event format, with no change to Tapas.
5. The audit log carries no personal information beyond what this spec names.
6. Audit events are kept for 1 year.

## Non-goals

- The Activity view for each person (#293).
- The trail of everything AI did in a run (#7).
- Events from llm-serving and Frames. They are later sources; the format must suit them.
- Audit events on stdout from applications. They follow nebari-infrastructure-core#807.
- Replacing Promtail. That is nebari-infrastructure-core#807 and nebari-dev/lgtm-pack#35.
- Recording refusals that Tapas does not record today.
- A new audit service with its own database.

**Audit events on stdout, later (decided 2026-12-18).** Once nebari-infrastructure-core#807 has NIC's collector read container logs and lgtm-pack removes Promtail (lgtm-pack#35), every container's stdout reaches the collector's `logs` pipeline, mixed with what applications send over OTLP, and the logs preset gives no separate pipeline for it. Stdout audit events then need routing by content. Decided for that work, not built in this epic:
1. A line is routed as an audit event only when it carries the reserved field `audit_version` (Q48) and comes from a namespace listed in `audit.sources`. The audit collector then applies the format's rules and drops what fails them, as it does for OTLP, so a line that merely carries the field from another namespace never reaches the audit Loki. Its first slice tests that every audit line carries the field and no ordinary line does.
2. The routing lives in lgtm-pack's override of NIC's collector: `logs` exports only to a `routing` connector, which feeds override-only pipelines to the shared Loki and to the audit collector. This keeps the override's rule that it sets only exporters on NIC's pipelines (lgtm-pack#30) and changes no contract of NIC's. It moves to NIC's base config only if another pack takes the `logs` pipeline.
3. Routed audit lines are dropped from the shared path, not copied to both: in the shared Loki any Grafana user could read them (Q46, Q51).

Keycloak's event lines reach the shared Loki today through Promtail and, after that change, through NIC's collector; that is no worse than today, and the routing above can later keep them out too. The pack's Keycloak reader reads Keycloak's lines from the node either way.

## Anti-goals

- Being a Tapas admin must not give access to other applications' audit events.
- An outage of Loki or a collector must not stop people from working.
- The audit log must not become a second copy of what people say or store.

## Decisions

Made or approved by the user on 2026-12-16 and 2026-12-17.

1. **Emit.** Each application sends audit events in one shared format over OTLP. No application holds Loki credentials. Writing them to stdout comes later, once NIC's collector has replaced Promtail (nebari-infrastructure-core#807); until then Promtail would copy them to the shared Loki. (Changed from stdout or OTLP, Q51.)
2. **Store.** Audit events go to a second, small Loki that holds nothing else, with deletion disabled and a retention of 1 year. Only the audit pipeline and the gateway can reach it. Grafana cannot. Its write-ahead log is on a persistent volume, because an event it loses after accepting it is not sent again. (Changed from a tenant in the shared Loki, Q46.)
3. **Read.** There is one read-only audit route on the Envoy gateway. It checks the person's Keycloak token for an auditor group.
4. **Show.** Tapas calls that route with the signed-in person's own token.
5. Tapas keeps its audit table. It saves the event in the same transaction as the change, marks on the row whether it has been sent, exports from there, and sends again after an outage. (There is no separate queue table, F7.)
6. An install without Loki shows Tapas's own table. #350 can start there and use the audit route once it exists.
7. A Tapas admin who is not in the auditor group still sees Tapas's own events.
8. The shared Loki, Promtail, the ordinary log pipeline and Grafana's data source stay as they are (Q46).
9. Keycloak is the second source. It cannot write the shared format itself, so its events are translated on the way.
10. The new pieces report their own health through OpenTelemetry (standard semantic conventions and `OTEL_*` variables): for example export lag, failed sends and refused reads. No collector, or an unreachable one, must not stop anything from running.
11. Work that merges before the epic is finished is dark on a default install.
12. Keycloak events are not turned on for a deployment until Grafana sign-in is restricted there (nebari-dev/lgtm-pack#41), because the raw lines, with emails and IP addresses, also reach the shared Loki.
13. Audited changes made with the `javo` command line are exported too.
14. An operator can list, retry or discard set-aside events with a `javo` command, and can discard every waiting event from before a date. Using it is itself audited. Old events that the pipeline refuses do not keep new ones from being sent.
15. The five riskiest assumptions (Q41 to Q45) are tested in the first slice. Nothing else starts until they pass.

### Personal information

1. The exported format is an allowlist. Only fields the format defines are sent, none of them is free text, and a new field is added on purpose.
2. People are recorded by Keycloak subject ID only: no username, email or display name. The Audit page looks the name up when someone views the event.
3. Objects are recorded by kind and ID. Names are looked up the same way. File paths are never exported.
4. Nothing from a conversation is included: no messages, titles, attachment names, tool arguments or tool results. No secrets. A connector call names the connector and, when the connector offers it, the tool that was called, and nothing else about the call.
5. Keycloak sign-in events keep the IP address.
6. Tapas stops recording file paths in its own audit table.

Accepted costs: an event about a deleted object shows only an ID, and searching by a name means Tapas finds the ID first.

### What this does not protect against

A compromised application can forge or leave out its own new events. It cannot change the ones already sent. If it sends a different event under an ID it has used before, both are kept and the Audit page shows both, marked as conflicting.

A compromised Tapas can read the audit log of every application. It stores people's offline tokens and can mint an audit token for an auditor among them. Accepted by the user on 2026-12-16 (F1). Asking auditors to sign in again for the page would reduce this and not remove it.

## Approaches

| Approach | Trade-off | Outcome |
|---|---|---|
| Each application stores its own events and serves them at an audit API; Tapas merges them | Keeps boundaries, but a compromised application can rewrite its history, every application needs durable storage, and there is one endpoint per application to protect | Rejected by the user |
| Export to Loki, admins read in Grafana | Least to build, but separate from the one UI, and Grafana access has to be locked down first | Rejected |
| **Export to a Loki of its own, one audit route that enforces RBAC, read in Tapas** | One endpoint, and applications cannot alter history; one more workload to run | **Picked by the user** |
| The same, as a tenant in the shared Loki | No second Loki, but Promtail, the collector and Grafana must move to tenants, and a Grafana Admin could read the audit tenant | Picked first, then replaced (Q46) |
| A new audit service | Cleanest boundary, but another service to run with few sources | Rejected |

## Program Design
**Scale:** full

Repos: tapas (this repo, primary), lgtm-pack (`../lgtm-pack`), and the deployment repo. The lgtm-pack path is relative to the main tapas checkout; from a worktree it is beside the directory `git rev-parse --git-common-dir` names. nebari-infrastructure-core is not changed (Q47); the Keycloak event lines it ships (#819) are an input. Every decision here is an answer in `## Architect Questions` or a `fix` in `## Review Decisions`; the Q or F number is given where it matters. A fix of the second review is written `2F1` to `2F9`, to keep it apart from the first review's F1 to F12. Every `Promote?` and Deviations row was approved in Q58.

### Existing patterns
| Pattern | Tag | Source | Promote? |
|---|---|---|---|
| Only `internal/store` touches SQL; a write goes through `mutate`, which commits its audit row in the same transaction; unaudited writes are listed in one comment | [documented: docs/architecture/patterns.md] | `internal/store/write.go:32-58`, `:106-120` | n/a |
| Features are wired only in `internal/cli/wiring`; `internal/gateway` imports no feature package | [documented: docs/architecture/patterns.md] | `internal/cli/wiring/wiring.go` | n/a |
| An optional feature that is off is a nil component whose methods are safe on nil | [documented: docs/architecture/patterns.md] | `internal/cli/wiring/wiring.go:132-135`, `:589-592` | n/a |
| A config section is a typed field of `config.Platform`, checked in `Platform.Validate` with `bad(key, ...)`; what is not in the file is checked at start in `servercmd` | [documented: docs/architecture/patterns.md] | `internal/config/config.go` | n/a |
| HTTP operations are huma operations registered by an `*API` struct's `Register`; an admin operation is added only through `authn.RegisterAdmin` | [documented: docs/architecture/patterns.md] | `internal/gateway/authn/authn.go:1104-1118`, `internal/gateway/calendar/calendar.go:91-101` | n/a |
| Who a request acts as is read from the request context by `authn` accessors; only `authn` builds an `agenttoken.Request` | [documented: docs/architecture/contracts.md] | `internal/gateway/authn/agentaccess.go:144-227`, `internal/gateway/agenttoken/source_test.go:23` | n/a |
| Clean-up that repeats is a `RunJanitor(ctx, every)` loop started with `go` in `servercmd`; every gateway replica runs it and its work is idempotent | [documented: docs/architecture/patterns.md] | `internal/cli/servercmd/gateway.go:218-220`, `:410` | n/a |
| Telemetry is configured only by the standard `OTEL_*` variables and is off when no endpoint is set; an instrument is a small struct in `internal/telemetry` whose nil value records nothing | [documented: docs/architecture/patterns.md] | `internal/telemetry/telemetry.go:75-78`, `internal/telemetry/modellist.go` | n/a |
| Words a person reads come from the `reasons` catalog; log events are `slog` lines with a dotted name | [documented: docs/architecture/patterns.md] | `internal/reasons/messages.go` | n/a |
| `values.yaml` comments are the user-facing reference | [documented: docs/architecture/patterns.md] | `deploy/helm/javo/values.yaml` | n/a |
| Components are structs with dependencies as fields and a `Now func() time.Time`; tests use real SQLite from `storetest` and fakes over `httptest`; unit tests are table driven | [documented: docs/architecture/patterns.md] | `internal/store/storetest`, `internal/gateway/nebi/tokens.go:39-50` | n/a |
| Another application's API is called with the signed-in person's own broker token, through a small client that follows no redirect and never logs the bearer; a request that is not a browser session is `authn.ErrNoSession` | [inferred] | `internal/ai/packapi/packapi.go:50-57`, `internal/gateway/limit.go:118-137` | yes |
| A value built from a verified caller is kept only when it is at most 128 characters of `[A-Za-z0-9._:/-]`, else it is left empty | [inferred] | `authn.TagValue` (contracts.md, `authn.ModelRequest` entry) | yes |
| A `javo` command opens the database through `dbflag.Opener`, with no platform config unless it takes `--config`, and its audited writes carry the actor `system:cli` | [inferred] | `internal/cli/dbflag/dbflag.go:19-21`, `internal/cli/usercmd/remove.go`, `internal/model/actor.go:11` | yes |
| lgtm-pack: the pack never writes a resource NIC owns; what it adds beside NIC's collector is a separate object in the collector's namespace | [inferred] | `../lgtm-pack/chart/templates/otel-collector-config-patch.yaml:1-23` | yes |
| lgtm-pack: an optional part of the chart is behind a values key that renders nothing when false | [inferred] | `../lgtm-pack/chart/templates/otel-collector-config-patch.yaml:1`, `nebariapp.yaml:1` | yes |
| deployment repo: Keycloak objects the packs need are made by its setup script, each looked up before it is created, printing no secret | [inferred] | the deployment repo | yes |
| deployment repo: an interface between two pieces of the deployment is a row in its contracts document | [documented: the deployment repo] | the deployment repo | n/a |

### Component contracts
| Contract | Status | Owner | Consumers | Verified by | Promote? | Notes |
|---|---|---|---|---|---|---|
| Audit event format v1 | new | tapas (`internal/audit`, `site/src/content/docs/reference/audit-events.md`) | lgtm-pack's audit collector; `internal/audit/lokiread`; every later source | n/a (new) | n/a | Q2, Q3, Q4, Q14, Q48, Q51, Q65, F3, F10, 2F1, 2F6 |
| Format v1 test events (`internal/audit/testdata/format-v1.json`) | new | tapas (`internal/audit`) | the test of `audit.Event.Validate`; lgtm-pack's collector test, from a copy at `chart/tests/audit/format-v1.json`; later sources, from the reference page | n/a (new) | n/a | F3 |
| Tapas audit export over OTLP/HTTP logs | new | tapas (`internal/telemetry/auditlogs.go`) | lgtm-pack's audit collector | n/a (new) | n/a | Q8, Q9, Q25, Q67, F2, F3, F12, 2F2, 2F8, 2F9 |
| Export state on `audit_events` (`export_state`, `export_failed_at`, `export_failure`, `actor_app_id`), table `audit_export_lease`, `store.AuditExport` | new | tapas (`internal/store`) | `audit.Exporter`; `internal/gateway/audit` (lag notice); `internal/cli/auditcmd`; `wiring.Audit` (the switch) | n/a (new) | n/a | F7, Q5, Q49, Q53, Q54, Q62, Q63, 2F2, 2F8. Replaces the outbox table of Q6 and the stored switch of Q56 |
| Audit actions `audit.export.enabled` and `audit.export.disabled` | new | tapas (`internal/store`) | auditors; the format's action list | n/a (new) | n/a | F11 |
| `javo audit set-aside list`, `retry`, `discard` (and `discard --waiting-before`); audit actions `audit.set_aside.retry`, `audit.set_aside.discard` and `audit.waiting.discard` | new | tapas (`internal/cli/auditcmd`) | operators; the alert's runbook text in lgtm-pack | n/a (new) | n/a | Q54, Q68, decision 14, 2F2. No command sends accepted events again (Q66) |
| Table `audit_events`, `store.AuditEvent`, `Audit.Append`, `Audit.List` | changed-compatible | tapas (`internal/store`) | 6 `Append` callers (the connector vault has two) and the broker's `appendRow`; `Audit.List` in `admin/audit.go` | `grep -rn 'Audit()\.' --include='*.go' --exclude='*_test.go' internal` | yes | Gains the export columns above, their two indexes, index `(at, id)` and `Audit.Page`. A new row waits for export by the column's default, so no caller changes; `Append` and `recordAudit` change only for a trusted agent, whose app ID they record (Q5). `store.AuditEvent` and what `Audit.List` answers are unchanged |
| Audit rows of kind `file` (`file.read`, `file.save`, `file.create`, `file.upload`) (implicit) | changed-compatible | tapas (`internal/gateway/storage`, `internal/gateway/chat`) | readers of the audit log; nothing parses `object_name` | `grep -rn 'st.audit(\|s.audit(\|a.audit(' --include='*.go' --exclude='*_test.go' internal/gateway/storage internal/gateway/chat` | yes | Q7, Q39. No path in `object_name`. The `file.upload` sentence in the documented chat uploads entry (contracts.md, `PUT /api/chat/conversations/{id}/uploads`) changes with it |
| Detail of a connector call's audit row (`callDetail`) gains `tool_offered` (implicit) | changed-compatible | tapas (`internal/connectors/broker/record.go`) | `audit.Translate`; nothing else reads the detail's keys in code | `grep -rn 'callDetail' --include='*.go' --exclude='*_test.go' internal` | yes | Q72. The command lists only `record.go`: the type's comment, the type and its one writer. `tool` is recorded as today |
| `GET /api/admin/audit` | unchanged | tapas (`internal/gateway/admin/audit.go`) | generated UI client only; one docs mention | `grep -rln -e 'adminAuditLog' -e 'admin/audit' --include='*.ts' --include='*.tsx' --include='*.md' --include='*.mdx' --exclude-dir=node_modules ui/src site/src` | yes | Q20: removed by a later slice, not by this design |
| `GET /api/audit/events` | new | tapas (`internal/gateway/audit`) | the Audit page (`ui/src/features/settings/admin/AdminAudit.tsx`) | n/a (new) | n/a | Q20 to Q24, F9, 2F1, 2F4 |
| `GET /api/audit/access` | new | tapas (`internal/gateway/audit`) | Admin (`ui/src/features/settings/sections.tsx`, `useAdminPlaces`) | n/a (new) | n/a | Q50, Q60, Q61, F9 |
| `GET /api/info` `Info` gains `audit` | changed-compatible | tapas (`internal/gateway/authn/tokens.go:55`) | `ui/src/lib/queries.ts` through the generated client | `grep -rln 'serverInfo' ui/src --include='*.ts' --include='*.tsx'` | yes | True only while `audit.page.enabled` |
| `authn.AuditRequest` (a seventh constructor of `agenttoken.Request`) | changed-compatible | tapas (`internal/gateway/authn/agentaccess.go`) | `internal/gateway/audit_reader.go` | `grep -rn -e 'ApprovalRequest(' -e 'ModelRequest(' -e 'AgentRequest(' -e 'AgentRequestFromToken(' --include='*.go' --exclude='*_test.go' internal cmd` | n/a | Q19. The documented entry lists six constructors today (`PageRequest` came on 2026-12-21) |
| `authn.People.BySubject` | unchanged | tapas (`internal/gateway/authn`) | gains `internal/gateway/audit` | `grep -rn 'BySubject(' --include='*.go' --exclude='*_test.go' internal` | n/a | Q24 |
| Config section `audit` | new | tapas (`internal/config`) | `wiring.Audit`; operators' values files | n/a (new) | n/a | Q25, Q27, F12 |
| Chart values `config.audit.*` | new | tapas (`deploy/helm/javo`) | operators' values files | n/a (new) | n/a | F12. Rendered into the platform config as the other `config.*` keys are. No `OTEL_*` variable is added or read for audit: `OTEL_EXPORTER_OTLP_LOGS_ENDPOINT` keeps its meaning for ordinary logs |
| Metrics `tapas.audit.export.pending`, `tapas.audit.export.oldest_age`, `tapas.audit.export.failures`, `tapas.audit.export.set_aside`, `tapas.audit.read.refusals` | new | tapas (`internal/telemetry/audit.go`) | lgtm-pack's audit panel and alert | n/a (new) | n/a | Q26, Q49 |
| Log events `audit.export_failed`, `audit.export_set_aside`, `audit.export_halted`, `audit.read_failed` | new | tapas | operators and their log pipelines | n/a (new) | n/a | Never a bearer, a field value of an event or a subject |
| lgtm-pack values `audit.*` and the audit Loki | new | lgtm-pack (`chart/`) | operators' values files; the audit collector; the audit route | n/a (new) | n/a | Q46, Q15, Q44, Q66, F6, 2F2, 2F7 |
| lgtm-pack audit collector: one OTLP receiver port per source with `app` a constant of the port, the record of what it rejects, Keycloak translation | new | lgtm-pack | Tapas's export; later OTLP sources; Keycloak | n/a (new) | n/a | Q9 to Q13, Q47, Q51, Q52, Q69, F3, F5, F8, 2F1, 2F3. A collector of the pack's own, used only for audit; NIC's collector is not touched. Applications send over OTLP only; Keycloak's log lines are the one thing read from pod logs, by a DaemonSet of its own, the Keycloak reader (decided 2026-12-22) |
| lgtm-pack audit route (HTTPRoute and SecurityPolicy) | new | lgtm-pack | Tapas (`audit.read.url`) | n/a (new) | n/a | Q17, Q18, Q42, 2F4 |
| lgtm-pack audit panel and alert | new | lgtm-pack (`chart/templates/grafana-dashboards.yaml`) | operators | n/a (new) | n/a | Q26, journey 10 |
| The shared Loki, Promtail, the override of NIC's collector and Grafana's data sources | unchanged | lgtm-pack | everything that logs today | `grep -rn -i -l -e loki -e promtail "$(git rev-parse --git-common-dir)/../../lgtm-pack/chart/templates"` | yes | Decision 8, Q47. The command lists the two templates that must show no diff |
| Keycloak group `auditors`, client `audit`, client scope `audit-audience` | new | deployment repo (Keycloak setup) | the audit route's JWT check; Tapas's agent-token broker | n/a (new) | n/a | Q18, Q43 |
| Audit audience (`agentTokens.services[audit]`, `audit.read.service`, the route's `audience`) | new | deployment repo (Tapas's and lgtm-pack's values) | Tapas gateway; the audit route | n/a (new) | n/a | Both sides must name `audit`, as the Frames MCP audience row does for `frames` |
| Audit export address (`config.audit.export.url` in Tapas's values; the `port` of Tapas's entry in `audit.sources` in lgtm-pack's values) | new | deployment repo (Tapas's and lgtm-pack's values) | Tapas gateway; the audit collector | n/a (new) | n/a | F5, F12. Both sides must name the same port |
| Keycloak event log lines (user and admin events) | new | nebari-infrastructure-core (#819) | lgtm-pack's Keycloak translation | n/a (new) | n/a | Q13, Q52. Not in this epic's repos; the translation is written against what #819 ships, and no deployment lists a Keycloak source until nebari-dev/lgtm-pack#41 is done |
| Object storage and the identity that may use it gain the audit Loki's | changed-compatible | deployment repo (infrastructure) | the audit Loki's pods | the deployment repo's own check, run by its operator | n/a | Q55, F6. The ServiceAccount's name follows the audit Loki's `nameOverride`. An operator applies the infrastructure change before the slice that deploys the audit Loki |

**Audit event format v1.** One event is a flat set of fields; the names are those of Q2. An event promises: `audit_version` is `1` (Q2's `version`, named so that it is also the reserved field that marks an audit line, Q48); `id` is unique for its app; `time` is when it happened, UTC; `action` and `outcome` match `[a-z0-9_.]{1,64}`; `operation` is optional, names what was called inside the action, for a connector call the tool, and never its arguments or results (Q65), and has its own pattern, the one MCP gives tool names, 1 to 128 characters of `[A-Za-z0-9_.-]`, since the pattern of `action` would leave out names such as `notion-search` (Q71); `result` is `allowed` or `refused`; `actor.kind` is `person`, `system` or `app`; `actor.component` names the system component that acted, matches `[a-z0-9_.]{1,64}` and is set only when `actor.kind` is `system` (F10); `via.kind` is `session`, `token`, `system` or `trusted`; `object.kind` matches `[a-z0-9_.]{1,64}`; `actor.subject`, `via.token_id`, `object.id` and `object.owner_subject` are at most 128 characters of `[A-Za-z0-9._:/-]`; `count` and `bytes` are non-negative integers; `source_ip` is an IP address. There is no other field and no free text. `app` is never taken from the event: the audit collector sets it as a constant of the receiver port the event arrived on (Q12, F5). In this epic applications send events over OTLP only (Q51): a line printed to stdout would also be copied to the shared Loki by Promtail, where any Grafana user can read it. The written format still defines the JSON form, one object on one line with exactly these keys, and reserves `audit_version` as the key a collector can route by, so that stdout can be added after nebari-infrastructure-core#807 without a new format version; nothing accepts that form yet. Keycloak's lines are not in this format: they are matched as its own event log lines (Q48). Over OTLP an event is one log record: timestamp `time` and one attribute `audit.<field>` per field; what a source puts in the body is ignored. The audit collector writes the body itself, from the fields it kept: the event's `id`, a space, and the SHA-256 of the fields in the format's order (2F1). So the stored body depends on every field. Loki drops an entry only when its time and body both repeat, which is then an exact repeat of the event, a resend. An event sent again with the same `id` and time and any field changed is a second entry and cannot take the first one's place; a reader shows both, marked as conflicting. Two events in the same millisecond are never one entry, since their IDs differ. Loki 3.7.11 keeps two entries that share a time and body and differ only in structured metadata, where 3.6.5 kept one; the audit collector derives the body from every field, so that case cannot arise from it (user, 2026-12-21). In Loki `app` is the only stream label and the fields are structured metadata named `audit_<field>` with dots as underscores (Q14). A source checks its own events against these rules before it sends them, as Tapas does (F3). The audit collector applies the same rules: it drops an event that fails one, still answers 2xx for the batch, and records the drop, as a count by `app` and rule on its metrics endpoint and one log line with the `app`, the rule and no field value. It also drops any attribute the format does not define. Requires of a source: nothing personal in any field (the Personal information rules), and an `action` vocabulary it documents.

**Format v1 test events.** `internal/audit/testdata/format-v1.json` is one list of events, each with whether it is valid and, when it is not, the rule it breaks; it has at least one event per rule. It is the written form of the rules for a machine: the test of `Event.Validate` runs over it, the reference page publishes it, and lgtm-pack keeps a copy, with the tapas commit it was taken from, that its collector test runs over, expecting the same answer for every event (F3). A rule changes by changing this file first.

**Tapas's translation.** An audit row is translated when it is sent, not when it is written (Q5, F7). `AuditExport.Pending` answers each waiting row with its identifiers resolved by the store at that moment: the actor, the owner and a `person` object by `people.name`, giving the person's subject at their issuer, or `people.id` when the issuer is `model.LocalIssuer`, since a local account's subject is its username (F4); a trusted agent by the app ID recorded on the row in `actor_app_id` when it was written, since a purge deletes the `apps` row (`internal/store/queries/apps.sql:81`). `javo user remove` leaves the `people` row, so a later removal changes nothing. A row whose person is not found exports an empty subject. An event of object kind `account` never exports the username: its `object.id` is the `people.id` of the person who signs in with that local account, where a `people` row exists, and empty where none does yet (F4, 2F5, changing Q4 for that kind). A connector call exports the tool's name as `operation`, through the same per-action table that maps `outcome`, `count` and `bytes` (Q65), and only when the connector offers that tool (Q72). The name on the row is the one the caller asked for, and an agent can ask for any text, so the broker also records on the row whether the name is one of the connector's offered tools (`tool_offered` in `callDetail`, `internal/connectors/broker/record.go:48`, decided where `offered` already decides it, `tools.go:106`). `Translate` copies the name only when that is true. For a call to a tool the connector does not offer, and for a row written before this change, `operation` is empty and the event still says the call was refused or failed. The local row is otherwise as it was. A system actor exports `actor.component` from the row's actor (`system:cli` is `cli`) (F10). `audit.Translate` is pure and never copies `detail`.

**Tapas audit export.** While `audit.export.enabled` is true, one gateway replica at a time posts batches of at most 200 events to `audit.export.url` and waits for the answer (F12: the address is Tapas's own config, and no `OTEL_*` variable is read for it). Before a batch is sent every event is checked with `Event.Validate`; one that fails is set aside with the rule's name and is never sent (F3). That raises `tapas.audit.export.set_aside`, so the alert fires, and export goes on: it does not count toward the refusals in a row below (Q63). A 2xx means the audit Loki has the batch (Q9), and only then are its rows marked sent. Only HTTP 400 is a refusal for good (F2): `Sender.Send` answers an error wrapping `audit.ErrRefused` for a 400 and for nothing else. The exporter then sends that batch's events one at a time: each one answered 400 again is set aside (Q49), with the status recorded on its row and one `audit.export_set_aside` log line with its ID and the status, and the events behind it are sent. Every other answer, any 5xx, 429 or other 4xx, and no answer, leaves the rows waiting, counts `tapas.audit.export.failures`, logs one `audit.export_failed` and tries again at the next tick. Setting aside stops after 3 in a row (F2, Q67): the count of events the pipeline refused since the last one it accepted is kept beside the lease, so every replica sees it; once it is 3, the next event that would be set aside is left waiting, the tick ends, one `audit.export_halted` is logged and the send counts as a failure. A stop cannot last for good (2F2). While export is stopped, each tick probes, the oldest waiting row first (Q73). It sends that row alone. If the pipeline accepts it, the count returns to 0 and export goes on in order, so nothing that waited out the stop is lost or put out of order. Only if it is refused is the newest waiting row sent alone. If the pipeline accepts that one, current events get through, so the refusals are about the old rows and not about the pipeline: the count returns to 0 and the loop goes on from the oldest row, setting aside what is refused, up to 3 before the next probe. If the newest is refused too, the pipeline refuses everything: nothing is set aside and export stays stopped until a probe is accepted. What the second probe costs is stated: once the newest row is stored, the audit Loki refuses waiting rows that are older than it by more than the Loki's out-of-order window, and those are then set aside. It is sent only after the oldest was refused 400 again, so only when the head of the backlog is already not being taken. An operator's retry or discard also returns the count to 0, and `discard --waiting-before` clears a backlog that can no longer be accepted. The sender builds the OTLP request and posts it itself, with its own HTTP client and a 15 second timeout, so that it sees the status code and nothing retries behind its back (2F9); it reads no `OTEL_*` variable, the header and certificate ones included. A 2xx whose body reports rejected records is a failure to try again, never a success. The lease is 60 seconds and the holder renews it before every send, so a send cannot outlive it (2F8). A row that is sent again is translated again, so it is the same entry unless a person's record changed in between. A set-aside row is never sent again by the loop; an operator decides with `javo audit set-aside` (Q54). Export never blocks a write: a write only inserts its audit row, as today.

**Export state on `audit_events`, `audit_export_lease`, `store.AuditExport`.** There is no queue table (F7). `audit_events` gains `export_state` (0 waiting, 1 set aside, 2 sent, 3 not for export; default 0), `export_failed_at`, `export_failure` (the status or the rule's name, never a response body) and `actor_app_id`. The migration marks every row that exists as not for export (Q6, Q7: no backfill); nothing else ever puts a row in that state but an operator's discard. A row written afterwards waits by the column's default, with export on or off (Q62), whichever process and whichever version of the binary wrote it, so the gateway, the controller and a `javo` command need no switch and no config (Q53, replacing Q56). No process sends anything unless it is a gateway with `audit.export.enabled`. `Lease(ctx, holder, leaseFor)` is one conditional update judged by the database's clock, as `OfflineTokens.Lease` is; it answers true when the lease is free, has run out, or is already this holder's, which renews it (2F8). `Pending(ctx, limit)` answers the oldest waiting rows by `(at, id)`, resolved as above. `Newest(ctx)` answers the newest waiting row, for the second probe. `Sent(ctx, ids)` marks sent only the rows that are still waiting, so a row an operator discarded or another replica set aside in the meantime keeps its state; it is idempotent and returns the count of refusals in a row to 0 only when it changed a row (2F8). `SetAside(ctx, id, failure, refused)` likewise changes only a waiting row and counts only a row it changed: it marks the row set aside and, when `refused` is true (the pipeline answered 400; false for an event Tapas found invalid, Q63), adds 1 to that count, in one transaction. `Stats(ctx)` answers the count and the oldest `at` of rows waiting, the count set aside, and the refusals in a row. `SetAsideList(ctx, limit)` answers the set-aside rows, oldest first, each with its ID, `at`, action, `export_failed_at` and `export_failure`. `Retry(ctx, actor, id)` makes a set-aside row wait again and clears its failure; `Discard(ctx, actor, id)` marks it not for export and keeps its failure; each goes through `mutate`, writes its own audit row (`audit.set_aside.retry`, `audit.set_aside.discard`, object kind `audit_event`, object ID the event's), returns the refusals in a row to 0, and answers `ErrNotFound` for an ID that is not set aside. `DiscardWaitingBefore(ctx, actor, before)` marks every waiting row older than `before` not for export, answers how many, returns the refusals in a row to 0 and writes one audit row, `audit.waiting.discard`, object kind `audit_event`, with the number as its `count` (2F2); that row is itself exported. Nothing here deletes an `audit_events` row. `Lease`, `Sent`, `SetAside` and the migration's mark are not audited (added to the list in `write.go`). Errors: store errors, wrapped.

**The switch as an audited event (F11).** `AuditExport.Switch(ctx, on)` is called by every gateway replica at start with `audit.export.enabled`. In one transaction it reads the newest row whose action is `audit.export.enabled` or `audit.export.disabled`; none reads as off. When that already says what `on` says it writes nothing, so a restart or a second replica adds no row. Otherwise it writes one `audit.export.enabled` or `audit.export.disabled` row, with the actor `model.SystemGateway` (`internal/model/actor.go:8`), object kind `settings` and object name `audit.export`, through `mutate`. It changes no other row. Events written while export is off wait on their rows and are sent, oldest first, once it is on (Q62), the off event and the on event among them with their own times, so an auditor sees when export was off and that the events of that time arrived late. Only rows from before the migration are never sent (Q7). A default install that never turns export on writes neither row, and its rows wait without anything reading them.

**`javo audit set-aside`.** The subcommands are `list`, `retry` and `discard` (Q68). `list` prints the set-aside events as a table (`--output json` for scripts). `retry <id>...` and `discard <id>...` act on the named events, or on all of them with `--all`; `discard` asks to confirm unless `--yes`. `discard --waiting-before <RFC 3339 time>` takes no ID: it says how many waiting events are older than that time, asks to confirm, and marks them not for export (2F2); it is for a backlog the audit Loki will no longer take, and the events stay in `audit_events`. There is no command that sends accepted events again (Q66): a row marked sent stays in `audit_events`, so one can be added when it is needed. The actor is `system:cli`, as for `javo user remove`. A retried event waits again and is sent at the loop's next tick, before newer ones, because waiting rows are sent in the order of the event's own time; if it is refused again it is set aside again. A discarded event is marked not for export and stays in `audit_events`, so the local view still lists it. Either brings `tapas.audit.export.set_aside` down, which is what clears the alert. The retry and the discard are themselves audited and exported like any other event. The command works with export off (it only changes the rows' export state) and needs no running gateway. Errors: an ID that is not set aside is reported per ID and the exit code is non-zero; the rest are still done.

**`audit_events` and `Audit.Page`.** The columns that exist are unchanged; the new ones are the export state above and are not part of `store.AuditEvent`. `Audit.Page(ctx, filter, after, limit)` answers rows newest first by `(at, id)`, after the cursor, matching every set field of the filter (action, actor, object kind, object ID, allowed, from, to). `Audit.List` is unchanged.

**Audit rows of kind `file`.** `file.read`, `file.save`, `file.create` and the archive `file.upload` record kind `file`, an empty `object_name`, the owner and `bytes`. The chat `file.upload` records the conversation's ID as `object_id` and an empty `object_name`. Existing rows keep their paths until the slice that blanks them (Q7); the new API never returns `object_name` for kind `file`.

**`GET /api/audit/events`.** Query: `scope` (`platform`, `tapas` or absent), `app`, `action`, `person` (identity name), `subject`, `objectKind`, `objectId`, `result` (`allowed`, `refused`), `from`, `to` (RFC 3339), `cursor`, `limit` (1 to 200, default 50). Answer: `{items, next, searchedTo, source, notice, pending, oldestPending, setAside}`. `source` is `platform` (read from the audit route) or `tapas` (read from `audit_events`). With `scope` absent the route is tried first when `audit.read.url` is set and the request is a browser session; when it cannot be used, a Tapas admin gets `source: tapas` with `notice` `not_auditor` (the route answered 403), `sign_in_again` (the broker has no token for the person), `route_timeout` or `route_unavailable`, and anyone else gets an error that says which it was (F9, 2F4): 403 `AuditNotAllowed`, 403 `AuditSignInAgain`, 504 `AuditRouteTimeout` or 502 `AuditRouteFailed`, each with its own message from the `reasons` catalog, so the page can tell an auditor to sign in again or that the audit store cannot be reached. `scope=tapas` is for Tapas admins only (`authz.ActAdminConsole`) and takes API tokens as `GET /api/admin/audit` does. `scope=platform` is a browser session only. Each item is an event in the format's fields plus `actor.name`, `object.name` and `object.ownerName`, filled by Tapas when it knows them: people by subject for every app, and for `app` `tapas` also by `people.id`, which is what a local account exports (F4); objects only for `app` `tapas` (Q24). `actor.component` and `operation` are passed through (F10, Q65). `pending`, `oldestPending` and `setAside` are Tapas's own export figures, set for `source: platform` (Q23, Q49). `next` is an opaque cursor; paging from the newest reaches the oldest with none skipped or repeated. For `source: platform` the read is bounded (2F4): the audit route is asked for one window of time after another, at most 30 days each, newest first, and one call spends at most 10 seconds on it. A call answers when it has `limit` items or has spent its time, so a page may be short or empty while `next` is set; `searchedTo` is the time the search has reached, and `next` is absent only when it has reached `from` or the oldest time kept. A filter that matches little over a year is therefore many quick calls that each say how far they got, and never one long one. A window that does not answer in time gives what was found so far with `next` when the call already has items, and otherwise the timeout's own answer, which is not the outage's. An exact repeat is listed once. Two entries with the same `(app, id)` and different bodies are two versions of one event: both are listed, each with `conflict: true` (2F1). The API marks them within a page and the page marks them across the pages it has loaded; versions further apart than that are both listed and not marked. Errors: 404 `AuditPageOff` while `audit.page.enabled` is false; 403 `AuditNotAllowed`; 403 `AuditSignInAgain`; 403 `AuditPlatformSessionOnly` for `scope=platform` with an API token; 422 for a bad cursor, range or filter value (a filter value must match the format's patterns, so no query text can be passed through); 504 `AuditRouteTimeout` when the first window of a call does not answer in time, and 502 `AuditRouteFailed` when the route fails, each for `scope=platform` and for anyone who has no local view to fall back to.

**`GET /api/audit/access`.** Answers `{show, reason}`: whether Admin shows the Audit tab to the caller (Q50), and why. `reason` is `admin`, `admitted`, `not_admitted`, `sign_in_again` or `route_unavailable` (F9). A Tapas admin gets `show: true`, `admin`, and nothing is asked. Anyone else in a browser session, with `audit.read.url` set, is checked against the audit route: the cheapest request the route forwards (`query_range` with `limit=1` over one second) with the person's own broker token. A 2xx is `show: true`, `admitted`; a 403 is `show: false`, `not_admitted`. Each replica keeps those two answers for a person for 5 minutes, so opening Settings again asks nothing (Q60). A check that could not be made is `sign_in_again` (the broker has no token for the person) or `route_unavailable`, and is never kept, so the next visit asks again (Q60, F9). For those two reasons `show` is false and the entry is hidden (Q61); the page at `/settings/audit`, opened directly, says what is wrong with the reason's message. A person who is not an admin and has only an API token, or an install with no `audit.read.url`, gets `show: false`, `not_admitted`. It reads no event and is not counted in `tapas.audit.read.refusals`. Errors: 404 `AuditPageOff` while `audit.page.enabled` is false; never a 403, so the UI needs no special case.

**`authn.AuditRequest`.** The request of the person whose browser session `ctx` comes from: kind `session`, no ID, scope `read-write`. A request with any API token, or with no person, is `ErrNoSession`. It does not check the service; the broker does.

**Config section `audit`.** `audit.export.enabled` (default false), `audit.export.url` (the full address of Tapas's receiver on the audit collector, path included, for example `http://<collector service>:<port>/v1/logs`; F12), `audit.page.enabled` (default false), `audit.read.url` (the audit route's address; empty means the local table only), `audit.read.service` (default `audit`). With `audit.export.enabled` true, load fails naming `audit.export.url` when it is empty, not http or https with a host, or carries a user, password, query or fragment; while the flag is false the URL is not validated and not used. With `audit.read.url` set, load fails naming the key when the URL is not http or https with a host, carries a user, password, query or fragment, when `agentTokens.enabled` is false, or when no `agentTokens.services` entry is named `audit.read.service`. Nothing else is validated while that URL is empty. Export reads no `OTEL_*` variable, so `OTEL_SDK_DISABLED` and `OTEL_EXPORTER_OTLP_*` change nothing about it; the health metrics below still follow them (decision 10).

**Metrics.** `tapas.audit.export.pending` (gauge, rows waiting) and `tapas.audit.export.oldest_age` (gauge, seconds) are reported by every replica from `Stats`; `tapas.audit.export.failures` (counter, no attributes) counts failed sends, a halted one included; `tapas.audit.export.set_aside` (gauge, rows set aside, from `Stats`) is the one an operator alerts on when it is above 0 (Q49), and it returns to 0 once the rows are retried or discarded (Q54); `tapas.audit.read.refusals` (counter, attribute `tapas.outcome`: `forbidden`, `sign_in_again`, `timeout`, `unavailable`) counts reads the route or the broker refused. With no meter provider they do nothing.

**lgtm-pack `audit.*` and the audit Loki.** With `audit.enabled` false (the default) the chart renders nothing new. With it true: a second single-binary Loki that holds only audit events, as an aliased dependency with a `nameOverride` of its own so that none of its objects takes a name of the shared Loki's, with its canary and its chart test off (F6), with its own storage settings, retention 8760h, the delete API off, the old-sample age and query length raised to cover a year, a persistent volume, which the chart requires and fails to render without (2F7, Q66: an audit Loki that loses its disk loses what it had not yet written to object storage, and nothing sends accepted events again), an out-of-order window set explicitly as `lokiAudit.loki.ingester.max_chunk_age` instead of left to Loki's default (2F2; 24h as the starting value, settled by the first slice's test), queries split by day, `split_queries_by_interval: 24h`, and not by Loki's default of an hour (Q77), and a query timeout below the route's; a NetworkPolicy that lets only the audit collector write to it and only the gateway's proxy read from it, and an init container that waits before Loki listens, so that the policy applies first (Q78). Grafana gets no data source for it and cannot connect to it. Values: `audit.enabled`, `lokiAudit` (the aliased Loki chart's own values: storage, retention and every Loki setting above; Helm gives an aliased subchart only its own values and `global`, so no `audit.loki` key can reach it, decided 2026-12-18), `audit.sources` (a list of `{namespace, app, format, port}`: `format: v1` is an application that sends over OTLP to `port`, which no other entry may use, and the chart fails to render when two share one; `format: keycloak` is Keycloak's pod logs and has no port), `audit.route` (`hostname`, `issuer`, `audience`, `groups`).

**lgtm-pack audit collector.** An OpenTelemetry collector of the pack's own (Q47), a DaemonSet with a Service, that handles nothing but audit events. It and the Keycloak reader below are the only senders the audit Loki accepts. It waits in an init container before it listens, as the audit Loki does (Q78). It has no config in common with NIC's collector and the pack's override of that collector is unchanged. Applications reach it over OTLP only (Q51). Each `format: v1` source has its own OTLP/HTTP receiver on its own port, its own pipeline, and its own NetworkPolicy rule that admits that source's namespace to that port and nobody else (F5). The pipeline sets `app` to the entry's `app` as a constant, so the name never depends on anything the sender says, a namespace attribute included. No pipeline batches or queues, so the sender's answer is the audit Loki's: its 400 reaches the sender as a 400 and its 5xx as a status that is not 400 (F2). An event that fails the format's rules is dropped and recorded as the format says (F3); the pack's panel shows that count. When the audit Loki refuses a batch, the collector logs Loki's refusal as Loki words it, which can name the refused event's time and `app` and no other field (decided 2026-12-21). After the rules, each pipeline writes the record's body from the fields it kept, as the format says (2F1), so a source cannot choose it. It reads no application's stdout and mounts no pod logs.

**lgtm-pack Keycloak reader.** Rendered only when a source has `format: keycloak`: a second DaemonSet, `<release>-audit-keycloak-reader`, with the collector's image, format rules and body (decided 2026-12-22). It is apart from the collector because it has to run as root to read the node's log files, and the process that takes OTLP from applications should not. It has no Service and no OTLP port, mounts the node's pod log folder read-only, and sends straight to the audit Loki, whose NetworkPolicy admits it only when it is rendered. Root and the host paths need the Pod Security level `privileged` on the release namespace. It reads only the container `container` (default `keycloak`) of pods whose name starts with `pod` (default `keycloak-keycloakx-`) in the source's namespace, so Keycloak's setup job or a sidecar cannot add events. A pod someone creates there with that name and container could; whoever can do that is trusted. `format: keycloak` matches Keycloak's own event log lines and translates them: user events `LOGIN`, `LOGIN_ERROR`, `LOGOUT` and admin events become `keycloak.<type>` actions with the user's ID as `actor.subject`, the client or resource as the object by ID, `source_ip` from the event, `via.kind` `session` for user events and `token` for admin events, the error code as `outcome`, and an `id` that is a hash of the line; usernames, emails and representations are dropped. Keycloak has no queue of its own behind it, so that pipeline keeps the delivery promise itself (F8): the log reader's position is stored on the node (a file store on a host path, rendered only with a Keycloak source) and survives a restart of the reader. Which answers it retries is stated (2F3): no answer, 429, 502, 503 and 504 are retried with no time limit while the reader waits, so nothing is read past an event that has not been stored. Any other answer, a 400 and a 500 included, is final for that event: it is dropped, counted on the reader's metrics endpoint by status, logged with no field value, and the pack's alert fires on that count. Two limits are stated: those dropped events are lost, and so are lines the kubelet rotates away during an outage longer than its log retention. Neither sends anything to the shared Loki. Keycloak's raw lines still reach the shared Loki through Promtail as they do for any pod, which is why a deployment lists a Keycloak source only after nebari-dev/lgtm-pack#41 restricts Grafana sign-in and nebari-infrastructure-core#819 ships the lines (Q52, decision 12); nothing in tapas waits for either.

**Audit Loki storage and identity.** The deployment repo gives the audit Loki a bucket of its own and an identity for its ServiceAccount, written as the shared Loki's are. The ServiceAccount's name follows the audit Loki's `nameOverride` (F6). An operator applies it, not a slice's automation (Q55).

**lgtm-pack audit route.** One HTTPRoute on its own hostname that forwards only `GET /loki/api/v1/query_range` to the audit Loki, with a SecurityPolicy that requires a JWT from `audit.route.issuer` whose `aud` holds `audit.route.audience` and whose `groups` claim holds one of `audit.route.groups`. No token, or one that fails verification, is 401; a valid token outside the group is 403; a token for another audience is also 403 (Q75); any other path or method is 404. `audit.route.groups` defaults to `[/auditors]`, a full group path only: with a groups mapper that sends bare names, a subgroup `auditors` anywhere in the realm would also match, so a deployment whose mapper cannot send full paths sets the list itself (user, 2026-12-21). `audit.route.issuer` and the address of its signing keys must be `https`, so that no one between the gateway and Keycloak can supply keys; `audit.route.allowInsecureIssuer` lifts that for local tests (user, 2026-12-21). The route has an explicit request timeout, `audit.route.timeout` (30 seconds as the starting value), and answers 504 when it passes (2F4); Tapas gives each window less than that, so it normally answers first.

**Keycloak pieces in the deployment repo.** Group `/auditors`; client `audit` (confidential, every flow off, an audience name only); client scope `audit-audience` with an audience mapper naming `audit` and a groups mapper that sends full group paths, Optional on Tapas's client and never Default. `agentTokens.services` gains `{name: audit, audience: audit, scope: "openid audit-audience", minTokenScope: read-write}`. lgtm-pack's values give Tapas's entry in `audit.sources` a port, and Tapas's values name the same port in `config.audit.export.url`.

### Deviations
| Pattern | Deviation | Reason |
|---|---|---|
| An admin operation is added only through `authn.RegisterAdmin` (patterns.md) | `GET /api/audit/events` is outside `/api/admin/` and asks `authz.Decide` for `ActAdminConsole` itself, in the handler, for `scope=tapas` and for the fallback | Q21: an auditor who is not a Tapas admin may use the same operation, so it cannot be an admin-only route. Approved, Q58 |
| No query reads the database's clock; every time a query compares with is passed in from Go (patterns.md, write transactions) | `AuditExport.Lease` compares and sets `until` with `nowMillisSQL`, by hand | Q6: the lease is shared by every gateway replica, and `OfflineTokens.Lease` already does this for the same reason. Approved, Q58 |
| Personal information rule 3 of this spec: objects are recorded by kind and ID | Template names, connector short names and group names are exported as `object.id` | Q4: these kinds have no ID and an admin chose the name; accepted by the user. Approved, Q58 |
| Telemetry is configured only by the standard `OTEL_*` variables (patterns.md) | The audit export sends OTLP to `audit.export.url` from the platform config and reads no `OTEL_*` variable | F12, decided by the user: audit events are application data with a delivery promise, not telemetry, and taking over `OTEL_EXPORTER_OTLP_LOGS_ENDPOINT` would stop an install from using it for ordinary logs. The health metrics still follow `OTEL_*`. Approved, Q70 |

### Data models and types

```go
// internal/audit/event.go
// Version is the format's version, and the value of the reserved field
// that marks an audit line (Q48).
const Version = 1

type Event struct {
	Version      int       `json:"audit_version"`
	ID           string    `json:"id"`
	Time         time.Time `json:"time"`
	App          string    `json:"app,omitempty"` // set by the audit collector; empty in what a source sends
	Action       string    `json:"action"`
	Result       string    `json:"result"`            // ResultAllowed | ResultRefused
	Outcome      string    `json:"outcome,omitempty"`
	Operation    string    `json:"operation,omitempty"` // what was called inside the action: a connector call's tool (Q65)
	Count        *int64    `json:"count,omitempty"`
	Bytes        *int64    `json:"bytes,omitempty"`
	ActorKind    string    `json:"actor.kind"`        // person | system | app
	ActorComponent string  `json:"actor.component,omitempty"` // the system component, only for kind system (F10)
	ActorSubject string    `json:"actor.subject,omitempty"`
	ViaKind      string    `json:"via.kind"`          // session | token | system | trusted
	ViaTokenID   string    `json:"via.token_id,omitempty"`
	ObjectKind   string    `json:"object.kind"`
	ObjectID     string    `json:"object.id,omitempty"`
	ObjectOwner  string    `json:"object.owner_subject,omitempty"`
	SourceIP     string    `json:"source_ip,omitempty"`
}

// Row is one Tapas audit row as it is when it is sent, with its
// identifiers resolved by the store at that moment (Q5, F7).
type Row struct {
	ID, Action           string
	At                   time.Time
	Allowed              bool
	Via                  string // as store.ActorStrings writes it
	ActorSubject         string // the person's subject, people.id for a local account (F4), or the trusted app's ID
	System               string // the component, for a system actor (F10)
	ObjectKind, ObjectID string
	ObjectName           string // used only by the kinds Q4 names; never for kind account (F4)
	ObjectSubject        string // for kind person, resolved as ActorSubject is; for kind account, the people.id of that local account, or empty (2F5)
	OwnerSubject         string
	Detail               json.RawMessage
}

// Queue, Sender and Meter are what the Exporter needs.
type Queue interface {
	Lease(ctx context.Context, holder string, leaseFor time.Duration) (bool, error)
	Pending(ctx context.Context, limit int) ([]Row, error)
	Newest(ctx context.Context) (Row, bool, error) // the second probe's row, tried only after the oldest was refused (2F2, Q73)
	Sent(ctx context.Context, ids []string) error
	SetAside(ctx context.Context, id, failure string, refused bool) error // refused: by the pipeline; false for a local Validate failure (Q63)
	Stats(ctx context.Context) (Stats, error)
}

// Send answers nil when the audit Loki has every event, an error wrapping
// ErrRefused when the answer is HTTP 400 and only then (F2), and any other
// error when the batch may be sent again.
type Sender interface {
	Send(ctx context.Context, events []Event) error
}
var ErrRefused = errors.New("audit: refused for good")

type Meter interface {
	Waiting(ctx context.Context, s Stats, now time.Time)
	Failed(ctx context.Context)
}
type Stats struct {
	Rows     int64     // waiting
	Oldest   time.Time // of the rows waiting; zero when Rows is 0
	SetAside int64
	Refused  int       // refused by the pipeline in a row since the last event accepted (F2, Q63)
}
```

Invariants: `Event.Validate` is the format's rule set; it and the audit collector's check are both tested against the format's test events (F3). The exporter calls it on every event before sending. `Translate` never copies `Detail`: it reads only `outcome`, `count` and `bytes` through the per-action table (Q3). A value that fails its pattern is exported empty, never truncated.

```sql
-- internal/store/migrations/<next>_audit_export.sql (additive)
ALTER TABLE audit_events ADD COLUMN export_state SMALLINT NOT NULL DEFAULT 0;
    -- 0 waiting, 1 set aside, 2 sent, 3 not for export
ALTER TABLE audit_events ADD COLUMN export_failed_at BIGINT NOT NULL DEFAULT 0;
ALTER TABLE audit_events ADD COLUMN export_failure TEXT NOT NULL DEFAULT '';
    -- the status or the rule it was set aside for
ALTER TABLE audit_events ADD COLUMN actor_app_id TEXT NOT NULL DEFAULT '';
    -- a trusted agent's app ID, written with the row (Q5)
UPDATE audit_events SET export_state = 3;  -- no backfill (Q6, Q7)
CREATE INDEX audit_events_waiting ON audit_events (at, id) WHERE export_state = 0;
CREATE INDEX audit_events_set_aside ON audit_events (export_failed_at, id) WHERE export_state = 1;
CREATE INDEX audit_events_at_id ON audit_events (at, id);
CREATE TABLE audit_export_lease (
    name TEXT PRIMARY KEY,    -- one row, 'export'
    holder TEXT NOT NULL,
    until BIGINT NOT NULL,    -- database clock, Unix milliseconds
    refused INTEGER NOT NULL DEFAULT 0 -- refused by the pipeline in a row since the last event accepted (F2, Q63)
);
```

The default of `export_state` is waiting on purpose: a row inserted by a statement that does not name the column, from a `javo` command or from a replica of the previous version during an upgrade, still waits. The queries that read waiting and set-aside rows write `export_state = 0` and `export_state = 1` as literals, so both engines use the partial indexes.

```go
// internal/store/audit.go
type AuditFilter struct {
	Action, Actor, ObjectKind, ObjectID string
	Allowed                             *bool
	From, To                            time.Time
}
type AuditCursor struct {
	At time.Time
	ID string
}

// internal/store/audit_export.go
type SetAside struct {
	ID       string
	At       time.Time
	Action   string
	FailedAt time.Time
	Failure  string
}

// internal/audit/lokiread/lokiread.go
type Query struct {
	App, Action, ActorSubject, ObjectKind, ObjectID, Result string
	From, To                                                time.Time
	Before                                                  *Cursor
	Limit                                                   int
}
type Cursor struct {
	At   time.Time
	Seen []string // a short hash of app, id and body of each entry already listed at At (the cursor goes into a URL)
}
type Item struct {
	audit.Event
	Body     string // the stored body: the id and the hash of the fields (2F1)
	Conflict bool   // another entry in this page has the same app and id and another body
}
type Page struct {
	Items      []Item
	Next       *Cursor   // nil only when From or the oldest time kept is reached
	SearchedTo time.Time // how far back this call got (2F4)
}

// internal/config/config.go
type AuditCfg struct {
	Export struct {
		Enabled bool   `json:"enabled"`
		URL     string `json:"url"` // F12
	} `json:"export"`
	Page struct {
		Enabled bool `json:"enabled"`
	} `json:"page"`
	Read struct {
		URL     string `json:"url"`
		Service string `json:"service"`
	} `json:"read"`
}

// internal/gateway/audit/audit.go: the API's JSON
type AuditEvent struct {
	ID       string      `json:"id"`
	At       time.Time   `json:"at"`
	App      string      `json:"app"`
	Action   string      `json:"action"`
	Result   string      `json:"result"`
	Outcome  string      `json:"outcome,omitempty"`
	Operation string     `json:"operation,omitempty"`
	Conflict bool        `json:"conflict,omitempty"` // 2F1
	Count    *int64      `json:"count,omitempty"`
	Bytes    *int64      `json:"bytes,omitempty"`
	Actor    AuditActor  `json:"actor"`  // kind, subject, name, component
	Via      AuditVia    `json:"via"`    // kind, tokenId
	Object   AuditObject `json:"object"` // kind, id, name, ownerSubject, ownerName
	SourceIP string      `json:"sourceIp,omitempty"`
}
type AuditAccess struct {
	Show   bool   `json:"show"`
	Reason string `json:"reason"` // admin | admitted | not_admitted | sign_in_again | route_unavailable (F9)
}
```

### Method signatures

```go
// internal/audit
func Translate(r Row) Event
func (e Event) Validate() error
func Actions() []string // every action the table maps, for the coverage test

type Exporter struct {
	Rows       Queue
	Send       Sender
	Meter      Meter
	Holder     string
	Batch      int
	MaxRefused int           // 3: stop setting aside after this many in a row (F2, Q67)
	LeaseFor   time.Duration // 60s, renewed before every send (2F8)
	Now        func() time.Time
}
func (x *Exporter) Run(ctx context.Context, every time.Duration)
func (x *Exporter) Flush(ctx context.Context) (sent int, err error)

// internal/audit/lokiread
type Client struct {
	BaseURL string
	HTTP    *http.Client
	Window  time.Duration // 30 days: the most one request to the route spans (2F4)
	Budget  time.Duration // 10s: the most one Events call spends
}
func (c *Client) Events(ctx context.Context, bearer string, q Query) (Page, error)
func (c *Client) Admitted(ctx context.Context, bearer string) (bool, error) // false, nil for a 403
var ErrForbidden, ErrUnauthorized, ErrTimeout, ErrUnavailable error // ErrTimeout: the route's 504 or the window's own deadline (2F4)

// internal/store
func (s *Store) AuditExport() *AuditExport
func (x *AuditExport) Switch(ctx context.Context, on bool) error // the audited switch (F11); the gateway calls it at start
func (x *AuditExport) Lease(ctx context.Context, holder string, leaseFor time.Duration) (bool, error)
func (x *AuditExport) Pending(ctx context.Context, limit int) ([]audit.Row, error)
func (x *AuditExport) Newest(ctx context.Context) (audit.Row, bool, error)
func (x *AuditExport) Sent(ctx context.Context, ids []string) error
func (x *AuditExport) SetAside(ctx context.Context, id, failure string, refused bool) error
func (x *AuditExport) Stats(ctx context.Context) (audit.Stats, error)
func (x *AuditExport) SetAsideList(ctx context.Context, limit int) ([]SetAside, error)
func (x *AuditExport) Retry(ctx context.Context, actor model.Actor, id string) error   // ErrNotFound
func (x *AuditExport) Discard(ctx context.Context, actor model.Actor, id string) error // ErrNotFound
func (x *AuditExport) DiscardWaitingBefore(ctx context.Context, actor model.Actor, before time.Time) (int64, error)
func (a *Audit) Page(ctx context.Context, f AuditFilter, after AuditCursor, limit int) ([]AuditEvent, error)

// internal/cli/auditcmd
func New(openStore dbflag.Opener) *cobra.Command // javo audit set-aside list | retry | discard

// internal/telemetry
func NewAuditSender(url string) (*AuditSender, error) // builds and posts the OTLP request itself; reads no OTEL_* variable (F12, 2F9)
func (s *AuditSender) Send(ctx context.Context, events []audit.Event) error
func NewAuditExport() *AuditExport
func (m *AuditExport) Waiting(ctx context.Context, s audit.Stats, now time.Time)
func (m *AuditExport) Failed(ctx context.Context)
func (m *AuditExport) ReadRefused(ctx context.Context, outcome string)

// internal/gateway/authn
func AuditRequest(ctx context.Context, service string) (agenttoken.Request, error)

// internal/gateway/audit
type Platform interface {
	Events(ctx context.Context, q lokiread.Query) (lokiread.Page, error)
	// Admitted is kept per person for 5 minutes when it answered; an error
	// (authn.ErrNoSession, the broker's sign-in-again, lokiread.ErrTimeout, lokiread.ErrUnavailable) is not kept (Q60, F9).
	Admitted(ctx context.Context) (bool, error)
}
type Rows interface {
	Page(ctx context.Context, f store.AuditFilter, after store.AuditCursor, limit int) ([]store.AuditEvent, error)
}
type Names interface {
	Person(ctx context.Context, app, subject string) (name string, ok bool) // for app tapas also by people.id (F4)
	Subject(ctx context.Context, person string) (subject string, ok bool)
	Object(ctx context.Context, kind, id string) (name string, ok bool)
}
type API struct {
	Enabled  bool
	Roles    config.Roles
	Rows     Rows
	Platform Platform // nil with no audit.read.url
	Names    Names
	Waiting  func(context.Context) (audit.Stats, error) // nil with export off
	Refused  func(ctx context.Context, outcome string)
	Now      func() time.Time
}
func (a *API) Register(api huma.API)

// internal/gateway/audit_reader.go
func newAuditReader(cfg Config) audit.Platform // nil when cfg.AuditRead is nil

// internal/cli/wiring
type AuditParts struct {
	Exporter *audit.Exporter  // nil with export off
	Read     *lokiread.Client // nil with no audit.read.url
	Service  string
}
func Audit(ctx context.Context, p config.Platform, db *store.Store) (AuditParts, error) // also calls AuditExport.Switch
```

### Program layout

```text
tapas
  internal/audit/
+   event.go            the format: Event, Validate            (pure package, as internal/naming)
+   testdata/format-v1.json  the format's test events (F3)
+   translate.go        Row, Translate, the per-action table   (one table in one place, as internal/store/madeby.go)
+   export.go           Exporter, Queue, Sender, Meter         (RunJanitor-style loop, as agenttoken/janitor.go)
+   lokiread/lokiread.go  client of the audit route            (as internal/ai/packapi)
  internal/store/
+   migrations/<next>_audit_export.sql                         (goose, additive)
+   queries/audit_export.sql                                   (sqlc, both engines)
+   audit_export.go     AuditExport: the export columns and the lease (lease by hand as offline_tokens.go)
~   queries/audit.sql   PageAudit; InsertAudit gains actor_app_id (sqlc)
~   audit.go            Page; Append records a trusted agent's app ID
~   write.go            recordAudit records a trusted agent's app ID; the unaudited-writes comment
  internal/telemetry/
+   auditlogs.go        AuditSender: builds the OTLP/HTTP logs request and posts it itself (2F9; go.opentelemetry.io/proto/otlp, in go.mod as indirect today, becomes direct)
+   audit.go            AuditExport metrics                    (as modellist.go)
  internal/config/
~   config.go           AuditCfg, Platform.Audit, Validate     (typed section)
  internal/gateway/
+   audit/audit.go      API, GET /api/audit/events and /api/audit/access (as internal/gateway/calendar)
+   audit_reader.go     auditReader: AuditRequest, broker, lokiread (as limit.go)
~   authn/agentaccess.go  AuditRequest
~   authn/tokens.go     Info.Audit
~   server.go           Config.AuditRead, Config.AuditPage; registers the API
~   storage/files.go, storage/archive.go, chat/uploads.go     no path in the audit row
  internal/connectors/broker/
~   record.go           callDetail.ToolOffered, set from the connector's offered tools (Q72)
  internal/cli/
+   auditcmd/auditcmd.go  javo audit set-aside               (as usercmd: dbflag.Opener, system:cli)
~   cli.go              adds the audit command
~   wiring/wiring.go    Audit
~   servercmd/gateway.go                                      wiring.Audit at start; go exporter.Run
  internal/reasons/
~   messages.go         MsgAuditPageOff, MsgAuditNotAllowed, MsgAuditSignInAgain, MsgAuditPlatformSessionOnly, MsgAuditRouteTimeout, MsgAuditRouteFailed
  ui/src/features/settings/admin/
+   AdminAudit.tsx, AdminAudit.test.tsx                        (as AdminLimits.tsx)
~   queries.ts
~   ../sections.tsx                                             the Audit tab in ADMIN; asks /api/audit/access once
  deploy/helm/javo/
~   values.yaml                                                 config.audit (F12: no new telemetry value)
  site/src/content/docs/
+   reference/audit-events.md                                   the written format and its test events (goal 4, F3)
+   admin/audit.md
  docs/architecture/contracts.md                                entries for every tapas row above

lgtm-pack                                                       (no contracts.md yet: the first slice there creates it)
~ chart/Chart.yaml, chart/values.yaml                           second Loki as an aliased dependency with its own nameOverride, canary and chart test off (F6); audit.*
+ chart/templates/audit/loki-networkpolicy.yaml
+ chart/templates/audit/collector.yaml                          the pack's own collector: ConfigMap, DaemonSet, Service, RBAC; one receiver port and pipeline per v1 source (F5)
+ chart/templates/audit/keycloak-reader.yaml                    only with a keycloak source: DaemonSet, ConfigMap, ServiceAccount, NetworkPolicy; pod log mount and position store (F8)
+ chart/templates/audit/collector-networkpolicy.yaml            one rule per source: its namespace to its port (F5)
+ chart/templates/audit/route.yaml                              HTTPRoute with its request timeout (2F4), SecurityPolicy
~ chart/templates/grafana-dashboards.yaml                       audit export panel and alert
~ chart/tests/assert-rendering.sh                               audit.enabled false renders nothing new; no two rendered objects share kind, namespace and name (F6)
+ chart/tests/audit/format-v1.json                              copy of tapas's test events, with the commit it was taken from (F3)
+ chart/tests/audit-collector.sh                                runs the rendered collector config over the test events

the deployment repo
~ infrastructure                                                the audit Loki's bucket and identity (an operator applies it)
~ Keycloak setup                                                group, client, scope
~ lgtm-pack values                                              audit.*, Tapas's source with its port; no keycloak source until lgtm-pack#41 and NIC#819
~ Tapas values                                                  agentTokens.services[audit], config.audit with export.url naming that port
~ its contracts and runbook documents
```

### Call stacks

```text
Production: a write that is audited (gateway, controller, or a javo command; not gated, and the same with export off)
  Store.mutate / Audit.Append
    → recordAudit / InsertAudit (audit_events; export_state is waiting by default)
        a trusted agent: apps by object name → actor_app_id
    nothing is translated or sent here; a javo command's row is sent by the running gateway's export loop

Production: gateway start (the switch, F11)
  servercmd → wiring.Audit → AuditExport.Switch(ctx, audit.export.enabled)
    → newest audit.export.enabled / audit.export.disabled row; the same as the config: nothing
    → changed: mutate: one audit row, audit.export.enabled or audit.export.disabled; no other row is touched (Q62)

Production: javo audit set-aside (not gated: it only changes export state)
  auditcmd list    → dbflag.Opener → AuditExport.SetAsideList
  auditcmd retry   → AuditExport.Retry   → mutate: the row waits again, refused = 0; audit row audit.set_aside.retry
  auditcmd discard → AuditExport.Discard → mutate: the row is not for export, refused = 0; audit row audit.set_aside.discard
  auditcmd discard --waiting-before → AuditExport.DiscardWaitingBefore → mutate: waiting rows before the time are not for export, refused = 0; one audit row audit.waiting.discard

Production: export loop (every gateway replica; gated by audit.export.enabled, checked before anything else: off means the loop is never started)
  servercmd: go Exporter.Run(ctx, every)
    → Exporter.Flush
      → AuditExport.Lease (database clock; false: report Stats and return)
      → AuditExport.Stats (refused in a row)
          stopped (refused = MaxRefused): probe (2F2, Q73)
            AuditExport.Pending(1) → Send the oldest alone; 2xx: AuditExport.Sent (refused = 0), go on in order
            400: AuditExport.Newest → Send it alone; 2xx: AuditExport.Sent (refused = 0), go on; 400: stay stopped, end the tick
            anything else: a failure, end the tick
      → AuditExport.Pending(batch) (rows with identifiers resolved now)
      → audit.Translate → Event.Validate
          invalid: AuditExport.SetAside (not counted as a refusal, Q63), slog audit.export_set_aside; never sent (F3)
      → AuditExport.Lease again (renewal, 2F8) → AuditSender.Send (OTLP/HTTP to audit.export.url, built and posted by the sender, 2F9)
        → lgtm-pack audit collector, Tapas's receiver port (no batch, no queue; app a constant)
          → the format's rules, then the body written from the fields (2F1) → audit Loki /otlp
      → 2xx: AuditExport.Sent(ids) (only rows still waiting)
      → ErrRefused (HTTP 400 only): Send each event alone; 400 again:
          refused < MaxRefused: AuditExport.SetAside, slog audit.export_set_aside
          otherwise: leave it waiting, Meter.Failed, slog audit.export_halted, end the tick (F2)
      → anything else (5xx, 429, other 4xx, no answer): Meter.Failed, slog audit.export_failed, rows keep waiting
      → AuditExport.Stats → Meter.Waiting

Production: GET /api/audit/events (gated by audit.page.enabled, checked first: off is 404 AuditPageOff)
  audit.API handler
    → scope platform, or absent with a route configured and a browser session:
        auditReader.Events
          → authn.AuditRequest → agenttoken.Broker.Token (service audit.read.service)
          → lokiread.Client.Events (bearer: the person's token)
              one window of at most 30 days after another, newest first, until limit items or 10 seconds (2F4)
            → audit route on the Envoy gateway (JWT: issuer, audience, groups; request timeout)
              → audit Loki GET /loki/api/v1/query_range
              drop exact repeats; mark two bodies of one (app, id) as conflicting (2F1)
        → Names.Person / Names.Object (People.BySubject, People.ByID for Tapas's local accounts; Tapas's own objects by ID)
        → Waiting (AuditExport.Stats) for the lag notice
    → 403, no token or failure with scope absent, and scope tapas:
        authz.Decide(ActAdminConsole) → Audit.Page (audit_events) → Names
        not an admin: 403 AuditNotAllowed, 403 AuditSignInAgain, 504 AuditRouteTimeout or 502 AuditRouteFailed, by what stopped the read (F9, 2F4)

Production: another application (a later OTLP source)
  the application's pod in a namespace listed in audit.sources with format v1
    → lgtm-pack audit collector, that source's receiver port (NetworkPolicy: that namespace to that port only, F5)
      → the format's rules: a failing event is dropped, counted and logged (F3); drop unknown attributes; app a constant of the port
        → audit Loki

Production: Keycloak (only once a keycloak source is listed, Q52)
  Keycloak's container log in the namespace listed with format keycloak
    → lgtm-pack Keycloak reader on that node (Keycloak's pods and container only; position stored on the node, F8)
      → match its event lines, translate, the format's rules, app a constant
        → audit Loki; no answer, 429, 502, 503, 504: retried with no time limit while the reader waits (F8)
                      any other answer: the event is dropped, counted and alerted on (2F3)

Production: GET /api/audit/access (gated by audit.page.enabled, checked first: off is 404 AuditPageOff)
  audit.API handler
    → authz.Decide(ActAdminConsole): allowed → show
    → otherwise, a browser session and a route configured: auditReader.Admitted
        → this replica's answer for the person, under 5 minutes old
        → or authn.AuditRequest → agenttoken.Broker.Token → lokiread.Client.Admitted
            → audit route (JWT) → audit Loki GET /loki/api/v1/query_range, limit 1
        → 2xx: admitted, kept; 403: not_admitted, kept
        → no token: sign_in_again; failure: route_unavailable; neither is kept (Q60, F9)

Production: the Audit page
  /admin → useAdminPlaces → getAuditAccess → GET /api/audit/access (once per visit)
  /admin/audit → AdminAudit → listAuditEvents (generated client) → GET /api/audit/events

Test: export loop
  Exporter.Flush → real SQLite audit_events (storetest) → fake Sender that fails, answers 500, answers 400, then accepts; and one that answers 400 for old rows only (the probes)

Test: GET /api/audit/events
  handler → fake Platform, or lokiread.Client against an httptest Loki stand-in → real SQLite for Audit.Page
```

### Component trees and DI

```text
servercmd (gateway)
  wiring.Audit(ctx, platform, db) → AuditParts
    db.AuditExport().Switch(ctx, audit.export.enabled)     the audited switch (F11); every replica, a no-op when nothing changed
    telemetry.NewAuditSender(audit.export.url)             → audit.Sender; only with export on
    telemetry.NewAuditExport()            → audit.Meter, and API.Refused
    audit.Exporter{Rows: db.AuditExport(), Send, Meter, Holder: pod name, Batch: 200, MaxRefused: 3, LeaseFor: 60s}
    lokiread.Client{BaseURL: audit.read.url, Window: 30 days, Budget: 10s}
  go parts.Exporter.Run(ctx, 5s)          only when Exporter is not nil
  gateway.Config{AuditPage: audit.page.enabled, AuditRead: parts.Read, AuditService: parts.Service,
                 AgentTokens: broker, People: people}
    gateway.NewServer
      auditReader{Tokens: cfg.AgentTokens, Service: cfg.AuditService, Loki: cfg.AuditRead}   → audit.Platform
      audit.API{Enabled, Roles, Rows: db.Audit(), Platform, Names: auditNames{People, db},
                Waiting: db.AuditExport().Stats, Refused, Now}.Register(api)

servercmd (controller, when it is its own process)
  nothing to wire                         its audit rows wait by the column's default; it runs no loop and never calls Switch

cli.New(newClaims, openStore)
  auditcmd.New(openStore)                 list, retry, discard over db.AuditExport(); no gateway, no sender
  every javo command that writes          nothing to wire: its audit rows wait by the column's default (F7)
```

`internal/audit` imports only the standard library. `internal/store` and `internal/telemetry` import `internal/audit`; `internal/audit/lokiread` imports `internal/audit`; `internal/gateway/audit` imports `internal/audit`, `lokiread`, `store` and `authn`. Nothing imports `internal/gateway` from below.

```text
UI
  Admin (ADMIN in sections.tsx)
    Audit tab                               shown when info.audit and getAuditAccess answered show (Q50); hidden for sign_in_again and route_unavailable (Q61); an admitted auditor who is not a Tapas admin sees Admin with this tab alone
    AdminAudit
      AuditFilters   props: value, onChange   (app, action, person through searchDirectory, object, result, dates)
      AuditNotice    props: source, notice, pending, oldestPending, setAside, searchedTo; and the message of a 403, 504 or 502 (sign in again, timed out, route unavailable; F9, 2F4)
      AuditTable     props: items, onMore     (useInfiniteQuery over cursor; more is offered while next is set, also after an empty page; marks conflicts across loaded pages)
        AuditRow     props: event; expanded: who, how, operation, object, result; a conflict mark (2F1)
```

### Test approach and seams
| Boundary | Seam | Real/fake | Level | Proves |
|---|---|---|---|---|
| Format rules | `audit.Event.Validate`, `audit.Translate` | real | unit, table driven | Every action written in `internal/store` and by the `Append` callers has a mapping, the switch and set-aside actions included; no field outside the allowlist; marker strings used as username (a Keycloak account and a local one, F4), email, path, names and chat content appear in no event (journey 12); an `account` event has the `people.id` as `object.id` where a `people` row exists and none otherwise, never the username (2F5, Q74); `operation` is the tool's name for an offered tool, `notion-search` included (Q71), and empty for a call that names a tool the connector does not offer, with a marker string as that name (Q72); a system event names its component (F10) |
| Format test events | `internal/audit/testdata/format-v1.json` | real | unit in tapas; collector test in lgtm-pack (`chart/tests/audit-collector.sh`, the rendered config in a real collector) | F3: `Validate` and the collector give the file's answer for every event; the collector counts and logs each one it rejects and stores none of them |
| Export state | `audit.Queue` | real SQLite and Postgres (`storetest`) | integration | F7: a row written by any writer waits; rows that existed before the migration are not for export; `Pending` resolves a Keycloak person to the subject, a local account to `people.id`, a removed person's row still resolves, a purged app's trusted agent still has its app ID, an `account` event resolves to the `people.id` where a row exists and to nothing where none does (Q5, F4, 2F5); one lease holder at a time, and the holder's own `Lease` renews it; `Sent` is idempotent; `Sent` and `SetAside` leave a row that is no longer waiting as it is and do not touch the count for it (2F8); both partial indexes are used on both engines |
| The switch | `AuditExport.Switch` | real SQLite and Postgres | integration | F11: off to on and on to off each write one audit row, a restart and a second replica write none; a default install writes neither. Q62: rows written while off, by the gateway and by a `javo` command, are all sent oldest first once it is on, with both switch rows in their place; rows from before the migration are not |
| Set-aside command | `dbflag.Opener` (`clitest.Opener`) | real SQLite | integration | Q54: `list` shows what was set aside; `retry` makes the event wait again and the next `Flush` sends it; `discard` marks it not for export and leaves the row; each writes its own audit row, which is exported; `set_aside` returns to 0 and so does the count of refusals in a row. 2F2: `discard --waiting-before` marks only waiting rows older than the time, leaves set-aside and newer rows, and writes one audit row with the number |
| Command-line writes | `dbflag.Opener` (`clitest.Opener`) | real SQLite | integration | Q53, F7: with no config given to the command, the audit rows `javo user remove` writes wait, and a `Flush` in another store handle on the same database sends them |
| Sender | `audit.Sender` | fake that fails to connect, answers 500, answers 400, then accepts | integration | Journey 7: writes succeed while it fails; afterwards every ID was sent, in order, once. F2: a 500, a 429 and a 404 set nothing aside; a 400 for one event sets it aside, the ones behind it are sent and `set_aside` is 1 (Q49); a 400 for every event sets 3 aside, then halts with `audit.export_halted` and the rest still waiting, and the loop goes on by itself once one is accepted. 2F2: with old rows refused and new ones accepted, the stop is followed by a probe of the oldest row, which is refused, then of the newest, which is accepted, export goes on, and every refused row ends set aside with none blocking the rest; with everything refused both probes are refused and nothing more is set aside; with the cause gone the oldest row's probe is accepted, the newest is never sent ahead, and every row is stored in order (Q73). 2F8: a send slower than a tick still holds the lease, and a second holder sends nothing meanwhile. F3, Q63: an event that fails `Validate` is set aside and never reaches the sender, and four such events in a row do not halt the loop |
| OTLP wire | `telemetry.AuditSender` | real, against an `httptest` OTLP receiver that decodes the request | integration | Timestamp and attribute names of the export contract, `operation` included; a 400 is `ErrRefused` and every other non-2xx is not (F2); a 2xx that reports rejected records is an error; it posts to `audit.export.url` only. 2F9: with `OTEL_EXPORTER_OTLP_ENDPOINT`, `OTEL_EXPORTER_OTLP_LOGS_ENDPOINT`, `OTEL_EXPORTER_OTLP_HEADERS`, `OTEL_EXPORTER_OTLP_LOGS_HEADERS`, `OTEL_EXPORTER_OTLP_CERTIFICATE` and `OTEL_EXPORTER_OTLP_CLIENT_CERTIFICATE` set, the request, its headers and its TLS settings are the same as with none set |
| Meter | `audit.Meter` | real `telemetry.AuditExport` with a manual reader | unit | The five metrics and their attributes; nil records nothing |
| Local read | `audit.Rows` | real SQLite and Postgres | integration | Journeys 2 and 11: one case per filter, paging over more than one page with none skipped or repeated |
| Audit route client | `lokiread.Client` | real, against an `httptest` Loki stand-in | integration | The query sent for each filter; 401, 403, 504 or a deadline, and other 5xx become the four errors; paging across events that share a timestamp; the bearer is in no error. 2F4: no request spans more than the window; a filter with matches only 11 months back returns short and empty pages with `next` and `searchedTo` and reaches them; a stand-in slower than the budget gives a page and not an error once it has items, and `ErrTimeout` when it has none. 2F1: an exact repeat is listed once, and two bodies for one `(app, id)` are both listed with `Conflict` |
| Platform read | `audit.Platform` | fake in handler tests; real `auditReader` with a fake broker in gateway tests | unit and integration | Journey 4's fallback and notices; a token on `scope=platform` is refused; a person who is no admin gets `AuditNotAllowed`, `AuditSignInAgain` or `AuditRouteFailed` by cause (F9). `GET /api/audit/access`: an admin is never checked at the route, an auditor is shown the entry, a member is not; a second call within 5 minutes asks nothing after an answer and asks again after a failed check (Q60); each reason is returned |
| Names | `audit.Names` | real store | integration | Journey 3: current name by subject, and by `people.id` for a local account's Tapas event (F4); unknown subject and other apps' objects show the ID |
| Flags | `audit.API.Enabled`, `wiring.Audit` | real SQLite and Postgres | integration | Page off: 404 with the message, `info.audit` false. Export off: no loop, no sender, nothing sent, and writes are as with it on. Config: export on with no `audit.export.url` fails load naming the key |
| UI | generated client mocked | fake | UI test | Journeys 2 and 3: filters, expanded row for a session, a token and a system event; the notice; more is offered after an empty page with `next`, with the date searched to (2F4); two versions of one event are both shown and marked, on one page and across two (2F1); the timeout's message differs from the outage's |
| lgtm-pack chart | `chart/tests/assert-rendering.sh` | real `helm template` | chart test | The audit Loki has a persistent volume and the render fails without one (2F7), its out-of-order window is set (2F2), and the route has its timeout (2F4). `audit.enabled` false renders nothing new; true renders the audit Loki, the audit collector, policies and route; with it true no two objects share kind, namespace and name, and no canary or chart-test object of the audit Loki is rendered (F6); each `v1` source has its own port, pipeline and policy rule, and two sources on one port fail the render (F5); the pod log mount and the position store appear only with a `format: keycloak` source (F8); the override of NIC's collector is byte for byte the same either way; the shared Loki, Promtail and data sources are unchanged |
| Collector to Loki | the rendered collector config | real collector, a Loki stand-in whose answer the test sets | integration in lgtm-pack, and one of the first slice's assumption tests | F2: Tapas's port answers a status that is not 400 for the stand-in's 500 and a 400 for its 400. F5: an event sent to one source's port is stored under that source's `app` whatever attributes it carries. 2F1: the stored body is the ID and the hash of the fields whatever body was sent; the same event twice is one entry, and the same `id` and time with one field changed is two. Keycloak slice, F8 and 2F3: lines printed while the stand-in refuses the connection or answers 503 are all stored after it accepts, for longer than the exporter's default retry limit, and after a restart of the collector none is stored twice or skipped; a line answered with 500 or 400 is dropped, counted, and the lines behind it are stored |
| Cluster | a Nebari deployment | real | narrated | Journeys 4, 5, 6, 8, 9, 10; journey 1 and the Keycloak half of 12 once a Keycloak source is listed (Q52, Q69); the assumption tests of the first slice, the year of events among them (2F4) |

### Rollout
| Flag | Config path | Default | Off means | Turned off mid-flight | Removal |
|---|---|---|---|---|---|
| `audit.export.enabled` | tapas `config.audit.export.enabled` | off | The export loop is not started, no sender is built and nothing is sent. Every process writes `audit_events` as with it on: a new row waits by default and is sent if export is ever turned on (Q62). `javo audit set-aside` still works on rows already set aside. A default install that never had it on writes no switch event | It takes effect when the gateways restart with the new value; the first to start writes one `audit.export.disabled` event (F11). Nothing is deleted: waiting and set-aside rows stay as they are. Turning it on again sends everything that waited, oldest first, the off event and the on event included (Q62); nothing is lost, events of that time only arrive late | Not removed: it is a permanent install option, since an install without an audit Loki leaves it off (decision 6, Q59). Tracked in nebari-dev/tapas#351 |
| `audit.page.enabled` | tapas `config.audit.page.enabled` | off | `GET /api/audit/events` and `GET /api/audit/access` answer 404 `AuditPageOff`, `GET /api/info` says `audit: false`, the Audit entry is not shown. `GET /api/admin/audit` is unchanged | Nothing is stored by the page, so nothing is lost | The last slice of the epic, after the flip on the Nebari deployment; the plan gives its number (Q59) |
| `audit.enabled` | lgtm-pack `audit.enabled` | off | The chart renders no audit Loki, audit collector, route, policy or panel | The audit Loki's storage is kept; Tapas's sends fail while it is off, so its events wait in `audit_events` and are sent when it is on again | Not removed: it is a permanent install option, the pack's switch for installs that want no audit store (Q59). Tracked in nebari-dev/tapas#351 |

Keycloak as a source has no flag of its own (Q69): it is on when `audit.sources` lists a `format: keycloak` entry, and no deployment lists one until nebari-dev/lgtm-pack#41 and nebari-infrastructure-core#819 are done (Q52). The tapas slices and the Tapas half of every journey do not wait for it.

The migration (four columns on `audit_events`, three indexes and one table) is additive and ships whatever the flags say; its one update marks existing rows as not for export and changes nothing a reader of today's columns sees. Blanking the paths in existing `audit_events` rows is destructive and goes in a slice after `audit.export.enabled` is flipped on the Nebari deployment (Q7).

## Design Risks

| Assumption | Why it is risky | Cheapest check |
|---|---|---|
| NetworkPolicy is enforced for the namespace the audit Loki runs in (Q41) | Goal 2 and journey 6 rest on a Tapas pod being unable to connect | From the Tapas gateway pod, `curl -m 5` a scratch pod in that namespace before and after a deny-all ingress policy on it |
| Envoy Gateway v1.9.1 authorizes on an array-valued `groups` claim and refuses every path but the one routed (Q42) | The route is the only access check in front of the audit Loki | A scratch HTTPRoute and SecurityPolicy to an echo backend; call with a token in the group, one outside it, none, and another path |
| Keycloak's token exchange gives a session-kind request an `audit` audience token that carries `groups` (Q43) | Without `groups` in that token the route refuses every auditor | Add the client and scope to `deploy/dev/keycloak/realm-javo.json`, exchange once, decode the token |
| Loki 3.6.5 single binary honours 8760h retention, a disabled delete API, and the raised old-sample age and query length as instance settings (Q44) | Goals 2 and 6 and paging back a year depend on them | Loki 3.6.5 in Docker with that config: push, call the delete API, query a 366 day range, read `/config` |
| With no batch processor and no sending queue the collector returns the audit Loki's failure to the OTLP sender, as a 400 for Loki's 400 and as a status that is not 400 for Loki's 5xx and for a Loki it cannot reach, and Loki keeps one copy of a resent entry (Q45, Q49, F2) | Journey 7: otherwise Tapas marks rows sent for events that were lost, or shows duplicates. F2: only a 400 sets an event aside, so a collector that turns a passing Loki error into a 400 would set good events aside (the stop after 3 in a row limits that to 3), and one that turns Loki's 400 into something else blocks the queue behind one bad event | A local collector with the exporter pointed at a closed port, then at a stand-in that answers 500: post one OTLP log each time and expect a status that is not 400; point it at Loki and post an entry older than the old-sample limit and expect a 400; then push the same entry twice and count |
| Loki drops an entry only when its timestamp and its body both repeat, and keeps two entries that share a timestamp and differ in body, whatever their structured metadata (2F1) | The body is the ID and a hash of the fields so that a resend collapses and a changed event does not. If Loki compared metadata too, or kept exact repeats, journey 7 shows duplicates; if it dropped on the timestamp alone, an event could be shadowed | In the first slice's Docker Loki: push one entry twice, then the same time and ID with another hash; expect two entries. Push the same time and body with different metadata and read what comes back. On Loki 3.7.11 that gives two entries; the collector's body makes the case impossible (user, 2026-12-21) |
| The collector's OTLP/HTTP receiver takes the request Tapas builds itself, and a hand-built request stays correct as the protocol's types move (2F9) | The sender no longer uses the OpenTelemetry log exporter, so encoding, content type and the partial-success answer are Tapas's to get right, with `go.opentelemetry.io/proto/otlp` as a direct dependency | The wire test decodes the request with the same proto types; the first slice posts one to the real collector image the chart pins and reads the entry back from Loki |
| Loki's OTLP endpoint can be set to index only the `app` resource attribute, and returns structured metadata with each entry on `query_range` | Q14 and the read client's parsing depend on it | In the same Docker Loki: push one OTLP record, query it, look at the stream labels and the entry's metadata |
| Keycloak's event log lines (nebari-infrastructure-core#819) carry the user ID, client, IP address and, for admin events, the resource path, in a form a collector can parse without the username | Journey 1, the admin-event part of Q13 and the Keycloak half of journey 12 depend on a format this epic does not own | Turn on the events logger in the dev Keycloak, sign in, add a user to a group, read the two lines |
| With a Keycloak source listed, the Keycloak reader reads the logs of Keycloak's own pods and container in that namespace only (Q47, Q51) | It mounts the node's pod log folder, so the path filter in its config is the only thing keeping other pods' lines out | `helm template` the reader and run it in Docker on a node log folder that holds Keycloak's pods, another pod and a sidecar in the same namespace, and pods in other namespaces, all with Keycloak-style event lines; query the audit Loki (`chart/tests/audit-keycloak.sh`) |
| A set-aside event that an operator retries is accepted by the audit Loki when the reason it was refused is gone, although newer events of the same `app` stream were written since (Q54) | Loki refuses an entry too far behind its stream's newest; if the window is shorter than the time an operator takes to act, `retry` can never succeed and only `discard` is of use | In the first slice's Docker Loki: push an entry, push newer ones to the same stream, then push one stamped a day earlier, with the instance's out-of-order and old-sample settings as planned; read the answer |
| No person's code runs in a namespace listed in `audit.sources`, and a person's pod cannot reach the audit collector's port (Tapas's release namespace holds only Tapas's own pods; app namespaces are denied cluster addresses, `internal/controller/namespace/egress.go:87-131`) | A listed namespace is trusted to send events; journey 9's second half fails otherwise | List the pods in Tapas's release namespace against the app namespaces the namespace reconciler manages, and a `curl -m 5` to the audit collector's Service from a person's app |
| Export state kept on `audit_events` costs little: the migration's update of every existing row, the two partial indexes, and the updates that mark rows sent (F7) | The table is never trimmed, so the update is as large as the install's history, on Postgres it rewrites every row, and marking rows sent adds one update per batch to a table every audited write inserts into. A partial index the planner does not use turns each tick into a scan | On a copy of a real deployment's database (SQLite, and the same data in Postgres): time the migration, then `EXPLAIN` the waiting and set-aside queries and time a `Flush` of 200 |
| A row translated again for a resend gives the same Loki entry (F7, 2F1) | Identifiers are resolved when the row is sent. If a send reached Loki but its answer was lost, and a person's record changed before the resend, the fields differ, the hash differs, and an auditor sees two versions marked as conflicting where nobody tampered | Count how often it can happen: only a lost answer followed by a change to `people.subject` or a purge within the retry interval. If the first slice shows it is not rare, the resolved identifiers are stored on the row at the first send |
| NetworkPolicy on the cluster can admit one namespace to one port of the audit collector and refuse it the others (F5) | `app` is a constant of the port, so a source that can reach another source's port can write under its name | With Q41's test: two scratch namespaces and a pod listening on two ports, a policy admitting each namespace to one port, `curl -m 5` all four pairs |
| The Keycloak reader keeps its position across restarts and holds back while sends fail, without dropping after a time limit (F8) | Keycloak events have no queue but the node's log file; a reader that moves on or forgets its place loses or repeats events. Lines rotated away by the kubelet during a long outage are lost whatever the reader does | In Docker, in the Keycloak slice: numbered event lines in a node log folder, the Loki stand-in refusing for longer than the exporter's default retry limit, a reader restart in the middle; count what is stored |
| A backlog that waited while export was off is accepted by the audit Loki when export is turned on (Q62) | The events carry their own times. Loki refuses with a 400 any entry older than its old-sample limit (raised to a year here) and any entry too far behind the newest in the `app` stream. An install that turns export on more than a year after the migration, or whose stream already holds newer entries, would have its oldest 3 events set aside and the loop halted (F2). A large backlog also takes many ticks of 200 | In the first slice's Docker Loki with the planned limits: push to an empty stream entries stamped 11 months back up to now, oldest first, and expect all stored; then one stamped 13 months back and read the answer. Decide from that whether the runbook says to discard older rows before turning export on |
| The audit Loki's out-of-order window can be set explicitly to the planned value on a single binary without costing more memory than the pod has (2F2) | Loki derives the window from the ingester's chunk age, so widening it keeps chunks open longer. The second probe relies on the window: after the newest row is accepted, waiting rows older than it by more than the window are refused and set aside | In the first slice's Docker Loki: set the value, push the newest entry, then entries 1 hour, 12 hours and 2 days older; read each answer and the ingester's memory under the year-of-events load |
| A filter that matches little, over a year of events at a real deployment's volume, answers within the window's time when asked one window of 30 days at a time (2F4) | Structured metadata is not indexed, so a sparse filter scans every chunk in its range. If a 30 day window is too slow the page looks broken; the window and budget are starting values | In the first slice: load a realistic year of events into the Docker Loki (a real deployment's `audit_events` rate times twelve months, plus sign-ins), then time a filter with one match 11 months back, per window and end to end |
| Envoy Gateway v1.9.1 applies the HTTPRoute's request timeout to the audit route and answers 504 (2F4) | The timeout's own answer depends on it; without it a slow query ends as a reset that reads as an outage | With Q42's scratch route: a backend that sleeps past the timeout; read the status |

## Journeys

| # | Item | Proof | Check method | Evidence |
|---|------|-------|--------------|----------|
| 1 | An auditor sees Tapas and Keycloak events in one list, newest first | A member of the auditor group creates an app in Tapas after signing in through Keycloak; the Audit page lists both events, the app event above the sign-in | narrated: screenshot of the page on the Nebari deployment, with the two event IDs | |
| 2 | The auditor can filter by app, action, person, object, result and date, and page back to the oldest event kept | Each filter returns only matching events, and paging from the newest reaches the oldest stored event with none skipped or repeated | automated: API test over a seeded store with more events than one page, one case per filter, plus a UI test of the filters; narrated: in the first slice, a filter that matches two events ten months back, timed through the route over a realistic year of events | |
| 3 | Expanding an event shows who, how, what it was done to and the result | The expanded row shows the person's current name, session, token or system, the object, and allowed or refused | automated: UI test for a session, a token and a system event | |
| 4 | A Tapas admin outside the auditor group sees Tapas's own events and no other app's | The page shows only Tapas events, and the audit route answers 403 to that person's token | narrated: screenshot, and a curl transcript against the route on the Nebari deployment | |
| 5 | An ordinary signed-in user cannot read audit events through Tapas, the audit route or Grafana | The Tapas API answers 403, the audit route answers 403, and Grafana, also as a Grafana Admin, cannot reach the audit Loki | narrated: three transcripts with an ordinary user's credentials on the Nebari deployment | |
| 6 | Someone in control of an app's pod cannot change or delete audit events already sent, or reach the audit Loki directly | From a shell in the Tapas pod, requests to the audit Loki's query, push and delete APIs fail to connect; a delete request sent from a permitted pod is refused; an event sent again with the same ID and time but a different actor is shown beside the original, both marked as conflicting, and an exact resend is shown once | narrated: transcripts of each request, and the event still readable afterwards; automated: the conflicting and the exact resend cases in the audit route client's tests | |
| 7 | With Loki down for an hour, people keep working and every Tapas and Keycloak event appears afterwards, once each | Actions in Tapas succeed during the outage; afterwards the IDs in the audit Loki for that hour equal the IDs in `audit_events`, with no duplicates shown | automated: integration test with a Loki stand-in that refuses the connection, answers 500, then accepts; narrated once on the Nebari deployment, for Keycloak events once that source is on | |
| 8 | Audit events outlive ordinary logs and are kept for 1 year | The audit Loki's effective retention is 1 year and the shared Loki's is its own shorter value; an audit event older than the ordinary retention is still returned | narrated: the effective limits of both Lokis, and the query result | |
| 9 | Another app becomes a source by following the written format, with no change to Tapas | An event in the format that a test pod in an allowlisted namespace sends over OTLP appears on the Audit page under its own app name, on an unchanged Tapas build; the same event sent or printed by a person's app in Tapas does not appear | narrated: the pod's manifest and a screenshot | |
| 10 | An operator sees in Grafana when audit events have stopped arriving | Blocking the export makes the lag or failure signal visible in Grafana within 10 minutes | narrated: screenshot before and after | |
| 11 | A Tapas install without Loki has a working Audit page with its own events | A default install with no audit route configured lists, filters and pages its own events | automated: API and UI tests with no audit route configured | |
| 12 | No audit event carries personal information beyond the subject ID and the sign-in IP address, or any secret or conversation content | Exported events contain only allowlisted fields; a run that uses marker strings as username (a Keycloak account and a local one), email, file path, app name, secret name, chat message, chat title, attachment name, tool argument, tool result and the name of a tool that does not exist finds none of them in the audit Loki | automated: a test that fails on any field outside the allowlist, and the marker test over every audited action; narrated once on the Nebari deployment for Keycloak events | |

## Architect Questions

Answered by the user on 2026-12-16, and from Q64 on 2026-12-17. They agreed to every pick, with two changes to Q13 (admin events; parsing in the OpenTelemetry collector).

| # | Item | Answer |
|---|---|---|
| Q1 | Scale | `full` |
| Q2 | Envelope fields of format v1 | (b): the fixed envelope plus typed `outcome`, `count` and `bytes`; `action` and `outcome` held to `[a-z0-9_.]{1,64}` |
| Q3 | Today's `detail` JSON | (a): never exported; `outcome`, `count` and `bytes` are mapped per action in code, with a test that fails on an unmapped action |
| Q4 | Object identity for kinds with no ID | (b): person and account become the subject ID; settings keep their constant name; admin-chosen template, connector and group names count as IDs; anything without a rule exports empty. The user accepts this exception to personal information rule 3 |
| Q5 | Where the actor's subject comes from | The actor and object identifiers are worked out when the row is sent, not when it is written (F7): `javo user remove` does not delete the `people` row. A person from another issuer exports that issuer's subject, except a local account, which exports its `people.id` (F4). A trusted agent exports the app's ID, recorded on the row if a purge could lose it |
| Q6 | Outbox shape | Replaced by F7: export state on `audit_events` itself, with existing rows marked as not for export. The loop in every gateway replica with a database lease stays |
| Q7 | History and file paths | No backfill to Loki. Existing file paths in `audit_events` are blanked in a later slice (destructive, accepted by the user). New `file` rows, `file.read` too, carry owner and bytes and no name. `file.upload` records the conversation ID as object ID |
| Q8 | Tapas's transport | (a): OTLP logs, synchronous per batch |
| Q9 | Where "sent" is decided | (b): a dedicated receiver and pipeline with no batching or sending queue, so a Loki failure reaches Tapas |
| Q10 | Who owns the audit pipeline | lgtm-pack, as its own pipeline and receiver on a separate port |
| Q11 | Stdout sources | Replaced by Q51: no stdout sources from applications in this epic. Only namespaces on an allowlist in lgtm-pack values may send over OTLP. Keycloak's own log lines are the one thing read from pod logs, by the audit collector and not Promtail (user). Since 2026-12-22 by a DaemonSet of its own, the Keycloak reader (user, at Slice 15) |
| Q12 | Who sets `app` | Set by the pipeline, never taken from the event. Each source has its own receiver port that only its namespace may reach, and `app` is a constant in that pipeline (F5) |
| Q13 | Keycloak translation | User events `LOGIN`, `LOGIN_ERROR` and `LOGOUT`, and also admin events, so that a change to who is in the auditor group is recorded (user). Parsed in the OpenTelemetry collector, not Promtail (user). Event ID is a hash of the line. Admin events follow the same allowlist: no representation, username or email |
| Q14 | Stored shape in Loki | `app` is the only stream label; every other field is structured metadata |
| Q15 | Tenant names and overrides | Replaced by Q46. The same limits (8760h retention, deletion disabled, raised old-sample age and query length) are instance settings of the audit Loki |
| Q16 | Grafana's path to Loki | Replaced by Q46: Grafana cannot reach the audit Loki |
| Q17 | Audit route contract | lgtm-pack owns it; a new hostname; `GET /loki/api/v1/query_range` only; Tapas calls the public hostname. No tenant header is needed after Q46, unless the audit Loki runs with tenants on |
| Q18 | Keycloak pieces | Group `auditors`, matched as `/auditors` only (a full path; user, 2026-12-21, at Slice 13); client `audit` with every flow off; scope `audit-audience`; created by the deployment repo's Keycloak setup |
| Q19 | Token source in Tapas | (a): the agent-token broker, with the local view and a notice when it cannot give a token. Tied to the person's agent access in the first version, accepted by the user. The read exposure this leaves is accepted too (F1) |
| Q20 | API contract | (b): a new `GET /api/audit/events`; the old route is unchanged until a later slice removes it |
| Q21 | Who may open the page | (b): Tapas admins, and anyone the audit route admits |
| Q22 | Paging and order | Opaque cursor of timestamp and IDs seen at it, newest first, deduplicated by event ID |
| Q23 | What an auditor's list is made of | (a): Loki only, with a lag notice; the local table when the route is down |
| Q24 | Name lookup | People by subject, for every application's events; object names for Tapas's own objects only; otherwise the ID |
| Q25 | Config section | `audit.export.enabled`, `audit.read.url`, `audit.read.service`; the endpoint from `OTEL_EXPORTER_OTLP_LOGS_*`; export only with the flag |
| Q26 | Health signals | The four metrics as proposed, plus the set-aside count from Q49; panel and alert in lgtm-pack |
| Q27 | Rollout flags | `audit.export.enabled`, `audit.page.enabled` and lgtm-pack `audit.enabled`, all off by default; the architect says which slice removes each |
| Q28 | Component placement in tapas | As proposed: `internal/audit`, `internal/audit/lokiread`, wiring, `internal/gateway/audit` |
| Q29 | Collector acknowledges before Loki has the event | Resolved by Q9 |
| Q30 | Anyone's code in Tapas could forge an event on stdout | Resolved by Q11 and Q12 |
| Q31 | Grafana Admins can read the audit tenant | Resolved by Q46 |
| Q32 | "The person's own token" needs the broker | Resolved by Q19 |
| Q33 | Subject ID only, against today's rows | Resolved by Q5 |
| Q34 | Kind and ID, against today's rows | Resolved by Q4 |
| Q35 | No change to Tapas, against name lookup | Resolved by Q24: other applications' objects show an ID |
| Q36 | Paging a year against Loki's limits | Resolved by Q15 and Q22 |
| Q37 | Resent events against Loki's ordering window | Resolved by Q6: one ordered sender |
| Q38 | Dark by default against turning on tenants | Gone with Q46: the audit Loki is behind lgtm-pack `audit.enabled` |
| Q39 | The `file.upload` contract changes | Accepted; the contracts entry changes with it |
| Q40 | Promtail's end of life | Nothing new is built on Promtail (user). Verified: end of life on 2026-03-02, per Grafana's docs |
| Q41 | Assumption: NetworkPolicy is enforced for the audit Loki's namespace | Test in the first slice |
| Q42 | Assumption: Envoy Gateway v1.9.1 authorizes on an array-valued `groups` claim and replaces a client's tenant header | Test in the first slice; the header half only if the audit Loki runs with tenants on |
| Q43 | Assumption: token exchange gives an `audit` audience token that carries `groups` | Test in the first slice |
| Q44 | Assumption: Loki 3.6.5 honours the retention and the disabled deletion | Test in the first slice, as instance settings |
| Q45 | Assumption: the collector returns Loki's failure, and Loki drops a resent identical entry | Test in the first slice |
| Q46 | Simpler alternative: a second small Loki only for audit | Yes (user). Changes decisions 2 and 8 |
| Q47 | Which collector process hosts the audit pipeline: NIC's, which mounts no pod logs and exposes only ports 4317 and 4318, or one of lgtm-pack's own | lgtm-pack's own collector, used only for audit (user). It is the only sender the audit Loki accepts. No NIC change |
| Q48 | How the pipeline recognises an audit line on stdout among a namespace's other JSON log lines | A reserved field that also carries the format's version, for example `audit_version: 1` (user). It stays in the format so that the collector can route stdout lines by it after nebari-infrastructure-core#807 (Q51). Keycloak's lines are matched as its own event log lines |
| Q49 | What the exporter does with an event the pipeline refuses for good | Set it aside: it stays in the queue table marked as failed, the events behind it are sent, and a metric an operator can alert on is raised (user) |
| Q50 | How an auditor who is not a Tapas admin finds the Audit page | When a person opens Settings, Tapas asks the audit route once whether it admits them, and shows the Audit entry only if it does. Tapas admins always see it (user) |
| Q51 | Builder check: stdout events would also reach the shared Loki through Promtail, where any Grafana user can read them | Applications send over OTLP only for now. Stdout is added once NIC's collector has replaced Promtail and can route by the reserved field (user). Changes decision 1, Q11 and Q48 |
| Q52 | Builder check: may Keycloak events be turned on for a deployment before Grafana sign-in is restricted | No. They wait for nebari-dev/lgtm-pack#41 and nebari-infrastructure-core#819; the Tapas parts do not wait (user) |
| Q53 | Builder check: are audited changes made with the `javo` command line exported | Yes. The command queues the event in the same transaction as its change, and the running gateway sends it. The command must know that export is on (user) |
| Q54 | Builder check: what can an operator do with a set-aside event, and how does the alert clear | A `javo` command lists set-aside events and retries or discards them, and is itself audited. A discard clears the alert and leaves the event in `audit_events` (user). A retry must work against Loki's ordering window; check it in the first slice |
| Q55 | Builder check: the audit Loki needs its own bucket and an identity that may use it | Added in the deployment repo, following its existing pattern, applied by an operator before that slice (minor, settled without the user) |
| Q56 | How a `javo` command, which opens the database with no platform config, learns that export is on: the gateway keeps the switch in the database, or every writing command takes `--config` | Replaced by F7: rows carry their own export state, so a `javo` command needs no switch |
| Q57 | Review decisions F1 to F12 | All decided as in `## Review Decisions`. Apply every `fix` there (user) |
| Q58 | `Promote? = pending` rows, and the Deviations rows | Every pending pattern and contract is `yes`. The Deviations rows are approved. A row that a fix makes untrue is dropped or reworded (user) |
| Q59 | Flag removal | `audit.export.enabled` and lgtm-pack `audit.enabled` stay as permanent install options. `audit.page.enabled` is removed by the last slice (user) |
| Q60 | The access check is kept for 5 minutes per person per replica | Approved (user). A failed check is not kept (F9) |
| Q61 | Is the Audit tab in Admin (was: entry in Settings) shown to a person who is not a Tapas admin when the access check cannot be made | No, hidden. `/admin/audit` opened directly says what is wrong (user) |
| Q62 | Are events written while export was off sent once it is turned on | Yes: they wait on their rows and are sent, oldest first. Only rows from before the migration are never sent (Q7). The switch is still an audited event (F11). Replaces the Rollout text that said they are never exported (user) |
| Q63 | Does an event Tapas itself finds invalid count toward the refusals in a row that stop export | No. It is set aside, the alert fires and export goes on. Only refusals by the pipeline count (user) |
| Q64 | Second review, decisions F1 to F9 | All decided as in `### Second review`. Apply every `fix` there (user) |
| Q65 | Second review F6: does an exported connector call name the tool | Yes: a typed `operation` field holding the tool's name, held to a pattern (changed by Q71). Never arguments or results (user) |
| Q66 | Second review F7: is there a command that sends accepted events again | Not now. The audit Loki must have a persistent volume. Tapas still holds its own rows (user) |
| Q67 | Number of pipeline refusals in a row that stop export | 3 (user). The second review's F2 changes how export recovers from the stop |
| Q68 | Subcommands of `javo audit set-aside` | `list`, `retry` and `discard` (user). Discarding waiting rows from before a date is added by the second review's F2 |
| Q69 | How Keycloak is turned on as a source | By listing it as a source, with no flag of its own (user) |
| Q70 | Deviations row: audit export is configured by `audit.export.url` and not by `OTEL_*` | Approved (user) |
| Q71 | Check of the second review's fixes: the pattern of `action` does not admit many real tool names (MCP allows capitals and hyphens, as in `notion-search`), so `operation` would often be empty and 2F6 would not be met | `operation` has its own pattern, the MCP one: 1 to 128 characters of `[A-Za-z0-9_.-]`. Changes the pattern in Q65 (approved by the user at spec review, 2026-12-17) |
| Q72 | Same check: an agent chooses the name it calls, so a call to a tool the connector does not offer can carry any text in `operation`, personal information included | The tool's name is exported only when the connector offers that tool. Otherwise `operation` is empty, and the event still says the call was refused or failed. Journey 12's marker test covers it (approved by the user at spec review, 2026-12-17) |
| Q73 | Same check: probing with the newest waiting row first can itself make the audit Loki refuse older rows that waited out a long stop | Each tick while stopped probes the oldest waiting row first. If it is accepted, export goes on in order and nothing is lost. Only if it is refused is the newest waiting row tried (approved by the user at spec review, 2026-12-17) |
| Q74 | Same check: the test seam for format rules says an `account` event has no `object.id`, which 2F5 changed | Corrected to match 2F5: the `people.id` where one exists, never the username |
| Q75 | First slice, C10: Envoy Gateway answers 403, not 401, to a valid token for another audience. Tapas reads a 403 as "not an auditor", so when Tapas and lgtm-pack name different audiences, auditors are told they are not auditors | The route's answers are corrected. The setup documentation says to compare the two audience values first when an auditor is told they are not one (user) |
| Q76 | First slice, C4: an event that arrives more than 48h late can't be read until Loki flushes its chunk, 30 minutes by default. It is not lost | Accepted and documented (user) |
| Q77 | First slice, C1: with Loki's default hourly query splitting, a one year query on an almost empty store took 18.6 to 30.0 s and one lost its connection; split by day it took 1.0 to 2.2 s | `split_queries_by_interval: 24h` is a required setting of the audit Loki (user) |
| Q78 | First slice, C13: with Amazon VPC CNI in its standard mode a pod that has just started accepts every connection for a moment, until its policies apply | The audit Loki and the audit collector each wait a few seconds in an init container before they listen. Slices 11 and 12 test it across a restart and settle the length (user) |

## Review Decisions

Review: `2026-12-16-nebari-audit-logging-design.review-1.md`. Decided by the user on 2026-12-16.

| Finding | Severity | Block | Decision | Reason |
|---|---|---|---|---|
| F1: a compromised Tapas can read the audit store | critical | yes | accept risk | Goal 2 is about tampering; the read risk is stated as a limit. Signing in again would only reduce it |
| F2: a passing Loki error can be taken as a final refusal | major | yes | fix | Only HTTP 400 is a final refusal; stop setting aside after a few in a row; test Loki answering 500 |
| F3: an invalid event is acknowledged and lost | major | yes | fix | Tapas checks events before sending; the collector records what it rejects; one shared set of events tests both |
| F4: local accounts export the username | major | yes | fix | Use the `people.id` for local accounts and no object ID for `account` events |
| F5: the sender's namespace can be forged | major | yes | fix | One receiver port per source, admitted by NetworkPolicy, with `app` a constant |
| F6: the second Loki collides with the shared one | major | no | fix | `nameOverride`, no canary or chart test, and a rendering check for clashes |
| F7: a mark on `audit_events` replaces the outbox | major | no | fix | Simpler, covers command-line changes with no switch. Replaces Q6 and Q56 |
| F8: Keycloak events have no delivery guarantee | major | no | fix | Retry with no time limit and a stored read position, in the Keycloak slice |
| F9: an auditor loses the page with no explanation | minor | no | fix | Distinct answers for signing in again and for an unavailable route |
| F10: no field for which system component acted | minor | no | fix | The format names the component |
| F11: turning export off leaves a gap nobody sees | minor | no | fix | The switch is an audited event |
| F12: the standard logs endpoint is taken over for audit | minor | no | fix | `audit.export.url` in config; the standard variable stays for ordinary logs |

### Second review

Review: `2026-12-16-nebari-audit-logging-design.review.md`. Decided by the user on 2026-12-17.

| Finding | Severity | Block | Decision | Reason |
|---|---|---|---|---|
| F1: an event can be shadowed by sending it again with the same ID and time | critical | yes | fix | The Loki body depends on all the fields. Only exact repeats are dropped; two versions are both shown, marked as conflicting |
| F2: the stop after 3 refusals can block export for good | major | no | fix | Audited discard of waiting rows before a date, the newest waiting row as a probe when export stops, and an explicit out-of-order window in the audit Loki |
| F3: the Keycloak pipeline drops events on a 500 or a 400 | major | no | fix | State which answers are retried without limit (none, 429, 502, 503, 504); anything else is dropped, counted and alerted on. Correct the test seam. Keycloak slice |
| F4: a sparse filter over a year can time out and look like an outage | major | no | fix | Bounded time windows, short pages with a `next` cursor, an explicit route timeout with its own answer, and a realistic year of events in the first slice |
| F5: events about local accounts do not say which account | minor | no | fix | `people.id` where one exists |
| F6: a connector call does not name the tool | minor | no | fix | A typed `operation` field (Q65) |
| F7: events lost by the audit Loki cannot be sent again | minor | no | fix | In part: a persistent volume is required; no resend command until one is needed (Q66) |
| F8: the export lease can run out in the middle of a batch | minor | no | fix | State its length and renew it; `Sent` and `SetAside` change only waiting rows, and count only a row they changed |
| F9: the OpenTelemetry log exporter does not fit the sender | minor | no | fix | The sender builds and posts the OTLP request itself; the wire test sets the `OTEL_*` header and certificate variables and expects no effect |
