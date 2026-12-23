# Nebari audit logging Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Auditors read who did what across Nebari's applications on one page in Tapas, from a store no application can change, and an install without that store gets the same page over Tapas's own events.

**Architecture:** Tapas translates its `audit_events` rows into a shared allowlisted format and one gateway replica at a time posts them over OTLP to lgtm-pack's own audit collector, which writes them to a second Loki that holds nothing else. Tapas reads them back through one Envoy gateway route that checks the person's Keycloak group, using that person's own token. Export state lives on `audit_events`, so an outage only delays events.

**Tech Stack:** Tapas: Go (module `github.com/nebari-dev/javo`), goose and sqlc on SQLite and Postgres, huma, OpenTelemetry Go v1.47.0, `go.opentelemetry.io/proto/otlp` v1.11.1, React with TanStack Query and vitest, Astro docs. lgtm-pack: Helm, Loki chart 6.53.0 (Loki 3.6.5), OpenTelemetry Collector, Envoy Gateway v1.9.1.

**Spec:** `docs/superpowers/specs/2026-12-16-nebari-audit-logging-design.md`. Executors read it beside this plan. Where a task says "the spec's types", "signatures" or "test row X", the blocks "Data models and types" and "Method signatures" and the table "Test approach and seams" are the exact source. A contract's behaviour is the bold paragraph with its name under "Component contracts". `Qn`, `Fn` and `2Fn` are rows of the spec's question and review tables.

**Delivery:** epic nebari-dev/tapas#351. Before Slice 1, draft one sub-issue per slice in the repo it changes, show the text to the user once, create them after approval, add them to org project 24 and assign the user. #350 is covered by Slices 4 and 5. Each slice's PR closes its issue.

## Journeys

Copied verbatim from the spec.

| # | Item | Proof | Check method | Evidence |
|---|------|-------|--------------|----------|
| 1 | An auditor sees Tapas and Keycloak events in one list, newest first | A member of the auditor group creates an app in Tapas after signing in through Keycloak; the Audit page lists both events, the app event above the sign-in | narrated: screenshot of the page on the Nebari deployment, with the two event IDs | |
| 2 | The auditor can filter by app, action, person, object, result and date, and page back to the oldest event kept | Each filter returns only matching events, and paging from the newest reaches the oldest stored event with none skipped or repeated | automated: API test over a seeded store with more events than one page, one case per filter, plus a UI test of the filters; narrated: in the first slice, a filter that matches two events ten months back, timed through the route over a realistic year of events | |
| 3 | Expanding an event shows who, how, what it was done to and the result | The expanded row shows the person's current name, session, token or system, the object, and allowed or refused | automated: UI test for a session, a token and a system event | |
| 4 | A Tapas admin outside the auditor group sees Tapas's own events and no other app's | The page shows only Tapas events, and the audit route answers 403 to that person's token | narrated: screenshot, and a curl transcript against the route on the Nebari deployment | passed, 2026-12-23, in the browser: a Tapas admin outside the group sees only Tapas's events, with the notice and no App column. No curl transcript, since only Tapas can get a token for the audit route, and no screenshot kept |
| 5 | An ordinary signed-in user cannot read audit events through Tapas, the audit route or Grafana | The Tapas API answers 403, the audit route answers 403, and Grafana, also as a Grafana Admin, cannot reach the audit Loki | narrated: three transcripts with an ordinary user's credentials on the Nebari deployment | passed, 2026-12-23: `/api/audit/events` 403 and `/api/audit/access` `not_admitted` for an ordinary user; from Grafana's pod every request to the audit Loki times out, while the ordinary Loki answers. The route's 403 was seen through Tapas only |
| 6 | Someone in control of an app's pod cannot change or delete audit events already sent, or reach the audit Loki directly | From a shell in the Tapas pod, requests to the audit Loki's query, push and delete APIs fail to connect; a delete request sent from a permitted pod is refused; an event sent again with the same ID and time but a different actor is shown beside the original, both marked as conflicting, and an exact resend is shown once | narrated: transcripts of each request, and the event still readable afterwards; automated: the conflicting and the exact resend cases in the audit route client's tests | passed, 2026-12-23: from a pod in Tapas's namespace (Tapas's image has no shell) query, push and delete time out; a delete sent inside the audit Loki's own pod is refused with 403. Afterwards 91 events from before the delete were read back, each once. Conflicting and exact resends: automated tests |
| 7 | With Loki down for an hour, people keep working and every Tapas and Keycloak event appears afterwards, once each | Actions in Tapas succeed during the outage; afterwards the IDs in the audit Loki for that hour equal the IDs in `audit_events`, with no duplicates shown | automated: integration test with a Loki stand-in that refuses the connection, answers 500, then accepts; narrated once on the Nebari deployment, for Keycloak events once that source is on | Tapas half passed, 2026-12-23: the audit Loki was off for about 26 minutes; its 34 events are stored once each, none waiting or set aside. The IDs were compared one by one: the 34 in the audit Loki are the 34 in `audit_events`, read through Tapas's API by a person who is admin and auditor. Keycloak half: Slice 22 |
| 8 | Audit events outlive ordinary logs and are kept for 1 year | The audit Loki's effective retention is 1 year and the shared Loki's is its own shorter value; an audit event older than the ordinary retention is still returned | narrated: the effective limits of both Lokis, and the query result | half, 2026-12-23: the audit Loki keeps 1 year with deletion disabled, the ordinary Loki 1 week. Reading back an event older than a week is possible from 2026-12-31 |
| 9 | Another app becomes a source by following the written format, with no change to Tapas | An event in the format that a test pod in an allowlisted namespace sends over OTLP appears on the Audit page under its own app name, on an unchanged Tapas build; the same event sent or printed by a person's app in Tapas does not appear | narrated: the pod's manifest and a screenshot | passed, 2026-12-23: an event from a pod in a listed test namespace shows on the Audit page under its own app name, with no change to Tapas for it (an unrelated release, 0.5.56, rolled out during the test); the same event from the namespace of people's apps timed out and was not stored. A pod in the namespace of people's apps also printed an event to its output, in the written form and as OTLP JSON: both lines reached the ordinary Loki and neither reached the audit Loki. The pods' manifests were not kept |
| 10 | An operator sees in Grafana when audit events have stopped arriving | Blocking the export makes the lag or failure signal visible in Grafana within 10 minutes | narrated: screenshot before and after | passed, 2026-12-23, counted from the first undelivered event (Deviations): the alert fired 9.5 minutes after the first undelivered event and 11 minutes after the audit Loki went off, and cleared afterwards. Seen as emails, not as screenshots |
| 11 | A Tapas install without Loki has a working Audit page with its own events | A default install with no audit route configured lists, filters and pages its own events | automated: API and UI tests with no audit route configured | passed, 2026-12-23: a default local install lists, filters and pages its own events (Slice 23's evidence), beside the API and UI tests |
| 12 | No audit event carries personal information beyond the subject ID and the sign-in IP address, or any secret or conversation content | Exported events contain only allowlisted fields; a run that uses marker strings as username (a Keycloak account and a local one), email, file path, app name, secret name, chat message, chat title, attachment name, tool argument, tool result and the name of a tool that does not exist finds none of them in the audit Loki | automated: a test that fails on any field outside the allowlist, and the marker test over every audited action; narrated once on the Nebari deployment for Keycloak events | Tapas half passed, 2026-12-23: marker words in username, email, names, secret, files, app, chat message, title and attachment; none in the audit store. Tool arguments, results and unknown tool names: automated tests only. Keycloak half: Slice 22 |

## Global Constraints

- This plan works for any Nebari deployment. "The deployment repo" is the GitOps repo of the one being set up, and its own settings stay there. Evidence from a deployment is pasted here without hostnames or anything that identifies a person.
- Reading a deployment is free. Every change to its repo, its cluster or its infrastructure needs the user's go-ahead first, each time.
- Defaults leave an install as it is today: `audit.export.enabled`, `audit.page.enabled` (Tapas) and `audit.enabled` (lgtm-pack) are false.
- An outage of Loki, a collector or the gateway route never blocks or fails a person's action. A write only inserts its audit row.
- The exported format is an allowlist with no free text. `action`, `outcome`, `actor.component` and `object.kind` match `[a-z0-9_.]{1,64}`; `operation` matches `[A-Za-z0-9_.-]{1,128}`; `actor.subject`, `via.token_id`, `object.id` and `object.owner_subject` match `[A-Za-z0-9._:/-]{1,128}`. A value that fails is exported empty, never truncated.
- No bearer, event field value, subject, username, path or response body is ever logged, put in an error, or pasted as evidence. One exception (user, 2026-12-21): the audit collector logs the audit Loki's refusal as Loki words it, which can name the refused event's time and its `app`; the collector cannot silence one component's errors, and those lines are how an operator learns that sends fail.
- Only HTTP 400 is a final refusal. Batch 200, tick 5s, sender timeout 15s, lease 60s renewed before every send, stop after 3 refusals in a row.
- Audit export reads no `OTEL_*` variable. The health metrics follow `OTEL_*` as everything else does, and do nothing with no meter provider.
- Migrations are additive until Slice 21. Take the next free number on the day; `00039` is the last one on `main` as this is written.
- Words a person reads come from `internal/reasons`. Go tests are table driven. Errors wrap with `%w`. `internal/audit` imports only the standard library.
- A slice that changes an HTTP operation runs `make openapi` and `cd ui && pnpm gen:api` and commits both results. A slice that changes SQL runs `make generate-sql`.
- Every Tapas slice ends with `make test`, `make test-local` and `go vet ./...` passing; a UI slice also with `cd ui && pnpm typecheck && pnpm test`. Every lgtm-pack slice ends with `bash chart/tests/assert-rendering.sh` passing.
- lgtm-pack slices build on 0.3.1 or later. Since 0.3.1 no role the chart renders may read Secrets or reach them (`nodes/proxy`, `pods/exec`, tokens, write verbs, wildcards), Grafana's sidecars watch ConfigMaps only, Loki's rules sidecar is off, and `rbac.defaultsLoaded` refuses `helm upgrade --reuse-values` from 0.3.0 or earlier. Since 0.3.0 Grafana's admin password is generated: a test reads it from its Secret, never `admin/admin`.
- The one new Go dependency is `go.opentelemetry.io/proto/otlp`, which moves from indirect to direct. No new npm dependency.
- Tasks have no commit step: implementers do not commit. The controller commits at the Checkpoint, after the fresh-eyes review and the user's answer. No AI attribution, no em dashes.

## Review Focus

1. **Two events in the same millisecond, across a page boundary.** Listed once each, none skipped, in both the local table and the route's client. (Tasks 5 and 24.)
2. **The clock moves back, or a row is written late.** A row whose `at` is older than rows already sent still waits and is sent; `Pending` selects by state, not by a position. (Task 10.)
3. **A filter value with LogQL characters** (`"`, `` ` ``, `{`, `|`, a newline). 422, and no request reaches the route. (Tasks 6 and 24.)
4. **A person whose Keycloak account was deleted and made again under the same username.** Old events keep the old subject and are not shown under the new person's name. (Task 25.)
5. **`discard --waiting-before` with a time in the future or without a zone.** A future time is refused, since it would also discard events that have just happened; a time without a zone is a usage error. (Task 16.)

---

## Slice Map
| # | Slice | Repos | PRs | Depends on | Journeys |
|---|---|---|---|---|---|
| 1 | Assumption tests (hard gate) | tapas | tapas#1 | - | none (rationale: checks only; a failed check changes the spec before anything is built) |
| 2 | Tapas: approved patterns and contracts as they are today | tapas | tapas#2 | Slice 1 | none (rationale: documents what exists) |
| 3 | Tapas: new audit rows carry no file path | tapas | tapas#3 | Slice 2 | 12 |
| 4 | Tapas: filters and paging over its own events | tapas | tapas#4 | Slice 2 | 2, 11 |
| 5 | Tapas UI: the Audit page | tapas | tapas#5 | Slice 4 | 2, 3, 11 |
| 6 | Tapas: the audit event format | tapas | tapas#6 | Slice 4 | 9, 12 |
| 7 | Tapas: export state on the audit table | tapas | tapas#7 | Slice 4, Slice 6 | 7 |
| 8 | Tapas: exporter, sender and health metrics | tapas | tapas#8 | Slice 7 | 7, 10 |
| 9 | Tapas: turn export on by config | tapas | tapas#9 | Slice 8 | 7, 10 |
| 10 | Tapas: `javo audit set-aside` | tapas | tapas#10 | Slice 9 | 7, 10 |
| 11 | lgtm-pack: a Loki for audit events only | lgtm-pack | lgtm-pack#11 | Slice 1 | 5, 6, 8 |
| 12 | lgtm-pack: the audit collector | lgtm-pack | lgtm-pack#12 | Slice 6, Slice 11 | 6, 7, 9 |
| 13 | lgtm-pack: the audit route | lgtm-pack | lgtm-pack#13 | Slice 11 | 4, 5 |
| 14 | lgtm-pack: audit panel and alert | lgtm-pack | lgtm-pack#14 | Slice 8, Slice 12 | 10 |
| 15 | lgtm-pack: Keycloak as a source | lgtm-pack | lgtm-pack#15 | Slice 12 | 1, 7, 12 |
| 16 | Tapas: a client for the audit route | tapas | tapas#16 | Slice 4, Slice 6, Slice 9 | 2, 6 |
| 17 | Tapas: the API reads the audit store | tapas | tapas#17 | Slice 9, Slice 16 | 2, 4 |
| 18 | Tapas UI: the page for auditors | tapas | tapas#18 | Slice 5, Slice 17 | 2, 3, 4, 6 |
| 19 | Deployment: storage, Keycloak group and the audit audience | deployment repo | deployment#19 | Slice 11, Slice 13 | none (rationale: prerequisites; nothing reads them yet) |
| 20 | Deployment: dark deploy, turn on, walk the journeys | deployment repo | deployment#20 | Slice 3, Slice 10, Slice 14, Slice 18, Slice 19 | 2, 3, 4, 5, 6, 7, 8, 9, 10, 12 |
| 21 | Tapas: blank the file paths in old audit rows | tapas | tapas#21 | Slice 20 | 12 |
| 22 | Deployment: Keycloak events on | deployment repo | deployment#22 | Slice 15, Slice 20 | 1, 7, 12 |
| 23 | Tapas: the Audit page on by default | tapas | tapas#23 | Slice 20 | 11 |
| 24 | Tapas: remove the page flag and the old audit route | tapas | tapas#24 | Slice 23 | 11 |
| 25 | lgtm-pack: chart dependencies current | lgtm-pack | lgtm-pack#25 | Slice 1 | none (rationale: maintenance; the audit Loki is built on the Loki chart it brings) |

Parallel streams once Slice 1 has passed, each in its own worktree:

- Tapas page: 2, 3, 4, 5
- Tapas export: 6, 7, 8, 9, 10 (after 4)
- lgtm-pack: 25, then 11, 12, 13, 14, 15 (12 takes the test events from 6; 11 and 12 rebase onto 25 once it merges)
- Tapas reading the store: 16, 17, 18 (after 5 and 9)
- Deployment: 19 to 22, then 23 and 24

Slices merge as they are reviewed: every one is dark at its defaults. Slice 22 waits for nebari-dev/lgtm-pack#41 and nebari-dev/nebari-infrastructure-core#819. Slices 23 and 24 do not wait for it.

---

## Slice 1: Assumption tests (hard gate)
**Goal:** Every assumption the design rests on has an observed answer, and the starting values are settled, before any product code is written.
**Repos / branches:** tapas: `spec/nebari-audit-logging` (base: main)
**PRs:** tapas#1 "Audit logging: spec, plan and assumption checks"
**Depends on:** -
**Contracts touched:** none
**Docs updated:** none
**Advances journeys:** none (rationale: checks only; a failed check changes the spec before anything is built)
**Flag:** n/a (rationale: no product code)
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| evidence | read `**Evidence:**` under this slice | every check C1 to C13 has its command, trimmed output, and pass or fail |
| gate | the user reads the results | the user says go; any failure is settled in the spec first |

Checks run from throwaway files in a scratch folder. Nothing from them is committed but the evidence. Images: `grafana/loki:3.6.5` and one pinned tag of `otel/opentelemetry-collector-k8s`, recorded in C5 and used by every later slice.

### Task 1: Loki and collector, on this machine
**Rating:** complex

**Files:**
- Modify: this plan (evidence), the spec's Design Risks and starting values if an answer differs

**Interfaces:**
- Produces: the collector image tag; the exact Loki settings for Slice 11; the collector building blocks for Slice 12; the settled window, budget and out-of-order values for Slices 11, 13 and 16

- [x] **C1 (Q44), Loki as configured:** run Loki 3.6.5 in Docker with retention 8760h, deletion off, old-sample age and query length over 366 days. Push an event stamped 11 months back, call `POST /loki/api/v1/delete`, query a 366 day range, read `/config`. Expected: stored, delete refused, query accepted, values as set.
- [x] **C2 (2F1), what Loki calls a duplicate:** push the same time and body twice; the same time with another body; the same time and body with other structured metadata. Expected: 1 entry, then 2, then record what comes back. A changed event must never replace the first.
- [x] **C3 (Q14), labels:** push one OTLP record with only `app` indexed. Expected: `app` is the only stream label and every `audit_*` field comes back with the entry from `query_range`.
- [x] **C4 (2F2, Q54, Q62), late entries:** with the out-of-order window at 24h, push a newest entry, then entries 1h, 12h and 2 days older; then to an empty stream, entries from 11 months back to now, oldest first. Expected: 1h and 12h stored, 2 days answered 400, the whole backlog stored. Record memory.
- [x] **C5 (Q45, Q49, F2), status codes:** a collector with no batching and no sending queue, its exporter pointed in turn at a closed port, a stand-in answering 500, one answering 503, and Loki refusing an old entry. Expected at the sender: never 400 for the first three, 400 for the last.
- [x] **C6 (2F1), the body:** a transform that writes `id`, a space and the SHA-256 of the fields in format order. Expected: the same for the same event whatever body was sent, and different when any one field changes or moves to a neighbouring field.
- [x] **C7 (F3), rejects:** one event that breaks a rule and one that does not, in one request. Find the configuration that answers 2xx, stores only the good one, counts the bad one by `app` and rule, and logs one line with both and no value. Try one filter processor per rule named for it (its own metric carries the name) and a routing connector to a debug exporter named for it at basic verbosity. Record the one that works.
- [x] **C8 (2F9), the hand-built request:** post one OTLP/HTTP request built with `go.opentelemetry.io/proto/otlp` v1.11.1 types to that image, and read the entry back from Loki.
- [x] **C9 (2F4), a year of events:** ask the user for the deployment's daily count of `audit_events` rows (one read-only count), generate 12 times that per month plus sign-ins, load it, and time a filter with two matches ten months back: per 30 day window, and end to end. Expected: each window under 10s. If not, shorten the window and record the new value.

### Task 2: Gateway, network policy and token exchange
**Rating:** complex

**Files:**
- Modify: this plan (evidence)

**Interfaces:**
- Produces: the working `SecurityPolicy` and `HTTPRoute` shapes for Slice 13; the Keycloak client and scope settings for Slice 19

- [x] **C10 (Q42, 2F4), the route, in kind with Envoy Gateway v1.9.1:** an HTTPRoute and SecurityPolicy in front of an echo backend, with a local Keycloak. Call with a token in the group (as `auditors` and as `/auditors`), one outside it, none, a wrong audience, another path, another method, and a backend that sleeps past the timeout. Expected: 200, 200, 403, 401, 401, 404, 404, 504.
- [x] **C11 (Q43), token exchange:** in a scratch copy of `deploy/dev/keycloak/realm-javo.json`, add client `audit` (every flow off) and the optional scope `audit-audience` (audience mapper and groups mapper). Exchange once as Tapas's broker does. Expected: the token's `aud` holds `audit` and it carries `groups`. Paste decoded claim names only, never a token.
- [x] **C12 (F7), the migration's cost:** generate databases with the deployment's number of `audit_events` rows, on SQLite and on Postgres. Run Slice 7's migration text, then `EXPLAIN` the waiting and set-aside queries and time marking 200 rows sent. Expected: both partial indexes used. Record the migration's time. (Generated rows replace the spec's copy of a real database, which would put people's data on this machine.)
- [x] **C13 (Q41, F5), network policy, on the deployment. Ask first:** show the user the two scratch namespaces, the two-port pod and the policies, and wait for approval. Then `curl -m 5` all four pairs of namespace and port, and from Tapas's gateway pod to a pod behind a deny-all policy. Expected: only the two admitted pairs connect. Delete everything and show that it is gone.

**Evidence:** run on 2026-12-17 with generated data only. C13 ran on the deployment, everything else on one machine. Images: `grafana/loki:3.6.5`, `otel/opentelemetry-collector-k8s:0.167.0`, `envoyproxy/gateway-helm` v1.9.1, Keycloak 26.8.1-0 (the dev digest), `postgres:17-alpine`.

| Check | Observed | Result |
|---|---|---|
| C1 | 11 months old: 204, and found by a 366 day query. 13 months old: 400. `POST /loki/api/v1/delete`: 403 "deletion is not available for this tenant". `/config` shows the values as set | pass, with the settings below |
| C2 | Exact repeat: 1 entry. Other body: 2. Same body with other metadata: the second is dropped and the first kept. Exact repeat after a flush: 2 entries | pass; the reader must drop exact repeats, as Q22 says |
| C2 on 3.7.11 (Slice 11 rebase, 2026-12-21) | Exact repeat: 1 entry. Other body: 2. Same time and body with other metadata: 2 entries | pass, expectation updated: the collector's body is the ID and a hash of every field, so differing metadata always means a differing body (user, 2026-12-21) |
| C3 | `series` answers `{"app":"tapas"}` only. Every `audit_*` field comes back with the entry. A sender's own `app` is overwritten | pass, with the settings below |
| C4 | 1h, 12h and 23h late: stored. 25h and 48h late: 400 "entry too far behind". Backlog of 1,336 events over 11 months, oldest first: all stored, all readable within 26 s. Loki used 79 MiB | pass; see difference 2 |
| C5 | Closed port 503, 500 gives 500, 502, 503 and 504 give 503, 429 gives 429, 401 gives 401, 404 gives 404, 413 gives 500, 400 gives 400. A real Loki refusing an old entry: 400. In a batch with one refused entry the answer is 400 and the good ones are stored | pass |
| C6 | 14 one-field changes and the original gave 15 different bodies, the same value in a neighbouring field included. A resend with another body text stayed 1 entry | pass |
| C7 | One good and 18 bad events in one request: 200, the good one stored, each of the 18 rules counted once. The log line names source and rule; a marker put in a bad value is not in the log. Lists, maps, bytes, doubles and booleans in a field are rejected without an error; an empty value in an optional field passes | pass, with a routing connector |
| C8 | A request built with `go.opentelemetry.io/proto/otlp` v1.11.1: 200, 0 rejected, read back from Loki | pass |
| C9 | Two matches ten months back, Loki limited to 2 CPU and 2 GiB, slowest 30 day window and whole year: 365,000 events 0.99 s and 8.6 s; 1,825,000 events 1.52 s and 12.9 s | pass: the deployment records about 203 events a day (its newest 1,000 span 4.92 days, read by the user), sign-ins not counted. The two loads are 1,000 and 5,000 a day, so the 30 day window and the 10 s budget stay |
| C10 | `/auditors` 200, `auditors` 200, outside the group 403, no token 401, changed signature 401, wrong audience 403, other paths 404, other methods 404, a 20 s answer 200, a 40 s answer 504 after 30.0 s | one difference, see 1 |
| C11 | Offline token, refresh, exchange: `aud` is `audit` and `groups` is there, also when only the scope has the groups mapper. Lifetime 300 s. Without the scope Keycloak answers 400 "Requested audience not available" | pass; a password grant in the scratch realm stood in for the browser sign-in |
| C12 | 1,000,000 rows, far more than the deployment has at about 203 a day: migration 1.6 s on SQLite, 11 s on Postgres. Both engines use both partial indexes. Marking 200 rows sent: 0.4 ms and 16 ms | pass |
| C13 | On the deployment, with the user's approval. Before the policies all pairs connect. After: namespace a reaches port 4318 and not 4319, namespace b 4319 and not 4318, by Service and by pod IP. Tapas's gateway pod, on another node, reaches an open pod and not one behind deny-all. Across 3 restarts of the two-port pod the forbidden port answered 5 of the requests sent several times a second. Both namespaces were deleted and Tapas did not restart | pass; see difference 4 |

Differences from what the spec expected:

1. A token for another audience is answered 403 ("Audiences in Jwt are not allowed"), not 401. Tapas reads 403 as "not an auditor", so when Tapas and lgtm-pack name different audiences, auditors are told they are not auditors.
2. An event that arrives more than 48h late can't be read until Loki flushes its chunk, 30 minutes by default (47h late: readable at once; 49h late: only after a flush). With `chunk_idle_period: 1m` it took 70 s. No event was lost. Loki only asks its in-memory part about the last `max_chunk_age` (derived `query_store_max_look_back_period: 48h41m`).
3. With Loki's default `split_queries_by_interval: 1h`, a one year query on an almost empty store took 18.6 to 30.0 s, and once the connection was dropped. With 24h it took 1.0 to 2.2 s, also when it was the only setting changed.
4. A pod that has just started accepts every connection for a moment, until the network plugin applies its policies (Amazon VPC CNI in its standard mode, as its documentation says). An audit Loki or collector that restarts is open for that moment.

Differences 1 to 3 are settled in the spec as Q75 to Q77. Difference 4 is settled as Q78: the audit Loki and collector wait before they listen. The wait is not tested yet; Slices 11 and 12 do that.

Settings for Slice 11 beyond the spec's: `ingester.max_chunk_age: 48h` (the late window is half of it), `querier.query_ingesters_within: 0`, and under `limits_config`: `split_queries_by_interval: 24h`, `discover_service_name: []` and `discover_log_levels: false` (without them Loki adds a `service_name` label and a `detected_level` field), `reject_old_samples_max_age: 8784h`, `max_query_length: 8800h`, `otlp_config.resource_attributes` with `ignore_defaults: true` and `app` as the only `index_label`. The load test also raised the ingestion limits, which normal use does not need.

Building blocks for Slice 12: per source, an `otlp` receiver, a `transform` that keeps only the `audit.*` fields and sets `app`, and a `routing` connector with one `log` condition per rule, each to a `debug/<app>.<rule>` exporter at `basic` verbosity. The count is `otelcol_exporter_sent_log_records` of that exporter. The default route goes through a `transform` that writes the body to `otlp_http` with `sending_queue` and `retry_on_failure` off. The first `transform` must also clear `trace_id`, `span_id`, `flags`, `observed_time_unix_nano`, severity and scope, because Loki stores those as fields.

Shapes for Slice 13: HTTPRoute match `{path: {type: Exact}, method: GET}` with `timeouts.request`; SecurityPolicy with `jwt.providers[].{issuer, audiences, remoteJWKS.uri}` and `authorization.defaultAction: Deny` plus one `Allow` rule on claim `groups`, `valueType: StringArray`. `//loki/api/v1/query_range` and a percent-encoded spelling of the same path are also forwarded; `../` to another path is 404. The route forwards the person's token to Loki.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 2: Tapas: approved patterns and contracts as they are today
**Goal:** The patterns and contracts approved in the spec are written down before anything changes them.
**Repos / branches:** tapas: `audit/02-registries` (base: main)
**PRs:** tapas#2 "Docs: audit contracts and patterns as they are today"
**Depends on:** Slice 1
**Contracts touched:** none
**Docs updated:** `docs/architecture/contracts.md` (Table `audit_events`, `store.AuditEvent`, `Audit.Append`, `Audit.List`; Audit rows of kind `file` (`file.read`, `file.save`, `file.create`, `file.upload`) (implicit); Detail of a connector call's audit row (`callDetail`) gains `tool_offered` (implicit); `GET /api/admin/audit`; `GET /api/info` `Info` gains `audit`), `docs/architecture/patterns.md` (Another application's API is called with the signed-in person's own broker token, through a small client that follows no redirect and never logs the bearer; a request that is not a browser session is `authn.ErrNoSession`; A value built from a verified caller is kept only when it is at most 128 characters of `[A-Za-z0-9._:/-]`, else it is left empty; A `javo` command opens the database through `dbflag.Opener`, with no platform config unless it takes `--config`, and its audited writes carry the actor `system:cli`)
**Advances journeys:** none (rationale: documents what exists)
**Flag:** n/a (rationale: docs only)
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| claims | run each `Verified by` command of the five contracts | the consumers named in the new entries |
| docs | `git diff --stat` | only the two files under `docs/architecture/` |

### Task 3: Write the five contracts and three patterns
**Rating:** routine

**Files:**
- Modify: `docs/architecture/contracts.md`, `docs/architecture/patterns.md`

- [x] **Step 1:** Add one `### <name>` entry per contract in the file's own form (Owner, Consumers with the command, Promises, Errors, Since), describing today's behaviour: file rows still carry a path, `callDetail` has no `tool_offered`, `Info` has no `audit`.
- [x] **Step 2:** Add the three patterns, each with its source and `**Confirmed:** 2026-12-17` with the spec's path.
- [x] **Step 3:** Run each `Verified by` command and compare it with the entry.

**Evidence:** run on 2026-12-17 against main at `466336ac`.

| Step | Observed | Result |
|---|---|---|
| claims | `Audit()\.`: 6 `Append` callers and 1 `List` caller, and the broker's `appendRow` beside them as the entry says. File rows: 4 calls. `callDetail`: only `record.go`. `admin/audit`: the generated client and one docs page. `serverInfo`: the generated client and `queries.ts` | pass; the spec said 5 `Append` callers and is corrected |
| docs | `contracts.md` and `patterns.md` under `docs/architecture/`, nothing else | pass |

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 3: Tapas: new audit rows carry no file path
**Goal:** Reading, saving or uploading a file no longer writes its path to the audit table.
**Repos / branches:** tapas: `audit/03-no-paths` (base: audit/02-registries)
**PRs:** tapas#3 "Keep file paths out of audit rows"
**Depends on:** Slice 2
**Contracts touched:** Audit rows of kind `file` (`file.read`, `file.save`, `file.create`, `file.upload`) (implicit)
**Docs updated:** `docs/architecture/contracts.md`
**Advances journeys:** 12
**Flag:** n/a (rationale: a privacy fix to rows every install writes; it adds no entry point)
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| tests | `go test ./internal/gateway/storage/... ./internal/gateway/chat/...` | pass |
| no path | `grep -rn 'ObjectName: rel\|ObjectName: dir' internal/gateway` | no output |

### Task 4: File and chat upload rows
**Rating:** routine

**Files:**
- Modify: `internal/gateway/storage/files.go:473-485`, `internal/gateway/storage/archive.go:119`, `internal/gateway/chat/uploads.go:184`, `:258-271`
- Test: `internal/gateway/storage/save_test.go`, `internal/gateway/storage/archive_test.go`, the chat upload tests

**Interfaces:**
- Produces: rows of kind `file` with an empty `ObjectName`; for a chat upload, `ObjectID` is the conversation's ID

- [x] **Step 1:** `save_test.go:100` and `:254` assert the path in `ObjectName`. That is the behaviour the spec changes (Q7), so change those two expectations to `""` and name them in the PR. Change no other assertion.
- [x] **Step 2:** Add a table test over `file.read`, `file.save`, `file.create`, archive `file.upload` and chat `file.upload` with the marker `marker-4711` in the folder and file name. Assert `ObjectName == ""`, `bytes` is kept, and the marker is in no column of the row. For chat, assert `ObjectID` is the conversation's ID.
- [x] **Step 3:** Run `go test ./internal/gateway/storage/... ./internal/gateway/chat/...`. Expected: FAIL on `ObjectName`.
- [x] **Step 4:** Change the signatures to `func (s *API) audit(ctx context.Context, action, ns string, size int)` and `func (a *API) audit(ctx context.Context, conversation, ns string, size int64)`. Drop `path` from the storage failure log line too.
- [x] **Step 5:** Run the same tests. Expected: PASS. Update the two contract entries (file rows, and the `file.upload` sentence of the chat uploads entry, Q39).

**Evidence:** run on 2026-12-17.

| Step | Observed | Result |
|---|---|---|
| tests | `make test`, `make test-local` and `go vet ./...` exit 0. Before the change the new tests failed on `ObjectName` for all five kinds of row | pass |
| no path | the grep prints nothing | pass |

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 4: Tapas: filters and paging over its own events
**Goal:** With the page flag on, a Tapas admin can filter Tapas's own events and page back to the oldest one over the API.
**Repos / branches:** tapas: `audit/04-local-api` (base: audit/03-no-paths)
**PRs:** tapas#4 "Audit events API over the local table"
**Depends on:** Slice 2
**Contracts touched:** Table `audit_events`, `store.AuditEvent`, `Audit.Append`, `Audit.List`, `GET /api/audit/events`, `GET /api/info` `Info` gains `audit`, Config section `audit`, Chart values `config.audit.*`
**Docs updated:** `docs/architecture/contracts.md`
**Advances journeys:** 2, 11
**Flag:** introduces audit.page.enabled
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| store | `JAVO_TEST_DB=sqlite go test ./internal/store/... -run Audit` and `make test-postgres` | pass on both engines |
| api | `go test ./internal/gateway/audit/... ./internal/gateway/... -run Audit` | pass |
| flag-off | `go test ./internal/gateway/audit/... -run 'Audit.*/page_off'` | 404 `AuditPageOff`, `info.audit` false, `GET /api/admin/audit` answers as before |

### Task 5: `Audit.Page`
**Rating:** complex

**Files:**
- Create: `internal/store/migrations/<next>_audit_page.sql` (index `audit_events_at_id ON audit_events (at, id)`)
- Modify: `internal/store/audit.go`, `internal/store/queries/audit.sql`
- Test: `internal/store/audit_test.go`

**Interfaces:**
- Produces: `AuditFilter`, `AuditCursor` and `func (a *Audit) Page(ctx context.Context, f AuditFilter, after AuditCursor, limit int) ([]AuditEvent, error)`, as the spec's types and signatures give them. A zero cursor means from the newest.

- [ ] **Step 1:** Write `TestAuditPage`: seed 450 events, 5 of them in one millisecond placed across a page boundary. Page by 50 and assert that all 450 IDs come back once each, in `(at, id)` descending order. One case per filter field, one with every field set, and one that matches nothing. `From` is inclusive and `To` is exclusive.
- [ ] **Step 2:** Run `JAVO_TEST_DB=sqlite go test ./internal/store/ -run TestAuditPage`. Expected: FAIL, `Page` undefined.
- [ ] **Step 3:** Add the query with every filter optional (the pattern of an existing optional filter in `internal/store/queries`), run `make generate-sql`, implement `Page`.
- [ ] **Step 4:** Run on SQLite and with `make test-postgres`. Expected: PASS.

### Task 6: Config, `GET /api/audit/events` for `scope=tapas`, and `info.audit`
**Rating:** complex

**Files:**
- Create: `internal/gateway/audit/audit.go`, `internal/gateway/audit/audit_test.go`
- Modify: `internal/config/config.go` (`AuditCfg`, the `Page` part), `internal/gateway/server.go`, `internal/gateway/authn/tokens.go:53-61`, `:220`, `internal/reasons/messages.go`, `deploy/helm/javo/values.yaml`, `ui/openapi.json`, `ui/src/api/`

**Interfaces:**
- Consumes: `Audit.Page` (Task 5)
- Produces: `audit.API` with `Enabled`, `Roles`, `Rows`, `Names`, `Now` (the other fields come in Slices 9 and 17), JSON types `AuditEvent`, `AuditActor`, `AuditVia`, `AuditObject`; `Info.Audit bool`; messages `MsgAuditPageOff`, `MsgAuditNotAllowed`; `Names` as in the spec, with `auditNames` over `People` and the store

- [ ] **Step 1:** Write table tests for the handler over a real SQLite store: off answers 404 `AuditPageOff`; an admin session and an admin API token get `source: tapas`; a member gets 403 `AuditNotAllowed`; each filter; a cursor round trip; 422 for a bad cursor, for `from` after `to`, and for a filter value holding `"`, `` ` ``, `{`, `|` or a newline; kind `file` never returns a name even for an old row that has a path; `limit` 1 to 200, default 50.
- [ ] **Step 2:** Run `go test ./internal/gateway/audit/...`. Expected: FAIL, package has no API.
- [ ] **Step 3:** Implement. The handler asks `authz.Decide` for `ActAdminConsole` itself (approved Deviation). `scope=platform` answers 403 `AuditNotAllowed` until Slice 17, and an absent scope means `tapas`. The cursor is base64url of `at` and `id`; check it on the way in.
- [ ] **Step 4:** Add the config key, `config.audit.page.enabled: false` in the chart, and `Info.Audit`. Run `make openapi` and `cd ui && pnpm gen:api`.
- [ ] **Step 5:** Run the Validation rows. Expected: pass. Write the contract entries.

**Evidence:** run on 2026-12-17.

| Step | Observed | Result |
|---|---|---|
| store | the SQLite run and `make test-postgres` exit 0: 450 events page back to the oldest once each, also when new events arrive between pages | pass |
| api | every package `ok` | pass |
| flag-off | `ok`, 19 passing cases: 404 `AuditPageOff` for every caller who reaches the route, `info.audit` false, `GET /api/admin/audit` as before | pass |
| full suites | `make test`, `make test-local`, `go vet ./...` and `pnpm typecheck` exit 0 | pass |

`pnpm test` is not a Validation row of this slice, which changes only generated client code in `ui/`. Run plainly on a busy machine it failed 38 of 1421 tests, and 33 on Slice 3, which has no such change. The failures are timeouts and elements not found in time. With `--maxWorkers=4` the last full run on this slice failed 1 test, a chat test about reconnecting; Slice 3 passed its one such run. The three test files that had failed in an earlier limited run were then run six times on each slice, alternating, and passed every time.

**Checkpoint review:** `fable-reviewer`, 2026-12-17: no blocking finding, four minor.

| # | Finding | What we do |
|---|---|---|
| C1 | `object.name` is shown for every kind but `file`, so an `account` event shows the local username | As it is: the same admins already see it in `GET /api/admin/audit`, and the export leaves it out |
| C2 | Six item fields of the spec are absent, and a Deviations row said otherwise | Row corrected; see the Slice 4 rows in Deviations |
| C3 | Building the index holds up audited writes on Postgres during the upgrade | Said in the PR |
| C4 | `audit_events_at` is redundant next to the new index | Follow-up, not in this slice |

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 5: Tapas UI: the Audit page
**Goal:** A Tapas admin reads, filters and expands Tapas's own events in Admin.
**Repos / branches:** tapas: `audit/05-page` (base: audit/04-local-api)
**PRs:** tapas#5 "Audit page for platform admins" (closes #350)
**Depends on:** Slice 4
**Contracts touched:** none
**Docs updated:** `site/src/content/docs/admin/audit.md`
**Advances journeys:** 2, 3, 11
**Flag:** behind audit.page.enabled
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| ui | `cd ui && pnpm typecheck && pnpm test` | pass |
| flag-off | `cd ui && pnpm test AdminAudit -t 'page off'` | no Audit tab in Admin with `info.audit` false, and `/admin/audit` says the page is off |
| look | run the dev install with the page on, as an admin | screenshots of the list, a filter, and an expanded session, token and system event |

### Task 7: `AdminAudit` with filters, table and rows
**Rating:** routine

**Files:**
- Create: `ui/src/features/settings/admin/AdminAudit.tsx`, `ui/src/features/settings/admin/AdminAudit.test.tsx`, `site/src/content/docs/admin/audit.md`
- Modify: `ui/src/features/settings/admin/queries.ts`, `ui/src/features/settings/sections.tsx` (an `ADMIN` entry `{ slug: 'audit', label: 'Audit', icon: 'evidence', element: <AdminAudit /> }`, hidden in `useAdminPlaces()` while `info.audit` is false; main registers every `ADMIN` route, so `/admin/audit` exists either way)

**Interfaces:**
- Consumes: `listAuditEvents` and `serverInfo` from the generated client
- Produces: `AuditFilters` (`value`, `onChange`), `AuditTable` (`items`, `onMore`), `AuditRow` (`event`), `AuditNotice` (Slice 18 gives it its content)

- [ ] **Step 1:** Update #350 first if the user agrees: its text still describes the raw `detail` in an expanded row and an admin-only route. Show the new text before posting it.
- [ ] **Step 2:** Write tests with the generated client mocked: each filter reaches the query; changing a filter starts from the newest; more is offered while `next` is set, also after an empty page; the expanded row for a session, a token and a system event shows who, how, the object, and allowed or refused; an object with no name shows its ID; loading, empty and error states.
- [ ] **Step 3:** Run `cd ui && pnpm test AdminAudit`. Expected: FAIL.
- [ ] **Step 4:** Implement in the style of `AdminLimits.tsx`, with `useInfiniteQuery` over `cursor` and `searchDirectory` for the person filter. Every control has a label and works from the keyboard.
- [ ] **Step 5:** Run the tests. Expected: PASS. Write the admin doc page: what is recorded, what is not, and how to turn the page on.

**Evidence:** run on 2026-12-17.

| Step | Observed | Result |
|---|---|---|
| ui | `pnpm typecheck` exits 0; `pnpm test --maxWorkers=4`: 125 files, 1459 tests pass | pass |
| flag-off | 3 tests pass. In a browser on an unmodified build: no Audit entry, `/settings/audit` says the page is off and asks for no events, the route answers 404 | pass |
| look | a local install with the page on, as an admin, over its own events and made-up rows: paging reached the oldest of 102; the action, result, person and date filters returned only matching events; a session, a token and a system event were expanded; an old file row's path was not shown; no sideways scrolling at 390 pixels | pass, screenshots taken |
| docs | `make docs` builds | pass |

The browser check found what the tests did not: words broken mid-word, a table wider than the page, and a person filter whose box and applied filter could differ. All are fixed and checked again in the browser. The person filter's faults do not show up under jsdom, so its tests describe the behaviour but would not have caught them.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 6: Tapas: the audit event format
**Goal:** The shared format exists as code, as test events and as a page another application can follow, and every Tapas action translates to it without personal information. Tapas's own events in the API gain the outcome, tool name, count and size the translation finds safe to show.
**Repos / branches:** tapas: `audit/06-format` (base: audit/05-page)
**PRs:** tapas#6 "Audit event format v1"
**Depends on:** Slice 4
**Contracts touched:** Audit event format v1, Format v1 test events (`internal/audit/testdata/format-v1.json`), Detail of a connector call's audit row (`callDetail`) gains `tool_offered` (implicit), `GET /api/audit/events`
**Docs updated:** `docs/architecture/contracts.md`, `site/src/content/docs/reference/audit-events.md`
**Advances journeys:** 9, 12
**Flag:** behind audit.page.enabled
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| format | `go test ./internal/audit/...` | pass |
| broker | `go test ./internal/connectors/broker/...` | pass |
| flag-off | `go test ./internal/gateway/audit/... -run 'Audit.*/page_off'` | the route answers 404 `AuditPageOff` as before |
| coverage | `make test` | no test writes an action the translation does not know |

### Task 8: `Event`, `Validate` and the test events
**Rating:** complex

**Files:**
- Create: `internal/audit/event.go`, `internal/audit/event_test.go`, `internal/audit/testdata/format-v1.json`, `site/src/content/docs/reference/audit-events.md`

**Interfaces:**
- Produces: `const Version = 1`, `type Event`, `func (e Event) Validate() error`, as the spec's types give them. A failure names its rule, for example `audit: rule action.pattern`, and never the value. `format-v1.json` is `[{"name", "valid", "rule", "event"}]`.

- [ ] **Step 1:** Write the test events: at least one valid event per `actor.kind` and one for a connector call with `operation: "notion-search"`; at least one invalid event per rule, with lengths at the limit and one over, an uppercase `action`, `actor.component` on a person, a bad IP, and a negative count.
- [ ] **Step 2:** Write `TestFormatEvents` (`Validate` gives the file's answer and rule for every event) and `TestEveryRuleHasAnEvent`. Run `go test ./internal/audit/`. Expected: FAIL.
- [ ] **Step 3:** Implement. Run again. Expected: PASS.
- [ ] **Step 4:** Write the reference page: the fields, the patterns, the OTLP mapping (`audit.<field>` attributes, the timestamp, and the body being written by the collector), what is never allowed in a field, how to check events against the test events, and that a source needs its own entry and port in lgtm-pack.

### Task 9: `Translate`, and the broker says whether a tool was offered
**Rating:** complex

**Files:**
- Create: `internal/audit/translate.go`, `internal/audit/translate_test.go`
- Modify: `internal/connectors/broker/record.go:48-75`, `:155-176`, `internal/store/storetest/storetest.go`
- Test: `internal/connectors/broker/audit_test.go`

**Interfaces:**
- Consumes: `Event` (Task 8)
- Produces: `type Row`, `func Translate(r Row) Event`, `func Actions() []string`; `callDetail.ToolOffered bool` with JSON key `tool_offered,omitempty`, true when `c.listed != nil` (the broker found the name in the connector's own list)

- [ ] **Step 1:** Broker tests: `tool_offered` is true for a listed tool whether the call succeeds, fails or is refused by policy. It is absent for a name the connector does not list, a tool that is off, and a call refused before its tools were read. Run, expect FAIL, implement, expect PASS. Existing expectations on the whole detail string gain the key; name them in the PR.
- [ ] **Step 2:** Translation tests, one case per action in `Actions()`, plus: a local account exports `people.id`; kind `account` exports that ID or nothing, never the name; a system actor names its component; template, connector and group export their name as `object.id`; every other kind exports no name; `operation` only with `tool_offered`.
- [ ] **Step 3:** The marker test of journey 12: every action, with a marker in each `Row` field that can hold a person's words (actor name, object name, every `Detail` key, an unoffered tool's name). No marker appears in the event's JSON except where the spec's Deviations allow it.
- [ ] **Step 4:** Implement with one per-action table. An action not in the table still translates, with no `outcome`, `count`, `bytes` or `operation`.
- [ ] **Step 5:** In `storetest.Open`'s cleanup, before the store closes, read the distinct `action` values of `audit_events` and fail the test on one that is not in `audit.Actions()`. Actions made up by tests (`app.open` in one, `connector-call` in another) go in a short list in `storetest`. This checks every write the test suite makes, so run `make test` and add what it finds.
- [ ] **Step 6:** Give the items of `GET /api/audit/events` `outcome`, `operation`, `count` and `bytes` from `Translate`, each left out when empty; `detail` itself is still never shown. Tests first: one connector call with an offered tool, one with an unoffered name (no `operation`), one file row (`bytes`). Run `make openapi` and `cd ui && pnpm gen:api`, and update the route's contract entry.
- [ ] **Step 7:** Decided plans are named `plan.applied`, `plan.rejected` and `plan.failed` in the format, in the items of `GET /api/audit/events` and in its `action` filter, for old rows too. The stored rows keep `ActionApplied`, `ActionRejected` and `ActionFailed`, and so does `GET /api/admin/audit`. One table holds both names, for translating and for filtering. The `action` filter goes back to the format's own pattern, so the stored names are refused. Change `TestAuditEventsFilterByTheActionOfADecidedPlan` to the new names (approved by the user, 2026-12-17), the route's contract entry, and the sentence about these actions in `site/src/content/docs/admin/audit.md`.

**Evidence:** run on 2026-12-17.

| Step | Observed | Result |
|---|---|---|
| format | `go test ./internal/audit/...` passes: 180 test events (18 valid, 162 not), at least one for each of the 19 rules, and the marker test over every action | pass |
| broker | `go test ./internal/connectors/broker/...` passes | pass |
| flag-off | the `page_off` cases pass: 404 `AuditPageOff` as before | pass |
| coverage | `make test` exits 0, the Postgres pass included; no action is unknown | pass |

**Checkpoint review:** no critical or major finding, none that blocks. Minor: a decided plan about a connector or a job exports no `object.id` (in Deviations below); the `storetest` check only logs when it cannot run (left as it is, since some tests break their database on purpose); Slice 9 must add `audit.export` to the setting names in `internal/audit/translate.go`, or its switch events export an empty `object.id`.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 7: Tapas: export state on the audit table
**Goal:** Every new audit row waits for export whoever wrote it, and the store can lease, list, mark and set aside rows on both engines.
**Repos / branches:** tapas: `audit/07-export-state` (base: audit/06-format)
**PRs:** tapas#7 "Export state for audit rows"
**Depends on:** Slice 4, Slice 6
**Contracts touched:** Export state on `audit_events` (`export_state`, `export_failed_at`, `export_failure`, `actor_app_id`), table `audit_export_lease`, `store.AuditExport`, Table `audit_events`, `store.AuditEvent`, `Audit.Append`, `Audit.List`; the object ID of a decided plan's row and of `token.revoke_for_app`'s (Deviations, Slice 6)
**Docs updated:** `docs/architecture/contracts.md`
**Advances journeys:** 7
**Flag:** n/a (rationale: an additive migration and store methods nothing calls yet)
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| both engines | `JAVO_TEST_DB=sqlite go test ./internal/store/...` and `make test-postgres` | pass |
| additive | migrate a database from `main`, then run `main`'s store tests against it | pass |

### Task 10: Migration, lease and queue
**Rating:** complex

**Files:**
- Create: `internal/store/migrations/<next>_audit_export.sql`, `internal/store/queries/audit_export.sql`, `internal/store/audit_export.go`, `internal/store/audit_export_test.go`
- Modify: `internal/store/queries/audit.sql` (`actor_app_id`), `internal/store/audit.go`, `internal/store/write.go` (record the app ID; the unaudited-writes comment)
- Modify (Step 5): `internal/connectors/broker/action.go` and `jobaction.go` (`PlanAudit`), `internal/gateway/apps/plans.go` (`PlanAuditor`), `internal/store/tokens.go` (`RevokeForApp`), and their tests

**Interfaces:**
- Consumes: `audit.Row`, `audit.Stats`
- Produces: `func (s *Store) AuditExport() *AuditExport` with `Lease`, `Pending`, `Newest`, `Sent`, `SetAside` and `Stats`, as the spec's signatures give them; it satisfies `audit.Queue` (Slice 8). The SQL is the spec's block without `audit_events_at_id`, which Slice 4 added.

- [ ] **Step 1:** Write the tests of the spec's test row "Export state" (all of its cases, on both engines), plus: a row whose `at` is older than rows already sent is returned by `Pending`; two holders racing for the lease, exactly one wins; `Lease` by the holder renews it; `Sent` with 200 IDs is one statement; `Sent` and `SetAside` on a row that is no longer waiting change neither the row nor the count; an `EXPLAIN` on each engine names the two partial indexes.
- [ ] **Step 2:** Run on SQLite. Expected: FAIL.
- [ ] **Step 3:** Write the migration and the queries with `export_state = 0` and `= 1` as literals. Write `Lease` by hand with `nowMillisSQL`, as `OfflineTokens.Lease` is. Resolve identifiers in `Pending` and `Newest` as the spec's "Tapas's translation" says.
- [ ] **Step 4:** Run on both engines. Expected: PASS. Write the contract entries.
- [ ] **Step 5:** Have every row that names a connector, a job or an app record its ID, so Translate can export an `object.id` (Deviations, Slice 6). A decided plan about a connector records the connector's ID, looked up by its short name when the plan is proposed; about a job, the job's ID when the job exists (a plan that makes a job records none). `PlanAuditor.PlanAudit` takes the request's context for the lookup. `token.revoke_for_app` records the app's ID as the object's ID. Tests first, one per writer: the row has the ID, and `audit.Translate` of it has `object.id`; a plan about a connector that does not exist records no ID and exports no `object.id`. Rows written before this slice stay as they are.

**Evidence:** run on 2026-12-18.

| Step | Observed | Result |
|---|---|---|
| both engines | `JAVO_TEST_DB=sqlite go test ./internal/store/...` passes; `make test-postgres` exits 0. `make test` (182 packages, no failures), `make test-local` and `go vet ./...` pass | pass |
| additive | slice 6's commit with only `00041_audit_export.sql` added: its store tests pass on SQLite and on Postgres | pass |

**Checkpoint review:** no finding that blocks. Minor: `Lease` with an empty holder always wins, since the condition is the same holder; nothing calls it yet, so Slice 9 refuses an empty `Holder` (carried to Slices 8 and 9). An `account` object is resolved through `people.subject` only, not `person_subjects`; dropped, since no code adds a subject there. Two undeclared deviations, in Deviations below.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 8: Tapas: exporter, sender and health metrics
**Goal:** Waiting rows reach an OTLP receiver once each and in order, through outages, refusals and a lost lease.
**Repos / branches:** tapas: `audit/08-exporter` (base: audit/07-export-state)
**PRs:** tapas#8 "Audit exporter and OTLP sender"
**Depends on:** Slice 7
**Contracts touched:** Tapas audit export over OTLP/HTTP logs, Metrics `tapas.audit.export.pending`, `tapas.audit.export.oldest_age`, `tapas.audit.export.failures`, `tapas.audit.export.set_aside`, `tapas.audit.read.refusals`, Log events `audit.export_failed`, `audit.export_set_aside`, `audit.export_halted`, `audit.read_failed`
**Docs updated:** `docs/architecture/contracts.md`
**Advances journeys:** 7, 10
**Flag:** n/a (rationale: not started anywhere; Slice 9 wires it behind its flag)
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| exporter | `go test -race ./internal/audit/... ./internal/telemetry/...` | pass |
| wiring | `grep -rn 'audit.Exporter{\|NewAuditSender(' internal --include='*.go' --exclude='*_test.go'` | only definitions, no caller |

### Task 11: `Exporter.Flush` and `Run`
**Rating:** complex

**Files:**
- Create: `internal/audit/export.go`, `internal/audit/export_test.go`

**Interfaces:**
- Consumes: `store.AuditExport` (Task 10) through `audit.Queue`
- Produces: `Exporter`, `Queue`, `Sender`, `Meter`, `Stats`, `ErrRefused`, `Run`, `Flush`, as the spec's types and signatures give them

- [ ] **Step 1:** Write the cases of the spec's test row "Sender" against a real SQLite `audit_events` and a fake `Sender`. Add: the oldest row is probed first and, when it is accepted, the newest is never sent ahead (Q73); with the oldest refused and the newest accepted, every refused row ends set aside; with both refused, nothing more is set aside.
- [ ] **Step 2:** Run `go test ./internal/audit/ -run TestExporter`. Expected: FAIL.
- [ ] **Step 3:** Implement the loop in the order of the spec's call stack "export loop". `Run` follows `RunJanitor`: one `Flush` per tick, and it stops with the context. A panic-free loop: an error from the store is logged and the next tick tries again.
- [ ] **Step 4:** Run with `-race`. Expected: PASS. Then run journey 7's automated test: 50 writes while the sender refuses the connection and then answers 500 all succeed, and afterwards the receiver holds exactly their IDs.

### Task 12: `AuditSender` and the metrics
**Rating:** complex

**Files:**
- Create: `internal/telemetry/auditlogs.go`, `internal/telemetry/auditlogs_test.go`, `internal/telemetry/audit.go`, `internal/telemetry/audit_test.go`
- Modify: `go.mod` (`go.opentelemetry.io/proto/otlp` becomes direct)

**Interfaces:**
- Consumes: `audit.Event`, `audit.ErrRefused`, `audit.Stats`
- Produces: `func NewAuditSender(url string) (*AuditSender, error)`, `Send`; `func NewAuditExport() *AuditExport` with `Waiting`, `Failed`, `ReadRefused`

- [ ] **Step 1:** Before writing it, show the user the OTLP request and partial-success types in the proto module at v1.11.1, with file and line.
- [ ] **Step 2:** Write the cases of the test rows "OTLP wire" and "Meter". Add: a redirect is not followed, an answer body over 64 KiB is not read further, and no error text holds the URL's query or a response body.
- [ ] **Step 3:** Run `go test ./internal/telemetry/ -run Audit`. Expected: FAIL. Implement with an `http.Client` of its own: 15 second timeout, its own transport, no environment read but the standard proxy variables. Expected: PASS.

**Evidence:** run on 2026-12-18.

| Step | Observed | Result |
|---|---|---|
| exporter | `go test -race ./internal/audit/... ./internal/telemetry/...` passes, journey 7's test included: 50 writes through a refused connection and then 500s all succeed, and the receiver holds exactly their IDs, in order, once each. `make test` (182 packages, no failures), `make test-local` and `go vet ./...` pass | pass |
| wiring | the grep finds only the definition `internal/telemetry/auditlogs.go:45` | pass |

**Checkpoint review:** one blocking finding, fixed: `docs/architecture/contracts.md` had no entry for the wire, the metrics or the log events. Fixed too: a send cut short by a shutdown no longer counts as a failure. Decided by the user, 2026-12-18: with a backlog of events the audit Loki refuses for good and no new event, the second probe is refused too and export stays stopped until an operator runs `discard --waiting-before` or new events arrive; accepted, and Slice 9's admin docs say so beside the alert. A 2xx whose answer is not empty and not protobuf is sent again, not counted as stored (a wrong URL or a proxy answering 200 must not mark events sent). Carried to Slice 9: wiring refuses an empty holder and sets `Batch`, `MaxRefused` and `LeaseFor`, since zero values fail quietly.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 9: Tapas: turn export on by config
**Goal:** An operator turns export on with two config keys, and the switch itself is an audited event.
**Repos / branches:** tapas: `audit/09-wiring` (base: audit/08-exporter)
**PRs:** tapas#9 "Audit export behind audit.export.enabled"
**Depends on:** Slice 8
**Contracts touched:** Config section `audit`, Chart values `config.audit.*`, Audit actions `audit.export.enabled` and `audit.export.disabled`
**Docs updated:** `docs/architecture/contracts.md`, `site/src/content/docs/admin/audit.md`, `site/src/content/docs/admin/configuration.md`
**Advances journeys:** 7, 10
**Flag:** introduces audit.export.enabled
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| wiring | `go test ./internal/config/... ./internal/cli/... ./internal/store/... -run Audit` | pass |
| flag-off | `go test ./internal/cli/wiring/... -run 'Audit/export_off'` | `Exporter` is nil, a listening receiver gets nothing, no switch row is written |

### Task 13: `AuditExport.Switch`
**Rating:** complex

**Files:**
- Modify: `internal/store/audit_export.go`, `internal/store/audit_export_test.go`, `internal/audit/translate.go`

**Interfaces:**
- Produces: `func (x *AuditExport) Switch(ctx context.Context, on bool) error`

- [ ] **Step 1:** Write the cases of the test row "The switch" on both engines, plus two replicas calling `Switch(true)` at once: one row.
- [ ] **Step 2:** Run. Expected: FAIL. Implement with the read and the write in one transaction; on Postgres take the lease row's lock first so that two replicas cannot both read "off". Expected: PASS.

### Task 14: Config, chart and the running loop
**Rating:** complex

**Files:**
- Modify: `internal/config/config.go`, `internal/cli/wiring/wiring.go`, `internal/cli/servercmd/gateway.go`, `internal/gateway/audit/audit.go` (`Waiting`), `deploy/helm/javo/values.yaml`, the two docs pages
- Test: `internal/config/config_test.go`, `internal/cli/wiring/`

**Interfaces:**
- Consumes: Tasks 11 to 13
- Produces: `AuditCfg.Export{Enabled, URL}`; `func Audit(ctx context.Context, p config.Platform, db *store.Store) (AuditParts, error)`, with `Read` nil until Slice 16

- [ ] **Step 1:** Config tests: export on with an empty URL, `ftp://`, no host, a user, a query or a fragment each fails naming `audit.export.url`; with export off a bad URL loads.
- [ ] **Step 2:** Wiring tests for on and off, as in the Validation table, and one where the replica's lease holder name is empty: wiring refuses it with export on, since `AuditExport.Lease` gives every empty holder the lease (Slice 7 checkpoint). The exporter it builds has `Batch` 200, `MaxRefused` 3 and `LeaseFor` 60s, each asserted, since a zero value fails quietly (Slice 8 checkpoint). Run. Expected: FAIL.
- [ ] **Step 3:** Implement. Start `go parts.Exporter.Run(ctx, 5*time.Second)` beside the janitors, only when it is not nil. The controller wires nothing.
- [ ] **Step 4:** Run the Validation rows. Expected: pass. Document both keys, what waits while export is off, and how to turn it on after a long time. Beside the alert, say that a backlog the audit Loki refuses for good can keep export stopped when no new event arrives, and that `javo audit set-aside discard --waiting-before` clears it.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

**Evidence:** run on 2026-12-18.

| Step | Result | Status |
|---|---|---|
| wiring | `go test ./internal/config/... ./internal/cli/... ./internal/store/... -run Audit`: config, wiring and store ok | pass |
| flag-off | `go test ./internal/cli/wiring/... -run 'Audit/export_off'`: `Exporter` is nil, the listening receiver gets 0 requests, no switch row is written; with no host name it still starts | pass |
| suite | `make test` (Postgres and SQLite, `test/helm` included): exit 0, 182 packages ok; `make test-local` exit 0; `go vet ./...` clean; `make docs` exit 0 | pass |

**Checkpoint review:** no blocking findings. C1, an export URL with a port and no host (`http://:4319/v1/logs`) passed the config check: fixed with `u.Hostname()` and a test row; the Slice 8 sender keeps its own `u.Host` check, which config now catches first. C2, the newest switch row is judged by each replica's clock, so skew can write one extra switch row: accepted (user, 2026-12-18). C3, a gateway on the old value that restarts mid-rollout writes the old value's event again: accepted, and the admin page says so (user, 2026-12-18). The task reviews' notes: no test covers the gateway's nil guard on the exporter (the wiring test proves `Exporter` is nil); a default-off gateway does one indexed read at every start, and a database error there stops the start, as other startup database work does.

## Slice 10: Tapas: `javo audit set-aside`
**Goal:** An operator can see, retry and discard refused events, and clear an old backlog, and each of those is audited.
**Repos / branches:** tapas: `audit/10-set-aside` (base: audit/09-wiring)
**PRs:** tapas#10 "javo audit set-aside"
**Depends on:** Slice 9
**Contracts touched:** `javo audit set-aside list`, `retry`, `discard` (and `discard --waiting-before`); audit actions `audit.set_aside.retry`, `audit.set_aside.discard` and `audit.waiting.discard`, Export state on `audit_events` (`export_state`, `export_failed_at`, `export_failure`, `actor_app_id`), table `audit_export_lease`, `store.AuditExport`
**Docs updated:** `docs/architecture/contracts.md`, `site/src/content/docs/admin/audit.md`, `site/src/content/docs/reference/cli.md`
**Advances journeys:** 7, 10
**Flag:** behind audit.export.enabled
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| command | `go test ./internal/cli/auditcmd/... ./internal/store/... -run Audit` | pass |
| flag-off | `go test ./internal/cli/auditcmd/... -run 'SetAside/export_off'` | `list` is empty on a default install, and every subcommand sends nothing |

### Task 15: Store methods
**Rating:** complex

**Files:**
- Modify: `internal/store/audit_export.go`, `internal/store/queries/audit_export.sql`, `internal/store/audit_export_test.go`, `internal/audit/translate.go`

**Interfaces:**
- Produces: `SetAsideList`, `Retry`, `Discard`, `DiscardWaitingBefore` and `type SetAside`, as the spec's signatures give them

- [ ] **Step 1:** Write the store half of the test row "Set-aside command" on both engines: states, the audit row each writes, the refusal count back to 0, `ErrNotFound` for a waiting, sent or unknown ID, and no `audit_events` row deleted.
- [ ] **Step 2:** Run, expect FAIL; implement through `mutate`; run, expect PASS.

### Task 16: The command
**Rating:** routine

**Files:**
- Create: `internal/cli/auditcmd/auditcmd.go`, `internal/cli/auditcmd/auditcmd_test.go`
- Modify: `internal/cli/cli.go`, the two docs pages

**Interfaces:**
- Consumes: Task 15, `dbflag.Opener`
- Produces: `func New(openStore dbflag.Opener) *cobra.Command`

- [ ] **Step 1:** Write tests with `clitest.Opener`: `list` as a table and with `--output json`; `retry` and `discard` by ID and with `--all`; confirmation and `--yes`; an unknown ID is reported, the others are done, and the exit code is non-zero; `discard --waiting-before` shows the number first, refuses a future time and a time without a zone, and cannot be combined with IDs or `--all`.
- [ ] **Step 2:** Run, expect FAIL; implement in the style of `usercmd`; run, expect PASS.
- [ ] **Step 3:** Document it with the runbook: what the alert means, how to find the cause, when to retry, and that a retry more than the out-of-order window behind the newest event will be refused again. Say too that an event more than 48h late can take about 30 minutes to become readable, and is not lost (Q76). Remove the sentence in `site/src/content/docs/admin/audit.md` that says the `javo audit set-aside` commands are not in this version yet, and make `discard --waiting-before` behave as that page already describes it (a count, then a confirmation) (Slice 9 checkpoint).

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

**Evidence:** run on 2026-12-18.

| Step | Result | Status |
|---|---|---|
| command | `go test ./internal/cli/auditcmd/... ./internal/store/... -run Audit`: store ok; the pattern matches no test in `auditcmd`, whose tests are named `SetAside`, so `-run 'Audit|SetAside'` was run too: ok | pass |
| flag-off | `go test ./internal/cli/auditcmd/... -run 'SetAside/export_off'`: `list`, `list --output json`, `retry --all`, `discard --all` and `discard --waiting-before` with nothing old: empty, nothing written, the command holds no sender | pass |
| suite | `make test` (Postgres included): exit 0, 183 packages ok; `make test-local` exit 0; `go vet ./...` clean; `make docs` exit 0 | pass |

**Checkpoint review:** no blocking findings. C1, `list --output json` stopped at 1000 events with no notice: the notice now goes to standard error, so the JSON is unchanged (user, 2026-12-18). C2, on PostgreSQL `discard --waiting-before` and the exporter's `Sent` can deadlock; one side is aborted and nothing is lost: the admin page says to run the command again (user, 2026-12-18). C3, an event sent just before a `--waiting-before` discard commits ends as not for export: as the spec defines discard, accepted (user, 2026-12-18). Noticed, not this slice's: `site/src/content/docs/reference/cli.md` is stale against the binary's help (bool flags now print as `--flag[=true|false]`), so the generator would rewrite every section; the new sections follow the page's style.

## Slice 11: lgtm-pack: a Loki for audit events only
**Goal:** With `audit.enabled`, the chart deploys a second Loki that keeps events for a year, cannot delete on request, and shares nothing with the first one.
**Repos / branches:** lgtm-pack: `audit/11-loki` (base: main, with 0.3.1 merged; if it is not, ask)
**PRs:** lgtm-pack#11 "Audit Loki behind audit.enabled"
**Depends on:** Slice 1
**Contracts touched:** lgtm-pack values `audit.*` and the audit Loki
**Docs updated:** `docs/architecture/contracts.md` (The shared Loki, Promtail, the override of NIC's collector and Grafana's data sources), `docs/architecture/patterns.md` (lgtm-pack: the pack never writes a resource NIC owns; what it adds beside NIC's collector is a separate object in the collector's namespace; lgtm-pack: an optional part of the chart is behind a values key that renders nothing when false)
**Advances journeys:** 5, 6, 8
**Flag:** introduces audit.enabled
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| render | `helm dependency update chart && bash chart/tests/assert-rendering.sh` | pass |
| startup | on a cluster whose network plugin applies policies late (ask first), in a scratch namespace: restart the pod while a pod the policy refuses keeps trying its port | never connected |
| flag-off | `diff <(helm template t ../lgtm-pack-main/chart $F) <(helm template t chart $F)` with `F='--set nebariapp.enabled=false --set grafana.adminPassword=fixed'`, with a worktree of `main` at `../lgtm-pack-main` (at the plain defaults both sides fail on `nebariapp.hostname` and the diff compares nothing; the password is generated per render) | no difference |
| run | install in kind with `audit.enabled`, push one entry, call the delete API, read `/config` | stored; delete refused; retention 8760h |

### Task 17: The aliased Loki, its settings and its network policy
**Rating:** complex

**Files:**
- Modify: `chart/Chart.yaml` (Loki 6.53.0 again, alias `lokiAudit`, condition `audit.enabled`), `chart/values.yaml`, `chart/templates/_helpers.tpl`, `chart/tests/assert-rendering.sh`
- Create: `chart/templates/audit/loki-networkpolicy.yaml`, `docs/architecture/contracts.md`, `docs/architecture/patterns.md`, `AGENTS.md` (the pointer)

**Interfaces:**
- Consumes: the Loki settings from C1 to C4
- Produces: values `audit.enabled`, the `lokiAudit` subchart values (every audit Loki setting, the window as `lokiAudit.loki.ingester.max_chunk_age`) with `nameOverride: audit-loki`; helper `nebari-lgtm-pack.audit.lokiURL`

- [ ] **Step 1:** Confirm in the pinned chart's source how a subchart takes its values under an alias, and say which keys `audit.loki.*` can feed and which an operator sets under `lokiAudit`. The spec names them `audit.loki` (storage, retention); if the chart cannot map them, record it in `## Deviations` and ask.
- [ ] **Step 2:** Add assertions: off renders nothing new; on renders the second Loki; no two objects share kind, namespace and name; no Service of one Loki selects the other's pods; no canary or chart-test object of the audit Loki; a persistent volume, and the render fails with a message when persistence is off; the out-of-order window, retention, deletion mode, old-sample age, query length and `split_queries_by_interval: 24h` (Q77) as set; the init container that waits before Loki listens (Q78); the shared Loki, Promtail, data sources and NIC override are byte for byte the same on and off; the audit Loki's rules sidecar is off; 0.3.1's role checks (no role reads Secrets or a way to them, every binding to a role of the chart) also run over a render with `audit.enabled`; a render with 0.3.1's values in place of the defaults, as `--reuse-values` gives, renders nothing new and does not fail on a missing `audit` key. Run. Expected: ASSERT FAIL.
- [ ] **Step 3:** Implement. Set `lokiAudit.sidecar.rules.enabled: false`, as 0.3.1 does for the shared Loki. Templates read `audit.*` so that a missing key is false. The policy admits only the audit collector (write) and the gateway's proxy (read); both selectors are values with defaults.
- [ ] **Step 4:** Run the Validation rows. Expected: pass. Write the two registry files for what exists plus this slice.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

**Evidence:** run on 2026-12-18, lgtm-pack main at `99b5d0f` (0.3.1 merged), Helm v3.18.2.

| Step | Result | Status |
|---|---|---|
| render | `bash chart/tests/assert-rendering.sh`: `All rendering assertions passed.`; `helm lint chart` with audit on and off: 0 charts failed | pass |
| startup | not run here: kind applies policies at once, so it cannot show the race. Moved to Slice 20, on the deployment (user, 2026-12-18) | deferred |
| flag-off | the `diff` with `F='--set nebariapp.enabled=false --set grafana.adminPassword=fixed'`: no difference | pass |
| run | kind cluster `lgtm-audit`, release with `audit.enabled`: an OTLP push from a pod with the collector's labels answered 204 and `query_range {app="tapas"}` read it back; the same push from an unlabelled pod timed out while that pod reached the shared Loki; `POST /loki/api/v1/delete` answered 403; `/config` shows `retention_period: 1y`, `deletion_mode: disabled`, `max_chunk_age: 48h0m0s`, `query_timeout: 25s`. After the volume fix, the StatefulSet's claim policy is Retain/Retain and the entry still reads back | pass |

**Checkpoint review:** one blocking finding, fixed: C1, the audit Loki's volume was deleted with its StatefulSet (the Loki chart's default auto-delete), so turning audit off, uninstalling or scaling to 0 lost the stored events; now `enableStatefulSetAutoDeletePVC: false`, and the render refuses true. Fixed too: C2, the network policy selects single-binary pods only, so the render refuses any other `deploymentMode` and either cache; C4, the contract says the shared Loki's sameness is tested on the Helm that runs the chart tests, and a deployment rendering with another Helm runs that test with it; C5, a string `audit.enabled` (which Helm's condition ignores) is refused with its own message. C3, this slice's flag-off row compared nothing at the plain defaults: corrected above. The task review's finding, that 6.54.0's helpers served the shared Loki under the alias `auditLoki`, was fixed by the alias `lokiAudit` (Deviations).

## Slice 12: lgtm-pack: the audit collector
**Goal:** An application listed as a source can send events in the format and nothing else, under a name it cannot choose, and gets the store's own answer back.
**Repos / branches:** lgtm-pack: `audit/12-collector` (base: audit/11-loki)
**PRs:** lgtm-pack#12 "Audit collector with one port per source"
**Depends on:** Slice 6, Slice 11
**Contracts touched:** lgtm-pack audit collector: one OTLP receiver port per source with `app` a constant of the port, the record of what it rejects, Keycloak translation
**Docs updated:** `docs/architecture/contracts.md`
**Advances journeys:** 6, 7, 9
**Flag:** behind audit.enabled
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| render | `bash chart/tests/assert-rendering.sh` | pass |
| collector | `bash chart/tests/audit-collector.sh` | every test event gets the file's answer; the status and body cases pass |
| startup | on a cluster whose network plugin applies policies late (ask first), in a scratch namespace: restart the pod while a pod the policy refuses keeps trying its port | never connected |
| flag-off | `F='--set nebariapp.enabled=false --set grafana.adminPassword=fixed'`; `helm template t chart $F \| grep -c audit`, and `diff` against the same render of Slice 11 | 0, and no difference |

### Task 18: Sources, pipelines and policy
**Rating:** complex

**Files:**
- Create: `chart/templates/audit/collector.yaml`, `chart/templates/audit/collector-networkpolicy.yaml`
- Modify: `chart/values.yaml`, `chart/tests/assert-rendering.sh`

**Interfaces:**
- Consumes: the image and the building blocks from C5 to C7
- Produces: `audit.sources: [{namespace, app, format, port}]`; per source `otlp/<app>`, the pipeline `logs/<app>`, a Service port, and one policy rule

- [ ] **Step 1:** Assertions: a source gets its own port, pipeline and rule, with `app` a constant; two sources on one port fail the render; an `app` or namespace that is not a DNS label, or a repeated `app`, fails it; no batch processor, no sending queue and no pod log mount with only `v1` sources; the init container that waits before the collector listens (Q78); the pod runs as non-root with a read-only root; its role only reads what its processors need, passes 0.3.1's role checks, and has a name the write check does not skip (it skips names with `otel`); `rbac.auditCollector.create: false` renders no role or binding for it, as `rbac.grafana.create` does. Run. Expected: ASSERT FAIL.
- [ ] **Step 2:** Implement the DaemonSet, Service, ConfigMap and policy. Rules are written once in a named template and included for each source. Expected: assertions pass.

### Task 19: The collector against the format's test events
**Rating:** complex

**Files:**
- Create: `chart/tests/audit/format-v1.json` (copy, with the tapas commit in `chart/tests/audit/README.md`), `chart/tests/audit-collector.sh`
- Modify: `.github/workflows/test.yaml`

**Interfaces:**
- Consumes: Slice 6's merged `internal/audit/testdata/format-v1.json`

- [ ] **Step 1:** The script renders the config, runs the pinned image with it in Docker beside a Loki stand-in and then a real Loki, and posts every test event. Cases, from the test rows "Format test events" and "Collector to Loki": the file's answer for each event; rejects counted and logged with `app` and rule and no value; an unknown attribute and a sent `app` are dropped; the stored body is the ID and hash whatever body was sent; the same event twice is one entry; one changed field is two; a stand-in answering 500 and a closed port never give the sender a 400; a 400 does.
- [ ] **Step 2:** Run it. Expected: FAIL on whatever Task 18 left out. Fix the config until it passes.
- [ ] **Step 3:** Add it to CI, and a check that fails with a clear message when the copy's hash differs from the one recorded in the README.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

**Evidence:** run on 2026-12-21 on the working tree over Slice 11's `a7fe261` (rebased onto Slice 25), Helm v3.18.2, Docker, `grafana/loki:3.7.11`, `otel/opentelemetry-collector-k8s:0.167.0`, stand-in `python:3.15-slim`.

| Step | Observed | Result |
|---|---|---|
| render | `bash chart/tests/assert-rendering.sh`: "All rendering assertions passed." | pass |
| collector | `bash chart/tests/audit-collector.sh`: 222 stand-in cases each got the file's answer, a 7-record batch mixing valid and rejected records included; every one of the 19 rules rejected at least one case and logged each reject; stand-in 500 gave the sender 500, 503 gave 503, a closed port 503, 400 gave 400; 225 cases beside real Loki 3.7.11, 29 entries stored of 29 expected; 381 sent values checked, 0 found in the collector's log; the audit Loki's refusal logged once with no other field value. No container left | pass |
| startup | not run: moved to Slice 20 with Slice 11's (Deviations) | deferred |
| flag-off | with `$F`: 0 lines with `audit`; the render is byte for byte Slice 11's, with audit off and with `audit.enabled=true` and no sources. The plain command fails on `nebariapp.hostname` and so counted nothing (checkpoint C1) | pass |

**Checkpoint review:** no blocking finding. C1, the flag-off row compared nothing at the plain defaults, as Slice 11's C3: corrected above. The undeclared deviations it listed are in Deviations. Integration points it confirmed: the 19 rules match Tapas's `rules` in name, order and pattern; the collector keeps exactly the 17 `audit.*` keys Tapas's sender writes; the test events copy matches `b81280a7`; a resource or scope `droppedAttributesCount`, `eventName` or schema URL reaches no stored field; `/v1/traces`, `/v1/metrics` and `/` on a source port answer 404. Not verified: protobuf requests (Slice 1's C8 covered the receiver). The task reviews' findings were fixed and re-reviewed: a sender's `dropped_attributes_count` reached the store; an empty init container list skipped the wait; a map of sources was accepted; no batch mixed valid and rejected records; an absent field was written back as an empty-typed attribute (Loki 3.7.11 stores nothing for it, so only the stand-in's new check saw it). Deferred minors: rejects are tested on one source's port only; the log check skips values under 8 characters; requests are JSON only; the script's container names are fixed; Helm is installed from `get-helm-3` on `main`; with sampling off the log grows with the reject rate.

## Slice 13: lgtm-pack: the audit route
**Goal:** The only way to read the audit Loki from outside is one path, with a token that names the auditor group.
**Repos / branches:** lgtm-pack: `audit/13-route` (base: audit/12-collector)
**PRs:** lgtm-pack#13 "Audit route with a group check"
**Depends on:** Slice 11
**Contracts touched:** lgtm-pack audit route (HTTPRoute and SecurityPolicy)
**Docs updated:** `docs/architecture/contracts.md`
**Advances journeys:** 4, 5
**Flag:** behind audit.enabled
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| render | `bash chart/tests/assert-rendering.sh` | pass |
| route | C10's calls against the rendered route, in kind, the bare group name added | `/auditors` 200, bare `auditors` 403 (default `[/auditors]`, user 2026-12-21), outside the group 403, no token 401, wrong audience 403, other path 404, other method and HEAD 404, slower than the timeout 504 |
| flag-off | `F='--set nebariapp.enabled=false --set grafana.adminPassword=fixed'`; `helm template t chart $F \| grep -cE 'kind: (HTTPRoute\|SecurityPolicy)'`, and `diff` against the same render of Slice 12 | 0, the same as Slice 12, and no difference |

### Task 20: HTTPRoute and SecurityPolicy
**Rating:** complex

**Files:**
- Create: `chart/templates/audit/route.yaml`
- Modify: `chart/values.yaml`, `chart/tests/assert-rendering.sh`

**Interfaces:**
- Produces: `audit.route.{hostname, issuer, audience, groups, timeout, parentRef}`; `groups` defaults to `[/auditors]` (user, 2026-12-21; was `[auditors, /auditors]`), `timeout` to `30s`, `audience` to `audit`

- [ ] **Step 1:** Assertions: exact path and `GET` only; the JWT provider has issuer and audience; authorization denies by default; the timeout is set; with `audit.enabled`, an empty `hostname`, `issuer` or `groups` fails the render, so a route without its check can never be deployed; an empty hostname with no `audit.route` at all renders no route. Run. Expected: ASSERT FAIL.
- [ ] **Step 2:** Implement with C10's shapes. Run the assertions and the kind calls. Expected: pass. In the setup documentation, say that an auditor who is told they are not one should first have the two audience values compared (Q75).

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

**Evidence:** run on 2026-12-21 on the working tree over Slice 12's `5f9547d`, Helm v3.18.2, in kind cluster `lgtm-audit-13` with Envoy Gateway v1.9.1, a local Keycloak (http, `audit.route.allowInsecureIssuer: true`) and the rendered audit Loki, its NetworkPolicy, HTTPRoute and SecurityPolicy. Tokens were never printed; their `iss`, `aud` and `groups` were.

| Step | Observed | Result |
|---|---|---|
| render | `bash chart/tests/assert-rendering.sh`: "All rendering assertions passed." | pass |
| route | `/auditors` 200; bare `auditors` 403; outside the group 403; no token 401; wrong audience 403; `/loki/api/v1/labels`, `/loki/api/v1/query_range/x` and `/loki/api/v1/query` 404; POST, DELETE and HEAD 404; a changed signature 401; another hostname 404; on a copy of the route with a sleeping backend, a 20 s answer 200 and a 40 s answer 504 after 30.0 s. The 200s are the audit Loki's own answers | pass |
| flag-off | with `$F`: 0 HTTPRoute or SecurityPolicy, as Slice 12; the render is byte for byte Slice 12's, also with `audit.enabled=true` and no route values. The plain command fails on `nebariapp.hostname` (checkpoint C1) | pass |

**Checkpoint review:** no blocking finding. C1, the flag-off row compared nothing at the plain defaults, as Slices 11 and 12: corrected above. Its undeclared deviations are in Deviations. Its own calls without a token: GET on the path and a garbage bearer 401; HEAD, POST, a trailing slash, `/push`, `/query`, `/labels`, `/tail`, `/`, an upper-case path, `..` and another hostname 404; `query%5Frange` and `//loki/...` 401, so they reach the route and stay behind the JWT check. The task review's findings were fixed and re-reviewed: a zero timeout turned the 504 off; the changed-signature call could change only padding bits; some values that cannot work rendered; the docs did not say https or what a private CA does; doc drift; HEAD untested and tokens passed as arguments. Decided by the user: `http` issuer and key address refused unless `audit.route.allowInsecureIssuer`; groups default `[/auditors]`. Known and documented: the caller's bearer reaches the audit Loki (Envoy Gateway v1.9.1 always forwards it); a Keycloak under a private CA cannot be used yet. Deferred minors: the https check accepts a tab or newline in the URL; no hostname length cap; an audience of only spaces; one overlong line in `configuration.md`.

## Slice 14: lgtm-pack: audit panel and alert
**Goal:** An operator sees in Grafana when events stop arriving, are set aside, or are dropped.
**Repos / branches:** lgtm-pack: `audit/14-panel` (base: audit/12-collector)
**PRs:** lgtm-pack#65 "Audit export panel and alert"
**Depends on:** Slice 8, Slice 12
**Contracts touched:** lgtm-pack audit panel and alert
**Docs updated:** `docs/architecture/contracts.md`
**Advances journeys:** 10
**Flag:** behind audit.enabled
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| render | `bash chart/tests/assert-rendering.sh` | pass |
| queries | load the dashboard in a local Grafana with the metrics present, signed in with the password from Grafana's generated Secret | every panel shows data, no query error, and each alert rule is loaded |
| flag-off | `F='--set nebariapp.enabled=false --set grafana.adminPassword=fixed'`; `helm template t chart $F \| grep -c tapas_audit`, and `diff` against the same render of Slice 12 | 0, and the only difference is Grafana's inert alerts init container (Deviations) |

### Task 21: Dashboard and alert rules
**Rating:** routine

**Files:**
- Create: `chart/dashboards-audit/nebari-audit.json`
- Modify: `chart/templates/grafana-dashboards.yaml`, `chart/values.yaml`, `chart/tests/assert-rendering.sh`

**Interfaces:**
- Consumes: the five `tapas.audit.*` metrics (check their names as Mimir stores them) and the collector's reject and failed-send counts from C7

- [ ] **Step 1:** Check in the Grafana chart 10.5.15 source and Grafana 12.4.17's docs how alert rules can be provisioned from a ConfigMap only, so that they still load after an admin changes the password in the UI (0.3.1 notes that the sidecars sign in with it, which is why dashboards are polled). Record the choice and its references. If no way works with `audit.enabled` as the only switch, add a row to `## Deviations` and ask.
- [ ] **Step 2:** Assertions: the dashboard and rules render only with `audit.enabled` (it is in its own folder because the template loads everything in `dashboards/`), both as ConfigMaps, and the dashboard has no Loki audit data source.
- [ ] **Step 3:** Panels: rows waiting, age of the oldest, failed sends, set aside, refused reads, rejects by app and rule. Alerts: oldest waiting over 5 minutes for 5 minutes, so journey 10's 10 minutes hold; set aside above 0; any reject. Each alert's text says what to run (`javo audit set-aside list`).
- [ ] **Step 4:** Run the Validation rows. Expected: pass.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

**Evidence:** run on 2026-12-21 on the working tree over Slice 12's `33b7b27` (rebased onto lgtm-pack 0.3.2), Helm v3.18.2 and v4.3.3. The queries row is the implementer's local run of the same day (fix round 1), in Docker with Grafana 13.4.0, Mimir 3.2.7, NIC's collector 0.143.0 and the audit collector 0.167.0, all removed afterwards.

| Step | Observed | Result |
|---|---|---|
| render | `bash chart/tests/assert-rendering.sh`: "All rendering assertions passed." on Helm v3.18.2 and on v4.3.3 | pass |
| queries | signed in with the generated password (`admin/admin` 401); all 6 panels returned data with no query error; all 5 rules loaded (`provenance: file`) and fired: the export alert about 9 minutes in at 180 s for 5 m; with Tapas's metrics stopped and the collector cut off from the scraper, both absence rules fired about 7 minutes after the last sample | pass |
| flag-off | with `$F`: `tapas_audit` 0; against Slice 12's render, additions only, all in Deployment `t-grafana`: init container `grafana-init-sc-alerts` (`k8s-sidecar:2.18.0`, `METHOD=LIST`, `LABEL=grafana_alert`, no Grafana API settings), its mount, Grafana's mount of `sc-alerts-volume` at `/etc/grafana/provisioning/alerting`, and that emptyDir. It runs as `t-grafana`, which ClusterRole `t-grafana-configmaps` already lets get, list and watch ConfigMaps, so a default install's Grafana still starts. The plain command fails on `nebariapp.hostname` (as Slices 11 to 13) | pass |

**Checkpoint review:** none from `fable-reviewer`: the slice's one task is `routine`. Task review: spec and quality passed; its two Important findings were fixed and re-reviewed. The alerts read no data as OK, so a dead Tapas or a scraper that never matches NIC's pods was silent: two absence rules now fire when Tapas's export metrics or the audit collector's metrics stop arriving (only with a source listed), and the collector's metrics carry `job="nebari-audit-collector"` so other collectors' series do not count. Grafana reads rule files only at start: documented in the steps to turn audit on (restart Grafana, confirm the rules loaded), and Slice 20's deployment check includes the restart and a rule-list query. Deferred minors: the dashboard's job-matcher assertion skips bare selectors; the absence rules can fire during a Mimir outage or right after install; the `job` mapping was checked with a static scrape target, not Kubernetes discovery (Slice 20); panel expressions are pinned by name and matcher only; one collector pod stopping while others report raises nothing. Controller fresh-eyes: the Tapas-metrics-missing rule rendered whenever any source was listed, so a deployment without a Tapas source got that alert for good; now rendered only with a source `app: tapas` (user, 2026-12-22).

## Slice 15: lgtm-pack: Keycloak as a source
**Goal:** With a Keycloak source listed, sign-ins, failed sign-ins, sign-outs and admin changes are stored as events without a username or email.
**Repos / branches:** lgtm-pack: `audit/15-keycloak` (base: audit/14-panel)
**PRs:** lgtm-pack#66 "Keycloak events in the audit store"
**Depends on:** Slice 12
**Contracts touched:** lgtm-pack audit collector: one OTLP receiver port per source with `app` a constant of the port, the record of what it rejects, Keycloak translation, Keycloak event log lines (user and admin events)
**Docs updated:** `docs/architecture/contracts.md`
**Advances journeys:** 1, 7, 12
**Flag:** behind audit.enabled
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| translation | `bash chart/tests/audit-keycloak.sh` | pass |
| flag-off | `bash chart/tests/assert-rendering.sh` | with no `format: keycloak` source: no pod log mount, no host path, no log reader |

### Task 22: Log reader, translation and delivery
**Rating:** complex

**Files:**
- Create: `chart/tests/audit-keycloak.sh`, `chart/tests/audit/keycloak-lines.txt` (made-up people only)
- Modify: `chart/templates/audit/collector.yaml`, `chart/tests/assert-rendering.sh`, `.github/workflows/test.yaml`

**Interfaces:**
- Consumes: Keycloak's event log lines as nebari-dev/nebari-infrastructure-core#819 will ship them. If that is not merged, take them from the Keycloak version it names with its event logger on, and compare again in Slice 22

- [ ] **Step 1:** Capture real lines from a local Keycloak: sign-in, failed sign-in (with a username that does not exist), sign-out, adding a person to a group and removing them. Replace names and emails with markers.
- [ ] **Step 2:** Write the script's cases: each line gives the action, subject, object, IP and outcome the spec names; no marker is stored; a line that is not an event is ignored; a pod in another namespace printing the same line is not read; while the stand-in refuses the connection or answers 503 for longer than the exporter's default retry limit, nothing is lost; after a collector restart nothing is repeated or skipped; a 500 or 400 drops that line, counts it, and the next ones are stored.
- [ ] **Step 3:** Run. Expected: FAIL. Implement the log reader for that namespace's path only, the position store on a host path, the translation and the unlimited retry. 0.3.1's role checks still pass with a Keycloak source listed. Expected: PASS.
- [ ] **Step 4:** Add an alert on dropped Keycloak lines beside Slice 14's.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

**Evidence:** run on 2026-12-22 on the working tree over Slice 14's `4fbd6fa`, Helm v3.18.2 and v4.3.3, in Docker with the audit collector's image 0.167.0, Loki 3.7.11 and Grafana 13.4.0; all containers removed afterwards.

| Step | Observed | Result |
|---|---|---|
| translation | `bash chart/tests/audit-keycloak.sh`: exit 0. 19 of 19 events stored with the fields each line names; 25 other lines ignored; 3 lines in an unknown format counted as `keycloak.unparsed`; other namespaces, another pod, a sidecar and the kubelet's temporary file not read. 50 personal-data markers looked for, 0 found in the store or the reader's log. A restart repeated and skipped nothing. 367 s without the audit Loki, with a reader restart in the middle: every line stored once, and the stuck alert fired at 343 s. 500 and 400 dropped that event only and counted it; 429, 502 and 504 were retried | pass |
| flag-off | `bash chart/tests/assert-rendering.sh`: "All rendering assertions passed." on both Helm versions. With no `format: keycloak` source the render is byte-identical to Slice 14's on both (defaults, `audit.enabled`, two v1 sources) | pass |
| alert rules (added) | Grafana 13.4.0 starts with the rendered file and lists all 10 rules, the five for Keycloak among them | pass |

**Checkpoint review:** `fable-reviewer`, 2026-12-22: nothing blocks; two minors, both documented. A backlog in two files on one node with lines over 24 h apart is partly refused (confirmed against the real audit Loki: 300 of 600 lines), so the dropped alert can fire once when the source is first listed. With Keycloak on several nodes, one node's reader that is down raises no alert while another's works. Its undeclared deviations are rows below. The task reviews took five fix rounds; the main finds were a stuck reader and a reader with no log to read, both silent, and an alert uid over Grafana's 40 characters, which stopped Grafana from starting. Grafana must be restarted after a keycloak source is added, or its five alerts do not exist (documented).

**Follow-ups:** the export dashboard does not show the Keycloak reader, though the dropped alert names it; an alert for one node's reader being down; a CI job that loads the alert rules in Grafana; `assert-rendering.sh` does not check yq's version. **For Slice 22:** restart Grafana after listing Keycloak, expect the dropped alert once, confirm events arrive from every Keycloak node, and check the JSON log format.

## Slice 16: Tapas: a client for the audit route
**Goal:** Tapas can read the audit store through the route, a window at a time, without hiding a changed event.
**Repos / branches:** tapas: `audit/16-lokiread` (base: audit/10-set-aside)
**PRs:** tapas#494 "Client for the audit route"
**Depends on:** Slice 4, Slice 6, Slice 9
**Contracts touched:** `authn.AuditRequest` (a seventh constructor of `agenttoken.Request`), Config section `audit`
**Docs updated:** `docs/architecture/contracts.md`
**Advances journeys:** 2, 6
**Flag:** behind audit.page.enabled
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| client | `go test ./internal/audit/lokiread/... ./internal/gateway/authn/... ./internal/config/... -run 'Audit\|Client'` | pass |
| flag-off | `grep -rn 'lokiread\.' internal --include='*.go' --exclude='*_test.go' --exclude-dir=lokiread` | only `wiring.go`, which builds no client without `audit.read.url` |

### Task 23: `authn.AuditRequest` and the read config
**Rating:** complex

**Files:**
- Modify: `internal/gateway/authn/agentaccess.go`, `internal/config/config.go`, `internal/cli/wiring/wiring.go`, `deploy/helm/javo/values.yaml`
- Test: beside each

**Interfaces:**
- Produces: `func AuditRequest(ctx context.Context, service string) (agenttoken.Request, error)`; `AuditCfg.Read{URL, Service}`, with `Service` defaulting to `audit`

- [ ] **Step 1:** Tests: a browser session gives kind `session` and scope `read-write`; an app token, job token, personal token and no person each give `ErrNoSession`. Config: `audit.read.url` with a bad form, with `agentTokens.enabled` false, or with no service of that name fails naming the key; empty checks nothing.
- [ ] **Step 2:** Run, expect FAIL; implement as `ApprovalRequest` is; run, expect PASS.

### Task 24: `lokiread.Client`
**Rating:** complex

**Files:**
- Create: `internal/audit/lokiread/lokiread.go`, `internal/audit/lokiread/lokiread_test.go`

**Interfaces:**
- Consumes: `audit.Event`
- Produces: `Client`, `Query`, `Cursor`, `Item`, `Page`, `Events`, `Admitted`, `ErrForbidden`, `ErrUnauthorized`, `ErrTimeout`, `ErrUnavailable`, as the spec's types and signatures give them

- [ ] **Step 1:** Write the cases of the test row "Audit route client" against an `httptest` Loki stand-in that filters by time range and limit. Add: 5 events in one millisecond across a page boundary come back once each; the exact LogQL for each filter and for all together; a filter value that breaks the format's pattern returns an error before any request; a redirect is not followed; the answer is capped at 4 MiB; an entry that does not parse is skipped and counted, and the page still returns.
- [ ] **Step 2:** Run `go test ./internal/audit/lokiread/`. Expected: FAIL.
- [ ] **Step 3:** Implement. Only `app` goes in the stream selector; every other filter is a structured metadata match with the value quoted by `strconv.Quote`. `Window` and `Budget` take the values C9 settled. `Admitted` asks for `limit=1` over one second.
- [ ] **Step 4:** Run with `-race`. Expected: PASS.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

**Evidence:** run on 2026-12-22 on the working tree over Slice 10's `a2ad43f3`.

| Step | Observed | Result |
|---|---|---|
| client | the row's `go test`, with `-race`: `ok` for `lokiread`, `authn` and `config` | pass |
| flag-off | the row's `grep`: two lines, both in `internal/cli/wiring/wiring.go`; the client is built only with `audit.read.url` set | pass |
| suites | `make test` and `make test-local`: exit 0; `go vet ./...` clean | pass |
| real Loki (added) | Loki 3.7.11 in Docker: 17 events, 14 of them at one timestamp, paged back once each at limits 1, 2, 3 and 50 | pass |

**Checkpoint review:** `fable-reviewer`, 2026-12-22: nothing blocks. One minor: a read with no start date stops at 366 days even where the store keeps more; stated in the `Config section audit` contract, and Slice 17 puts it in the admin docs. Its undeclared deviations are rows below. The task reviews found no Critical or Important issue. The audit route itself (Envoy, a real token) is not tested here; Slice 20 does that.

## Slice 17: Tapas: the API reads the audit store
**Goal:** An auditor gets events of every application from the API, and a Tapas admin who is not one still gets Tapas's own.
**Repos / branches:** tapas: `audit/17-platform-read` (base: main; slices 1 to 16 merged on 2026-12-22)
**PRs:** tapas#495 "Audit events API over the audit route"
**Depends on:** Slice 9, Slice 16
**Contracts touched:** `GET /api/audit/events`, `GET /api/audit/access`
**Docs updated:** `docs/architecture/contracts.md`
**Advances journeys:** 2, 4
**Flag:** behind audit.page.enabled
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| api | `go test ./internal/gateway/audit/... ./internal/gateway/... -run Audit` | pass |
| flag-off | `go test ./internal/gateway/audit/... -run 'Audit.*/page_off'` | both operations answer 404 and nothing is asked of the route |

**Evidence (2026-12-22):**
| Step | Result |
|---|---|
| api | pass, also with `-race` |
| flag-off | pass |
| running gateway | `javo local` built with the page on: `GET /api/audit/events` 200 with `source` and items, `GET /api/audit/access` `{"show":true,"reason":"admin"}`, `scope=platform` 403 with no route configured; built with the page off: all three 404, `info.audit` false; signed out: 401 |
| suites | `make test` (Postgres included), `make test-local`, `go vet ./...`, `make docs`, the UI typecheck and all 153 UI test files pass; the UI suite had 5 timeouts in a first run beside `make test`, none in a second |
| not checked | the real audit route with a real token (Slice 20) |

**Checkpoint review:** (Fable, 2026-12-22) nothing that blocks. One minor: `scope=platform` with no `audit.read.url` is 403 `AuditNotAllowed`, also to a Tapas admin, so the page (Slice 18) leaves `scope` out. Five differences it found are in the Deviations table. Task reviews: Task 25 had one important finding (a subject the format refuses gave 502, which said that the username exists) and 5 minor, all fixed; Task 26 had 4 minor, all fixed.

### Task 25: `auditReader` and `scope=platform`
**Rating:** complex

**Files:**
- Create: `internal/gateway/audit_reader.go`, `internal/gateway/audit_reader_test.go`
- Modify: `internal/gateway/audit/audit.go`, `internal/gateway/server.go`, `internal/reasons/messages.go`

**Interfaces:**
- Consumes: Tasks 23 and 24, `agenttoken.Broker.Token`
- Produces: `audit.Platform`; `func newAuditReader(cfg Config) audit.Platform`, nil with no `audit.read.url`; messages `MsgAuditSignInAgain`, `MsgAuditPlatformSessionOnly`, `MsgAuditRouteTimeout`, `MsgAuditRouteFailed`

- [x] **Step 1:** Write the cases of the test row "Platform read" for the events operation: what each person gets when the route answers, refuses, times out or fails, and when the broker has no token, with the exact status, code and `notice` of the spec; `scope=platform` with an API token is 403; `pending`, `oldestPending` and `setAside` come with `source: platform`; each refusal is counted once by outcome. Names: by subject for every app, by `people.id` for `app` `tapas`, an unknown subject shows its ID, and an old subject is not given the name of a new person with the same username.
- [x] **Step 1b:** Add the field `Waiting func(context.Context) (audit.Stats, error)` to `audit.API` in `internal/gateway/audit/audit.go` and wire it in `internal/gateway/server.go` to `db.AuditExport().Stats`, as the spec's DI tree gives it; `pending`, `oldestPending` and `setAside` come from it. Slice 9 left it out, since the API had no use for it yet (Deviations, Slice 9).
- [x] **Step 1c:** From Slice 16: the client has no error value of its own for a bad filter, so check the filters for the 422 before calling it; a store that keeps more than 8784h needs an explicit `From` (say so in `admin/audit.md`, with a section on `audit.read.*`); HTTP tracing on the client would put filter values in span URLs; `Seen` grows with events at one timestamp (about 25 bytes each in the URL), so settle what a cursor too long for a URL answers.
- [x] **Step 2:** Run, expect FAIL; implement in the order of the spec's call stack; run, expect PASS. Run `make openapi` and `pnpm gen:api`.

### Task 26: `GET /api/audit/access`
**Rating:** complex

**Files:**
- Modify: `internal/gateway/audit/audit.go`, `internal/gateway/audit_reader.go` and their tests

**Interfaces:**
- Produces: `AuditAccess{Show, Reason}`; `Platform.Admitted` kept per person for 5 minutes, with only an answer kept

- [x] **Step 1:** Write the access cases of the test row "Platform read", plus: the cache is keyed by person, holds a bounded number of people, and drops expired ones; two calls at once for one person make one request.
- [x] **Step 2:** Run, expect FAIL; implement; run with `-race`, expect PASS.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 18: Tapas UI: the page for auditors
**Goal:** An auditor finds the page and understands what it shows when events are late, changed, slow to search or out of reach.
**Repos / branches:** tapas: `audit/18-auditor-page` (base: audit/17-platform-read). Built by Johnny Bouder (`jbouder`), not by subagents: when Slice 17 has a PR, comment on #369 that it is ready; the Checkpoint reviews the PR. The Audit tab is an `ADMIN` entry in `sections.tsx` (Deviations, Slice 5). Admin shows only a banner to a person who is not a Tapas admin: this slice lets an admitted auditor (`/api/audit/access` answers `show: true`, `admitted`) into Admin with only the Audit tab, and changes nothing for anyone else (user, 2026-12-21)
**PRs:** tapas#497 "Audit page over every application"
**Depends on:** Slice 5, Slice 17
**Contracts touched:** none
**Docs updated:** `site/src/content/docs/admin/audit.md`
**Advances journeys:** 2, 3, 4, 6
**Flag:** behind audit.page.enabled
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| ui | `cd ui && pnpm typecheck && pnpm test` | pass |
| flag-off | `cd ui && pnpm test AdminAudit -t 'page off'` | no entry, and `getAuditAccess` is never called |

### Task 27: Entry, notices and conflict marks
**Rating:** routine

**Files:**
- Modify: `ui/src/features/settings/sections.tsx`, `ui/src/features/settings/admin/Admin.tsx`, `ui/src/features/settings/admin/AdminAudit.tsx`, `ui/src/features/settings/admin/AdminAudit.test.tsx`, `ui/src/features/settings/admin/queries.ts`

**Interfaces:**
- Consumes: `getAuditAccess`, and `source`, `notice`, `searchedTo`, `conflict` from the events answer

- [ ] **Step 1:** Write the rest of the test row "UI", plus: a person who is no admin and is admitted sees the entry and no other admin page; the entry is hidden for each other reason; opened directly, the page shows that reason's message; an empty page with `next` says how far the search got and offers to keep looking; two versions of an event are marked across two pages; the app filter; the `operation`, `outcome`, `count` and `bytes` lines in an expanded event, each shown only when the event has it (Slice 6 added them to the API).
- [ ] **Step 2:** Run, expect FAIL; implement; run, expect PASS. Take screenshots of each notice for the PR.
- [ ] **Step 3:** Extend the admin doc: who is an auditor, what `conflict` means and the honest case that also causes it, and the limits named in the spec.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

**Evidence:** run on 2026-12-22 on main at `d248861e`, after the merge.
| Step | Result |
|---|---|
| ui | `pnpm typecheck` passes. `pnpm test`: 1806 passed, 1 skipped, 1 timed out: "writes the cron for each kind of schedule" in `jobs.test.tsx`, a file this slice does not touch, which passed twice when run alone |
| flag-off | pass (3 tests): no Audit tab, and `getAuditAccess` is never called |
| not checked | the page in a browser; `tools/layout-check.mjs` since the filter bar was added; the notices have no screenshots in the PR; the real audit route with a real token (Slice 20) |

**Checkpoint review:** (the controller, reading the merged UI code and docs against Task 27) nothing to fix. An admitted auditor who is no admin gets the Audit page alone, `scope` is never sent, a failure partway keeps the events loaded, and two versions of an event are marked across loaded pages. Its differences are in the Deviations table.

## Slice 19: Deployment: storage, Keycloak group and the audit audience
**Goal:** The deployment has the bucket, the identity, the auditor group and the token audience that audit logging needs, with nothing using them.
**Repos / branches:** deployment repo: `audit/19-prerequisites` (base: main)
**PRs:** deployment#19 "Audit logging prerequisites"
**Depends on:** Slice 11, Slice 13
**Contracts touched:** Keycloak group `auditors`, client `audit`, client scope `audit-audience`, Object storage and the identity that may use it gain the audit Loki's, Audit audience (`agentTokens.services[audit]`, `audit.read.service`, the route's `audience`)
**Docs updated:** `docs/architecture/contracts.md` and the patterns document of the deployment repo (deployment repo: Keycloak objects the packs need are made by its setup script, each looked up before it is created, printing no secret)
**Advances journeys:** none (rationale: prerequisites; nothing reads them yet)
**Flag:** n/a (rationale: no audit component is deployed and no flag is set)
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| plan | the infrastructure plan, read by the user before it is applied | adds the bucket and the identity, changes and destroys nothing |
| token | C11's exchange against the deployment's Keycloak, by the user | `aud` holds `audit`, `groups` present; claim names only are recorded |
| unchanged | sign in to Tapas and use an agent | works as before |

### Task 28: Prerequisites
**Rating:** complex

**Files:**
- Modify: in the deployment repo: the infrastructure, the Keycloak setup, Tapas's values (`agentTokens.services`), its contracts

- [ ] **Step 1:** Read what the deployment has today and compare it with what the plan expects. Report differences before changing anything.
- [ ] **Step 2:** Write the changes: the bucket and identity named after the audit Loki's ServiceAccount; group `auditors`; client `audit` with every flow off; scope `audit-audience`, Optional and never Default, whose groups mapper sends full group paths (`full.path` on), since the route matches `/auditors` only (Slice 13, user 2026-12-21); the `audit` service. Each Keycloak object is looked up before it is created.
- [ ] **Step 3:** Show the diff and the infrastructure plan. **STOP** for the user's go-ahead. The user applies the infrastructure and chooses who is in `auditors`.
- [ ] **Step 4:** Run the Validation rows with the user. Roll back by reverting the PR; the bucket is empty.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

**Evidence:** run on 2026-12-22. The PR is merged and the infrastructure applied.
| Step | Result |
|---|---|
| plan | pass: 10 to add, 0 to change, 0 to destroy, all for the audit bucket and its identity. Applied from a saved plan; a fresh plan then showed no changes |
| setup | the setup job ran once on the deployment and passed: it created only the group, the client, the scope and its two mappers, and the group has 0 members |
| token | pass, 2026-12-23: on the deployment, the access token evaluated for an auditor with `audit-audience` has `audit` in `aud` and `/auditors` in `groups`. On a throwaway Keycloak 26.8.1: `aud` is `audit`, and `groups` holds `/auditors` for a member only; without the scope the exchange is refused; the audiences of the other services' tokens are unchanged |
| unchanged | pass, 2026-12-23: Tapas restarted and is healthy, its site answers, and a person signed in and an agent answered |

**Checkpoint review:** `fable-reviewer`, 2026-12-22: nothing blocks. One minor finding, fixed: a group that already existed would have been taken over with its members unseen, so the job's readback now prints how many members it has. Its undeclared deviations are rows below. The task review's four findings were in the docs and are fixed.

## Slice 20: Deployment: dark deploy, turn on, walk the journeys
**Goal:** Auditors on a real deployment read Tapas's events from the audit store, and an outage loses none.
**Repos / branches:** deployment repo: `audit/20-turn-on` (base: main)
**PRs:** deployment#20 "Turn on audit logging"
**Depends on:** Slice 3, Slice 10, Slice 14, Slice 18, Slice 19
**Contracts touched:** Audit export address (`config.audit.export.url` in Tapas's values; the `port` of Tapas's entry in `audit.sources` in lgtm-pack's values)
**Docs updated:** `docs/architecture/contracts.md` and the runbook of the deployment repo
**Advances journeys:** 2, 3, 4, 5, 6, 7, 8, 9, 10, 12
**Flag:** dark audit.page.enabled, dark audit.export.enabled, dark audit.enabled, flips audit.enabled, flips audit.export.enabled
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| flag-off | deploy the releases with every flag off | no new pod, route or policy; no Audit entry; both operations 404; the shared Loki, Grafana and sign-in work as before |
| flag-on | turn on one step at a time, as below | each step's check passes before the next |
| startup | from Slices 11 and 12: restart the audit Loki, then the audit collector, while a pod their policies refuse keeps trying their ports | never connected |
| alerts | from Slice 14: after turning `audit.enabled` on, restart Grafana and list its alert rules; query Mimir for `otelcol_process_uptime{job="nebari-audit-collector"}` and `tapas_audit_export_oldest_age` | all 5 audit rules loaded; both series present, so NIC's collector scrapes the audit collector under Kubernetes discovery and the absence rules stay quiet |
| journeys | journeys 4, 5, 6, 7, 8, 9, 10 and 12 as their Check method says | evidence in the Journeys table, with people's names and hostnames removed |

"Flips" means the two permanent install options stay on in this deployment. Their chart defaults stay off (Q59).

### Task 29: Deploy dark, then turn on
**Rating:** complex

**Files:**
- Modify: in the deployment repo: both values files, the runbook

- [ ] **Step 1:** Show the user the whole sequence and its rollback. Each step below needs its own go-ahead.
- [ ] **Step 2:** Deploy the new Tapas and lgtm-pack releases with every flag off. Record the migration's time against C12. Run the flag-off row.
- [ ] **Step 3:** lgtm-pack `audit.enabled`, with Tapas's source and port. Check: Loki ready, its volume bound, `/config` as C1, only the audit collector and the gateway connect.
- [ ] **Step 4:** Tapas `audit.export.enabled` and its URL. Check: the waiting count falls to 0, nothing is set aside, and the backlog since the migration is stored.
- [ ] **Step 5:** Tapas `audit.page.enabled` and `audit.read.url`. Check: an auditor, a Tapas admin who is not one, and an ordinary user each see what they should.
- [ ] **Step 6:** Rollback is the flags in reverse. Turning export off loses nothing: rows wait.

### Task 30: Walk the journeys
**Rating:** complex

**Files:**
- Modify: this plan (Evidence column)

- [ ] **Step 1:** Run journeys 4, 5, 6, 8 and 9 as written. Journey 9 uses a test pod in a scratch namespace listed as a source, and is removed afterwards.
- [ ] **Step 2:** Journeys 7 and 10 together, at a time the user picks: scale the audit Loki to 0 for an hour while people work. The alert shows within 10 minutes. Afterwards the IDs for that hour match, once each.
- [ ] **Step 3:** Journey 12's marker run with a test account, then search the audit store for every marker.
- [ ] **Step 4:** Report each row as passed, failed or not run. A failed row stops the slice.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

**Evidence:** run on the deployment on 2026-12-23, with lgtm-pack 0.4.2 and Tapas 0.5.50 to 0.5.56. Each step was its own merged PR there.
| Step | Result |
|---|---|
| flag-off | both releases ran with every flag off first: no audit object was made, and logs, metrics, traces and Grafana worked as before. Not recorded on the deployment: no Audit entry and the two operations' 404 (automated tests cover both), and the migration's time |
| flag-on | audit Loki, export and page turned on in that order, each checked before the next. The events since the migration were sent and stored, none waiting. One was set aside: Tapas wrote the object kind `gap-report`, which the format refuses. Fixed in #513, resent and stored |
| startup | pass: a refused pod tried the audit Loki and all 6 collector pods 4 times a second while they restarted, and none of 3,360 attempts connected. In the first 2 seconds 44 attempts reached the new pods, where nothing listened yet; the programs start after a 10 second wait, and by then the rules were active |
| alerts | the missing-metrics alert fired between turning the audit Loki on and turning export on, and cleared then; the outage alert fired and cleared (journey 10). All 5 audit rules are loaded, and both series are in Mimir |
| journeys | 4, 5, 6, 9 and 10 passed; 7 and 12 passed for Tapas's events; 8 is half done (Evidence column). 2 and 3 were not walked here: they rest on the automated tests and Slice 1's timing |

**Found on the way:** Argo CD starts no new sync while one waits for a pod that cannot start, so the change that ended the outage test had to be helped by cancelling the waiting sync (nebari-dev/nebari-infrastructure-core#855). The Audit page shows a person's ID under Object when the event is about reading the audit log (#517).

## Slice 21: Tapas: blank the file paths in old audit rows
**Goal:** No audit row holds a file path, however old.
**Repos / branches:** tapas: `audit/21-blank-paths` (base: main)
**PRs:** tapas#21 "Blank file paths in existing audit rows"
**Depends on:** Slice 20
**Contracts touched:** Audit rows of kind `file` (`file.read`, `file.save`, `file.create`, `file.upload`) (implicit)
**Docs updated:** `docs/architecture/contracts.md`, `site/src/content/docs/admin/upgrades.mdx`
**Advances journeys:** 12
**Flag:** n/a (rationale: a one-time data change, accepted by the user in Q7)
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| both engines | `JAVO_TEST_DB=sqlite go test ./internal/store/... -run Migrat` and `make test-postgres` | pass |
| deployment | after the upgrade, count rows of kind `file` with a name | 0 |

### Task 31: The migration
**Rating:** complex

**Files:**
- Create: `internal/store/migrations/<next>_audit_blank_paths.sql`
- Test: the store's migration tests

- [ ] **Step 1:** Test: rows of kind `file` from before lose `object_name` and keep every other column, export state included; rows of other kinds are unchanged; running on an empty table works.
- [ ] **Step 2:** Write `UPDATE audit_events SET object_name = '' WHERE object_kind = 'file' AND object_name <> ''`. The down step does nothing and says so, because the paths are gone. Run. Expected: PASS.
- [ ] **Step 3:** Say in the upgrade notes that it cannot be undone and that database backups from before still hold the paths.
- [ ] **Step 4:** **STOP.** Ask the user before this merges and again before it reaches the deployment.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

**Evidence:** run on 2026-12-23.
| Step | Result |
|---|---|
| both engines | pass: the migration tests and the store, audit and gateway audit tests on SQLite, and `make test-postgres`. The new test fails without either statement |
| cost | one scan of the table for each statement; the first version, with one statement, took 0.3 s on SQLite and 1.8 s on a test Postgres for 300,000 rows |
| deployment | not run yet: count the rows of kind `file` with a name after the upgrade |

**Checkpoint review:** `fable-reviewer`, 2026-12-23: nothing blocks. Two minor: an old gateway that still runs during an upgrade from 0.5.46 or earlier can write a path afterwards, and the database's files can hold remnants until a `VACUUM`. Both are in the upgrade notes.

## Slice 22: Deployment: Keycloak events on
**Goal:** Auditors see sign-ins and Keycloak admin changes beside Tapas's events.
**Repos / branches:** deployment repo: `audit/22-keycloak` (base: main)
**PRs:** deployment#22 "Keycloak events in the audit store"
**Depends on:** Slice 15, Slice 20
**Contracts touched:** Keycloak event log lines (user and admin events)
**Docs updated:** `docs/architecture/contracts.md` of the deployment repo
**Advances journeys:** 1, 7, 12
**Flag:** n/a (rationale: Keycloak is on by being listed as a source, Q69)
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| blocked by | nebari-dev/lgtm-pack#41 and nebari-dev/nebari-infrastructure-core#819 | both released and deployed |
| journeys | journey 1, and the Keycloak halves of 7 and 12 | evidence in the Journeys table |

### Task 32: List Keycloak as a source
**Rating:** complex

**Files:**
- Modify: in the deployment repo: lgtm-pack's values

- [ ] **Step 1:** Confirm that Grafana sign-in is restricted on the deployment. If it is not, stop: raw Keycloak lines with emails and IP addresses also reach the shared Loki (decision 12).
- [ ] **Step 2:** Compare the released event lines with `chart/tests/audit/keycloak-lines.txt`. A difference goes back to lgtm-pack as a fix first.
- [ ] **Step 3:** Show the change, get the go-ahead, deploy, run the Validation rows.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 23: Tapas: the Audit page on by default
**Goal:** Every install shows its admins the Audit page without setting anything.
**Repos / branches:** tapas: `audit/23-page-default` (base: main)
**PRs:** tapas#23 "Audit page on by default"
**Depends on:** Slice 20
**Contracts touched:** Config section `audit`, Chart values `config.audit.*`
**Docs updated:** `docs/architecture/contracts.md`, `site/src/content/docs/admin/audit.md`, `site/src/content/docs/admin/upgrades.mdx`
**Advances journeys:** 11
**Flag:** flips audit.page.enabled
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| default | a default install with no audit config | an admin lists, filters and pages Tapas's own events (journey 11) |
| off | the same with `audit.page.enabled: false` | as Slice 4's flag-off row |

### Task 33: Flip the default
**Rating:** routine

**Files:**
- Modify: `internal/config/config.go`, `deploy/helm/javo/values.yaml`, the docs; tests that assert the default

- [ ] **Step 1:** Change the default's test first: an unset key is on, an explicit `false` is off. `Enabled` must tell unset from false, so follow how the config already does that for another default-on key. Run, expect FAIL; implement; run, expect PASS.
- [ ] **Step 2:** Announce in the upgrade notes that `GET /api/admin/audit` goes in the next release, with the replacement `GET /api/audit/events?scope=tapas`, which takes the same API tokens.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

**Evidence:** run on 2026-12-23.
| Step | Result |
|---|---|
| default | pass: a default `javo local`, with no audit setting, gave its admin the Audit page; 33 events in pages of 2 came back once each, newest first, and the action filter matched. A signed-out caller got 401 |
| off | pass: automated tests of the config, the chart and the gateway with an explicit `false` |

## Slice 24: Tapas: remove the page flag and the old audit route
**Goal:** There is one audit API and no temporary flag.
**Repos / branches:** tapas: `audit/24-cleanup` (base: main)
**PRs:** tapas#24 "Remove the audit page flag and GET /api/admin/audit"
**Depends on:** Slice 23
**Contracts touched:** `GET /api/admin/audit`, Config section `audit`, Chart values `config.audit.*`, `GET /api/info` `Info` gains `audit`
**Docs updated:** `docs/architecture/contracts.md`, `site/src/content/docs/admin/audit.md`, `site/src/content/docs/admin/upgrades.mdx`
**Advances journeys:** 11
**Flag:** removes audit.page.enabled
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| gone | `grep -rn 'adminAuditLog\|AuditPageOff\|page.enabled' internal ui/src deploy site/src` | no output |
| all | `make test && make test-local && cd ui && pnpm typecheck && pnpm test` | pass |

### Task 34: Remove both
**Rating:** routine

**Files:**
- Delete: `internal/gateway/admin/audit.go` and its tests
- Modify: `internal/store/audit.go` (`List` and its query, when nothing else uses it), `internal/config/config.go`, `internal/gateway/audit/audit.go`, `internal/gateway/authn/tokens.go` (`Info.Audit`), `internal/reasons/messages.go`, the UI's use of `info.audit`, the chart, the docs

- [ ] **Step 1:** Ask the user whether a script or another tool still calls `GET /api/admin/audit`, and wait for a release to have carried Slice 23's notice.
- [ ] **Step 2:** Check that a config file that still has `audit.page` loads or fails as removed keys do today, and say which in the upgrade notes.
- [ ] **Step 3:** Remove, regenerate the client, run the Validation rows. Expected: pass.
- [ ] **Step 4:** Walk every row of the Journeys table with fresh evidence, or the user's waiver, before the epic is called done.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 25: lgtm-pack: chart dependencies current
**Goal:** Every chart lgtm-pack depends on is at its newest release, taken from where it is maintained now, and an install of 0.3.1 upgrades to it with nothing lost.
**Repos / branches:** lgtm-pack: `audit/25-deps` (base: main)
**PRs:** lgtm-pack#25 "Bump chart dependencies to current"
**Depends on:** Slice 1
**Contracts touched:** The shared Loki, Promtail, the override of NIC's collector and Grafana's data sources (the Loki chart, its version and its repository)
**Docs updated:** `docs/architecture/contracts.md`, `docs/src/content/docs/configuration.md` (the subchart table)
**Advances journeys:** none (rationale: maintenance; it merges before Slices 11 and 12, which rebase onto it)
**Flag:** n/a (rationale: a dependency update changes every install's render; the upgrade row proves an install of 0.3.1 keeps working)
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| render | `helm dependency update chart && bash chart/tests/assert-rendering.sh` | pass |
| versions | `helm show chart <repo>/<chart>` for each dependency, against `chart/Chart.lock` | each the newest release of the repository that maintains it on the day; Promtail unchanged |
| upgrade | kind, scratch namespace: install 0.3.1 with `dev/values.yaml`, push a log line to the shared Loki, then `helm upgrade` to this branch | every pod Ready; the line reads back; Grafana, Tempo and Mimir answer their ready checks |

Grafana Labs moved its open-source charts to `grafana-community/helm-charts` (the old charts' READMEs: updates there after 2026-01-30). The Grafana and Tempo charts in `grafana/helm-charts` are marked deprecated, and from 7.1 the `grafana/loki` chart is the chart for Grafana Enterprise Logs; the open-source Loki chart is `grafana-community/loki`. On 2026-12-21: grafana 15.5.0, tempo 3.2.2 and loki 22.5.0 (22.6.0 by the end of the day) from grafana-community; mimir-distributed 6.2.3 from grafana; kube-state-metrics 9.2.0 and prometheus-node-exporter 6.0.1 from prometheus-community. Promtail stays: lgtm-pack#35 removes it.

### Task 35: Bump the dependencies
**Rating:** complex

**Files:**
- Modify: `chart/Chart.yaml`, `chart/Chart.lock`, `chart/values.yaml`, `dev/values.yaml` when a key moves, `chart/tests/assert-rendering.sh`, `docs/architecture/contracts.md`, `docs/src/content/docs/configuration.md`

- [ ] **Step 1:** For each dependency, read the upstream changes between the pinned and the new version (changelog, upgrade notes, a diff of `values.yaml`), and list every breaking change that touches a value this chart sets or an object it relies on, with a versioned link. Tempo 2.9 to 3.1 and Loki 3.6 to 3.7 are new application versions: list their upgrade notes too.
- [ ] **Step 2:** Add assertions for what must survive the bump: the existing ones, plus the repository of each dependency. Run. Expected: ASSERT FAIL on the repositories.
- [ ] **Step 3:** Bump, moving values whose keys changed. Expected: pass. Record in the contract the shared Loki's new chart and version.
- [ ] **Step 4:** Run the Validation rows.

After it merges, Slice 11 rebases: the audit Loki moves to `grafana-community/loki` on a version other than the shared Loki's, since one chart version listed twice renders Loki's rollout-operator (helm/helm#11484), with the alias order and the helper checksums reviewed again; its image follows the shared Loki's. The condition's second key, `lokiAudit.enterprise.enabled`, no longer exists in the community chart, so without a new second key a `--reuse-values` upgrade turns the audit Loki on: pick one that exists and is false in that chart, and test it with 0.3.1's `values.yaml` passed as `-f` (Slice 25 checkpoint, C1). The audit Loki gets `abort_if_cluster_join_fails: false` too, and its policy keeps admitting itself on 7946. Slice 11 writes the shared Loki's new chart, repository and version into `docs/architecture/contracts.md`, which it creates. Before Slice 11 merges, Slice 1's Loki checks (retention, the delete API off, the query length, and an entry dropped only when its time and body both repeat) run again on Loki 3.7.11 (C2). Slice 12's Task 19 runs against the new Loki image.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

**Evidence:** run on 2026-12-21, lgtm-pack main at `99b5d0f` (0.3.1), Helm v3.18.2.

| Step | Result | Status |
|---|---|---|
| render | `bash chart/tests/assert-rendering.sh`: `All rendering assertions passed.`; the docs site builds (11 pages) | pass |
| versions | `helm search repo` against `chart/Chart.lock`: grafana 15.5.0, tempo 3.2.2, loki 22.6.0 (grafana-community); mimir-distributed 6.2.3 (grafana); kube-state-metrics 9.2.0, prometheus-node-exporter 6.0.1 (prometheus-community); each the newest; Promtail 6.17.1 unchanged | pass |
| upgrade | kind `lgtm-deps` (Kubernetes 1.37), namespace `t35`, `dev/values.yaml` with `otelCollectorOverrides.enabled=false` and a stand-in for the OIDC client Secret the Nebari operator would make: 0.3.1 installed; a log line pushed (204) and a trace sent to Tempo (200), both read back; Tempo flushed as the upgrade notes say; `helm upgrade` to the branch deployed in 64s. Four minutes later: every pod Ready with 0 restarts (Loki 3.7.11, Tempo 3.1.2, Mimir 3.2.7, Grafana 13.4.0); no `failed to join memberlist` line; the log line and the trace read back; Loki, Tempo and Mimir `/ready` 200; Grafana health `database: ok`, admin sign-in 200, data sources at the same URLs; Promtail still ships to Loki. Cluster deleted | pass |

**Checkpoint review:** no blocking finding. C1: the community Loki chart has no `enterprise` key, so Slice 11's second condition key stops working on its rebase; carried to the rebase note above. C2: Slice 1's Loki checks were run on 3.6.5 and Loki 3.7 changes how parsed labels and structured metadata meet; they run again on 3.7.11 before Slice 11 merges (rebase note). C3: the chart version was still 0.3.1, so main would hold a 0.3.1 that differs from the released one: set to 0.4.0 (user, 2026-12-21); the Promtail removal moves to 0.4.1 and 0.5.0. C4 and C5: docs that still named the old Loki objects and `SingleBinary`, and two changes the upgrade notes left out (Tempo's OpenCensus port 55678 is gone; node-exporter excludes some mounts and filesystem types): fixed. C6: distributed Mimir was rendered but not upgraded on a cluster; the PR says so. The task review's findings (Loki's join abort, the missing upgrade notes, Grafana's tag following its chart, sturdier archive checks, the dashboards) were fixed and re-reviewed.

## Deviations
| Slice | Task | Spec or plan said | What was built | Reason | User approved |
|---|---|---|---|---|---|
| 3 | 4 | Two existing test expectations change, both in `save_test.go` | Four change: also one in `archive_test.go` and one in `internal/gateway/chat_upload_test.go` | All four asserted the path the spec removes; the plan had missed two | yes, 2026-12-17 |
| 4 | 6 | JSON types named `AuditEvent` and so on | `AuditLogEvent` and `AuditLogPage`; `AuditActor`, `AuditVia` and `AuditObject` as planned | The admin route already has a type of that name, and two types of one name share one schema in the API document | yes, 2026-12-17 |
| 4 | 6 | The handler asks `authz.Decide` | The operation's own middleware asks it, before the query is checked | Otherwise a bad filter would answer 422 with the page off, or to someone who may not read events | yes, 2026-12-17 |
| 4 | 6 | `Names.Person` answers a name and whether there is one | It also answers an error, which is a 500 | A failed lookup read as "this person did nothing" | yes, 2026-12-17 |
| 4 | 6 | A filter matches the format's pattern | `action` also takes capitals | Decided plans are recorded as `ActionApplied`, `ActionRejected` and `ActionFailed`. What the export calls them is open for Slice 6 | yes, 2026-12-17 |
| 4 | 6 | No new gateway setting named | `gateway.Config.OIDCIssuer`, filled from `auth.oidc.issuer` | A subject is only a person's at one issuer | yes, 2026-12-17 |
| 4 | 6 | An item has `outcome`, `operation`, `conflict`, `count`, `bytes` and `sourceIp` | Left out for now; no task added them for Tapas's own events. Slice 6 now adds `outcome`, `operation`, `count` and `bytes` (Task 9, Step 6), since it decides which are safe to show | They come from the per-action table of Slice 6; the other two exist only for events read from the audit store | yes, 2026-12-17 |
| 4 | 6 | Two new messages | Six: also `AuditFilterInvalid`, `AuditQueryInvalid`, `AuditRangeInvalid` and `AuditCursorInvalid` | Each refusal says what to correct | yes, 2026-12-17 |
| 4 | 6 | 422 for a bad cursor, range or filter value | Also for a query that cannot be read whole: broken encoding, `;`, a parameter given twice | A filter with broken encoding was dropped without a word and everyone's events came back | yes, 2026-12-17 |
| 4 | 6 | `auditNames` looks up local accounts through `People.ByID` | It asks the store's `People` | The gateway's `People` interface has no `ByID` | yes, 2026-12-17 |
| 5 | 7 | The entry goes in `SettingsPage.tsx` | It is in `Settings.tsx` | That is where the list of settings pages is | yes, 2026-12-17 |
| 5 | 7 | The page is `/settings/audit`, an entry in Settings | It is `/admin/audit`, an `ADMIN` tab in `sections.tsx`, hidden while `info.audit` is false | Main moved every platform page into a separate Admin area (review on #377 and #386) | yes, 2026-12-21 |
| 5 | 7 | A filter by app | Not in this slice; Task 27 adds it | Only Tapas's own events can be read until Slice 17 | yes, 2026-12-17 |
| 6 | 9 | Nothing about the names of decided plans, which break the format's pattern for `action` | `plan.applied`, `plan.rejected` and `plan.failed` in the export, the API and its filter; stored rows unchanged. The `action` filter no longer takes capitals, which undoes that row of Slice 4 | One event has one name wherever a person reads it | yes, 2026-12-17 |
| 6 | 8 | No pattern for an event's own `id`, and an IP address for `source_ip` | `id` is required and has the pattern of `object.id`; `source_ip` takes no IPv6 zone | Either could hold free text | yes, 2026-12-18 |
| 6 | 8 | `time` is when it happened | It must also be after the start of 1970 | OTLP reads zero as no time | yes, 2026-12-18 |
| 6 | 9 | A connector's name is exported as `object.id` | Only when the row has the connector's ID | With none, the name is what an agent asked for, which can be any text. So a decided plan about a connector or a job, and `token.revoke_for_app`, export no `object.id`: their rows do not hold it. Slice 7 has those writers record it, before anything is exported | yes, 2026-12-18 |
| 6 | 9 | `outcome` is mapped per action | `connector.disconnect` exports `revoked`, `revoke_failed`, `revoke_unsupported` or `revoke_skipped`, not the stored words | `failed` read as a disconnect that failed, when only revoking the tokens did | yes, 2026-12-18 |
| 6 | 9 | `storetest` checks the actions before the store closes | After it closes | One connection fewer on Postgres | yes, 2026-12-18 |
| 7 | 10 | `PlanAuditor.PlanAudit` takes the request's context and looks the connector up by its short name; `plans.go` changes | Signature unchanged. `PlanAudit` reads the connector's ID that `Plan` pinned in the stored proposal, and the job's ID from the job's pin | Names the exact connector or job the person decided on; a lookup by name when it is decided could find another one made under the same name | yes, 2026-12-18 |
| 7 | 10 | `InsertAudit` gains `actor_app_id`; `audit.Stats` in `internal/audit/export.go` | `InsertAudit` is unchanged; `SetAuditActorApp`, in the same transaction, records the app's ID on a trusted agent's row. `Stats` is in `internal/audit/stats.go` | With the column in the insert, three backup tests that run today's store on a schema from before 00041 failed. `export.go` comes with Slice 8 | yes, 2026-12-18 |
| 8 | 11 | `Sender` answers `ErrRefused` or any other error | Any other failure wraps a new `audit.SendError{Status}`; the exporter logs only that status | The sender's error text can hold what the pipeline answered, which can hold event values | yes, 2026-12-18 |
| 8 | 11 | Files `export.go` and `export_test.go` | Also `Makefile`: `./internal/audit/...` in `DB_PACKAGES` | Its tests use a real store, so `make test-db` runs them | yes, 2026-12-18 |
| 8 | 12 | `go.opentelemetry.io/proto/otlp` is the one dependency that becomes direct | `google.golang.org/protobuf`, same version, also becomes direct | The proto module has only the types; encoding comes from that module. No new module, `go.sum` unchanged | yes, 2026-12-18 |
| 8 | 11 | The probe sends the oldest waiting row alone | Invalid rows ahead of it, at most a batch a tick, are set aside first; an invalid newest row ends the tick as halted | A probe can only send an event that passes `Validate` | yes, 2026-12-18 |
| 8 | 11 | `Sent` runs in the tick's context | Detached from cancellation, bounded at 5s | An accepted batch is marked sent during a shutdown, so it is not sent again | yes, 2026-12-18 |
| 8 | 11 | `audit.export_halted` names no fields | `id`, `status`, and `newest_id` after a second probe | An operator needs the row to look at; IDs are not event values | yes, 2026-12-18 |
| 8 | 12 | A 2xx means the audit Loki has the batch; only rejected records make it a failure | A 2xx whose answer is not empty and not protobuf is sent again | Only an OTLP answer can say the records were stored | yes, 2026-12-18 |
| 9 | 13 | `Switch` reads and writes in one transaction | Reads first outside any transaction and returns when nothing changed; only a change takes the lock and reads again inside the transaction | An unchanged start, the usual case, takes no lock; the outcome is the same | yes, 2026-12-18 |
| 9 | 13 | No migration in this slice | `00042_audit_switch_index.sql`, a partial index on `audit_events (at, id)` for the two switch actions | Without it the newest switch row is a scan of `audit_events` at every gateway start | yes, 2026-12-18 |
| 9 | 14 | `internal/gateway/audit/audit.go` gets `Waiting` | Not added: `audit.API` has no use for it until `pending`, `oldestPending` and `setAside` are answered; Slice 17's Task 25 adds it | A field nothing reads | yes, 2026-12-18 |
| 9 | 14 | `AuditParts` holds `Exporter`, `Read` and `Service` | Only `Exporter` | The other two have no type yet; the slices that build them add them | yes, 2026-12-18 |
| 9 | 14 | The holder is the pod name | The host name (the pod's name on Kubernetes), refused when empty or unreadable; the admin page says replicas need distinct host names | Nothing in the gateway learns its pod name today | yes, 2026-12-18 |
| 9 | 14 | (not asked) | `TestAuditExportValuesReachTheConfigFile` in `test/helm` | The chart values are a contract of this slice | yes, 2026-12-18 |
| 10 | 15 | `SetAsideList`, `Retry`, `Discard`, `DiscardWaitingBefore` | A fifth method, `WaitingBefore`, for the count `discard --waiting-before` shows before it asks | The spec's command shows the count first | yes, 2026-12-18 |
| 10 | 15 | `SetAsideList` answers oldest first | First set aside first (`export_failed_at`, `id`), not by event time; the help says so | The order of the partial index `audit_events_set_aside` | yes, 2026-12-18 |
| 10 | 16 | `list` prints the set-aside events | At most 1000, with a notice past that (standard error for `--output json`); `--waiting-before` with nothing older stops without asking or writing; a repeated ID is acted on once | A bounded answer; nothing to confirm when nothing would change | yes, 2026-12-18 |
| 11 | 17 | Values `audit.loki.*` (storage, retention, `outOfOrderWindow`) | Every audit Loki setting under `lokiAudit.*`; no `audit.loki` key | Helm gives an aliased subchart only its own values and `global` (Helm v3.18.2 engine.go:400-406, coalesce.go:116-181), and the Loki chart builds its config from its own values | yes, 2026-12-18 |
| 11 | 17 | Loki 6.53.0 again, as an aliased dependency | The audit Loki is Loki chart 6.54.0 under the alias `lokiAudit`, its image pinned to the shared Loki's 3.6.5; the shared Loki stays on 6.53.0 | The same chart listed twice shares one chart object, and Helm then renders the audit copy's rollout-operator (cluster-wide webhooks, a Role that reads Secrets) with no value to turn it off (helm/helm#11484; Helm v3.18.2 `pkg/chartutil/dependencies.go:142-190`) | yes, 2026-12-18 |
| 11 | 17 | Condition `audit.enabled` | `audit.enabled,lokiAudit.enterprise.enabled` | Without the second key, a `--reuse-values` upgrade from 0.3.1, which has no `audit` key, would turn the audit Loki on | yes, 2026-12-18 |
| 11 | 17 | The policy admits the collector to write and the gateway's proxy to read | Both are admitted to port 3100, where Loki takes pushes and queries alike; the route keeps the proxy to `query_range` | A NetworkPolicy cannot tell paths apart | yes, 2026-12-18 |
| 11 | 17 | The alias `auditLoki` | The alias and values key `lokiAudit`; a test that the shared Loki renders the same with audit on and off (defaults, dev values and three values the two versions treat differently), and a record of both Loki charts' helpers that fails on any Loki bump | Helm keeps one copy of each named template for all subcharts, and the chart parsed last wins (Helm v3.18.2 `engine.go:347-371`); `lokiAudit` sorts after `loki`, so 6.53.0's helpers serve both Lokis and the shared Loki never changes | yes, 2026-12-18 |
| 11 | 17 | (no second image) | The startup wait runs `docker.io/library/busybox:1.37.0`; the docs name `lokiAudit.singleBinary.initContainers` to override it for a mirror or an air-gapped install | The wait needs only `sleep`, which a small busybox image has | yes, 2026-12-18 |
| 11 | 17 | The listed files | Also `docs/src/content/docs/configuration.md`; the chart tests now need `jq` | Operators read the values on that page; the JSON comparisons need `jq`, which CI's runner has | yes, 2026-12-18 |
| 11 | 17 | The audit Loki's settings from Slice 1 | Also `limits_config.query_timeout: 25s` | The spec wants it below the route's timeout and gives no value; the route's is 30s | yes, 2026-12-18 |
| 11 | 17 | The shared Loki unchanged with audit on | Tested on the Helm that runs the chart tests; the contract says a deployment rendering with another Helm runs that test with it | The sameness rests on Helm's template order | yes, 2026-12-18 |
| 11 | 17 | (not in the spec) | The render refuses an audit Loki that is not single-binary, has a cache, or deletes its volume with the StatefulSet, and a string `audit.enabled` | Its policy selects single-binary pods only; a year of events must outlive the StatefulSet | yes, 2026-12-18 |
| 11 | 17 | Validation row startup | Moved to Slice 20 | kind applies policies at once and cannot show the race | yes, 2026-12-18 |
| 12 | 18 | No event field value is logged | The audit collector logs the audit Loki's refusal as Loki words it, which can name the event's time and `app`; the contract and the admin docs say so | The collector has no per-component log level; without these lines an operator cannot see failing sends until the panel slice | yes, 2026-12-21 |
| 25 | 35 | Record the shared Loki's new chart and version in `docs/architecture/contracts.md` | Recorded in `configuration.md` and `architecture.md`; the contract entry moves to Slice 11's rebase | The file does not exist on lgtm-pack main; Slice 11 creates it | yes, 2026-12-21 |
| 25 | 35 | Docs: `configuration.md` | Also `README.md`, `architecture.md`, `getting-started.md`, `index.md`, and an "Upgrading from 0.3.1" section in `deployment.md` | They named the old versions and objects; an upgrade from 0.3.1 loses unflushed traces and cannot go back from Grafana 13 without a backup | yes, 2026-12-21 |
| 25 | 35 | Bump, moving values whose keys changed | Also `abort_if_cluster_join_fails: false` for the shared Loki, and `grafana.image.tag: "{{ .Chart.AppVersion }}"` (the non-distroless image) | Loki 22.x aborts a slow start that 0.3.1 waited out; Grafana's admin-password hook needs a shell, which the new default image lacks | yes, 2026-12-21 |
| 25 | 35 | loki 22.5.0 | 22.6.0 | Released after the plan was written; the same chart content apart from its version | yes, 2026-12-21 |
| 11 | rebase | Slice 1 C2: the same time and body with other metadata is dropped (Loki 3.6.5) | Loki 3.7.11 keeps it as a second entry; the audit Loki runs 3.7.11 with the shared Loki | The collector writes every body from all fields, so the case cannot come from it; pinning 3.6.5 would split the two Lokis' images | yes, 2026-12-21 |
| 12 | 18 | The collector's role reads only what its processors need; `rbac.auditCollector.create: false` renders none | No role, no binding, no `rbac.auditCollector` value; a ServiceAccount with no token | The collector reads nothing from the Kubernetes API; Slice 15 adds the value if its Keycloak reader needs one | yes, 2026-12-21 |
| 12 | 18 | With `audit.enabled` the chart renders the audit collector | Nothing of the collector renders until `audit.sources` has an entry | A collector with no pipeline does not start | yes, 2026-12-21 |
| 12 | 18 | `port` is a port no other entry uses | Also 1024 to 65535, a whole number, not 8888 or 13133; sources listed while `audit.collector` is empty, or as a map, are refused; any `format` but `v1` is refused until Slice 15 | Ports the collector itself uses, and values that would render a broken collector | yes, 2026-12-21 |
| 12 | 18 | Slice 11's audit Loki validation | The render also fails when `lokiAudit.singleBinary.initContainers` is empty, and the collector's own `initContainers` may be overridden but not emptied | An empty list skips the wait for the NetworkPolicy; changes Slice 11's contract, recorded there | yes, 2026-12-21 |
| 12 | 18, 19 | The format's rules, as `Event.Validate` has them | An attribute sent twice is rejected under its field's rule; an empty optional text field is removed before the rules and the hash; `audit_version` must be an integer | pdata keeps both copies of a repeated key and the rules read only the first; an empty `outcome` is valid in the format file; 1.0 passed as 1 | yes, 2026-12-21 |
| 12 | 18 | Body: the `id`, a space and the SHA-256 of the fields in the format's order | The hash also covers `app` and the time in Unix nanoseconds, joined with `\|`, an absent field written `<nil>`; stated in the contract | The same fields under another `app` or time are another event; nothing recomputes the hash | yes, 2026-12-21 |
| 12 | 19 | The collector's logs as the image has them | `service.telemetry.logs.sampling.enabled: false` | With sampling, 10 rejects in 10 s logged once, breaking "one log line per drop" | yes, 2026-12-21 |
| 12 | 18, 19 | Files as listed; Slice 6's merged `format-v1.json` | Also `_helpers.tpl`, `configuration.md`, `chart/tests/audit/cases.py` and `loki-standin.py` (a stand-in in `python:3.15-slim`); the test events copied from tapas `b81280a7`, unmerged (#400) | Templates live in the helpers; the stand-in answers chosen codes and records what reaches it; the copy's hash is checked when #400 merges | yes, 2026-12-21 |
| 13 | 20 | With `audit.enabled`, an empty `hostname`, `issuer` or `groups` fails the render | A route renders, and is checked, once `hostname` or `issuer` is set; with neither, as in the defaults, no route renders | The defaults carry `audience`, `groups` and `timeout`, so "no `audit.route`" never happens; an audit Loki without a route is valid until Slice 19 | yes, 2026-12-21 |
| 13 | 20 | Values `hostname, issuer, audience, groups, timeout, parentRef` | Also `jwksURI` (default `<issuer>/protocol/openid-connect/certs`) and `allowInsecureIssuer` (default false) | Envoy Gateway v1.9.1 needs the signing keys' address and does not discover it; `allowInsecureIssuer` is the user's decision | yes, 2026-12-21 |
| 13 | 20 | The render fails on an empty `hostname`, `issuer` or `groups` | Also on: a hostname that is not one lowercase DNS name; an empty or non-string `audience`; a blank group; a timeout that is zero or not a Gateway API duration; an empty `parentRef`; an `http` issuer or `jwksURI` without `allowInsecureIssuer` | Each is a route that would deploy without its check, never time out, or fail only at apply time | yes, 2026-12-21 |
| 13 | 20 | `groups` defaults to `[auditors, /auditors]` | `[/auditors]`; the Keycloak groups mapper must send full paths (Task 28) | With bare names a subgroup `auditors` anywhere in the realm would match | yes, 2026-12-21 |
| 13 | 20 | Files: `route.yaml`, `values.yaml`, `assert-rendering.sh` | Also `_helpers.tpl` and `configuration.md` | The checks live in the helpers; Step 2's setup documentation is the configuration page | yes, 2026-12-21 |
| 13 | 20 | The route's 504, against the rendered route | Measured on a copy with another name, hostname and a sleeping backend, the same rule, timeout and policy | The audit Loki ends a query at 25 s itself, so it cannot reach 30 s | yes, 2026-12-21 |
| 13 | 20 | No bearer is logged | The caller's bearer is forwarded to the audit Loki, which ignores it; stated in the contract | Envoy Gateway v1.9.1 always forwards a checked JWT (`internal/xds/translator/jwt.go:190`); removing it needs a header filter, a later decision | yes, 2026-12-21 |
| 14 | 21 | `audit.enabled` the only switch, nothing else differs with it off | Grafana's pod always has the alerts init container `grafana-init-sc-alerts`, its mount and an emptyDir; with audit off it finds no labelled ConfigMap and loads nothing | Subchart values cannot depend on `audit.enabled`; the init container calls no Grafana API, so rules load after a UI password change | yes, 2026-12-21 |
| 14 | 21 | Export alert: oldest waiting over 5 minutes for 5 minutes | Over 180 s for 5 minutes | With the 60 s export and 1m evaluation, 5 + 5 fires after 10 minutes, past journey 10 | yes, 2026-12-21 |
| 14 | 21 | Three alerts | Five: two more fire when Tapas's export metrics (with a source `app: tapas`) or the audit collector's metrics (with any source) stop arriving | Task review: with no data read as OK, a dead path was silent | yes, 2026-12-22 |
| 14 | 21 | `templates/audit/grafana-dashboards.yaml`; the rejects alert names `javo audit set-aside list` | `templates/audit/grafana.yaml`, dashboard file in `chart/dashboards-audit/`; the rejects alert gives a `kubectl logs` command | The chart test allows audit objects only from `templates/audit/` and `templates/grafana-dashboards.yaml` loads every file in `dashboards/`; a rejected event is answered 2xx and never set aside | yes, 2026-12-22 |
| 14 | 21 | Metric names as Tapas writes them (`tapas.audit.*`, label `outcome`) | Stored as `tapas_audit_export_oldest_age` and so on, with no unit or `_total` suffix, label `tapas_outcome`; the audit collector's own metrics carry `service.name` `nebari-audit-collector` (Mimir `job`) | Mimir 3.2.7's default translation; the Go code's label is `tapas.outcome` | yes, 2026-12-22 |
| 14 | 21 | (not in the plan) | The render fails when sources are listed and `audit.collector.metricsScraper` is empty | The NetworkPolicy needs a peer for port 8888 | yes, 2026-12-22 |
| 15 | 22 | Base `audit/12-collector` | Base `audit/14-panel` | Step 4 adds alerts beside Slice 14's, in its file | yes, 2026-12-22 |
| 15 | 22 | The audit collector reads Keycloak's logs; change `collector.yaml` | A DaemonSet of its own, the Keycloak reader (`templates/audit/keycloak-reader.yaml`), rendered only with a keycloak source; the collector is unchanged by one | It must run as root to read the node's log files; the process that takes OTLP from applications should not (user, 2026-12-22) | yes, 2026-12-22 |
| 15 | 22 | The collector is the only sender the audit Loki accepts | The reader sends straight to the audit Loki, whose NetworkPolicy admits it only when a keycloak source is listed | Through the collector it would need a port there, and would open the OTLP side to a root process | yes, 2026-12-22 |
| 15 | 22 | Reads every container log in the listed namespace | Reads only container `container` (default `keycloak`) of pods whose name starts with `pod` (default `keycloak-keycloakx-`), two new source fields | Any other pod or sidecar there could print an event line; the JSON log format is checked in Slice 22 (user, 2026-12-22) | yes, 2026-12-22 |
| 15 | 22 | `via` not given for Keycloak events | `via.kind` is `session` for user events and `token` for admin events | The format requires it (user, 2026-12-22) | yes, 2026-12-22 |
| 15 | 22 | (not in the plan) | The release namespace must allow Pod Security `privileged` once a keycloak source is listed | hostPath volumes are allowed at no other level; if refused, only Keycloak events stop, with an alert | yes, 2026-12-22 |
| 15 | 22 | (not in the plan) | Values `audit.keycloakReader.*`: position path, DNS peer, tolerations, nodeSelector, affinity, resources | The reader has to run on every node Keycloak can use and reach the audit Loki through the cluster's DNS | yes, 2026-12-22 |
| 15 | 22 | A line that is not an event is ignored | Also: a line of the logger `org.keycloak.events` that the reader cannot read is counted as a reject, `keycloak.unparsed` | A change of Keycloak's log format would otherwise drop every event unseen | yes, 2026-12-22 |
| 15 | 22 | One alert, on dropped Keycloak lines | Five: dropped, rejected, stuck, reading no log, and reader metrics missing | Task reviews: each of the others lost every Keycloak event with no alert | yes, 2026-12-22 |
| 15 | 22 | Dropped events are counted by status | Counted by gRPC code name (`error_type`): 400 is `InvalidArgument`, 500 and most others `Unknown`; the HTTP status is in the reader's log line | The collector's exporter counts only that code at 0.167.0 | yes, 2026-12-22 |
| 15 | 22 | Admin events become `keycloak.<type>` | `keycloak.admin.<resource type>.<operation>`, `object.kind` the resource type; no `object.id` for a `USER_SESSION` event | The type alone does not say what changed; that event's path holds a session ID | yes, 2026-12-22 |
| 15 | 22 | No limit on keycloak entries | Two keycloak entries for one namespace fail the render | Both would read the same lines and store each event twice | yes, 2026-12-22 |
| 15 | 22 | Files as listed in the task | Also `_helpers.tpl`, `grafana.yaml`, both NetworkPolicy templates, `values.yaml`, `configuration.md`, `chart/tests/audit/keycloak.py`, `loki-standin.py` and `README.md` | The reader has its own policy, values, alerts and operator docs | yes, 2026-12-22 |
| 16 | 24 | Base `main` | Base `audit/10-set-aside` | Slices 4, 6 and 9 have not merged | yes, 2026-12-22 |
| 16 | 24 | Task 23, then Task 24 | Task 24 first | The wiring of Task 23 builds the client of Task 24 | yes, 2026-12-22 |
| 16 | 24 | `Cursor.Seen` holds `app/id/body` | A 16-character hash of the three | The cursor goes into a URL in Slice 17: 50 seen entries were 9.9 KB, now 1.3 KB | yes, 2026-12-22 |
| 16 | 24 | A read with no items when time runs out is `ErrTimeout` | Only when the call got no further than where it began; after empty windows it is an empty page with `Next` | A sparse filter would otherwise search the same windows forever | yes, 2026-12-22 |
| 16 | 24 | No `From` reads back to the oldest time kept; no `To` is now | 8784h back, the oldest event the store accepts; 10 minutes after now | The route does not say what it keeps; an event from a fast clock would be hidden | yes, 2026-12-22 |
| 16 | 24 | An entry that does not parse is skipped and counted | The count is one log line, `audit.read_skipped`, with no value | `Page` has no field for it | yes, 2026-12-22 |
| 16 | 23 | `AuditRequest` is the sixth constructor of `agenttoken.Request` | The seventh | `PageRequest` reached main first | yes, 2026-12-22 |
| 16 | 23 | With `audit.read.url` set, a load failure names that key | A missing broker names `agentTokens.enabled`, a missing service `audit.read.service` | It names the key to change, as `frames` and `ai.person` do | yes, 2026-12-22 |
| 16 | 24 | Four errors from the client | Also `context.Canceled` when the caller gave up, and a plain error for a bad filter. Over 5,000 entries at one nanosecond is `ErrUnavailable` | Loki answers at most 5,000 entries, so those cannot be paged | yes, 2026-12-22 |
| 16 | 24 | `Budget` is the most one `Events` call spends | It also bounds `Admitted`; only a 200 counts as admitted | An access check needs a limit too; Loki answers 200 | yes, 2026-12-22 |
| 17 | 25 | The fallback to Tapas's own events is described for a request; paging is not mentioned | A cursor names its source. A platform cursor continues only on the route, and gives the route's error if it fails, also to a Tapas admin; a tapas cursor continues on the table without asking the route | Changing the source in the middle of a list would hide or repeat events | yes, 2026-12-22 |
| 17 | 25 | An empty answer is an empty page | Before an empty page that the route was not asked for (a name nobody has, a range with nothing kept), one small request asks whether the route admits the person | Without it someone who is not an auditor would get 200 for an unknown name and 403 for a known one, and learn which usernames exist | yes, 2026-12-22 |
| 17 | 25 | `Names` has `Person`, `Subject`, `Object` | Adds `FindSubject`, which returns a failed lookup as an error | `Subject` hides the failure, and a filter must not read it as nobody | yes, 2026-12-22 |
| 17 | 25 | No word on a failed count of the waiting rows, or on export being off | `gateway.Config.AuditExport` leaves the figures out with export off; a failure is logged as `audit.export_figures_failed` and leaves them out | The events are still answered | yes, 2026-12-22 |
| 17 | 25 | `lokiread` as Slice 16 built it | Adds `Page.Asked` (the route gave an answer) and `Oldest` | The check above runs only when the route was not asked, and `searchedTo` is the same for a known and an unknown name | yes, 2026-12-22 |
| 17 | 25 | "settle what a cursor too long for a URL answers" | No limit when a cursor is made (822 characters at 50 events of one timestamp, 6422 at 400); one over 64 KiB is refused with 422; `admin/audit.md` names the proxy limit | A limit when it is made would hide events | yes, 2026-12-22 |
| 17 | 26 | `newAuditReader(cfg Config)` | Takes the clock as a second argument | As `newPackLimits` does; the tests move it | yes, 2026-12-22 |
| 17 | 26 | The answer is kept for 5 minutes per person; no bound or time limit given | At most 1000 people per replica, and 35 seconds for one check | Past 1000 the cost is a request, never a wrong answer; a shorter limit could cut off a token exchange that is replacing the stored sign-in | yes, 2026-12-22 |
| 17 | 25 | No answer given for `scope=platform` with no `audit.read.url` | 403 `AuditNotAllowed` for everyone, admins included | Nobody can read the platform's events there; nothing is exposed | yes, 2026-12-22 |
| 17 | 25 | The meter `wiring.Audit` makes is also `API.Refused` | `gateway.NewServer` makes its own `telemetry.NewAuditExport()` | The wiring makes one only with export on; both use the same instruments | yes, 2026-12-22 |
| 17 | 25 | `actor.name` is filled for people | For Tapas's own events it is also the app's name when a trusted agent did it | The page over Tapas's own table shows it too | yes, 2026-12-22 |
| 17 | 25 | The stops named are the route's 403, no token for the person, a timeout and a failing route | The route's 401 and every other refusal of the broker (a blocked person included) are `route_unavailable`, 502 | None of them is something the person can fix; the log names the cause | yes, 2026-12-22 |
| 17 | 26 | A check is not counted; nothing on logging | A failed check is logged as `audit.read_failed`, without the person | An operator otherwise sees nothing when the tab is missing for every auditor | yes, 2026-12-22 |
| 14, 15 | 21, 22 | The rules and the dashboard match `job="nebari-audit-collector"` and `job="nebari-audit-keycloak-reader"` | They match the name with or without a namespace before it (`job=~"(.+/)?..."`) | NIC's collector sets `service.namespace` (`k8sattributes`), so Mimir stores `<namespace>/<service.name>`: seven rules did not work. Found with real pod discovery on a kind cluster, 2026-12-22 | yes, 2026-12-22 |
| 18 | 27 | `GET /api/audit/access` is asked once per visit to Admin | Asked when the app loads, for people who are not admins, while the page is on; kept for 5 minutes, except `route_unavailable`, which is asked again every minute | An auditor who is no admin finds the page only if the sidebar shows it | merged by jbouder, 2026-12-22 |
| 18 | 27 | Nothing on a new filter bar or on filters in the address | One filter bar, with recent time ranges and the rarer filters under Add filter; the filters are in the page's address, so a person's name or email can be in browser history and proxy logs | A filtered list can be shared or kept | yes, 2026-12-22 |
| 19 | 28 | Nothing uses the prerequisites; Tapas works as before | Merging restarted Tapas once, with a short outage | Its config gained the `audit` service, and its one gateway pod reads the config when it starts | yes, 2026-12-22 |
| 19 | 28 | Lists the Keycloak objects to create | The setup job also fails when a mapper of `audit-audience` or its full group paths are missing | Without them the route would refuse every auditor, with nothing to show why | yes, 2026-12-22 |
| 19 | 28 | Updates the deployment repo's patterns document | The repo had none; a short one was added | The pattern needed a place | yes, 2026-12-22 |
| 19 | 28 | Files: infrastructure, Keycloak setup, Tapas's values, contracts | Also the runbook, with one older command that cut off the setup job's log | The new readback lines would have pushed the older checks out of view | yes, 2026-12-22 |
| 20 | 29 | One PR, "Turn on audit logging" | One PR per step | Each merge there deploys at once | yes, 2026-12-23 |
| 20 | 29 | The releases as published | lgtm-pack 0.4.2, not 0.4.1 | The 0.4.1 package lacked the audit Loki | yes, 2026-12-23 |
| 20 | 29 | Nothing on the route's address | A gateway listener and a certificate of its own | The deployment's shared certificate does not cover the audit hostname | yes, 2026-12-23 |
| 20 | 29 | Nothing on where alerts go | Alerts go out by email, and Grafana keeps its settings on a volume | Without a contact point nobody hears of a stopped export | yes, 2026-12-23 |
| 20 | 30 | The audit Loki scaled to 0 for an hour | Held off for about 26 minutes with a node selector that no node matches | GitOps scales it back within minutes. Tapas retries every few seconds without giving up and the collector has no queue, so an hour tests nothing more | yes, 2026-12-23 |
| 20 | 30 | Journey 10: visible within 10 minutes of blocking the export | The 10 minutes count from the first event that could not be delivered. The alert fired after 9.5 minutes, 11 minutes after the audit Loki went off | Until an event waits, nothing is late and the rule has nothing to measure | yes, 2026-12-23 |
| 21 | 31 | One `UPDATE` that blanks the paths | A second one before it copies the conversation's ID of a chat upload to `object_id` | Up to 0.5.46 only the path named the conversation, and newer rows have it there | yes, 2026-12-23 |
| 21 | 31 | No audit row holds a file path, however old | True for rows of kind `file`. The error of a failed plan to create an app can name the app's folder, and a workflow import records its folder in the repository | They hold folders, not a person's file names, and neither the page nor the export shows them | yes, 2026-12-23 |
| 21 | 31 | Docs: `contracts.md` and `upgrades.mdx` | Also `admin/audit.md`, whose sentence on older events became false | The page would have said the opposite | told, 2026-12-23 |
