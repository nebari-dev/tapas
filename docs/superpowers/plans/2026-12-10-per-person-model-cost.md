# Per-person model cost Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Every model call Tapas makes for a person goes to the pack's internal endpoint under that person's Keycloak token, tagged with surface, agent and instance; Tapas offers each person exactly the models their groups allow; and a limit checker in the pack caps what each person spends in dollars per calendar month across every path to the model endpoint, with OpenMeter as the one spend counter.

**Architecture:** In llm-serving-pack, the operator copies the token's `azp` and `aud` into trusted headers, the usage collector keeps Tapas's tag headers only from a listed trusted client and records `surface`, `agent`, `instance` and `subject` as meter dimensions, the key manager gains a limits store (a ConfigMap), a limits API, a record of each person's current groups and a trusted-client route rule, and a new `limit-checker` external processor answers every model request from in-memory spend refreshed in the background from OpenMeter. In Tapas, a new `ai.identity: person` mode gets each call's token from the agent token broker through `authn.ModelRequest`, which also builds the tags from the verified credential; the model proxy and the platform features send that token and those tags, the per-person model list is stored per person and refreshed in the background, and Tapas relays the pack's limits to people and admins without storing any. Powershift switches over in ordered, approved steps.

**Tech Stack:** Tapas: Go (module `github.com/nebari-dev/javo`), goose + sqlc on SQLite and Postgres, huma, OpenTelemetry Go (already in `go.mod`), React + vitest, Astro docs site. Pack: Go modules `shared`, `key-manager`, `operator`, `usage-console/server`, new `limit-checker` (module path `github.com/nebari-dev/llm-serving-pack/limit-checker`), controller-runtime, Benthos (OpenMeter collector) pipeline tests, Helm, React + biome (`frontend/`, `usage-console/console/`), pytest journey suite under `tests/journeys/`. Envoy Gateway v1.9.1, Envoy AI Gateway v1.1.0, OpenMeter v1.0.0-beta.234. Powershift: Argo CD GitOps.

**Spec:** `docs/superpowers/specs/2026-12-10-per-person-model-cost-design.md` (in nebari-dev/tapas, branch `spec/per-person-model-cost`). Executors read the spec beside this plan. Where a task says "the spec's test row X", that row of the spec's "Test approach and seams" table is the test list and its assertions; where it names a type or signature, the spec's "Data models and types" or "Method signatures" block is the exact source; the paragraph under "Component contracts" that starts with a contract's id (T1, P8, ...) is that contract's behaviour. `Qn` is a row of "Architect Questions", `Dn` of the decisions table, `Bn` of "Builder Check Calls".

**Pins this plan builds on (2026-12-10):** tapas `origin/main` b5b05955 (the spec branch is 9cb9ce0b); llm-serving-pack `origin/main` 34edadbe (the spec read 1ed63251; nothing in between touches the files this plan changes except pins; Slice 1 ran at aebc0db2, and each pack slice bases on the `origin/main` of its day); powershift `origin/main` c3b5648 runs pack chart 4a88735 with images `sha-b3a34f9` and Tapas 0.5.15 (the spec's "0.5.5" is stale).

**Delivery:** epic nebari-dev/tapas#202. Before the first slice starts, draft one sub-issue per slice in the repo that slice changes (titles "Per-person model cost, slice N: <title>", body: Goal, plan link, PR line, "Part of nebari-dev/tapas#202"), show the text to the user once, and create them only after they approve; then add each to org project 24 and assign the user. Each slice PR closes its slice issue.

## Journeys

Copied verbatim from the spec.

| # | Item | Proof | Check method | Evidence |
|---|------|-------|--------------|----------|
| 1 | Chat lists only the models a person's Keycloak groups allow | On powershift, user A (in a model's group) sees it in the chat model picker; user B (not in it) does not, and a direct chat request for it is refused | narrated: two browser sessions, screenshots of both pickers, plus the refused request's response | automated, Task 49 (`make e2e-person-models`, kind, fresh cluster, 2026-12-12, PASS): GET /api/ai/agent lists [mock/small mock/large mock/team-a] for alice (team-a) and [mock/small mock/large] for bob (team-b). bob's proxy request for mock/team-a gets 403 with "That model is not one you may use..." (MsgModelNotAllowed). bob's own token to the pack's internal endpoint for mock/team-a gets 403 "RBAC: access denied". Narrated on powershift, Slice 32 (2026-12-14, PASS): test users ps-test-a (/llm) and ps-test-b (/llm-test, temporary PassthroughModel openrouter-test, powershift#71). GET /api/ai/agent: ps-test-a [moonshotai/kimi-k3 (default), anthropic/claude-opus-5.5, anthropic/claude-sonnet-5.5, anthropic/claude-haiku-5.5], embeddings hidden; ps-test-b [openai/gpt-5-nano]. ps-test-b's chat message naming anthropic/claude-opus-5.5: 422 "Choose one of the models your admin allows." (API transcript; no picker screenshots taken). |
| 2 | A chat message is billed to the person, not a Tapas key | One chat message by user A produces an OpenMeter event with subject = A's `sub`, surface `chat`, agent `pi`, and no Tapas API key client id | narrated: send message, then OpenMeter events query transcript filtered by request id | automated, Task 49 (PASS): alice's chat message produced OpenMeter event 4d3dfe09-... with surface=chat, agent=pi, instance=javo-apps/alice-899739f7-pi-chat, access_path=jwt, api_key=login and subject = alice's sub. The event window starts at the message. Narrated on powershift, Slice 32 (2026-12-14, PASS): ps-test-a's chat message (pi replied on moonshotai/kimi-k3, screenshot ps-test-a-chat.png) produced llm.request and llm.tokens events at 14:27:36 with subject efdbff14-... (ps-test-a's sub), user ps-test-a, surface chat, agent pi, instance javo-apps/ps-test-a-c0db3d83-pi-chat, access_path jwt, api_key login. No Tapas key on any request since the switch. |
| 3 | Pi coding-agent cost and pi chat cost show separately for one person | After user A uses pi chat and a pi coding-agent app, an OpenMeter query grouped by surface and agent for A's `sub` shows two rows (`chat/pi`, `app/pi`) with dollar amounts | narrated: OpenMeter query transcript; automated: Tapas proxy test asserting the tag headers per surface | automated, Task 49 (PASS): Event c4904b09-... has surface=app, agent=pi and instance=javo-apps/alice-899739f7-say-hello-1797089392. llm_requests for alice by surface/agent: chat/pi 1, app/pi 1, platform/title 2. OpenMeter cost query (priced features) for alice: chat/pi $2.9456, app/pi $2.9434, platform/title $0.2196. Narrated on powershift, Slice 32 (2026-12-14, PASS): after a Build with pi app (hello-file-writer, screenshot ps-test-a-app.png), llm_tokens for ps-test-a's subject grouped by surface, agent, model and token type, priced at the pack's Kimi K3 rates: chat/pi 11,334 in, 54 out, 64 cache read = $0.0030; app/pi 22,883 in, 125 out, 64 cache read = $0.0064; platform/title 326 in, 8 out = $0.0002. |
| 3b | An admin sees the agent breakdown in the usage console | The usage console, grouped by surface and agent for user A, shows `chat/pi` and `app/pi` with dollar amounts matching journey 3's query | narrated: usage console screenshot beside the query transcript | Narrated on powershift, Slice 32 (2026-12-14, PASS): usage console Spend, Breakdown, group by Surface, filter User ps-test-a, last 24 hours (screenshot by the user): app $0.0064 (2 requests, 23k tokens), chat $0.0030 (1, 11k), platform $0.0002 (1, 334), total $0.0096, matching journey 3's query. |
| 3c | Platform features work for a person outside the platform model's group | User B, not in `ai.model`'s group but allowed another model, gets an explanation; the call uses B's default model and is tagged `platform/explain` | automated: `ai.Service` test with a person list lacking `ai.model`; narrated on powershift | Narrated on powershift, Slice 32 (2026-12-14, PASS, through Describe it, not Explain, which needs a failed app): ps-test-b (only openai/gpt-5-nano, not ai.model's group) called POST /api/ai/draft: 200, model openai/gpt-5-nano; gateway log ai.call feature=draft outcome=ok; OpenMeter events for ps-test-b's subject on model_resource openrouter-test with surface platform, agent draft. |
| 3d | Turning off agent access turns off AI under that identity | In person mode, after the person's own revoke and after an admin block, chat and explain answer with an "AI access off" message: for a self-revoke (or an aged-out sign-in) "Your AI access is off. Sign in again to turn it back on.", for a block "turned off by an admin" and no model call leaves Tapas; after allow and sign-in, both work again | automated: proxy and `ai.Service` tests for revoked and blocked persons; narrated on powershift | Narrated on powershift, Slice 32 (2026-12-14, PASS): self-revoke (DELETE /api/auth/agent-access) then Describe it: "Your AI access is off. Sign in again to turn it back on.", GET /api/ai/agent mode login; signing in again restored gpt-5-nano. Admin block (Settings > Agents, by the user): the block ended ps-test-b's session; after signing in again, agent-access blocked true, Describe it "An admin turned your AI access off. Ask a platform admin to turn it back on.", GET /api/ai/agent 403 with the same words. After the admin allowed it again: blocked false, active false, mode login until ps-test-b signed in again, then gpt-5-nano. |
| 4 | A job's calls carry the job tag and are limited like any other | A call through the proxy with a job token carries surface `job` and the job id; with A over limit it is refused with 429 | automated: proxy test with a job token (tags and 429 passthrough); narrated on powershift once #133 lands | automated, Task 49 (PASS, tag only): A job token call through the model proxy produced event 6508b882-... with surface=job, agent=e2e-job and instance=01a26ae0-5af4-772a-872a-711c3d3e4084. That instance is the row id on alice's run Job (label javo.dev/job, owner alice). The 429-for-jobs half is not covered. Slice 34 (kind, pack 03ab9ce, 2026-12-15, PASS): alice's job, run again once she is over her limit, logs `model call: 429 {"error":{"code":"spend_limit_exceeded",...}}` (run 01a27a2a-6fff-7b6a-8eee-7523f59278c4; the same in three runs). The narrated powershift half still waits for #133. Recorded as done (user, 2026-12-15): the powershift narration follows #133, tracked in #346. |
| 5 | Admin sets default, group and personal limits; effective limit follows the rule | Through the limits API and the admin page: default $D, group G $g > $D, override for A; A in G gets the override, B in G gets $g, C in no group gets $D; for someone in two groups the higher wins | automated: limits API tests for each case; narrated: admin page screenshots | Narrated on powershift, Slice 34 (2026-12-15, PASS): limits set on the admin page: default $50, group /llm-power-user $150, personal limits for mem0 ($25) and one person; screenshot of Tapas's admin Limits section by the user. GET /api/ai/limit as ps-test-a: in /llm only, limit 50 source default; after joining /llm-power-user and signing in again, limit 150 source group; with a personal limit, limit 0.01 source person; after both were removed, limit 50 source default again. Not narrated: a person in two groups with limits (the higher wins); covered by the pack's shared/limits Effective tests. |
| 6 | Over-limit person is refused on every path; others keep working | With A over limit: Tapas chat, a coding-agent app, `curl` to `llm-internal` with A's token, and `curl` to `llm` with A's API key all get 429; user B's identical requests get 200 | narrated: curl transcripts for all four of A's paths and B's, plus Tapas screenshots; automated: checker tests for token and API-key identity | automated, Task 49 (PASS): With alice over her $0.01 limit, each of these returns 429, x-llm-limit=exceeded, spend_limit_exceeded: the internal endpoint with her token, the external endpoint with her API key, the proxy with her pi app token, and the proxy with her chat app token. Her chat message returns a 200 stream whose error event carries the 429 spend_limit_exceeded. bob gets 200 on all four paths and his chat answers. Narrated on powershift, Slice 34 (2026-12-15, PASS): ps-test-a under a $0.01 personal limit (spent $0.00963) got 200 on Tapas's Describe it at 13:58:38; that call took it to $0.0125 and GET /api/ai/limit said over=true at 13:58:45. The gateway access log then shows 429 response_code_details=spend_limit_exceeded on llm-internal for its subject on the platform call (13:58:53) and on four chat-app calls (13:59:21 to 13:59:35); ps-test-b (default $50) got 200 on the same call. The API-key path was not narrated (ps-test-a has no key). |
| 7 | Tapas explains the cut-off | Over limit, Tapas chat shows spent, limit and reset date taken from the limits API, not a bare error | narrated: screenshot; automated: UI test of the over-limit state | automated, Task 49 (PASS): GET /api/ai/limit for alice: enabled=true, over=true, spent=6.1238 (at least the limit), limit=0.01, source=person, resetsAt=2027-01-01T00:00:00Z. The UI rendering is not covered. Narrated on powershift, Slice 34 (2026-12-15, PASS): Describe it over the limit answers Tapas's message ("You reached your AI spending limit for this month. It starts again on the first of next month (UTC), or a platform admin can raise it."); home chat shows the limit card "You have reached your AI spending limit for this month. Spent: $0.01. Limit: $0.01. Resets: 1 Jan, 01:00." with Try again (screenshot). The reset time is in the browser's time zone with no zone shown, and two-decimal rounding shows spent equal to the limit when it is over: follow-ups. |
| 8 | Tapas limits screen respects pack admin rights | A Tapas admin in `llm-usage-admins` changes a limit from Tapas and the pack API shows it; a Tapas admin not in the group cannot change it (read-only or hidden, and the API refuses) | narrated: both sessions with screenshots and the API's refusal | automated, Task 49 (PASS): carol (in /tapas-admins, not in llm-usage-admins) gets 200 on GET /api/admin/storage. On GET /api/admin/ai/limits and PUT /api/admin/ai/limits/people she gets 403 with "The LLM serving pack did not let you manage spending limits..." (MsgAILimitsForbidden). dana's PUT through Tapas shows "0.01" in the pack's GET /api/limits. |
| 9 | OpenMeter outage fails open | With OpenMeter unreachable from the checker, a person under their limit at the last refresh (or anyone after a checker restart) gets 200 while a person already over stays refused; with the checker itself unreachable every model call succeeds (`failOpen: true`); fail-open counters, the spend-age gauge and log lines show it | automated: checker test with OpenMeter down; narrated: powershift scale-down or NetworkPolicy block transcript with metric value | automated, Slice 34 (pack 03ab9ce, PASS): TestCacheSpent (7 cases: totals kept at any age within the month on a failed refresh, dropped at the month boundary, nothing loaded before the first refresh), TestCacheRunLogsFailedRefresh and TestDecideWithSpendCache (over and under, OpenMeter up and down). Narrated on kind, Slice 34 (2026-12-15, `TAPAS_E2E_PM_OUTAGE=1`, PASS): with usage-openmeter-api scaled to 0 for 45s, alice (over) 429 x-llm-limit=exceeded and bob (under) 200, and the checker logs "spend refresh failed; keeping the last totals"; llm.limit.spend_age runs 0-30s until OpenMeter goes down at 14:31:14, then climbs to 44.6s and 73.3s on the two replicas by 14:31:59; with the checker scaled to 0, alice and bob both 200 (failOpen). Not shown: llm.limit.fail_open from a checker started while OpenMeter is down. 30s after the new pods were Ready they recorded no decision for alice's call, so her 200 was the gateway failing open; why the gateway does not reach new checker pods sooner is a follow-up. |
| 10 | Shared-key deployments unchanged | Tapas with the shared-key mode config passes its existing AI and agent proxy tests and a dev deployment chats as before | automated: existing test suites plus a test that the new mode is off by default | automated, Task 49 (PARTIAL): `person-models-up.sh shared` sets ai.enabled=false with no identity and no agentTokens. TestAIWithAFakeModel PASS. TestDiagnosisPlansAndMCP FAIL on the pre-existing colored-traceback rule miss: FORCE_COLOR=1 at internal/podspec/podspec.go:60, the regex at internal/diagnose/rules.go:18, and the condition at test/e2e/ai_test.go:76. The default-mode unit tests pass. Recorded as done (user, 2026-12-15): the TestDiagnosisPlansAndMCP failure predates #202 and is tracked in #347. |
| 11 | Telemetry optional and present | With no `OTEL_EXPORTER_OTLP_ENDPOINT`, or an unreachable one, journeys 2 and 6 still pass; with one configured, spans for limit checks and model calls appear | automated: tests with no and unreachable endpoint; narrated: trace screenshot from powershift LGTM | automated, Task 49 (PASS, no-endpoint half): No OTEL_EXPORTER_OTLP_ENDPOINT is set on javo-system/javo or on llm-operator-limit-checker, and journeys 1-4, 6, 7 and 8 all passed. The unreachable-endpoint case is not covered. Slice 34 (kind, 2026-12-15, PASS): with an OTLP collector (TAPAS_E2E_PM_OTLP=collector), the checker exports llm.limit.check spans (llm.limit.caller, llm.limit.refused) and the llm.limit.checks, llm.limit.refusals and llm.limit.spend_age metrics, and Tapas exports model.call spans and counts by tapas.surface, tapas.agent and tapas.outcome (spend_limit among them); with an unreachable endpoint (http://10.255.255.1:4318, TAPAS_E2E_PM_OTLP=unreachable) on both, journeys 1-4 and 6-8 pass. Not done: a trace screenshot from powershift's LGTM. |

## Global Constraints

- Shared mode is unchanged byte for byte: with `ai.identity` unset or `shared`, Tapas sends the same requests with the same headers as today; `TestAgentCallCarriesOnlyTraceContext` (`internal/ai/aisettings/aisettings_test.go:364`) passes unmodified; with `limits.enabled: false` (the default) no limit is enforced and the limits API is off; the key manager still records each person's groups and username (P17) and fills a missing key subject (P13) on every install.
- Names, exactly: Tapas config `ai.identity` (`shared` default, `person`), `ai.person.service`, `ai.person.keyManagerURL`, `ai.person.hiddenModels`; template field `agent`; agent kinds `session`, `token`, `job` (beside `app`); surfaces `chat`, `app`, `job`, `platform`; platform agent tags `explain`, `suggest`, `draft`, `title`, `palette`, `admin`; headers `x-llm-usage-surface`, `x-llm-usage-agent`, `x-llm-usage-instance`, `x-auth-client`, `x-auth-audience`, `x-llm-limit: exceeded`; refusal body OpenAI error with `type: "spend_limit_exceeded"`, no `Retry-After`; access-log fields `auth_client`, `auth_audience`, `usage_surface`, `usage_agent`, `usage_instance`; event and meter fields `surface`, `agent`, `instance`, `subject`; chart values `auth.trustedClients` (`[{clientId, audience}]`), `limits.enabled` (default false) and `limits.*`; env `LLM_TRUSTED_CLIENTS`, `LLM_LIMITS_ENABLED`, `LLM_LIMITS_ADMIN_GROUPS` (default `llm-usage-admins`); ConfigMaps `<chart fullname>-limits` (key `limits.json`) and `<chart fullname>-identities` (key `identities.json`); pack telemetry `llm.limit.checks`, `llm.limit.refusals`, `llm.limit.fail_open` (attribute `reason`), gauge `llm.limit.spend_age`; reasons `MsgAIAccessOff` ("Your AI access is off. Sign in again to turn it back on."), `MsgAIAccessBlocked`, `MsgAISpendLimit`, `MsgModelNotAllowed`; log events `ai.model_list_refresh_failed`, proxy outcome `spend_limit`.
- Tag value rule: at most 128 characters of `[A-Za-z0-9._:/-]`; an empty value means the header is left out.
- Period: calendar month in UTC. Identity records are used for limits only when `recordedAt` is within 7 days; a record is rewritten at most once a day when nothing changed. Checker: two replicas, a PodDisruptionBudget, `failOpen: true`, explicit `messageTimeout`; no OpenMeter call on the request path.
- Model ids are matched exactly (no case folding, no aliasing).
- No credential (Keycloak token, API key, offline token) is ever logged, stored, put in an error, or pasted into a plan, PR or issue; decoded claims only.
- Tapas: migration `internal/store/migrations/00039_person_models.sql` (the next free number on main today; take the next free one if main has moved); `person_models` writes go in the unaudited list in `internal/store/write.go`; words a person reads come from `internal/reasons`; Go tests are table-driven; errors wrap with `%w`; `make openapi` and `cd ui && pnpm gen:api` run in any slice that changes an HTTP operation; `make test-local` passes after every Tapas slice; no new Go or npm dependency in Tapas.
- Pack: new dependencies only in `limit-checker/` and `key-manager/` (Envoy `go-control-plane` ext_proc v3 types, `google.golang.org/grpc`, OpenTelemetry Go SDK and OTLP exporters), at versions recorded in Slice 1's C5 and checked against those versions' source before use (C5: `github.com/envoyproxy/go-control-plane/envoy v1.39.0`, `google.golang.org/grpc` v1.82.0 or later, `google.golang.org/protobuf` v1.36.11 or later, OpenTelemetry Go v1.43.0; `limit-checker/go.mod` declares `go 1.25.0`); `go mod tidy -diff` clean in every module touched; a new image is added to `.github/workflows/build-images.yaml` in the slice that adds its Dockerfile.
- OpenTelemetry: configured only by `OTEL_*` variables; no endpoint, or an unreachable one, never blocks or fails anything. The Go SDK ignores `OTEL_SDK_DISABLED` (C5), so each new service checks it itself, and shutdown runs under a bounded context.
- Branches: tapas `model-cost/NN-<name>` (the first Tapas slice bases on `spec/per-person-model-cost` unless it has merged); pack `model-cost/NN-<name>` from `main`; powershift `model-cost/NN-<name>` from `main`. Within a repo, a slice whose `Depends on` names an unmerged slice in the same repo stacks on its branch; independent streams branch separately and run in parallel worktrees.
- The tapas job-connector stack (#132, Slices 9-18) is still landing on `main` and touches `internal/gateway/authn`, `internal/gateway/mcp.go` and `internal/gateway/server.go`: rebase this work onto `main` as those PRs merge, and keep `mcp.go:63`'s zero-value comparison of `AgentCaps` deciding as before (T5).
- Powershift: reading is free; every change to the repo or the cluster needs the user's go-ahead first (another session deploys there). Tapas changes run on powershift from the branch before anything merges to `main`.
- Commits: prefixes as in each repo's history (`feat(<area>):`, `fix:`, `docs:`, `test:`); no em dashes; no AI attribution.

## Review Focus

1. **A limit of `0`, and spend exactly at the limit.** An admin who sets $0 expects that person to get nothing. `Over` is `spent >= limit`, so a $0 limit refuses the first call and a person at exactly $10.00 of $10 is refused. `ParseAmount` accepts `"0"`, `"0.00"`, `"10"`, `"10.50"` and refuses `"-1"`, `"1e3"`, `""`, `" 5"`, `"abc"`, `"+5"`; the limits API refuses a JSON number (`10`) with 400. (Task 8 tests; Task 15 for the API body.)
2. **Group names in another form.** A group limit stored as `/org/team-a` and a token carrying `team-a`, or the reverse, under each `oidc.GroupForm`: both are normalised with the configured form (`oidc.Normalize`) and compared exactly, the same rule the key manager uses for model access, so they match only when that rule says so; `/org/team-a` never matches `/org/team-a-b`. (Task 8 tests.)
3. **Model ids that differ only in case or carry `/` and `:`.** The person's list has `openrouter/anthropic/claude-sonnet:beta` and `gpt-4o`: a request for `Gpt-4o` is 403 in person mode, the exact id with slashes and colon is forwarded unchanged, and a hidden id is 403 even though the key manager listed it. (Task 36 tests.)
4. **A streaming request refused by the checker.** `"stream": true` with an upstream answering 429, `x-llm-limit: exceeded` and a JSON error body: the proxy relays status, body and header unchanged without parsing it as server-sent events, logs outcome `spend_limit` once, and calls `LimitSeen` once. (Task 36 tests.)
5. **Tag values Tapas would build that the collector would drop.** An app id, a job id or a template `agent` longer than 128 characters or holding a character outside `[A-Za-z0-9._:/-]`: `ModelRequest` leaves that tag empty (so the header is left out) instead of sending it, and the call still goes out with the other tags. (Task 29 tests.)

---

## Slice Map
| # | Slice | Repos | PRs | Depends on | Journeys |
|---|---|---|---|---|---|
| 1 | Spike checks (hard gate) | tapas | tapas#1 | - | none (rationale: check-only; confirms Q36-Q39 and the Envoy Gateway and ext_proc APIs before any code depends on them) |
| 2 | Architecture registries | tapas, pack | tapas#2, pack#2 | Slice 1 | none (rationale: promoted contracts and patterns as they are today) |
| 3 | Powershift: pack upgrade, no new behaviour | powershift | powershift#3 | Slice 1 | none (rationale: brings powershift to current pack main so later rollout steps change one thing each) |
| 4 | Caller identity headers carry client and audience | pack | pack#4 | Slice 2 | none (rationale: headers the collector and checker consume in later slices) |
| 5 | Usage collector keeps trusted tags and records subject | pack | pack#5 | Slice 4 | 2, 3 |
| 6 | Meters group by tags and subject | pack | pack#6 | Slice 5 | 3 |
| 7 | Shared limits and spend libraries | pack | pack#7 | Slice 2 | 5 |
| 8 | Key manager lists declared model ids | pack | pack#8 | Slice 2 | 1 |
| 9 | Key manager accepts trusted clients on listed routes | pack | pack#9 | Slice 2 | 1, 8 |
| 10 | Key manager records current groups; key owners answer them | pack | pack#10 | Slice 9 | 6 |
| 11 | Limits store and limits API | pack | pack#11 | Slice 7, Slice 10 | 5, 8 |
| 12 | Key manager limits pages | pack | pack#12 | Slice 11 | 5 |
| 13 | Limit checker: decision and background spend | pack | pack#13 | Slice 7 | 6, 9 |
| 14 | Limit checker: server, sources and image | pack | pack#14 | Slice 13 | 6, 9, 11 |
| 15 | Chart: limit checker, extension policy and guards | pack | pack#15 | Slice 6, Slice 11, Slice 14 | 6, 9 |
| 16 | Usage console server: breakdown by surface, agent, instance | pack | pack#16 | Slice 6 | 3b |
| 17 | Usage console UI: breakdown by surface, agent, instance | pack | pack#17 | Slice 16 | 3b |
| 18 | Pack journeys and docs | pack | pack#18 | Slice 5, Slice 8, Slice 12, Slice 15, Slice 17 | 2, 3, 5, 6, 9, 11 |
| 19 | Tapas: person mode config, template agent, caller kinds | tapas | tapas#19 | Slice 2 | 10 |
| 20 | Tapas: `authn.ModelRequest` and agent caps | tapas | tapas#20 | Slice 19 | 2, 3, 4 |
| 21 | Tapas: per-call credentials for platform features | tapas | tapas#21 | Slice 2 | 3c, 10 |
| 22 | Tapas: per-person model list store and source | tapas | tapas#22 | Slice 2 | 1 |
| 23 | Tapas: model proxy and credential source in person mode | tapas | tapas#23 | Slice 20, Slice 21, Slice 22 | 1, 2, 3, 3d, 4, 10, 11 |
| 24 | Tapas: wiring and Settings > AI in person mode | tapas | tapas#24 | Slice 23 | 3c, 10, 11 |
| 25 | Tapas: model list in chat, agent status and pods | tapas | tapas#25 | Slice 24 | 1 |
| 26 | Tapas: agent access covers all AI in person mode | tapas | tapas#26 | Slice 24 | 3d |
| 27 | Tapas: limit status and admin limits pass-through | tapas | tapas#27 | Slice 24 | 7, 8 |
| 28 | Tapas UI: over-limit notice, admin limits, AI settings | tapas | tapas#28 | Slice 25, Slice 26, Slice 27 | 7, 8 |
| 29 | Tapas docs | tapas | tapas#29 | Slice 28 | none (rationale: admin docs for the new mode) |
| 30 | Tapas against the pack on kind-dev | tapas | tapas#30 | Slice 18, Slice 29 | 1, 2, 3, 4, 6, 7, 8, 10, 11 |
| 31 | Powershift: pack release, access log, Keycloak, trusted clients | powershift | powershift#31 | Slice 3, Slice 18 | 2 |
| 32 | Powershift: Tapas person mode | powershift | powershift#32 | Slice 30, Slice 31 | 1, 2, 3, 3b, 3c, 3d |
| 33 | Powershift: limits on | powershift | powershift#33 | Slice 32 | 5, 6, 7, 8, 9 |
| 34 | Narrated journeys, evidence and follow-ups | tapas | tapas#34 | Slice 33 | 1, 2, 3, 3b, 3c, 3d, 4, 5, 6, 7, 8, 9, 10, 11 |

Parallel streams after the Slice 1 gate (each its own worktree and branch, built against the spec's contracts with fakes):

- Pack usage data: 4 -> 5 -> 6 -> 16 -> 17
- Pack shared libraries and checker: 7 -> 13 -> 14 (15 joins 6, 11, 14)
- Pack key manager: 8; 9 -> 10 -> 11 -> 12 (11 also needs 7)
- Tapas core: 19 -> 20; 21 and 22 from 2; 23 joins 20, 21, 22; then 24 -> 25, 26, 27 -> 28 -> 29
- Powershift: 3 runs as soon as Slice 1 passes and the user says go

Merge order: pack PRs merge in slice order once Slice 18's journeys pass and a pack release is cut; tapas PRs merge after Slice 32's powershift evidence; powershift PRs merge as each step is approved and applied.

---

## Slice 1: Spike checks (hard gate)
**Goal:** The token claims, meter history, model list agreement, processor latency and the exact Envoy Gateway and ext_proc APIs this design relies on are checked and written into a checks file before any code depends on them.
**Repos / branches:** tapas: `model-cost/01-spike` (base: `spec/per-person-model-cost`)
**PRs:** tapas#1 "Spike checks for per-person model cost"
**Depends on:** -
**Contracts touched:** none
**Docs updated:** `docs/superpowers/specs/2026-12-10-per-person-model-cost-design.checks.md` (new), the spec's Design Risks rows (answered)
**Advances journeys:** none (rationale: check-only; confirms Q36-Q39 and the Envoy Gateway and ext_proc APIs before any code depends on them)
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| record | the checks file has sections C1-C5, each with command, output excerpt (claims only) and an `Outcome:` line | every check has an outcome; `grep -nE 'eyJ[A-Za-z0-9_-]{10,}' <checks file>` finds nothing |
| gate | C1-C4 outcomes | all pass, or the user has decided a design change (B5) |

### Task 1: Token claims (Q36) and model list agreement (Q38)
**Rating:** complex

**Files:**
- Create: `docs/superpowers/specs/2026-12-10-per-person-model-cost-design.checks.md`
- Modify: the spec's Design Risks rows for Q36/Q42/Q47 and Q38

**Interfaces:**
- Produces: C1, the claims (`azp`, `aud`, `groups`, `sub`, `preferred_username`) of a token the Tapas broker would mint, and the audience value Slice 31 configures; C2, whether key-manager `GET /api/models` and a call on `llm-internal` agree for a person outside a model's group.

- [x] **Step 1: C1.** On powershift, reproduce the broker's mint for a test person by hand, as `internal/features/authoidc/offline.go` `Mint` does (refresh with the person's offline token under client `javo-javo`, then an RFC 8693 exchange with the Frames audience). Decode the result locally (`cut -d. -f2 | base64 -d | jq '{azp,aud,groups,sub,preferred_username}'`). Record only the claims. If this needs any Keycloak change (a test user, direct grants), ask the user first.
- [x] **Step 2: C2.** As a person outside one model's group (kind-dev `make -C dev integration-up`, or powershift read-only), compare `GET /api/models` on the key manager with `POST /v1/chat/completions` for that model on `llm-internal`: expect the model absent from the list and the call 403. Also record whether `GET /v1/models` on `llm-internal` is filtered by group (spec "Current state", inferred).
- [x] **Step 3: Gate.** If `azp` is not `javo-javo`, `aud` does not carry the exchanged audience, or `groups` is missing, stop and bring it to the user (B5).
- [x] **Step 4: Commit** `docs: check broker token claims and model list agreement`.

### Task 2: Meter history (Q37), processor latency (Q39) and API reading (C5)
**Rating:** complex

**Files:**
- Modify: the checks file (C3, C4, C5); the spec's Design Risks rows for Q37, Q39/Q48 and the `EnvoyExtensionPolicy` row

**Interfaces:**
- Produces: C3, whether adding `groupBy` dimensions to a config-declared meter keeps history queryable, and whether a cost query can group by a new dimension (Q27 row); C4, added latency of a stub processor and the time of a model call with it killed under `failOpen: true`; C5, the versioned references Slices 13-15 build on.

- [x] **Step 1: C3.** On kind-dev (`make -C dev integration-up`), send model calls, add one dimension to `llm_tokens` in `charts/nebari-llm-serving/charts/nebari-openmeter/templates/config.yaml`, restart OpenMeter, then query a window from before the change and run a feature cost query grouped by the new dimension. Record both answers.
- [x] **Step 2: C4.** Attach a stub ext_proc server (answers `CONTINUE` on request headers) with an `EnvoyExtensionPolicy` selecting the model routes by the C1 label; measure p50/p99 of 50 calls with and without it; scale it to zero and time the next call with `failOpen: true`.
- [x] **Step 3: C5.** Read, at the pinned tags, and record file:line links: Envoy Gateway v1.9.1 `api/v1alpha1/envoyextensionpolicy_types.go` and `ext_proc_types.go` (target selectors by label, `processingMode` with request headers only, `failOpen`, `messageTimeout`); the `go-control-plane` release whose ext_proc v3 protos match Envoy 1.39 (`envoy/service/ext_proc/v3`: `ProcessingRequest`, `ImmediateResponse`, `HeaderMutation`); the OpenTelemetry Go SDK and OTLP exporter versions to use in the pack (match the operator's indirect `go.opentelemetry.io/otel` line unless a newer one is needed, and say why).
- [x] **Step 4: Gate.** If C3 loses history or cannot group by the new dimension, or C4 shows a killed processor holding requests, stop and bring it to the user (B5).
- [x] **Step 5: Commit** `docs: check meter history, processor latency and the policy API`.

**Validation evidence (2026-12-10):**
| Step | Result |
|---|---|
| record | checks file has C1 (1 `Outcome:`), C2 (1), C3 (1), C4 (1), C5 (3, one per sub-check); `grep -nE 'eyJ[A-Za-z0-9_-]{10,}'` on it finds nothing (exit 1) |
| gate | C1 pass, C2 pass (caveats feed Slice 8), C4 pass; C3 pass for history and fail for the upgrade path: user chose a pre-upgrade meter update hook (Slice 6, Deviations row 1); C5 pass with corrections folded into Global Constraints and Slices 14-15 |

**Checkpoint review (fable-reviewer, base e0da813c):** no `Block: yes`. Fixed in the plan: the Slice 6 hook must not read the release's meter ConfigMap and must pass the API NetworkPolicy (C1); exit 0 when OpenMeter is not installed, one-way rollback note, a Slice 31 meters row (C2); the spec's label-selection cell says source-only (C3); Slice 15 rows for a hung checker and the identity headers (C4); the model audience's client scope in Slices 31-32 (C5); the stale `/v1/models` line, the pack pin and these checkboxes (C6). Left as is: the stub source and helper scripts stay in the session scratchpad; the checks file keeps the excerpts. Three undeclared deviations added to Deviations.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 2: Architecture registries
**Goal:** The contracts and patterns the user promoted are written to each repo's registry as they are today, so later slices change documented entries.
**Repos / branches:** tapas: `model-cost/02-registries` (base: `model-cost/01-spike`); pack: `model-cost/02-registries` (base: `main`)
**PRs:** tapas#2 "Registries for per-person model cost"; pack#2 "Document usage, key-owner and OpenMeter contracts and service patterns" (links the spec and plan in nebari-dev/tapas)
**Depends on:** Slice 1
**Contracts touched:** T8 `agentproxy.Proxy` and `agentproxy.Upstream` (exported fields), T9 `provider.Request` gains `Bearer` and `Headers`; new `provider.SpendLimitError` and sentinels `provider.ErrAccessOff`, `provider.ErrAccessBlocked` (user, 2026-12-10), T10 Model proxy route `POST /api/ai/openai/v1/chat/completions`, `GET .../models`, T16 `GET` and `PUT /api/admin/ai` (Settings > AI), P4 Usage events `llm.request` and `llm.tokens`: `data` gains `surface`, `agent`, `instance`, `subject`, P5 Meters `llm_tokens` and `llm_requests` `groupBy` gain `surface`, `agent`, `instance`, `subject`, P13 `GET /internal/v1/key-owners/{clientID}`: the answer gains `currentGroups`, `groupsRecorded` and `groupsRecordedAt`, and `subject` is filled from the recorded username when the key has no creator subject, P15 OpenMeter `POST /api/v3/openmeter/features/{id}/cost/query` and `GET /api/v3/openmeter/features`, P18 Usage console server API under `/api/v1/<tenant>`: `/spend`, `/receipts`, `/receipts/count`, `/stream/traffic` gain grouping and filters by surface, agent and instance
**Docs updated:** tapas `docs/architecture/contracts.md` (T8 `agentproxy.Proxy` and `agentproxy.Upstream` (exported fields); T9 `provider.Request` gains `Bearer` and `Headers`; new `provider.SpendLimitError` and sentinels `provider.ErrAccessOff`, `provider.ErrAccessBlocked` (user, 2026-12-10); T10 Model proxy route `POST /api/ai/openai/v1/chat/completions`, `GET .../models`; T16 `GET` and `PUT /api/admin/ai` (Settings > AI)); pack `docs/architecture/contracts.md` (P4 Usage events `llm.request` and `llm.tokens`: `data` gains `surface`, `agent`, `instance`, `subject`; P5 Meters `llm_tokens` and `llm_requests` `groupBy` gain `surface`, `agent`, `instance`, `subject`; P13 `GET /internal/v1/key-owners/{clientID}`: the answer gains `currentGroups`, `groupsRecorded` and `groupsRecordedAt`, and `subject` is filled from the recorded username when the key has no creator subject; P15 OpenMeter `POST /api/v3/openmeter/features/{id}/cost/query` and `GET /api/v3/openmeter/features`; P18 Usage console server API under `/api/v1/<tenant>`: `/spend`, `/receipts`, `/receipts/count`, `/stream/traffic` gain grouping and filters by surface, agent and instance); pack `docs/architecture/patterns.md` (Pack: each Go service is its own module at the repo root (`key-manager/`, `openmeter-setup/`, `usage-console/server/`) that reaches common code through `shared/`; Pack: a key-manager setting is an `LLM_*` environment variable read once in `key-manager/cmd/main.go`, set on the Deployment from a chart value; Pack: key-manager handlers are stdlib `http.ServeMux` routes on a `Handler` that depends on narrow interfaces (`ModelLister`, `KeyManager`); errors are plain-text `http.Error`; Pack: a pack pod that calls OpenMeter carries the label `llm.nebari.dev/openmeter-client: "true"`, which the pack's NetworkPolicy admits; Pack: the collector pipeline is one Benthos file with a Benthos test file beside it; Pack: dollars are computed by OpenMeter at query time, one priced feature per model resource over `llm_tokens`)
**Advances journeys:** none (rationale: promoted contracts and patterns as they are today)
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| tapas docs | `grep -c '^### ' docs/architecture/contracts.md` before and after | grows by the entries added; each new entry has Owner, Consumers with a verified-by command, Promises |
| pack docs | in the pack: `grep -nE 'llm_tokens\|key-owners\|cost/query\|/spend' docs/architecture/contracts.md` | one entry per promoted contract |
| em dashes | `grep -c "$(printf '\342\200\224')"` on every changed file | 0 |

### Task 3: Write the promoted entries in both repos
**Rating:** routine

**Files:**
- Modify: tapas `docs/architecture/contracts.md`; pack `docs/architecture/contracts.md`, `docs/architecture/patterns.md`

- [x] **Step 1:** For each promoted contract, write an entry in the producer repo's `contracts.md` in that file's existing entry format, describing the contract as it is today (not as this work changes it), with the spec row's Consumers and its `Verified by` command re-run now; a consumer list that no longer reproduces is fixed and noted in the PR.
- [x] **Step 2:** Write the six promoted pack patterns to `patterns.md` in its existing format, each with its source file:line from the spec's Existing patterns table and "Confirmed: 2026-12-10 (spec: nebari-dev/tapas docs/superpowers/specs/2026-12-10-per-person-model-cost-design.md)".
- [x] **Step 3: Commit** in each repo: `docs: document contracts and patterns for per-person model cost`.

**Validation evidence (2026-12-10):**
| Step | Result |
|---|---|
| tapas docs | `grep -c '^### '` 86 before, 90 after (T8, T9, T10, T16), each with Owner, Consumers (verified-by re-run), Promises, `Planned change` |
| pack docs | P4 (`:393`), P5 (`:398`), P13 (`:404`), P15 (`:410`), P18 entries present; six patterns added |
| em dashes | 0 in tapas `contracts.md`, pack `contracts.md` and `patterns.md` |

**Checkpoint review (opus, task and slice):** spec compliance pass, Block: no, no Important findings. Four minor fixes made in pack 93d594ed (two pattern line ranges, P15 consumers and verified-by, the `Planned change` intro sentence, P18 `limit` wording). The spec's Existing patterns rows carry the same two line-range slips; left in the spec.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 3: Powershift: pack upgrade, no new behaviour
**Goal:** Powershift runs the current pack release with limits code absent and nothing else changed, so each later rollout step changes one thing.
**Repos / branches:** powershift: `model-cost/03-pack-upgrade` (base: `main`)
**PRs:** powershift#3 "Upgrade the llm-serving pack to <release>"
**Depends on:** Slice 1
**Contracts touched:** none
**Docs updated:** powershift `docs/RUNBOOK.md` (pack pin)
**Advances journeys:** none (rationale: brings powershift to current pack main so later rollout steps change one thing each)
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| sync | `kubectl -n argocd get application nebari-llm-serving -o jsonpath='{.status.sync.status} {.status.health.status}'` | `Synced Healthy` |
| models | a chat message in Tapas and `curl` with an API key to `llm.<domain>` | both 200 |
| usage | the usage console shows the two calls | present, attributed as before |

**Evidence (2026-12-10, after powershift#56 merged at 3d460da):**
| Step | Result |
|---|---|
| sync | `Synced Healthy`; Argo revisions `70a851db` (pack chart) and `3d460daa` (powershift); all pack pods run `sha-aebc0db` (frontend, key-manager, operator, usage-console, openmeter-setup jobs) |
| models | Tapas chat message answered (19:30 UTC); API-key `curl` to `llm.powershift.openteams.app/v1/chat/completions` with `moonshotai/kimi-k3`: `200` (19:33 UTC) |
| usage | OpenMeter `llm_requests` grouped by user, access_path, response_code, model: 19:30 and 19:33 rows `api_key 200 moonshotai/kimi-k3` under the user; the mem0 service account's `jwt` calls also attributed as before |

### Task 4: Pin the current pack release on powershift
**Rating:** complex

**Files:**
- Modify: powershift `apps/pack-apps/nebari-llm-serving.yaml` (chart `targetRevision` and image tags), `docs/RUNBOOK.md`

- [ ] **Step 1:** Read the pack's release notes between 4a88735 and the latest release; list every values or CRD change that powershift's `apps/pack-values/nebari-llm-serving.yaml` must follow. Show the list and the diff to the user.
- [ ] **Step 2:** With the user's go-ahead, commit and open the PR; after they merge or say go, watch Argo CD sync and run the validation rows.
- [ ] **Step 3:** Record the new pin and any value changes in `docs/RUNBOOK.md`.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 4: Caller identity headers carry client and audience
**Goal:** On the internal endpoint with usage metering on (as for `x-auth-subject`), every authenticated request carries the verified token's `azp` in `x-auth-client` and its `aud` in `x-auth-audience`, and a caller can never set either.
**Repos / branches:** pack: `model-cost/04-client-headers` (base: `main`)
**PRs:** pack#4 "Copy the token's azp and aud into trusted caller headers"
**Depends on:** Slice 2
**Contracts touched:** P2 C2 caller identity headers gain `x-auth-client` (the token's `azp`) and `x-auth-audience` (its `aud`)
**Docs updated:** pack `docs/architecture/contracts.md` (P2), `docs/src/content/docs/extending-the-gateway.md` (C2 list)
**Advances journeys:** none (rationale: headers the collector and checker consume in later slices)
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| unit | `cd operator && make test` | ok |
| render | `bash scripts/check-chart-render.sh` | ok |

### Task 5: `claimToHeaders` and `CallerIdentityHeaders` gain client and audience
**Rating:** complex

**Files:**
- Modify: `operator/internal/controller/reconcilers/auth.go` (`claimToHeaders` in `buildJWTSecurityPolicy`), `operator/internal/controller/reconcilers/listener_headers.go` (`CallerIdentityHeaders`)
- Test: the existing reconciler tests beside each file

**Interfaces:**
- Produces: request headers `X-Auth-Client` (claim `azp`) and `X-Auth-Audience` (claim `aud`) on JWT-authenticated routes; both stripped from callers on every listener.

- [ ] **Step 1: Failing tests:** the spec's test row "Operator headers": the generated `SecurityPolicy` maps `azp` to `X-Auth-Client` and `aud` to `X-Auth-Audience`; `CallerIdentityHeaders` contains `x-auth-client` and `x-auth-audience` and the listener patch removes both from requests.
- [ ] **Step 2:** Run `cd operator && go test ./internal/controller/reconcilers/...`. Expected: FAIL.
- [ ] **Step 3:** Implement. Check how Envoy Gateway v1.9.1 renders a list-valued claim (`aud`) into a header (C5 reference) and note it in the contracts entry.
- [ ] **Step 4:** Re-run. Expected: PASS.
- [ ] **Step 5: Commit** `feat(operator): trusted headers for the token's client and audience`.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 5: Usage collector keeps trusted tags and records subject
**Goal:** A usage event carries `surface`, `agent` and `instance` only when the call came by token from a listed trusted client, and every event carries the `subject` it is billed to.
**Repos / branches:** pack: `model-cost/05-collector-tags` (base: `model-cost/04-client-headers`)
**PRs:** pack#5 "Usage events: trusted agent tags and subject"
**Depends on:** Slice 4
**Contracts touched:** P1 Tag headers `x-llm-usage-surface`, `x-llm-usage-agent`, `x-llm-usage-instance`, P3 Access-log fields (`examples/usage-access-log.yaml`) gain `auth_client`, `auth_audience`, `usage_surface`, `usage_agent`, `usage_instance`, P4 Usage events `llm.request` and `llm.tokens`: `data` gains `surface`, `agent`, `instance`, `subject`, P6 Chart value `auth.trustedClients` (list of `{clientId, audience}`)
**Docs updated:** pack `docs/architecture/contracts.md` (P1, P3, P4, P6), `docs/src/content/docs/usage.mdx` (event fields)
**Advances journeys:** 2, 3
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| pipeline | `cd dev && make test-usage-collector` | ok |
| render | `bash scripts/check-chart-render.sh` and `helm lint charts/nebari-llm-serving/` | ok |
| journeys tooling | `make -C dev test-journey-tooling` | ok |

### Task 6: Access-log fields, trusted-client rule and event fields
**Rating:** complex

**Files:**
- Modify: `examples/usage-access-log.yaml` (five fields from request headers), `charts/nebari-llm-serving/files/usage-collector.yaml`, `charts/nebari-llm-serving/values.yaml` (`auth.trustedClients: []`, commented), the collector Deployment template (env from `auth.trustedClients`), `dev/manifests/` copies of the access log and collector patch that the access-log contract lists (run P3's `Verified by` to find them), `operator/.../usage.go` if it embeds the field list
- Test: `charts/nebari-llm-serving/files/usage-collector_benthos_test.yaml`

**Interfaces:**
- Consumes: `x-auth-client`, `x-auth-audience` (Slice 4).
- Produces: event `data.surface`, `data.agent`, `data.instance` (empty strings when untagged), `data.subject` (the event's subject); the collector reads trusted clients from one env variable holding the JSON of `auth.trustedClients`.

- [ ] **Step 1: Failing tests:** the spec's test row "Collector tags": tags kept when `access_path` is `jwt` and one trusted entry matches both `auth_client` and `auth_audience` (audience matched as one of the token's audiences); dropped when only `azp` matches, only `aud` matches, on the API-key path, or with no trusted clients; a value of 129 characters or with a space is dropped and the event kept; `subject` present in every event's `data`, equal to the key owner's subject from a fake key-owners answer (including one filled from a recorded username, Q59); a log line in the old format (no new fields) maps to empty tags.
- [ ] **Step 2:** Run `cd dev && make test-usage-collector`. Expected: FAIL.
- [ ] **Step 3:** Implement in the Benthos pipeline (normalize step); keep the existing event fields and ids unchanged.
- [ ] **Step 4:** Re-run. Expected: PASS.
- [ ] **Step 5: Commit** `feat(usage): keep agent tags from trusted clients and record subject`.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 6: Meters group by tags and subject
**Goal:** OpenMeter's `llm_tokens` and `llm_requests` meters can be grouped and priced by surface, agent, instance and subject, with history before the change still queryable.
**Repos / branches:** pack: `model-cost/06-meters` (base: `model-cost/05-collector-tags`)
**PRs:** pack#6 "Meters: group by surface, agent, instance and subject"
**Depends on:** Slice 5
**Contracts touched:** P5 Meters `llm_tokens` and `llm_requests` `groupBy` gain `surface`, `agent`, `instance`, `subject`, P15 gains OpenMeter `GET` and `PUT /api/v1/meters/{slug}` with consumer `openmeter-setup`'s meters step
**Docs updated:** pack `docs/architecture/contracts.md` (P5, P15), `docs/src/content/docs/usage.mdx` (dimensions; usage before the change has empty tags)
**Advances journeys:** 3
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| render | `bash scripts/check-chart-render.sh` | ok |
| tests | `cd openmeter-setup && go test ./...` and `cd usage-console/server && go test ./...` | ok |
| kind-dev | after `make -C dev integration-up`, one tagged call then a cost query grouped by `subject` | one row for the caller's `sub` with a non-zero cost |
| upgrade | on kind-dev installed from `origin/main` with usage recorded, `helm upgrade` to this branch | the meter hook Job succeeds, the OpenMeter API pod becomes Ready with no `group by mismatch`, and a query of the pre-upgrade window returns the same totals (Slice 1 C3) |

### Task 7: Add the four dimensions to both meters, with a pre-upgrade meter update
**Rating:** complex

**Files:**
- Modify: `charts/nebari-llm-serving/charts/nebari-openmeter/templates/config.yaml`; any copy P5's `Verified by` lists (`openmeter-setup`, `dev/manifests/usage-openmeter-values.yaml`)
- Create: in `openmeter-setup`, a `meters` step that, for each meter in the config, reads the stored meter and `PUT /api/v1/meters/{slug}` with the config's `groupBy` when the stored `groupBy` is a strict subset of it; any other difference (a removed or changed key, another aggregation, event type or value property) fails with a message naming the meter and the difference. A chart template runs it as a Job with `helm.sh/hook: pre-upgrade` (Argo CD maps it to PreSync, which also runs on a first sync), using the existing openmeter-setup image. Helm runs the hook before it applies the release's ConfigMaps, so the Job must not mount the release's meter ConfigMap (it would read the old `groupBy` and do nothing): the new meters reach it rendered into its args or env, or through a hook ConfigMap with a lower `helm.sh/hook-weight`. Its pod carries a label the OpenMeter API NetworkPolicy admits (`charts/nebari-llm-serving/charts/nebari-openmeter/templates/networkpolicy.yaml:15-30`). When the OpenMeter API is not installed yet (no Service, or no endpoints), it exits 0; a reachable API that errors fails the Job.
- Test: the chart render check, asserting the hook Job's meters come from its own args, env or hook ConfigMap and its pod label is one the API NetworkPolicy admits; `openmeter-setup` table-driven tests against a fake OpenMeter (stored equals config: no PUT; stored subset: one PUT with the full config `groupBy`; stored has a key the config lacks: error; meter absent: no PUT, OpenMeter creates it from config; API not installed: exit 0; API answers 5xx: error)
- Docs: the upgrade notes in `docs/src/content/docs/usage.mdx` say the update is one-way: rolling back past this release needs each meter's old `groupBy` restored through `PUT /api/v1/meters/{slug}` first

Why (Slice 1 C3, user decision 2026-12-10): OpenMeter v1.0.0-beta.234 creates meters only from config and its API refuses to start when a stored meter differs (`group by mismatch`); adding keys through the API is allowed.

- [ ] **Step 1: Failing test:** add to `scripts/check-chart-render.sh` an assertion that both meters' `groupBy` hold `surface`, `agent`, `instance`, `subject` (from `$.surface` and so on); run it. Expected: FAIL.
- [ ] **Step 2:** Add the dimensions. Re-run. Expected: PASS.
- [ ] **Step 3:** Failing `openmeter-setup` tests for the meters step (cases in Test above); implement the step and the pre-upgrade hook Job; re-run. Expected: PASS.
- [ ] **Step 4:** Run the kind-dev and upgrade validation rows (Slice 1's C3 recipe).
- [ ] **Step 5: Commit** `feat(openmeter): group meters by surface, agent, instance and subject`.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 7: Shared limits and spend libraries
**Goal:** One shared implementation decides a person's effective limit, the current period and a subject's spend, for the key manager and the checker alike.
**Repos / branches:** pack: `model-cost/07-shared-limits` (base: `main`)
**PRs:** pack#7 "shared: limits and spend"
**Depends on:** Slice 2
**Contracts touched:** P10 `shared/limits` (`Set`, `Effective`, `Period`) and `shared/spend` (`Total`), P15 OpenMeter `POST /api/v3/openmeter/features/{id}/cost/query` and `GET /api/v3/openmeter/features`
**Docs updated:** pack `docs/architecture/contracts.md` (P10; P15 gains the new consumer)
**Advances journeys:** 5
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| unit | `cd shared && go vet ./... && go test -race ./...` | ok |
| tidy | `cd shared && go mod tidy -diff` | no diff |

### Task 8: `shared/limits`: `Amount`, `Set`, `Effective`, `Period`
**Rating:** routine

**Files:**
- Create: `shared/limits/limits.go`, `shared/limits/limits_test.go`

**Interfaces:**
- Produces: exactly the spec's `shared/limits` types and functions: `Amount` (decimal USD, JSON string), `ParseAmount(s string) (Amount, error)`, `Amount.Cmp`, `Amount.String`, `Kind` (`person`, `group`, `default`), `Entry`, `Set`, `Effective`, `(Set) Effective(subject string, groups []string, form oidc.GroupForm) Effective`, `Period(now time.Time) (start, end time.Time)`, and `Over(spent Amount, limit *Amount) bool` (`spent >= *limit`; false for nil).

- [ ] **Step 1: Failing tests** (table-driven): the spec's test row "Effective limit" (person entry wins; else highest group with "no limit" above any amount; else default; else none); Review Focus 1 (`ParseAmount` cases; `Over` with limit 0 and spent 0 is true, spent equal to limit is true); Review Focus 2 (group forms); `Period` for 2026-12-31T23:59:59Z, 2027-01-01T00:00:00Z and a non-UTC input; `Set` JSON round trip including a `null` limit.
- [ ] **Step 2:** Run `cd shared && go test ./limits/...`. Expected: FAIL.
- [ ] **Step 3:** Implement with `math/big.Rat`; normalise groups with the same `oidc` helper the key manager uses for model access.
- [ ] **Step 4:** Re-run. Expected: PASS.
- [ ] **Step 5: Commit** `feat(shared): limits, effective limit and monthly period`.

### Task 9: `shared/spend`: `Costs`, `All`, `Total` over OpenMeter
**Rating:** routine

**Files:**
- Create: `shared/spend/spend.go`, `shared/spend/spend_test.go`
- Modify: `shared/openmeterapi/client.go` only if the grouped cost query needs a helper

**Interfaces:**
- Consumes: `limits.Amount` (Task 8).
- Produces: `spend.Feature`, `spend.Costs` interface, `All`, `Total` exactly as the spec's `shared/spend` block; `spend.OpenMeter` (the production `Costs` over `shared/openmeterapi`), whose `BySubject` runs the feature's cost query grouped by `subject`.

- [ ] **Step 1: Failing tests:** with a fake `Costs`, `All` sums every priced feature per subject and `Total` answers one subject (absent subject is zero); with an `httptest` OpenMeter, `spend.OpenMeter.Features` and `BySubject` parse the v1.0.0-beta.234 answers recorded in Slice 1's C3, and an error status is an error naming the feature, not the body.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Re-run with `-race`. Expected: PASS.
- [ ] **Step 5: Commit** `feat(shared): spend per subject from OpenMeter`.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 8: Key manager lists declared model ids
**Goal:** `GET /api/models` names the model ids a person may call, including each id declared inside a PassthroughModel.
**Repos / branches:** pack: `model-cost/08-model-ids` (base: `main`)
**PRs:** pack#8 "Key manager: list declared model ids"
**Depends on:** Slice 2
**Contracts touched:** P7 Key-manager REST API: `GET /api/models` entries gain `Models`
**Docs updated:** pack `docs/architecture/contracts.md` (P7)
**Advances journeys:** 1
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| unit | `cd key-manager && go test ./...` | ok |
| frontend | `cd frontend && npm run check && npm test` | ok |

### Task 10: `ModelInfo.Models`
**Rating:** routine

**Files:**
- Modify: `key-manager/internal/models/watcher.go` (`ModelInfo.Models []string`), `frontend/src/lib/types.ts`
- Test: `key-manager/internal/models/watcher_test.go`, `key-manager/internal/api/handler_test.go`

- [ ] **Step 1: Failing tests:** a PassthroughModel with `spec.models` `[a, b]` lists `Models: [a, b]`; an LLMModel lists `[its ModelName]`; existing fields keep their values; the JSON key is `Models` (PascalCase, P7).
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement; add `Models?: string[]` to the frontend type.
- [ ] **Step 4:** Re-run. Expected: PASS.
- [ ] **Step 5: Commit** `feat(key-manager): list the model ids each entry serves`.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 9: Key manager accepts trusted clients on listed routes
**Goal:** A token from a listed trusted client (its `azp` and `aud` both matching one entry) can read the model list and limits routes and nothing else.
**Repos / branches:** pack: `model-cost/09-trusted-clients` (base: `main`)
**PRs:** pack#9 "Key manager: trusted clients for the model list and limits"
**Depends on:** Slice 2
**Contracts touched:** P14 Key-manager bearer check, and `shared/oidc.Config` gains `Trusted`, P6 Chart value `auth.trustedClients` (list of `{clientId, audience}`)
**Docs updated:** pack `docs/architecture/contracts.md` (P14, P6 gains the key manager as consumer), `docs/src/content/docs/configuration.mdx` (`auth.trustedClients`)
**Advances journeys:** 1, 8
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| unit | `cd shared && go test -race ./oidc/...` and `cd key-manager && go test ./...` | ok |
| render | `bash scripts/check-chart-render.sh` | ok |

### Task 11: `oidc.Config.Trusted` and the route rule
**Rating:** complex

**Files:**
- Modify: `shared/oidc/validator.go` (`TrustedClient`, `Config.Trusted`, a way for the caller to know the token was accepted as a trusted client's), `key-manager/internal/api/middleware.go`, `key-manager/cmd/main.go` (`LLM_TRUSTED_CLIENTS`), `charts/nebari-llm-serving/templates/key-manager-deployment.yaml` (renders `{{ .Values.auth.trustedClients | default list | toJson }}`), `charts/nebari-llm-serving/values.yaml` (`auth.trustedClients: []` with the same comment as Task 6; whichever of Slices 5 and 9 merges second keeps one copy)
- Test: `shared/oidc/validator_test.go`, `key-manager/internal/api/middleware_test.go`

**Interfaces:**
- Produces: `oidc.TrustedClient{ClientID, Audience}` and `Config.Trusted` exactly as the spec; a request context value the middleware sets for a trusted client's token, read by the route rule; trusted routes are `GET /api/models`, `GET /api/limits/me` and the limits admin routes (`/api/limits`, `/api/limits/default`, `/api/limits/groups`, `/api/limits/people`).

- [ ] **Step 1: Failing tests:** the spec's P14 paragraph as table rows: SPA token accepted everywhere as today; trusted token (`azp` and `aud` both match) gets 200 on `GET /api/models` and 403 on `/api/keys` and `/api/me`; `azp` match with another `aud` is 401; `aud` match with another `azp` is 401; with `ClientID` empty, a trusted token is still held to the trusted routes; the usage console's `oidc.Config` literal (no `Trusted`) behaves as before.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement; `LLM_TRUSTED_CLIENTS` is the JSON of `auth.trustedClients`; a malformed value fails startup naming the variable.
- [ ] **Step 4:** Re-run with `-race`. Expected: PASS.
- [ ] **Step 5: Commit** `feat(key-manager): accept trusted clients on the model list and limits routes`.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 10: Key manager records current groups; key owners answer them
**Goal:** The key manager remembers each person's current groups and username from the tokens it sees, and the key-owners answer gives them, and a subject for keys minted without one.
**Repos / branches:** pack: `model-cost/10-identity-record` (base: `model-cost/09-trusted-clients`)
**PRs:** pack#10 "Key manager: record current groups and answer them for key owners"
**Depends on:** Slice 9
**Contracts touched:** P17 Key manager's record of each person's current groups and username, P13 `GET /internal/v1/key-owners/{clientID}`: the answer gains `currentGroups`, `groupsRecorded` and `groupsRecordedAt`, and `subject` is filled from the recorded username when the key has no creator subject
**Docs updated:** pack `docs/architecture/contracts.md` (P17, P13)
**Advances journeys:** 6
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| unit | `cd key-manager && go test -race ./...` | ok |
| render | `bash scripts/check-chart-render.sh` | ok |

### Task 12: `identity.Recorder` and `ConfigMapRecorder`
**Rating:** complex

**Files:**
- Create: `key-manager/internal/identity/record.go`, `key-manager/internal/identity/record_test.go`
- Modify: `key-manager/internal/api/middleware.go` (hand every accepted token's `sub`, groups and `preferred_username` to the recorder), `key-manager/cmd/main.go`, `charts/nebari-llm-serving/templates/key-manager-role.yaml` (only if the identities ConfigMap needs a rule the role lacks), `charts/nebari-llm-serving/templates/key-manager-deployment.yaml` (env naming the identities ConfigMap, `<fullname>-identities`)
- Test: `key-manager/internal/api/middleware_test.go`

**Interfaces:**
- Produces: `identity.Seen`, `identity.Recorder` (`Record`, `Lookup`, `ByUsername`) exactly as the spec; `identity.NewConfigMapRecorder(c client.Client, namespace, name string, now func() time.Time) *ConfigMapRecorder`.

- [ ] **Step 1: Failing tests** against controller-runtime's fake client: missing ConfigMap is an empty record; first token writes; the same groups and name within a day writes nothing; the same after more than a day rewrites `recordedAt`; changed groups write at once; a `resourceVersion` conflict is retried; `ByUsername` finds the record; a failed write is logged and the request still succeeds (middleware test).
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement per the spec's P13, P17 paragraph (read, change one entry, update with `resourceVersion`, retry on conflict).
- [ ] **Step 4:** Re-run with `-race`. Expected: PASS.
- [ ] **Step 5: Commit** `feat(key-manager): record each person's current groups and username`.

### Task 13: Key owners answer current groups and fill a missing subject
**Rating:** complex

**Files:**
- Modify: `key-manager/internal/identity/lookup.go` (`Owner` fields), its handler
- Test: `key-manager/internal/identity/lookup_test.go`

**Interfaces:**
- Consumes: `identity.Recorder` (Task 12).
- Produces: `Owner.CurrentGroups`, `GroupsRecorded`, `GroupsRecordedAt` exactly as the spec; `groups` keeps its mint-time meaning.

- [ ] **Step 1: Failing tests:** owner seen: `currentGroups`, `groupsRecorded: true`, `groupsRecordedAt`; owner never seen: `groupsRecorded: false` and neither field; a key with no creator subject whose creator username has a record answers that record's subject (Q59); with no record, an empty subject as today; `username` is the recorded one when present.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Re-run. Expected: PASS.
- [ ] **Step 5: Commit** `feat(key-manager): key owners answer current groups`.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 11: Limits store and limits API
**Goal:** Pack admins set default, group and personal limits through the key manager's API, and any person can read their own spend, limit and reset time.
**Repos / branches:** pack: `model-cost/11-limits-api` (base: `model-cost/10-identity-record`, rebased on Slice 7 if merged, else merging `model-cost/07-shared-limits` in)
**PRs:** pack#11 "Key manager: limits store and API"
**Depends on:** Slice 7, Slice 10
**Contracts touched:** P8 Limits API `GET /api/limits/me`, `GET /api/limits`; `PUT` and `DELETE /api/limits/default`, `/api/limits/groups`, `/api/limits/people`, P9 Limits store, P12 Chart values `limits.enabled` (default false) and `limits.*`
**Docs updated:** pack `docs/architecture/contracts.md` (P8, P9, P12 key-manager values)
**Advances journeys:** 5, 8
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| unit | `cd key-manager && go vet ./... && go test -race ./...` | ok |
| tidy | `cd key-manager && go mod tidy -diff` | no diff |
| render | `bash scripts/check-chart-render.sh` | ok; with `limits.enabled: false` the key manager Deployment is unchanged but for env defaults |

### Task 14: `limits.ConfigMapStore`
**Rating:** complex

**Files:**
- Create: `key-manager/internal/limits/store.go`, `key-manager/internal/limits/store_test.go`

**Interfaces:**
- Consumes: `limits.Set`, `limits.Entry` (Task 8).
- Produces: `limits.Store` interface and `NewConfigMapStore(c client.Client, namespace, name string) *ConfigMapStore` per the spec's P9 paragraph.

- [ ] **Step 1: Failing tests** (fake client): missing object or key is an empty `Set`; `Put` then `Load` round-trips each kind; `Delete` of an absent entry is no error; a conflict on update is retried and the other writer's entry survives.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Re-run with `-race`. Expected: PASS.
- [ ] **Step 5: Commit** `feat(key-manager): limits store in a ConfigMap`.

### Task 15: `limits.Handler`, routes, env and chart values
**Rating:** complex

**Files:**
- Create: `key-manager/internal/limits/handler.go`, `key-manager/internal/limits/handler_test.go`
- Modify: `key-manager/cmd/main.go` (`LLM_LIMITS_ENABLED`, `LLM_LIMITS_ADMIN_GROUPS`, the store and costs, routes behind `api.AuthMiddleware`, OpenTelemetry setup per Slice 1 C5), `charts/nebari-llm-serving/values.yaml` (`limits.enabled: false`, `limits.adminGroups`), `charts/nebari-llm-serving/templates/key-manager-deployment.yaml` (env; the `llm.nebari.dev/openmeter-client: "true"` label when `limits.enabled`), `charts/nebari-llm-serving/templates/openmeter-networkpolicy.yaml` if the label alone does not admit it

**Interfaces:**
- Consumes: `limits.Store` (Task 14), `spend.Costs`, `spend.Total` (Task 9), `identity.Recorder` (Task 12).
- Produces: `limits.NewHandler(...)` and `RegisterRoutes` exactly as the spec; the P8 paragraph's routes, bodies, statuses and 404 when off.

- [ ] **Step 1: Failing tests:** the spec's test row "Limits API and bearer check" (routes, admin group check, bodies, optional `name`, 404 when off, group and subject from body or query and 400 without them); journey 5's cases through `GET /api/limits/me` (override, group, default, two groups, none); a group of `/org/team-a` in a `DELETE` query; a person row's `username` from the record, else the stored `name`; `limit` given as a JSON number is 400 (Review Focus 1); a trusted client's token reaches these routes and still needs the admin group for admin routes; with no `OTEL_EXPORTER_OTLP_ENDPOINT`, with an unreachable one, and with `OTEL_SDK_DISABLED=true`, the key manager's telemetry setup returns and `GET /api/limits/me` answers; an in-memory exporter sees one span per limits request.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement in the `Handler on narrow interfaces` pattern with plain-text `http.Error`.
- [ ] **Step 4:** Re-run with `-race`. Expected: PASS.
- [ ] **Step 5: Commit** `feat(key-manager): limits API`.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 12: Key manager limits pages
**Goal:** In the key manager's web page, a person sees their spend, limit and reset date, and a pack admin sets and removes default, group and personal limits.
**Repos / branches:** pack: `model-cost/12-limits-pages` (base: `model-cost/11-limits-api`)
**PRs:** pack#12 "Key manager: my limit and limits admin pages"
**Depends on:** Slice 11
**Contracts touched:** none
**Docs updated:** `docs/src/content/docs/usage.mdx` (setting limits)
**Advances journeys:** 5
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| frontend | `cd frontend && npm ci && npm run check && npm test && npm run build` | ok |

### Task 16: `LimitCard`, `LimitsAdmin` and their hooks
**Rating:** routine

**Files:**
- Create: `frontend/src/components/LimitCard/`, `frontend/src/components/LimitsAdmin/`, `frontend/src/hooks/useMyLimit.ts`, `frontend/src/hooks/useLimits.ts` (each component with a test beside it, in the folder's existing test style)
- Modify: `frontend/src/App.tsx`, `frontend/src/lib/types.ts`

- [ ] **Step 1: Failing tests:** `LimitCard` shows spent, limit (or "No limit"), source and the reset date; `LimitsAdmin` renders only when `/api/me` groups include an admin group, lists default, groups and people (username shown), saves with `PUT` bodies per P8 and removes with `DELETE ?group=` / `?subject=`; a 400 shows the server's text.
- [ ] **Step 2:** Run `npm test`. Expected: FAIL.
- [ ] **Step 3:** Implement following the existing `KeysCard` component and hooks.
- [ ] **Step 4:** Re-run. Expected: PASS.
- [ ] **Step 5: Commit** `feat(frontend): my limit and limits admin`.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 13: Limit checker: decision and background spend
**Goal:** A checker decision answers allow or refuse from limits and in-memory spend, never calling OpenMeter, and the spend it uses is refreshed in the background with the outage and month-boundary rules.
**Repos / branches:** pack: `model-cost/13-checker-core` (base: `model-cost/07-shared-limits`)
**PRs:** pack#13 "Limit checker: decision and spend cache"
**Depends on:** Slice 7
**Contracts touched:** P11 Limit checker: external processor on the model routes, and its refusal (429, header `x-llm-limit: exceeded`, OpenAI error body `type: "spend_limit_exceeded"`, no `Retry-After`)
**Docs updated:** pack `docs/architecture/contracts.md` (P11, decision rules)
**Advances journeys:** 6, 9
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| unit | `cd limit-checker && go vet ./... && go test -race ./...` | ok |
| tidy | `cd limit-checker && go mod tidy -diff` | no diff |

### Task 17: `spendcache.Cache`
**Rating:** complex

**Files:**
- Create: `limit-checker/go.mod` (module `github.com/nebari-dev/llm-serving-pack/limit-checker`, `replace` for `shared` as `key-manager/go.mod` does), `limit-checker/internal/spendcache/cache.go`, `cache_test.go`
- Modify: `.github/workflows/test.yaml` and `lint.yaml` (the module's tidy, vet and test steps)

**Interfaces:**
- Consumes: `spend.Costs`, `spend.All`, `limits.Period` (Tasks 8, 9).
- Produces: `spendcache.Cache{Costs, Every, Now}`, `Run(ctx)`, `Spent(subject) (limits.Amount, time.Duration, bool)` exactly as the spec; an `Age()` for the gauge.

- [ ] **Step 1: Failing tests** with a fake `Costs` and a fake clock: the spec's test row "Checker to OpenMeter" for the cache (one `All` per interval; before the first refresh `loaded` is false; a failed refresh keeps the totals at any age within the month; at the month boundary the totals are dropped and `loaded` is false until a refresh for the new month succeeds; absent subject is zero once loaded; age grows during an outage and resets on success); `Run` returns when its context ends.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement; swap totals atomically; the refresh runs on `Run`'s own context, never a request's.
- [ ] **Step 4:** Re-run with `-race`. Expected: PASS.
- [ ] **Step 5: Commit** `feat(limit-checker): background spend cache`.

### Task 18: `check.Checker.Decide`
**Rating:** complex

**Files:**
- Create: `limit-checker/internal/check/check.go`, `check_test.go`

**Interfaces:**
- Consumes: `spendcache.Cache` as `check.Spend` (Task 17), `limits.Set.Effective`, `limits.Over` (Task 8).
- Produces: `check.Caller`, `check.Decision`, `check.Limits`, `check.Owners`, `check.Spend`, `check.Checker` and `Decide` exactly as the spec; `check.GroupsMaxAge = 7 * 24 * time.Hour`, applied by `sources.Owners`; `Decide` uses the groups `Owners.Owner` answers.

- [ ] **Step 1: Failing tests** with fakes: the spec's test rows "Checker to OpenMeter" (Decide makes no OpenMeter call; person over at the last refresh stays refused during an outage; under passes), and "Checker to the key manager" (owner mapped; groups answered by `Owners` are used; nil groups fall to the person entry then the default; never mint-time groups; a 404 owner limits the key as its own subject; an owner lookup error fails open with reason `owner_lookup`); a limits read error fails open with reason `limits`; before the first refresh, fail open with reason `spend_not_loaded`; an over-limit person refused regardless of model (Q31).
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Re-run with `-race`. Expected: PASS.
- [ ] **Step 5: Commit** `feat(limit-checker): decide from limits and cached spend`.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 14: Limit checker: server, sources and image
**Goal:** The checker runs as a gRPC external processor that reads request headers only, answers over-limit calls with the agreed 429, reads limits and key owners from the key manager's sources, emits its telemetry, and ships as an image.
**Repos / branches:** pack: `model-cost/14-checker-server` (base: `model-cost/13-checker-core`)
**PRs:** pack#14 "Limit checker: ext_proc server and image"
**Depends on:** Slice 13
**Contracts touched:** P11 Limit checker: external processor on the model routes, and its refusal (429, header `x-llm-limit: exceeded`, OpenAI error body `type: "spend_limit_exceeded"`, no `Retry-After`), P16 Pack telemetry: counters `llm.limit.checks`, `llm.limit.refusals`, `llm.limit.fail_open`, one span per check, `OTEL_*` only
**Docs updated:** pack `docs/architecture/contracts.md` (P11 refusal shape, P16)
**Advances journeys:** 6, 9, 11
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| unit | `cd limit-checker && go vet ./... && go test -race ./...` | ok |
| tidy | `cd limit-checker && go mod tidy -diff` | no diff |
| image | `docker build -f limit-checker/Dockerfile .` | builds |

### Task 19: `sources.Limits` and `sources.Owners`
**Rating:** complex

**Files:**
- Create: `limit-checker/internal/sources/limits.go`, `owners.go`, tests beside them

**Interfaces:**
- Produces: `sources.NewLimits(c client.WithWatch, namespace, name string) *Limits` (a `check.Limits` that watches the one ConfigMap and serves the last good `Set`); `sources.Owners{BaseURL string; HTTP *http.Client; TTL time.Duration; Now func() time.Time}` (a `check.Owners` over P13, caching answers for `TTL`, with a request timeout shorter than `messageTimeout`).

- [ ] **Step 1: Failing tests:** limits: missing object is an empty `Set`; an update is seen without a restart; a malformed `limits.json` keeps the last good `Set` and answers an error once; owners (`httptest`): mapped subject; groups answered only when `groupsRecordedAt` is within `check.GroupsMaxAge` of `Now()` at the time of the call (6 days: groups; 8 days, `groupsRecorded: false` or absent: nil), also for an answer served from the cache; 404 is `found: false`; timeout and 5xx are errors; a cached answer is reused within `TTL`.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Re-run with `-race`. Expected: PASS.
- [ ] **Step 5: Commit** `feat(limit-checker): limits and key-owner sources`.

### Task 20: `extproc.Server`, `cmd/main.go`, telemetry, Dockerfile and CI image
**Rating:** complex

**Files:**
- Create: `limit-checker/internal/extproc/server.go`, `server_test.go`, `limit-checker/internal/extproc/metrics.go`, `limit-checker/cmd/main.go`, `limit-checker/Dockerfile` (like `key-manager/Dockerfile`)
- Modify: `.github/workflows/build-images.yaml` (job `limit-checker`, context `.`, dockerfile `limit-checker/Dockerfile`)

**Interfaces:**
- Consumes: `check.Checker` (Task 18), sources (Task 19), `spendcache.Cache` (Task 17).
- Produces: `extproc.NewServer(c *check.Checker, m *Metrics) *Server`; identity from `x-auth-subject` and `x-auth-groups` (token path) or `x-llm-client-id` (key path); refusal per P11.

- [ ] **Step 1: Failing tests** with an in-process gRPC client: the spec's test row "Envoy to the checker" (headers only; the 429 with `x-llm-limit: exceeded`, body `{"error":{"type":"spend_limit_exceeded",...}}`, no `Retry-After`; token and API-key identity); counters `llm.limit.checks`, `llm.limit.refusals`, `llm.limit.fail_open{reason}` and gauge `llm.limit.spend_age` read from an in-memory reader; one span per check; with no `OTEL_EXPORTER_OTLP_ENDPOINT`, and with an unreachable one, `main`'s setup returns and checks still answer.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement against the `go-control-plane` and OpenTelemetry versions recorded in Slice 1 C5; at debug level, log the request header names of each check (names only, never values); `main` reads env (`LLM_LIMITS_*`, the ConfigMap name, the key-owners URL, `LLM_SPEND_REFRESH`, `LLM_OWNER_TTL`), starts `go cache.Run(ctx)`, serves gRPC and a health port. Telemetry setup honours `OTEL_SDK_DISABLED=true` itself and shuts down under a 5s context (C5).
- [ ] **Step 4:** Re-run with `-race`; build the image. Expected: PASS, builds.
- [ ] **Step 5: Commit** `feat(limit-checker): ext_proc server, telemetry and image`.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 15: Chart: limit checker, extension policy and guards
**Goal:** With `limits.enabled: true`, the chart runs the checker in front of every model route on both endpoints with fail-open, two replicas and a PDB, admits it to OpenMeter and the key manager, refuses to render without usage metering, and warns about unpriced models.
**Repos / branches:** pack: `model-cost/15-chart` (base: `model-cost/14-checker-server`, with Slices 6 and 11 merged or merged in)
**PRs:** pack#15 "Chart: limit checker and extension policy"
**Depends on:** Slice 6, Slice 11, Slice 14
**Contracts touched:** P12 Chart values `limits.enabled` (default false) and `limits.*`, P11 Limit checker: external processor on the model routes, and its refusal (429, header `x-llm-limit: exceeded`, OpenAI error body `type: "spend_limit_exceeded"`, no `Retry-After`)
**Docs updated:** pack `docs/architecture/contracts.md` (P12), `docs/src/content/docs/configuration.mdx` (`limits.*`), `docs/src/content/docs/extending-the-gateway.md` (the shipped limit checker as an instance of the processor notes)
**Advances journeys:** 6, 9
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| lint | `helm lint charts/nebari-llm-serving/` | ok |
| render | `bash scripts/check-chart-render.sh` and `make chart-check-examples` | ok; default render unchanged (`make chart-diff-render` shows only new files gated off) |
| guard | `helm template charts/nebari-llm-serving --set limits.enabled=true --set usage.enabled=false` | fails naming `limits.enabled` |
| guard (OpenMeter) | `helm template charts/nebari-llm-serving --set limits.enabled=true --set openmeter.enabled=false` | fails naming `limits.enabled` |
| kind-dev | `make -C dev integration-up` with limits on; scale the checker to 0; one model call | 200 |
| filter order | with limits on, one over-limit call on a model route; `kubectl logs` the AI Gateway ext_proc and the checker | the checker refuses with 429; the order seen matches the pack doc ("after Envoy AI Gateway's own processor") |
| hung checker | the Slice 1 C4 stub image changed to sleep past `messageTimeout`, put behind the policy in place of the checker; one model call | 200 in about `messageTimeout` |
| headers seen | the checker's debug log of request header names on one call | `x-auth-subject`, `x-auth-groups`, `x-llm-client-id` present |

### Task 21: Checker templates, policy, RBAC, network policies, guard and notes
**Rating:** complex

**Files:**
- Create: `charts/nebari-llm-serving/templates/limit-checker-deployment.yaml`, `-service.yaml`, `-pdb.yaml`, `-serviceaccount.yaml`, `-role.yaml`, `-rolebinding.yaml`, `-extensionpolicy.yaml`
- Modify: `charts/nebari-llm-serving/values.yaml` (`limits.*`: image, replicas 2, `messageTimeout`, refresh interval, owner TTL, resources), `templates/key-manager-networkpolicy.yaml` (admit the checker), `templates/openmeter-networkpolicy.yaml` or the label, `templates/NOTES.txt` (Q64), the chart's validation helper (Q53); `dev/` profile so `integration-up` can turn limits on

- [ ] **Step 1:** Write render assertions in `scripts/check-chart-render.sh`'s existing style: with limits on, the policy selects `HTTPRoute`s by `matchLabels` `app.kubernetes.io/managed-by: nebari-llm-operator` (C5), sets `processingMode.request: {}` explicitly (Envoy Gateway sends nothing when `processingMode` is absent, C5) and no response or body phase, sets `failOpen: true` and `messageTimeout`; when model routes live outside the policy's namespace, `targetSelectors[].namespaces.from` and a ReferenceGrant per route namespace (C5); the Role names only the limits ConfigMap (`get`, `list`, `watch`); the PDB `minAvailable: 1`; the guard and NOTES warnings. Run. Expected: FAIL.
- [ ] **Step 2:** Implement using the C5 field names.
- [ ] **Step 3:** Re-run; run the kind-dev row. Expected: PASS, 200.
- [ ] **Step 4: Commit** `feat(chart): limit checker behind limits.enabled`.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 16: Usage console server: breakdown by surface, agent, instance
**Goal:** The usage console's API groups and filters spend and receipts by surface, agent and instance, and answers as before without the new parameters.
**Repos / branches:** pack: `model-cost/16-console-server` (base: `model-cost/06-meters`)
**PRs:** pack#16 "Usage console server: surface, agent and instance"
**Depends on:** Slice 6
**Contracts touched:** P18 Usage console server API under `/api/v1/<tenant>`: `/spend`, `/receipts`, `/receipts/count`, `/stream/traffic` gain grouping and filters by surface, agent and instance
**Docs updated:** pack `docs/architecture/contracts.md` (P18)
**Advances journeys:** 3b
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| unit | `cd usage-console/server && go vet ./... && go test ./...` | ok |

### Task 22: Three more dimensions in the server's queries
**Rating:** routine

**Files:**
- Modify: `usage-console/server/internal/openmeter/usage.go`, `filter.go`, `spend.go`, `receipts.go`, `stream.go`, `usage-console/server/internal/model/types.go`
- Test: the test files beside each

- [ ] **Step 1: Failing tests** (`httptest` OpenMeter): the spec's test row "Usage console breakdown" for the server: `/spend` grouped by `surface`, by `agent`, by `instance`; each filter with any-of semantics like `team`; a receipt carries the three values; requests without them answer byte-identical to a golden from today.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Re-run. Expected: PASS.
- [ ] **Step 5: Commit** `feat(usage-console): group and filter by surface, agent and instance`.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 17: Usage console UI: breakdown by surface, agent, instance
**Goal:** An admin groups spend by surface and agent, and filters by instance, in the usage console.
**Repos / branches:** pack: `model-cost/17-console-ui` (base: `model-cost/16-console-server`)
**PRs:** pack#17 "Usage console: surface, agent and instance in the UI"
**Depends on:** Slice 16
**Contracts touched:** none
**Docs updated:** `docs/src/content/docs/usage.mdx` (the breakdown)
**Advances journeys:** 3b
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| console | `cd usage-console/console && npm ci --ignore-scripts && VITE_DATA=api npm run build && npm test` | ok |

### Task 23: Grouping and filters in the spend and traffic pages
**Rating:** routine

**Files:**
- Modify: `usage-console/console/src/pages/spend.tsx`, `spend-data.ts`, `traffic.tsx`, `src/state/traffic-feed.ts`, `src/data/mock.ts`, `src/components/gw/receipt-drawer.tsx`, `src/data/catalog.ts`

- [ ] **Step 1: Failing tests** (vitest, mock mode): spend grouping options include surface, agent, instance; the three filters reach the request; a receipt shows its surface, agent and instance; mock data has `chat/pi` and `app/pi` rows.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Re-run. Expected: PASS.
- [ ] **Step 5: Commit** `feat(usage-console): breakdown by surface, agent and instance`.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 18: Pack journeys and docs
**Goal:** The pack's journey suite proves tags, limits, fail-open and telemetry on kind-dev, and the docs describe the whole feature, so a pack release can be cut.
**Repos / branches:** pack: `model-cost/18-journeys` (base: `main` once Slices 4-17 have merged; otherwise the top of the stream branches merged together)
**PRs:** pack#18 "Journeys and docs for spend limits and agent tags"
**Depends on:** Slice 5, Slice 8, Slice 12, Slice 15, Slice 17
**Contracts touched:** none
**Docs updated:** `docs/src/content/docs/usage.mdx`, `configuration.mdx`, `extending-the-gateway.md` (final pass), `tests/journeys/features.toml` (F16, F17)
**Advances journeys:** 2, 3, 5, 6, 9, 11
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| tooling | `make -C dev test-journey-tooling` | ok |
| journeys | `make -C dev integration-up && make -C dev integration-test FEATURES=F14,F16,F17` | all pass |
| docs | `make docs-build && make docs-check-links && make docs-test` | ok |

### Task 24: Journey features F16 (spend limits) and F17 (agent tags)
**Rating:** routine

**Files:**
- Create: `tests/journeys/journeys/test_limits.py`, `tests/journeys/llm_journeys/limits.py`, `tests/journeys/tests_lib/test_limits.py`
- Modify: `tests/journeys/features.toml`, `tests/journeys/journeys/test_usage.py` (tags), `tests/journeys/llm_journeys/keys.py` (`Models`)

- [ ] **Step 1:** Add F16 "A person over their monthly spend limit is refused with 429 on token and API-key paths while others pass; the checker failing open lets calls through" and F17 "Usage events carry surface, agent and instance only from a trusted client, and subject always" in `features.toml`.
- [ ] **Step 2: Failing journeys** (tiers `integration`): limits set through the API as admin (journey 5 cases); with a person over: `curl` to `llm-internal` with their token and to `llm` with their API key both 429 with `x-llm-limit: exceeded`, another person 200 (journey 6, pack half); OpenMeter blocked by a NetworkPolicy: a person under passes, one already over stays refused, `llm.limit.fail_open` and `llm.limit.spend_age` move (journey 9); checker scaled to zero: 200; a trusted-client token's tags land in the event, a forged tag from a non-trusted token does not (journey 2 pack half); telemetry with no and with an unreachable endpoint (journey 11 pack half). Run. Expected: FAIL before the stack is deployed, PASS after.
- [ ] **Step 3:** Implement helpers in `llm_journeys/` and unit-test them in `tests_lib/`.
- [ ] **Step 4:** Run the validation rows. Expected: PASS.
- [ ] **Step 5: Commit** `test(journeys): spend limits and agent tags`.

### Task 25: Docs final pass
**Rating:** routine

**Files:**
- Modify: `docs/src/content/docs/usage.mdx` (limits: the rule D8, the period, overshoot from the spec's Non-goals, the unpriced-model warning), `configuration.mdx` (every new value), `extending-the-gateway.md`; `README.md` "No per-user quotas" line

- [ ] **Step 1:** Write the sections; run `make docs-build docs-check-links docs-test`. Expected: ok.
- [ ] **Step 2: Commit** `docs: spend limits and agent tags`.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 19: Tapas: person mode config, template agent, caller kinds
**Goal:** Tapas accepts and validates `ai.identity: person` and its settings, templates can name their agent, and the broker knows the new caller kinds, with shared mode unchanged.
**Repos / branches:** tapas: `model-cost/19-config` (base: `model-cost/02-registries`)
**PRs:** tapas#19 "Person model mode: config, template agent and caller kinds"
**Depends on:** Slice 2
**Contracts touched:** T1 Tapas config `ai.identity`, `ai.person.service`, `ai.person.keyManagerURL`, `ai.person.hiddenModels`, T4 `agenttoken.Agent.Kind` values and the `agent_kind` field of log event `agent_token.issued` gain `session`, `token`, `job`, T6 Template setting `agent` (`TemplateSpec.Agent`)
**Docs updated:** tapas `docs/architecture/contracts.md` (T1, T4, T6), `deploy/helm/javo/values.yaml` (commented `ai.identity`, `ai.person.*`)
**Advances journeys:** 10
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| unit | `go test -count=1 -race ./internal/config/... ./internal/model/... ./internal/gateway/agenttoken/...` | ok |
| local | `make test-local` | ok |
| vet | `go vet ./...` | ok |

### Task 26: `AICfg.Identity`, `AIPersonCfg` and validation
**Rating:** routine

**Files:**
- Modify: `internal/config/config.go` (`AICfg`, `AIPersonCfg`, `Platform.Validate`), `deploy/helm/javo/values.yaml`
- Test: `internal/config/config_test.go`

**Interfaces:**
- Produces: `config.AICfg.Identity` (`"shared"` default, `"person"`), `config.AICfg.Person` of type `AIPersonCfg{Service, KeyManagerURL string; HiddenModels []string}`; `AICfg.PersonMode() bool`.

- [ ] **Step 1: Failing tests:** each failure of the spec's T1 paragraph names its key (`ai.provider`, `ai.baseURL`, `agentTokens.enabled`, `ai.person.service`, `ai.person.keyManagerURL` with no scheme, `ftp://`, no host, a user, a query, a fragment); an unknown `ai.identity` value names `ai.identity`; empty `ai.identity` is shared; a valid person config loads; journey 10: a config with no `ai.identity` is shared mode.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement with `bad(key, ...)`, never echoing a secret.
- [ ] **Step 4:** Re-run. Expected: PASS.
- [ ] **Step 5: Commit** `feat(config): ai.identity and ai.person`.

### Task 27: `TemplateSpec.Agent`, shipped templates and agent kinds
**Rating:** routine

**Files:**
- Modify: `internal/model/template.go` (field and validation), `deploy/helm/javo/files/templates/pi.yaml`, `chat.yaml` (`agent: pi`), `claude-code.yaml` (`agent: claude-code`), `internal/gateway/agenttoken/agenttoken.go` (`AgentSession`, `AgentToken`, `AgentJob`)
- Test: `internal/model/validate_test.go`, `internal/gateway/agenttoken/agenttoken_test.go`

- [ ] **Step 1: Failing tests:** `agent` accepts `pi`, `claude-code`, a 32-character name; refuses uppercase, `_`, a space and 33 characters, each naming `spec.agent`; the shipped templates load with the expected `agent`; `agent_token.issued` logs `agent_kind` `session`, `token`, `job` for requests of those kinds.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Re-run. Expected: PASS.
- [ ] **Step 5: Commit** `feat(model): templates name their agent; broker caller kinds`.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 20: Tapas: `authn.ModelRequest` and agent caps
**Goal:** For any request under `/api/`, `authn` says whether it may call a model as a person and builds the broker request and the tags from the verified credential alone.
**Repos / branches:** tapas: `model-cost/20-model-request` (base: `model-cost/19-config`)
**PRs:** tapas#20 "authn: ModelRequest and the caps it reads"
**Depends on:** Slice 19
**Contracts touched:** T2 `authn.ModelRequest`, `authn.SignInModelRequest`, `authn.ModelTags`, `authn.ErrNoModelCaller`, T3 `authn` is the only constructor of `agenttoken.Request`; `AgentRequest`, `AgentRequestFromToken`, `ApprovalRequest`, T5 `authn.AgentCaps` gains `Agent string` and `Chat bool`
**Docs updated:** tapas `docs/architecture/contracts.md` (T2, T3 lists five constructors, T5)
**Advances journeys:** 2, 3, 4
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| unit | `go test -count=1 -race ./internal/gateway/authn/... ./internal/gateway/apps/... ./internal/gateway/agenttoken/... ./internal/gateway/...` | ok, `TestOnlyAuthnBuildsARequest` included |
| local | `make test-local` | ok |

### Task 28: `AgentCaps.Agent` and `Chat` from `apps.AgentTokens`
**Rating:** complex

**Files:**
- Modify: `internal/gateway/authn/authn.go` (`AgentCaps`), `internal/gateway/apps/apiaccess.go:124-163` (`AgentTokens`)
- Test: `internal/gateway/apps/apiaccess_test.go`, `internal/gateway/mcp_test.go` (the existing `connectorCaller` cases)

**Interfaces:**
- Produces: `authn.AgentCaps{Deploy, Model, Trusted, Frames bool; Agent string; Chat bool}`.

- [ ] **Step 1: Failing tests:** the spec's T5, T6 paragraph: a template with `agentModel` and `agent: pi` gives `Model`, `Agent: "pi"`; kind `chat` sets `Chat`; a template setting `agent` without `agentModel` gives zero caps; `connectorCaller` (`mcp.go:63`) decides as before for every existing case.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Re-run with `-race`. Expected: PASS.
- [ ] **Step 5: Commit** `feat(authn): agent caps carry the template's agent and chat kind`.

### Task 29: `ModelRequest`, `SignInModelRequest`, `JobModels`, `ViaModelJobToken`
**Rating:** complex

**Files:**
- Modify: `internal/gateway/authn/agentaccess.go`, `internal/gateway/authn/authn.go` (`Authenticator.JobModels`, read on every request for a job token, like `Agents`; `ViaModelJobToken`)
- Test: `internal/gateway/authn/agentaccess_test.go` (table per caller kind, with the `apitest` fixture and real SQLite)

**Interfaces:**
- Consumes: `AgentCaps` (Task 28), `agenttoken.AgentSession`, `AgentToken`, `AgentJob` (Task 27).
- Produces: `authn.ErrNoModelCaller`, `authn.ModelTags{Surface, Agent, Instance string}`, `authn.ModelRequest(ctx, service) (agenttoken.Request, ModelTags, error)`, `authn.SignInModelRequest(person, service string) agenttoken.Request`, `Authenticator.JobModels func(ctx, job string) (agent string, ok bool, err error)`, `authn.ViaModelJobToken(ctx) bool`; job tokens are admitted only when `JobModels` is set, which wiring does only in person mode.

- [ ] **Step 1: Failing tests:** the spec's T2 table, one row per caller (session, personal token, app token with `Model`, app token with `Chat`, job token with `agentModel` in person mode) plus every `ErrNoModelCaller` case (app without `Model`, shared app, job without `agentModel`, job token in shared mode, no person); scope per row; a job token of scope `read` never reaches `ModelRequest` on a `POST` (existing scope rule); a pod-sent `x-llm-usage-*` header changes no tag; Review Focus 5 (an over-long or bad-character value leaves that tag empty); `SignInModelRequest` is kind `session`, scope `read-write`; `TestOnlyAuthnBuildsARequest` still passes.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement; tags only from the token record, `AgentCaps`, `JobModels` and constants.
- [ ] **Step 4:** Re-run with `-race`. Expected: PASS.
- [ ] **Step 5: Commit** `feat(authn): ModelRequest builds a person's model request and tags`.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 21: Tapas: per-call credentials for platform features
**Goal:** Platform features can send each call with the person's token, the tag headers and the person's default model, and tell a spend-limit refusal from a provider rate limit, with shared mode unchanged.
**Repos / branches:** tapas: `model-cost/21-ai-credentials` (base: `model-cost/02-registries`)
**PRs:** tapas#21 "AI: per-call credentials and spend-limit errors"
**Depends on:** Slice 2
**Contracts touched:** T9 `provider.Request` gains `Bearer` and `Headers`; new `provider.SpendLimitError` and sentinels `provider.ErrAccessOff`, `provider.ErrAccessBlocked`
**Docs updated:** tapas `docs/architecture/contracts.md` (T9)
**Advances journeys:** 3c, 10
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| unit | `go test -count=1 -race ./internal/ai/... ./internal/reasons/...` | ok, existing AI tests unmodified |
| local | `make test-local` | ok |

### Task 30: `provider.Request.Bearer`, `Headers`, `Credential`, `SpendLimitError`; the openai provider
**Rating:** complex

**Files:**
- Modify: `internal/ai/provider/provider.go`, `internal/ai/provider/openai/openai.go`
- Test: `internal/ai/provider/openai/openai_test.go`

**Interfaces:**
- Produces: `provider.Request.Bearer`, `provider.Request.Headers`, `provider.Credential`, `*provider.SpendLimitError` exactly as the spec; `provider.ErrAccessOff` and `provider.ErrAccessBlocked` (sentinels a `Credential` source wraps).

- [ ] **Step 1: Failing tests** (`httptest` OpenAI server): with `Bearer` set, `Authorization` carries it and not the configured key; `Headers` are added; with both empty the request is byte-identical to today's; a 429 with `x-llm-limit: exceeded` is `*SpendLimitError`; a 429 without it is `*RateLimitedError` as today; the error text never contains the bearer.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Re-run. Expected: PASS.
- [ ] **Step 5: Commit** `feat(provider): per-call bearer and headers; spend-limit error`.

### Task 31: `ai.Credentials`, `NoBudget` and `Service` in person mode
**Rating:** complex

**Files:**
- Create: `internal/ai/credentials.go`
- Modify: `internal/ai/service.go` (fill the request from `Credentials.For(ctx, c.feature)`; model swap; `SpendLimitError` to `reasons.MsgAISpendLimit`; skip the start self-test when `Credentials` is set), `internal/reasons/messages.go` (`MsgAISpendLimit`, `MsgAIAccessOff` with the exact text, `MsgAIAccessBlocked`), `internal/reasons/catalog.go` if codes are listed there
- Test: `internal/ai/service_test.go`, `internal/reasons/catalog_test.go`

**Interfaces:**
- Consumes: `provider.Credential`, `SpendLimitError` (Task 30).
- Produces: `ai.Credentials` interface, `Service.Credentials`, `ai.NoBudget` exactly as the spec.

- [ ] **Step 1: Failing tests** with a fake `Credentials`: the spec's test row "Platform features to the provider" (bearer and tags per call; agent tag is the feature name for each of `explain`, `suggest`, `draft`, `title`, `palette`, `admin`; a person whose list lacks `ai.model` is served by `Credential.Model`, also when title or suggest name the admin's agent model, journey 3c; `SpendLimitError` gives `MsgAISpendLimit`; no start self-test); a `Credentials` error is passed up and no provider call is made; a `Credentials` error wrapping `provider.ErrAccessOff` answers `MsgAIAccessOff`, one wrapping `provider.ErrAccessBlocked` answers `MsgAIAccessBlocked`, one wrapping `provider.ErrUnavailable` answers `MsgAIUnavailable`; no provider call is made (journey 3d); with `Credentials` nil every existing test passes unmodified; `NoBudget.Reserve` never refuses.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Re-run with `-race`. Expected: PASS.
- [ ] **Step 5: Commit** `feat(ai): platform features call as the person in person mode`.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 22: Tapas: per-person model list store and source
**Goal:** Tapas stores each person's model list from the key manager, serves it without calling the key manager on a request, refreshes it in the background, and picks each person's default model by one rule.
**Repos / branches:** tapas: `model-cost/22-person-models` (base: `model-cost/02-registries`)
**PRs:** tapas#22 "Per-person model list"
**Depends on:** Slice 2
**Contracts touched:** T13 Table `person_models`, `store.PersonModels` and `store.PersonModelList`
**Docs updated:** tapas `docs/architecture/contracts.md` (T13)
**Advances journeys:** 1
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| unit | `go test -count=1 -race ./internal/store/... ./internal/ai/packapi/... ./internal/gateway/personmodels/...` | ok |
| postgres | `make test-postgres` | ok |
| local | `make test-local` | ok |

### Task 32: Migration, queries and `store.PersonModels`
**Rating:** routine

**Files:**
- Create: `internal/store/migrations/00039_person_models.sql`, `internal/store/queries/person_models.sql`, `internal/store/person_models.go`, `internal/store/person_models_test.go`
- Modify: `internal/store/write.go` (unaudited list), the person-delete path so the row goes with the person (follow `offline_tokens`)

**Interfaces:**
- Produces: `store.PersonModelList`, `(*Store).PersonModels() *PersonModels`, `Get` (`ErrNotFound`), `Put` exactly as the spec.

- [ ] **Step 1: Failing tests** (`storetest`, both engines): put then get; put replaces; missing is `ErrNotFound`; deleting the person deletes the row; models keep their order and exact ids (`a/b:c`).
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement; `make generate-sql`.
- [ ] **Step 4:** Re-run on SQLite and `make test-postgres`. Expected: PASS.
- [ ] **Step 5: Commit** `feat(store): person_models`.

### Task 33: `packapi.Client.Models`, `personmodels.Source` and `Default`
**Rating:** complex

**Files:**
- Create: `internal/ai/packapi/packapi.go`, `packapi_test.go` (following `internal/memory`'s HTTP client), `internal/gateway/personmodels/personmodels.go`, `personmodels_test.go`
- Create: `internal/telemetry/modellist.go` (a nil-safe refresh-failure counter following `calls.go`; its name recorded in T17's entry)

**Interfaces:**
- Consumes: `store.PersonModels` (Task 32), `agenttoken.Request`, `agenttoken.Issued`, `agenttoken.Status`.
- Produces: `packapi.Client{BaseURL; HTTP}`, `(*Client).Models(ctx, bearer) ([]string, error)` (flattens each entry's `Models`, falling back to `ModelName` only for an entry that is not a passthrough, since a passthrough's `ModelName` is its provider host; a catch-all passthrough with no declared ids adds nothing; de-duplicated in order); `personmodels.Lister`, `Tokens`, `Source`, `Refresh`, `For`, `Default` exactly as the spec; `Source` gains an optional counter field (nil records nothing); `personmodels.Visible(list, hidden []string) []string`, used by `Source.For`; `personmodels.RefreshAge = time.Hour` (user, 2026-12-10), the age after which `For` starts a refresh; the tests use it.

- [ ] **Step 1: Failing tests:** packapi (`httptest`): passthrough `Models` flattened; a 401/403/5xx is an error without the body or bearer. personmodels: the spec's test row "Person model list" (`For` never calls the key manager; a missing or old row starts one background refresh, not one per call; a failed refresh keeps the stored list, logs `ai.model_list_refresh_failed` and counts it; hidden ids never listed and never the default; `Default` rule: platform default when listed, else first, with no list the platform default alone).
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement; background refresh on a context detached from the request, at most one in flight per person.
- [ ] **Step 4:** Re-run with `-race`. Expected: PASS.
- [ ] **Step 5: Commit** `feat(gateway): per-person model list source`.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 23: Tapas: model proxy and credential source in person mode
**Goal:** In person mode, a coding agent's or chat's model call goes out with the person's token, their tags and only their models, the pack's refusal reaches the agent unchanged, and a blocked or signed-out person gets a clear refusal with no call leaving Tapas.
**Repos / branches:** tapas: `model-cost/23-proxy` (base: `model-cost/20-model-request`, with Slices 21 and 22 merged in)
**PRs:** tapas#23 "Model proxy: per-person credentials, tags and model list"
**Depends on:** Slice 20, Slice 21, Slice 22
**Contracts touched:** T7 Headers a model call from `agentproxy` carries to the provider, T8 `agentproxy.Proxy` and `agentproxy.Upstream` (exported fields), T10 Model proxy route `POST /api/ai/openai/v1/chat/completions`, `GET .../models`, T17 Tapas telemetry for model calls (`telemetry.ModelCalls`)
**Docs updated:** tapas `docs/architecture/contracts.md` (T7, T8, T10, T17), `docs/architecture/patterns.md` (the proxy's fixed header list gains the person-mode set)
**Advances journeys:** 1, 2, 3, 3d, 4, 10, 11
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| unit | `go test -count=1 -race ./internal/ai/... ./internal/telemetry/... ./internal/gateway/...` | ok; `TestAgentCallCarriesOnlyTraceContext` unmodified |
| local | `make test-local` | ok |

### Task 34: `telemetry.ModelCalls`
**Rating:** routine

**Files:**
- Create: `internal/telemetry/modelcalls.go`, `modelcalls_test.go` (following `calls.go`)

**Interfaces:**
- Produces: `telemetry.ModelCallAttrs{Surface, Agent, Model}`, `NewModelCalls() *ModelCalls`, `(*ModelCalls).Start(ctx, a) (context.Context, func(outcome string))`; nil `*ModelCalls` records nothing; span name and counter names follow `calls.go`'s naming, recorded in T17's contracts entry.

- [ ] **Step 1: Failing tests:** in-memory exporter gets one span with surface, agent, model and outcome; the counter increments; nil receiver is safe; with no and with an unreachable endpoint nothing blocks (journey 11).
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Re-run. Expected: PASS.
- [ ] **Step 5: Commit** `feat(telemetry): a span and counter per model call`.

### Task 35: `modelCredentials` (`For`, `ForAgent`) with the sign-in split
**Rating:** complex

**Files:**
- Create: `internal/gateway/modelcreds.go`, `modelcreds_test.go`
- Modify: `internal/reasons/messages.go` (`MsgModelNotAllowed`)

**Interfaces:**
- Consumes: `authn.ModelRequest` (Task 29), `personmodels.Source`, `Tokens`, `Default` (Task 33), `provider.Credential` (Task 30).
- Produces: `modelCredentials` and its `For(ctx, feature)` (an `ai.Credentials`) and `ForAgent(ctx)` (for `Proxy.Credentials`) exactly as the spec; errors that wrap both the broker's `ErrSignInAgain` and `provider.ErrAccessOff` or `provider.ErrAccessBlocked`; `agenttoken.ErrUnavailable` wrapped together with `provider.ErrUnavailable`; and a method `Models(ctx, person string) ([]string, error)` for `Proxy.Models`: builds the request with `authn.ModelRequest`, answers `Source.For`'s list, or the one platform default when none is stored.

- [ ] **Step 1: Failing tests** with a real broker over the fake OpenID provider (the spec's test row "Tapas to Keycloak"): each caller kind gets the person's token and tags; self-revoked and aged-out persons both give `MsgAIAccessOff`, a blocked person `MsgAIAccessBlocked` (from `Broker.Status`); after a new sign-in both work; `Credential.Model` is `personmodels.Default`; `Credential.Bearer` appears in no log line (capture `slog`); `Models` answers the stored list, and the one platform default when `Source.For` finds no row.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Re-run with `-race`. Expected: PASS.
- [ ] **Step 5: Commit** `feat(gateway): broker-backed model credentials`.

### Task 36: `agentproxy` person-mode branch
**Rating:** complex

**Files:**
- Modify: `internal/ai/agentproxy/agentproxy.go` (`Proxy.Credentials`, `Models`, `LimitSeen`, `Calls`; the person-mode branch of `chat` and `models`), `internal/gateway/server.go:427` (`Proxy.Caller` admits `authn.ViaModelJobToken` in person mode)
- Test: `internal/ai/agentproxy/agentproxy_test.go`, a new person-mode header test beside `TestAgentCallCarriesOnlyTraceContext` in `internal/ai/aisettings/aisettings_test.go`

**Interfaces:**
- Consumes: `modelCredentials.ForAgent` and `modelCredentials.Models` (Task 35), `telemetry.ModelCalls` (Task 34).
- Produces: the `Proxy` fields in the spec's `agentproxy` block; the T7 person-mode header set; T10's person-mode statuses.

- [ ] **Step 1: Failing tests:** the spec's test row "Proxy to the pack endpoint" (exact person-mode header set; 403 `permission_denied` for an unlisted model; 429 and `x-llm-limit` relayed with outcome `spend_limit`; shared mode byte-identical); 401 `MsgAIAccessOff` and 403 `MsgAIAccessBlocked` with no upstream call (journey 3d); 503 for `ErrUnavailable`; `GET .../models` answers the person's list; errors map by the `provider` sentinels; a job token of a job with `agentModel` is admitted in person mode and tagged `job` (journey 4), refused in shared mode; Review Focus 3 and 4.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement; never forward the caller's Tapas token, cookies or `baggage`; drop the admin key in person mode.
- [ ] **Step 4:** Re-run with `-race`. Expected: PASS.
- [ ] **Step 5: Commit** `feat(agentproxy): person mode with per-person credentials and models`.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 24: Tapas: wiring and Settings > AI in person mode
**Goal:** A Tapas started with `ai.identity: person` builds every new component, never sends the admin's or a person's own key, and lets admins change only the model in Settings > AI; started in shared mode it builds none of them.
**Repos / branches:** tapas: `model-cost/24-wiring` (base: `model-cost/23-proxy`)
**PRs:** tapas#24 "Wire person model mode"
**Depends on:** Slice 23
**Contracts touched:** T16 `GET` and `PUT /api/admin/ai` (Settings > AI)
**Docs updated:** tapas `docs/architecture/contracts.md` (T16)
**Advances journeys:** 3c, 10, 11
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| unit | `go test -count=1 -race ./internal/ai/aisettings/... ./internal/gateway/... ./internal/cli/...` | ok |
| openapi | `make openapi && (cd ui && pnpm gen:api) && git diff --stat ui/` | only the `identity` field added |
| local | `make test-local` | ok |
| kind | `JAVO_CLUSTER=kind make up` with shared config; open chat; send a message | as before (journey 10) |

### Task 37: `aisettings` person mode and the admin view's `identity`
**Rating:** complex

**Files:**
- Modify: `internal/ai/aisettings/aisettings.go` (no key on the upstream in person mode; `Save` refuses provider, base URL or key changes with a `FieldError`), `internal/gateway/admin/ai.go` (view `identity`)
- Test: `internal/ai/aisettings/aisettings_test.go`, `internal/gateway/admin/ai_test.go`

- [ ] **Step 1: Failing tests:** person mode: `Upstream` carries no key; a `PUT` changing provider, base URL or key is 422 naming the field; changing the model saves; `GET` answers `identity: "person"`; shared mode answers `identity: "shared"` and behaves as today.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement; regenerate the OpenAPI spec and client.
- [ ] **Step 4:** Re-run. Expected: PASS.
- [ ] **Step 5: Commit** `feat(aisettings): person mode keeps no key; only the model may change`.

### Task 38: Wiring, `servercmd` and gateway seams
**Rating:** complex

**Files:**
- Modify: `internal/cli/wiring/wiring.go` (`PersonModels`, `packapi.Client`, `modelCredentials`, `ai.NoBudget`, proxy fields, `Authenticator.JobModels` from the job's template; `Source.MaxAge` from a named constant `personmodels.RefreshAge = time.Hour` (user, 2026-12-10)), `internal/cli/servercmd/gateway.go`, `controller.go`, `internal/gateway/server.go` (`Config.PersonModels`, `Config.PackAPI`; hand the seams to apps, admin, chat)
- Test: `internal/cli/wiring/wiring_test.go`, `internal/gateway/apitest/fixture.go` (a person-mode fixture option), one gateway test per mode

- [ ] **Step 1: Failing tests:** shared config: every new component is nil and `DBBudget` is used; person config: all are built, `NoBudget` is used, the start self-test is skipped (Q20), and a fixture request through the proxy reaches an `httptest` pack with the person's bearer (journey 3c through `explain`).
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Re-run; run the kind validation row. Expected: PASS.
- [ ] **Step 5: Commit** `feat(wiring): build person model mode`.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 25: Tapas: model list in chat, agent status and pods
**Goal:** Chat, the agent status route and new agent pods offer each person exactly their stored model list and default, and a sign-in refreshes the list.
**Repos / branches:** tapas: `model-cost/25-model-list` (base: `model-cost/24-wiring`)
**PRs:** tapas#25 "Per-person model list in chat, agent status and pods"
**Depends on:** Slice 24
**Contracts touched:** T11 `GET /api/ai/agent` `models` and chat message `model`, T12 `JAVO_AGENT_MODEL`, `JAVO_AGENT_MODELS`, `JAVO_AGENT_MODE` (implicit)
**Docs updated:** tapas `docs/architecture/contracts.md` (T11, T12)
**Advances journeys:** 1
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| unit | `go test -count=1 -race ./internal/gateway/... ./internal/controller/workspace/...` | ok |
| ui | `cd ui && pnpm typecheck && pnpm test` | ok |
| local | `make test-local` | ok |

### Task 39: `GET /api/ai/agent` and chat's model check from the person's list
**Rating:** routine

**Files:**
- Modify: `internal/gateway/apps/agent.go` (`model`, `models` from `personmodels.Source.For` and `Default` in person mode; `AgentConfig.Models` per person), `internal/gateway/chat/chat.go` (`Models` seam takes the caller's list)
- Test: `internal/gateway/apps/agent_test.go`, `internal/gateway/chat/chat_test.go`

- [ ] **Step 1: Failing tests:** person mode: `GET /api/ai/agent` answers the caller's list without hidden ids and `mode: platform`; two people get different lists; with no row, the platform default alone; chat with a model not in the caller's list is 422 `ChatModelNotAllowed`; person mode: a person's own stored key is never used (`apps/agent.go`); shared mode unchanged.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Re-run. Expected: PASS.
- [ ] **Step 5: Commit** `feat(gateway): chat and agent status use the person's models`.

### Task 40: Pod env from the owner's stored list
**Rating:** routine

**Files:**
- Modify: `internal/controller/workspace/reconciler.go` (`Reconciler.PersonModels`), `internal/controller/workspace/agent.go` (`agentModelOf`), `internal/cli/servercmd/controller.go` and `wiring.go` (set it in person mode)
- Test: `internal/controller/workspace/agent_test.go`

- [ ] **Step 1: Failing tests:** the spec's T11-T13 paragraph for the controller: with a row, `JAVO_AGENT_MODEL` is the owner's default and `JAVO_AGENT_MODELS` their list without hidden ids; with no row, mode `platform`, the platform default and no `JAVO_AGENT_MODELS`, never `login`; shared mode env unchanged (golden).
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement; the controller's `PersonModels` func (built in wiring) reads `store.PersonModels.Get` and filters with `personmodels.Visible`.
- [ ] **Step 4:** Re-run. Expected: PASS.
- [ ] **Step 5: Commit** `feat(workspace): agent pods get the owner's models`.

### Task 41: Refresh the list after sign-in
**Rating:** complex

**Files:**
- Modify: `internal/gateway/modelcreds.go` (a `refreshingKeeper` that wraps the broker as `authn.OfflineKeeper`: `Keep`, then on success `go source.Refresh(detached ctx, authn.SignInModelRequest(person, service))`), `internal/gateway/server.go` (use it in person mode)
- Test: `internal/gateway/modelcreds_test.go`

- [ ] **Step 1: Failing tests:** a successful `Keep` starts one refresh with a `session` request for that person; `ErrBlocked` starts none; the sign-in answers without waiting for the refresh; a refresh failure does not change the sign-in's outcome.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Re-run with `-race`. Expected: PASS.
- [ ] **Step 5: Commit** `feat(gateway): refresh a person's models after sign-in`.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 26: Tapas: agent access covers all AI in person mode
**Goal:** In person mode, the agent-access switch says it covers every AI call made as the person, and people and admins read that in Settings.
**Repos / branches:** tapas: `model-cost/26-agent-access` (base: `model-cost/24-wiring`)
**PRs:** tapas#26 "Agent access covers all AI in person mode"
**Depends on:** Slice 24
**Contracts touched:** T18 `GET /api/auth/agent-access` and `GET /api/admin/people/{name}/agent-access`: `AgentAccess` gains `allAI`; the five agent-access operations' summaries and descriptions are reworded
**Docs updated:** tapas `docs/architecture/contracts.md` (T18)
**Advances journeys:** 3d
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| unit | `go test -count=1 -race ./internal/gateway/authn/... ./internal/gateway/...` | ok |
| openapi | `make openapi && (cd ui && pnpm gen:api)` | `allAI` added; summaries reworded |
| ui | `cd ui && pnpm typecheck && pnpm test` | ok |

### Task 42: `AgentAccess.AllAI`, operation texts and UI wording
**Rating:** routine

**Files:**
- Modify: `internal/gateway/authn/agentaccess.go` (`AllAI`, summaries and descriptions), `internal/reasons/messages.go` (agent-access texts for person mode), `ui/src/features/settings/AgentAccess.tsx`, `ui/src/features/settings/admin/AdminAgents.tsx`
- Test: `internal/gateway/authn/agentaccess_test.go`, the two components' tests

- [ ] **Step 1: Failing tests:** `allAI` true in person mode, false in shared; Settings and the admin form show the person-mode wording when `allAI`; the shared-mode wording is unchanged.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement; regenerate the OpenAPI spec and client.
- [ ] **Step 4:** Re-run. Expected: PASS.
- [ ] **Step 5: Commit** `feat(agent-access): the switch covers all AI in person mode`.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 27: Tapas: limit status and admin limits pass-through
**Goal:** Tapas tells a person their spend, limit and reset time from the pack, and lets an admin change pack limits only with their own pack rights.
**Repos / branches:** tapas: `model-cost/27-limits` (base: `model-cost/24-wiring`)
**PRs:** tapas#27 "Limit status and admin limits through the pack"
**Depends on:** Slice 24
**Contracts touched:** T14 `GET /api/ai/limit`, T15 `GET /api/admin/ai/limits`; `PUT` and `DELETE /api/admin/ai/limits/default`, `/api/admin/ai/limits/groups`, `/api/admin/ai/limits/people`
**Docs updated:** tapas `docs/architecture/contracts.md` (T14, T15)
**Advances journeys:** 7, 8
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| unit | `go test -count=1 -race ./internal/ai/packapi/... ./internal/gateway/...` | ok, parity tests included |
| openapi | `make openapi && (cd ui && pnpm gen:api)` | the new operations only |
| local | `make test-local` | ok |

### Task 43: `packapi.Client.MyLimit` and `Forward`
**Rating:** complex

**Files:**
- Modify: `internal/ai/packapi/packapi.go`
- Test: `internal/ai/packapi/packapi_test.go`

**Interfaces:**
- Produces: `packapi.Limit`, `MyLimit`, `Forward` exactly as the spec; `Forward`'s `path` is one of the client's constants (`PathLimits`, `PathDefault`, `PathGroups`, `PathPeople`).

- [ ] **Step 1: Failing tests** (`httptest`): `MyLimit` parses the P8 answer with `limit: null` as `""`; `Forward` relays status and body for 200, 204, 400 and 403; a group `/org/team-a` and a subject `a&b=c#d` reach the pack as one escaped query value each and the path is unchanged (Q65); an unknown path constant is refused before any request.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Re-run. Expected: PASS.
- [ ] **Step 5: Commit** `feat(packapi): my limit and admin forward`.

### Task 44: `GET /api/ai/limit`, admin limits routes and `LimitSeen`
**Rating:** complex

**Files:**
- Create: `internal/gateway/apps/limit.go`, `internal/gateway/admin/limits.go`, tests beside them
- Modify: `internal/gateway/server.go` (per-replica cache of a few seconds keyed by person; `Proxy.LimitSeen` drops the entry), `internal/cli/wiring/wiring.go`

- [ ] **Step 1: Failing tests** (`apitest`, `httptest` pack): the spec's test row "Tapas admin limits routes" (admin-only, session-only in the parity test, the pack's 403 relayed with its status, escaped group and subject); `GET /api/ai/limit` answers `{enabled: false}` in shared mode and the pack's figures in person mode; a second call within the cache window makes no pack call; after `LimitSeen` the next call does (Q14); the admin routes use a `session` broker request for the admin, never the person named in the body.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement with `authn.RegisterAdmin`; regenerate the OpenAPI spec and client.
- [ ] **Step 4:** Re-run with `-race`. Expected: PASS.
- [ ] **Step 5: Commit** `feat(gateway): limit status and admin limits through the pack`.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 28: Tapas UI: over-limit notice, admin limits, AI settings
**Goal:** A person over their limit sees what they spent, their limit and when it resets in chat; an admin manages limits in Tapas within their pack rights; Settings > AI shows person mode.
**Repos / branches:** tapas: `model-cost/28-ui` (base: `model-cost/27-limits`, with Slices 25 and 26 merged in)
**PRs:** tapas#28 "UI: over-limit notice and admin limits"
**Depends on:** Slice 25, Slice 26, Slice 27
**Contracts touched:** none
**Docs updated:** none
**Advances journeys:** 7, 8
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| ui | `cd ui && pnpm typecheck && pnpm test && pnpm check:layout` | ok |
| parity | `go test ./internal/gateway -run 'TestUICallsOnlyDocumentedOperations|TestEveryUIOperationAcceptsToken'` | ok |

### Task 45: `LimitNotice` in chat
**Rating:** routine

**Files:**
- Create: `ui/src/features/chat/LimitNotice.tsx`, `LimitNotice.test.tsx`
- Modify: `ui/src/features/chat/ChatSession.tsx`, `queries.ts` (`useModelLimit`, refetched when a reply fails)

- [ ] **Step 1: Failing tests:** over and enabled: spent, limit and reset date shown in place of the bare error (journey 7); not over or not enabled: nothing; "No limit" when `limit` is empty.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Re-run. Expected: PASS.
- [ ] **Step 5: Commit** `feat(ui): over-limit notice in chat`.

### Task 46: `AdminLimits` and person mode in `AdminAI`
**Rating:** routine

**Files:**
- Create: `ui/src/features/settings/admin/AdminLimits.tsx`, `AdminLimits.test.tsx`
- Modify: `ui/src/features/settings/admin/AdminAI.tsx`, `queries.ts`, the admin settings navigation

- [ ] **Step 1: Failing tests:** `AdminLimits` lists default, groups and people, saves and removes through the generated client; a 403 renders the screen read-only with the pack's reason (journey 8); `AdminAI` in person mode shows the identity and only the model field.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Re-run. Expected: PASS.
- [ ] **Step 5: Commit** `feat(ui): admin limits and person mode in AI settings`.

### Task 47: Person-mode chat states
**Rating:** routine

**Files:**
- Modify: `ui/src/features/chat/ChatSetup.tsx`, `ChatHome.tsx`, `ui/src/features/settings/AgentSettings.tsx` (paths as found), and the chat error banner in `ChatSession.tsx`
- Tests: beside each

- [ ] **Step 1: Failing tests:** in person mode, a blocked person (403) and a provider outage (503) on `GET /api/ai/agent` see the problem title, not the setup screen; `login` in person mode says to sign in again or ask an admin for model access, never to add an own key; a chat error in pi's `<status>: <json>` form shows the JSON's `message`; shared mode unchanged.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Re-run. Expected: PASS.
- [ ] **Step 5: Commit** `feat(ui): person-mode chat states`.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 29: Tapas docs
**Goal:** An admin can set up person mode from the docs: the pack prerequisites, the config, what changes for people, and the rollout order.
**Repos / branches:** tapas: `model-cost/29-docs` (base: `model-cost/28-ui`)
**PRs:** tapas#29 "Docs: per-person model mode"
**Depends on:** Slice 28
**Contracts touched:** none
**Docs updated:** `site/src/content/docs/admin/ai.md`, `deploy/helm/javo/values.yaml` (final comments)
**Advances journeys:** none (rationale: admin docs for the new mode)
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| docs | `make docs` | builds, no broken links |
| em dashes | `grep -c "$(printf '\342\200\224')"` on changed files | 0 |

### Task 48: Person mode in the admin AI page
**Rating:** routine

**Files:**
- Modify: `site/src/content/docs/admin/ai.md`, `deploy/helm/javo/values.yaml`

- [ ] **Step 1:** Write: what person mode does; required settings (T1) with a values example; the broker service and Keycloak audience; `hiddenModels`; that `dailyTokensPerUser` and stored keys are off; agent access covers all AI (T18); limits come from the pack; rollout order (B2b) and the mem0 note (Q32).
- [ ] **Step 2:** `make docs`. Expected: ok.
- [ ] **Step 3: Commit** `docs: per-person model mode`.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 30: Tapas against the pack on kind-dev
**Goal:** Tapas in person mode, running against the pack's kind-dev profile with limits on, passes the automated halves of the journeys end to end.
**Repos / branches:** tapas: `model-cost/30-kind` (base: `model-cost/29-docs`)
**PRs:** tapas#30 "End-to-end: Tapas person mode against the pack"
**Depends on:** Slice 18, Slice 29
**Contracts touched:** none
**Docs updated:** this plan's Journeys Evidence column (automated rows)
**Advances journeys:** 1, 2, 3, 4, 6, 7, 8, 10, 11
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| e2e | `go test -tags e2e ./test/e2e -run TestPersonModels -count=1` against the combined kind cluster | ok |
| shared | `make e2e-ai` | ok (journey 10) |

### Task 49: `TestPersonModels` on a combined kind cluster
**Rating:** routine

**Files:**
- Create: `test/e2e/person_models_test.go`, a script or Make target that brings up the pack's kind-dev profile and Tapas in person mode in one cluster (documented in the test's header)

- [ ] **Step 1:** Write the test: two people in different model groups see different lists in `GET /api/ai/agent` (journey 1); a chat message and an agent call produce events with `chat/pi` and `app/pi` and the person's subject (journeys 2, 3); a job token call is tagged `job` (journey 4); with person A over a $0.01 limit, chat, the proxy, `curl` with A's token and with A's API key all get 429 and B gets 200 (journey 6); `GET /api/ai/limit` shows A over (journey 7); a Tapas admin outside `llm-usage-admins` gets 403 from the limits routes (journey 8); with no OTLP endpoint everything passes (journey 11).
- [ ] **Step 2:** Run it. Expected: PASS. Fix by finding the mechanism in the slice that owns it; log any spec difference in `## Deviations`.
- [ ] **Step 3:** Paste results into the Journeys Evidence column (automated parts).
- [ ] **Step 4: Commit** `test(e2e): person model mode against the pack`.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.


## Slice 31: Powershift: pack release, access log, Keycloak, trusted clients
**Goal:** Powershift runs the pack release with this work (limits still off), logs the five new access-log fields, mints Tapas model tokens with the model audience, and trusts Tapas's client for tags and the key manager's listed routes.
**Repos / branches:** powershift: `model-cost/31-pack-release` (base: `main`)
**PRs:** powershift#31 "Pack release with agent tags; Tapas model audience"
**Depends on:** Slice 3, Slice 18
**Contracts touched:** S1 Powershift row "Usage access log", S2 Powershift Keycloak setup: model audience scope and client on `javo-javo`
**Docs updated:** powershift `docs/architecture/contracts.md` (S1, S2), `docs/RUNBOOK.md`
**Advances journeys:** 2
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| sync | Argo CD status of `nebari-llm-serving` | `Synced Healthy` |
| log | one model call; the collector's input shows `auth_client`, `auth_audience` and the three `usage_*` fields | present |
| key manager pin | powershift pack values `keyManager.keycloak.pinClientAudience` | `true` (F1 holds only with the pin; Slice 9 checkpoint C3) |
| broker token claims | decode one Tapas broker token (claims only, never print the token) | carries the groups claim and `preferred_username` like the SPA token (else the identity record flips; Slice 10 checkpoint C4) |
| meters | Argo CD PreSync hook Job for the meter update; OpenMeter API pod; a usage query of the window before the sync | Job `Succeeded`; API Ready, no `group by mismatch`; totals unchanged |
| token | Slice 1's C1 recipe with the model audience and its client scope (C1: without the scope Keycloak refuses with `Requested audience not available`) | `aud` the model audience, `azp` `javo-javo` |
| key manager | broker-style token: `GET /api/models` and `GET /api/keys` | 200, then 403 |

**Validation evidence (2026-12-14, after powershift#69 merged at ade3243):**
| Step | Result |
|---|---|
| sync | `nebari-llm-serving` and `keycloak-setup` `Synced Healthy` at ade3243; every pack image `sha-41955eb` (limit-checker's quay push fixed and rebuilt first) |
| log | met, read from OpenMeter rather than the collector's input: ps-test-a's events carry surface, agent and instance, which the collector keeps only when `auth_client` and `auth_audience` match `auth.trustedClients` (journey 2) |
| key manager pin | `true` in the values; the key manager pod env carries `LLM_KEYCLOAK_SPA_CLIENT_ID` (the live frontend's client id) and `LLM_TRUSTED_CLIENTS`; the key manager UI as ps-test-a: `/api/me`, `/api/models`, `/api/keys` all 200 |
| broker token claims | inferred, not decoded: the identity records for ps-test-a and ps-test-b (recorded 13:55 and 14:02 from key manager UI tokens) were not rewritten by Tapas's model-list calls after 14:07, so the Tapas token carries the same username and groups. Falsify: decode one broker token's claims |
| meters | Job log "added the config's new groupBy keys to [llm_tokens llm_requests]"; both meters list surface, agent, instance and subject; API Running, no `group by mismatch`. The before-and-after usage totals were not compared |
| token | not run as written (needs javo-javo's client secret). Covered by Tapas: `agent_token.issued service=llm` for both test users and 3 real users, and the key manager answered their model lists |
| key manager | 200 on `GET /api/models` with Tapas's tokens (the lists in journey 1); 403 on `GET /api/keys` NOT checked (needs a token minted outside Tapas) |
| Keycloak | setup Job succeeded: client `llm-models`, scope `llm-models-audience` with its audience mapper, Optional (not Default) on `javo-javo` |

### Task 50: Pin, access log, Keycloak setup and trusted clients
**Rating:** complex

**Files:**
- Modify: powershift `apps/pack-apps/nebari-llm-serving.yaml`, `apps/manifests/networking/envoyproxy.yaml`, `apps/pack-manifests/keycloak-setup/setup.sh` (mirror steps 7-10 for Frames), `apps/pack-values/nebari-llm-serving.yaml` (`auth.trustedClients: [{clientId: javo-javo, audience: <C1 audience>}]`), `docs/architecture/contracts.md`, `docs/RUNBOOK.md` (note that a NIC regen drops the access-log fields, Q33)

- [x] **Step 1:** Prepare the diff; show it to the user; apply only on their go-ahead.
- [x] **Step 2:** After sync, run each validation row; paste claims only.
- [x] **Step 3: Commit** (with the user's go-ahead) `feat: pack release with agent tags and the Tapas model audience`.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 32: Powershift: Tapas person mode
**Goal:** Tapas on powershift, from the stack's top branch, sends every model call as the person to `llm-internal`, and the narrated journeys that need no limits pass there.
**Repos / branches:** powershift: `model-cost/32-tapas-person` (base: `main`)
**PRs:** powershift#32 "Tapas: per-person model mode"
**Depends on:** Slice 30, Slice 31
**Contracts touched:** S3 Powershift rows "PassthroughModel openrouter" and "Tapas model key Secret"
**Docs updated:** powershift `docs/architecture/contracts.md` (S3), `docs/RUNBOOK.md` section 11
**Advances journeys:** 1, 2, 3, 3b, 3c, 3d
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| groups | every Tapas user is in a model group (Keycloak admin read) | all are (B2a) |
| sync | Argo CD status of Tapas | `Synced Healthy` |
| journeys | journeys 1, 2, 3, 3b, 3c, 3d narrated | evidence pasted, none failing |

**Validation evidence (2026-12-14, after powershift#70 merged at f6c09bd):**
| Step | Result |
|---|---|
| groups | the user confirmed every Tapas user is in `/llm`, a realm default group (Keycloak admin read by the user) |
| sync | `javo` `Synced Healthy` at f6c09bd on Tapas 0.5.21; gateway log clean (`memory.ready`, `frames.ready`, no WARN or ERROR since); `/readyz` 200. Database backup first: `/var/lib/javo-backups/manual-pre-person-mode-20261214T140247Z.db` |
| journeys | 1, 2, 3, 3b, 3c, 3d PASS, evidence in the Journeys block |
| running apps | the four chat apps running before the switch were restarted (pods replaced by the controller); the only activity in the 15 minutes before was the user's own, not a reply in progress |

### Task 51: Switch Tapas to person mode and run the first narrated journeys
**Rating:** complex

**Files:**
- Modify: powershift `apps/pack-values/javo.yaml` (`ai.identity: person`, `ai.baseURL` the `llm-internal` endpoint, `ai.person.*` with `hiddenModels` naming the embeddings id, the `agentTokens.services` entry with the model `audience` and a `scope` that names its client scope, since an empty scope means `openid email` and Keycloak then refuses the audience (Slice 1 C1)), the Tapas image tag to the stack's top branch build; `docs/architecture/contracts.md`, `docs/RUNBOOK.md`

- [x] **Step 1:** Check B2a; build the Tapas image from the top branch; prepare the diff; show it to the user and apply only on their go-ahead.
- [x] **Step 2:** Run journeys 1, 2, 3, 3b, 3c and 3d as their Check method says; paste evidence into the Journeys block.
- [x] **Step 3:** Record how to go back to shared mode (the values diff) in `docs/RUNBOOK.md`.
- [x] **Step 4: Commit** (with the user's go-ahead) `feat: Tapas per-person model mode`.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 33: Powershift: limits on
**Goal:** Spend limits are enforced on powershift from a calendar month boundary, with service subjects given explicit limits first.
**Repos / branches:** powershift: `model-cost/33-limits-on` (base: `main`)
**PRs:** powershift#33 "Enable spend limits"
**Depends on:** Slice 32
**Contracts touched:** none
**Docs updated:** powershift `docs/RUNBOOK.md` (limits, how to raise one, how to turn them off)
**Advances journeys:** 5, 6, 7, 8, 9
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| keys | count of API keys with no creator subject (Q59) | recorded; the user decided re-mint or lookup |
| services | `GET /api/limits` | a person entry for each service subject (mem0's client) |
| on | at 2027-01-01T00:00Z or a later month boundary, `limits.enabled: true` synced | checker pods Ready, 2 replicas, PDB present |
| journeys | journeys 5, 6, 7, 8, 9 narrated | evidence pasted, none failing |

**Evidence (2026-12-15, powershift):** keys: 3 key records, 1 revoked, 0 live keys without a creator subject (Q59), so no re-mint. services: mem0's subject `5d6552ec-cee7-4652-b16d-ee577370c7dc` has a $25 personal limit. on: limits turned on mid-month, not at the boundary, through powershift #79 (merged 66e1b202): with nothing stored nobody is limited, and the one person over the $50 default from December's shared-key traffic got a temporary personal entry until 2027-01-01. The checker runs 2/2 Ready on sha-03ab9ce with its PodDisruptionBudget and EnvoyExtensionPolicy (Accepted on nebari-gateway); powershift #80 ignores the three backendRef fields the API server defaults, so the app shows Synced. journeys: see the Journeys block (5, 6, 7 narrated on powershift; 9 on kind).

### Task 52: Service overrides, the switch and the limit journeys
**Rating:** complex

**Files:**
- Modify: powershift `apps/pack-values/nebari-llm-serving.yaml` (`limits.enabled: true`, `limits.*`), `docs/RUNBOOK.md`

- [ ] **Step 1:** Count keys without a creator subject; bring the count to the user (B2c, Q59).
- [ ] **Step 2:** With the user's go-ahead, set the default limit and explicit person entries for service subjects through the limits API (as a `llm-usage-admins` member).
- [ ] **Step 3:** Prepare the values diff for the month boundary; apply only on the user's go-ahead, never before Slice 32 is live (B2b).
- [ ] **Step 4:** Run journeys 5-9 (journey 9 states the person's standing, per the Design Risks row); paste evidence.
- [ ] **Step 5: Commit** (with the user's go-ahead) `feat: enable spend limits`.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 34: Narrated journeys, evidence and follow-ups
**Goal:** Every journey has fresh evidence in this plan, and the follow-ups the spec defers are filed.
**Repos / branches:** tapas: `model-cost/34-evidence` (base: `model-cost/30-kind`)
**PRs:** tapas#34 "Evidence for per-person model cost"
**Depends on:** Slice 33
**Contracts touched:** none
**Docs updated:** this plan's Journeys Evidence column
**Advances journeys:** 1, 2, 3, 3b, 3c, 3d, 4, 5, 6, 7, 8, 9, 10, 11
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| journeys | every Journeys row | Evidence cell filled with a fresh result, none failing |
| follow-ups | the issue links | filed after the user approved their text |

### Task 53: Fill the Journeys block and file the follow-ups
**Rating:** routine

**Files:**
- Modify: this plan's Journeys block

- [x] **Step 1:** Walk every Journeys row with the `definition-of-done-journeys` verification gate; re-run any whose evidence is older than the last deploy; journey 4's narrated half waits for #133 and says so.
- [x] **Step 2:** Draft follow-up issues and show them to the user: per-person in-flight cap (review F6); carry the person's identity through mem0 (Q32); a person's own breakdown in Tapas (Goal 13); moving the identities record to a database past about 5,000 people (Q55). Open them only after the user approves. Filed 2026-12-15 under #345: #346, #347, #348, nebari-dev/llm-serving-pack#410, nebari-dev/llm-serving-pack#411, nebari-dev/llm-serving-pack#412, plus the Slice 33 and 34 findings #329, #330, nebari-dev/llm-serving-pack#407, nebari-dev/llm-serving-pack#408 and nebari-dev/llm-serving-pack#409.
- [x] **Step 3: Commit** `docs: evidence for per-person model cost`.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Deviations
| Slice | Task | Spec or plan said | What was built | Reason | User approved |
|---|---|---|---|---|---|
| 1 | 2 | C4 attaches the stub by the route label | Two named `targetRefs`; `targetSelectors` read in source only, first applied in Slice 15 | Kept the stub simple; the label is the pack's documented one | n/a (check only) |
| 1 | 2 | Stub on the versions C5 pins | Stub on `go-control-plane/envoy v1.40.0`, grpc v1.85.1; C5's v1.39.0 / v1.82.0 compile-probed only | `go mod tidy` picked newer; the ext_proc protos are identical | n/a (check only) |
| 1 | 1 | C1 by hand with a test user, asking first | Throwaway Keycloak user created and deleted on powershift | Method chosen by the user | yes, 2026-12-10 |
| 6 | 7 | Add the four dimensions to the meter config (routine) | Also a pre-upgrade hook that updates stored meters through OpenMeter's API first (complex) | Spike C3: an upgrade with changed `groupBy` crash-loops OpenMeter's API | yes, 2026-12-10 |
| 22 | 33 | `Source` fields as the spec | `Source` gains an optional refresh-failure counter field (nil records nothing), beside `internal/telemetry/modellist.go` | The spec names a counter but no field or producer | n/a (internal, controller ruling) |
| 10 | 12 | `NewConfigMapRecorder(client, namespace, name)` | Also takes `now func() time.Time` | The once-a-day write test needs a clock | n/a (internal, controller ruling) |
| 21, 23 | 30, 31, 35 | access-off errors unexported in `internal/gateway`; messages in Task 35 | exported `provider.ErrAccessOff`/`ErrAccessBlocked`; messages and `ai.Service` tests in Task 31 | `internal/ai` cannot import gateway errors (pre-flight 2) | yes, 2026-12-10 |
| 4 | 5 | P2: every authenticated request carries `x-auth-client` and `x-auth-audience` | Set only with usage metering on, like `x-auth-subject`; caller copies are stripped only then | Setting them without the strip would let a forged value through; both consumers need metering | yes, 2026-12-10 |
| 9 | 11 | P8 paragraph named only the groups and people `DELETE`s; P8 row, Q13 and T15 list `DELETE /api/limits/default` | Trusted routes include `DELETE /api/limits/default`; spec P8 paragraph corrected | Fable checkpoint C1 (Block: yes); the rows win, three to one | n/a (controller ruling, spec self-contradiction) |
| 10 | 12, 13 | Global constraint: with `limits.enabled: false` the pack renders and behaves as today | The identity record (P17) and the key-owners subject fill (P13) run on every install, with `LLM_IDENTITIES_CONFIGMAP` | Spec P17 records on every accepted token; attribution of old keys is wanted without limits too | yes, 2026-12-10 |
| 22 | 32 | `fetched_at TIMESTAMP NOT NULL`; `Get` and `Put` only | `fetched_at BIGINT` (Unix ms, like `person_offline_tokens`); also `Delete` for the row going with the person | Store convention; the plan's removal rule needs it | n/a (controller ruling) |
| 22 | 33 | `Source` has seven fields; `packapi.Client` has `BaseURL`, `HTTP`; counter recorded in T17 | Also an in-flight guard, a 30 s refresh timeout, a per-person `RetryGap` after a failed refresh (sign-in-again and blocked not counted), redirects refused, 4 MiB answer cap, 10 s default timeout; counter recorded in T13's entry | Slice 22 checkpoint C1: without a gap a standing failure costs a call, a log line and a count per request | n/a (controller ruling) |
| 21 | 30 | Shared mode unchanged; `Headers` are added to the call | Every 4xx other than 400 and 429 answers `openai: status N` with no SDK error in the chain, in both modes (the SDK error keeps the request and its `Authorization`); a `Headers` entry named `Authorization` is skipped | Credential safety; no text is lost at openai-go v3.81.0 (`apierror.go:44-52`) | n/a (controller ruling) |
| 21 | 31 | No `ai.Service` audit outcomes named; test in `catalog_test.go`; no explain-cache or empty-bearer rule | `ai.call` gains `spend_limit`, `access_off`, `access_blocked`; test in `messages_test.go` (codes live there); person mode asks `Credentials` before the explain cache and refuses a call with an empty bearer | Slice 21 checkpoint C1, C2: journey 3d, and the admin key never goes out in person mode | n/a (controller ruling) |
| 10 | 12, 13 | No read cache; P13 names no error; files list without `dev/manifests` and `cmd/openmeter.go`; `NewHandler(keys)` | Lookups share a 5 s snapshot and serve the last good one during an outage (503 only before any good read); writes in one process are serialised; an in-memory `known` map skips rewrites; dev manifest sets `LLM_IDENTITIES_CONFIGMAP`; `NewHandler(keys, names)` | Collector lookups per event would exceed client-go's 5 qps; an outage must not bill keys instead of people (Slice 10 checkpoint C1) | n/a (controller ruling) |
| 13 | 17 | limit-checker `go 1.25.0` (C5 pin) | `go 1.26.10` | `go mod tidy` raises it to `shared/go.mod`'s version, which every module depending on `shared` already carries | n/a (controller ruling) |
| 13 | 18 | fail-open reasons `owner_lookup`, `limits`, `spend_not_loaded` | Also `no_subject`: a token call with no subject and no client fails open before reading limits | Spec line 248: a failure to learn identity fails open and is counted; "" never accrues spend (P10) | n/a (controller ruling) |
| 20 | 28, 29 | `connectorCaller` cases in `mcp_test.go`; files `authn/agentaccess.go` and `authn/authn.go`; app instance tag "the app id" | New `mcp_internal_test.go` (the external test package cannot reach `connectorCaller`); also `gateway.Config.JobModels` and `apitest.Options.JobModels` (nil unless set; wiring fills it in person mode); app instance tag `<namespace>/<object name>`, the same string as `Agent.ID` | Test placement; the seam wiring needs anyway; the spec leaves "app id" open and this form is unique and fits the tag rule | n/a (controller ruling) |
| 14 | 19 | limit checker dependencies: go-control-plane, grpc and OTel only | Also controller-runtime v0.23.3, k8s.io/api and apimachinery v0.35.0 (the key manager's pins) | The brief's own `client.WithWatch` source needs them; same versions as the key manager | n/a (controller ruling) |
| 11 | 15 | Env names listed in the spec | Also `LLM_LIMITS_CONFIGMAP` (the limits ConfigMap name, always rendered) and `LLM_OPENMETER_CUSTOMER_SYNC` (rendered `"false"` only with limits on and customer sync off; unset keeps today's behaviour) | Without the second, `/api/limits/me` answers 503 whenever customer sync is off | n/a (controller ruling) |
| 6 | 7 | No dev tooling change; a meter difference fails naming the meter; P15 lists the cost query and features list | `dev/integration-up.sh` trusts the dev realm's `nebari-frontend-spa` client for agent tags (kind-dev only, needed for the tagged-call validation row); all-or-nothing: when any meter differs, neither is PUT and every difference is reported; `contracts.md` P15 also covers `GET` and `PUT /api/v1/meters/{slug}` (declared in Contracts touched) | Validation needs a trusted dev client; stricter is safer; the hook calls the meters API | n/a (controller ruling) |
| 11 | 15 | P8 `GET /api/limits` answers `{"default": {"limit"}, ...}`; P9 `Store` has `Read`, `Put`, `Delete`; group normalising described for matching | `default` is `null` when none is stored (Slice 12 `LimitsAdmin` and Tapas `AdminLimits` handle `null`); a group is normalised with the configured form before it is stored, answered and deleted; `Store.DeleteGroup(ctx, group, form)` removes every stored spelling of a group in one update; person subjects are trimmed; `/me` spend read bounded at 20 s; trailing body data is 400 | Tells "no default" from a stored "no limit" default; an entry stored before a `groupsClaimForm` change stays removable; review fixes | n/a (controller ruling; internal interface) |
| 14 | 19, 20 | `NewLimits` returns a watching `check.Limits`; deps listed in the earlier row; Task 20 files: extproc, main, Dockerfile, `build-images.yaml`; `main` reads the `LLM_LIMITS_*` names, key-owners URL, `LLM_SPEND_REFRESH`, `LLM_OWNER_TTL`; caller kind from the headers | `Limits.Run(ctx)` started by main (checks fail open with `limits` before the first read); also a direct `k8s.io/client-go v0.35.0`; hand-edits `.github/rulesets/main.json` and its `contracts.md` entries (Lint/Test limit-checker as required contexts, applied by a maintainer); also `LLM_OPENMETER_URL`, `LLM_OPENMETER_TOKEN`, `LLM_OIDC_GROUPS_CLAIM_FORM`, `LLM_EXTPROC_MESSAGE_TIMEOUT` (must equal the policy's `messageTimeout`), `LLM_LISTEN_ADDR`, `LLM_HEALTH_ADDR`, `LLM_LOG_LEVEL`; caller kind from the route name (`-external` api key, `-internal` token), as the collector does, with a `no_route` fail-open; negative owner answers cached briefly | Run needs a context; client-go for the scheme; the new checks must be required; the same names as the key manager; a forged `x-auth-subject` on an unprotected listener must not escape limits | yes (route name: user, 2026-12-11); rest controller ruling |
| 16 | 22 | P18: `/spend`, `/receipts`, `/receipts/count`, `/stream/traffic` accept `surface`, `agent`, `instance` filters | Also a `user` filter on `/spend` (journey 3b is "for user A"); the month projection stays unfiltered | Journey 3b needs a per-person split; the projection is the tenant's month figure | yes (user, 2026-12-11) |
| 12 | 16 | Admin page built like the existing pages; admin group names not exposed by the API | The chart renders `limitsAdminGroups` from `limits.adminGroups` into the UI config when limits are on; the client shows the admin section by matching groups (as written or path form); the server still decides with 403 | The page cannot otherwise know custom admin groups | n/a (controller ruling) |
| 23 | 35 | `modelCredentials{..., Models, ...}`; with no stored list, the platform default | Field named `Source` (a method is named `Models`); one shared `personmodels` rule decides visible models and the default, hidden ids removed in every case, no row included | Go forbids a field and method of one name; Q61 and spec line 804 | yes (shared rule: user, 2026-12-11) |
| 15 | 21 | Q53/P12 guards: `usage.enabled` and OpenMeter; files: key-manager and OpenMeter policies; `processingMode.request: {}`; `limits.*` image, replicas, `messageTimeout`, refresh, owner TTL, resources; branch `model-cost/15-chart` | Also a guard on `keyManager.enabled`; a checker ingress NetworkPolicy with `limits.checker.networkPolicy.enabled` (default true); `processingMode.request.attributes: [xds.route_name]` (from the Slice 14 route-name decision); also `ownerNegativeTTL`, `logLevel`, `limits.checker.extraEnv`, `keyManager.extraEnv`; checker image tag in the release pin list; PDB only with 2+ replicas; a NOTES paragraph on identity-header stripping; branch `model-cost/15-chart-checker` | The checker needs the key-owners answer; the gRPC port must be admitted only from the gateway; telemetry must be settable from values for journeys 9 and 11; a one-pod PDB blocks drains | yes (extraEnv, NetworkPolicy toggle: user, 2026-12-11); rest controller ruling |
| 23 | 35, 36 | Global constraints name the reasons `MsgAIAccessOff`, `MsgAIAccessBlocked`, `MsgAISpendLimit`, `MsgModelNotAllowed`; chat checks via `Proxy.Models`; T2 surface `ModelRequest`, `SignInModelRequest`, `ModelTags`, `ErrNoModelCaller`; proxy audit outcome `spend_limit` | Adds `MsgAIAccessUnavailable` and `MsgModelListUnavailable` for the proxy's 503s; chat checks `cred.Models` from the same `Credentials` call (same `personmodels.Allowed` rule, one read fewer); exports `authn.TagValue`; a failed `Broker.Status` read answers 503; `Models` refuses a person who is not the request's own; `ai.call` lines also carry `model_not_allowed`, `access_off`, `access_blocked`, `unavailable` | Words a person reads come from `internal/reasons`; one store read per call; the tag rule applied once; fail closed | no (controller ruling) |
| 6, 16, 17 | 7, 26, 27 | Meters always gain `surface`, `agent`, `instance`, `subject`; the console always offers tag filters and groupings | New chart value `openmeter.meters.tagDimensions` (default false) gates the four keys and the meters hook Job; the console server queries them and `GET /session` reports `features.tagDimensions` only when it is on; the UI shows tag filters, groupings and the receipt Source line only then | Every merged PR must be dark on a default install; adding groupBy keys is one-way | yes (dark by default, user, 2026-12-11) |
| 10, 11 | 12, 13 | P17: the identity record is kept on every install | `LLM_IDENTITIES_CONFIGMAP` (and so the record) only with `usage.enabled` or `limits.enabled`; unset leaves a nil recorder | Dark by default; only usage attribution and limits read it | yes (user, 2026-12-11) |
| 12 | 16 | `LimitCard` on the key manager page | Mounted only when the runtime config has `limitsAdminGroups` (written only with `limits.enabled`) | A default install made a failing `/api/limits/me` call on every page load | yes (user, 2026-12-11) |
| 15 | 21 | `limits.enabled` guard: usage and OpenMeter | Also fails with the bundled OpenMeter unless `openmeter.meters.tagDimensions` is on (an external OpenMeter must have the `subject` key; the chart cannot check it) | The checker reads spend grouped by `subject`, which only `tagDimensions` adds | yes (follows the tagDimensions decision, user, 2026-12-11) |
| 18 | 24 | Journeys run in the integration tier | Integration CI is a two-leg matrix: F16 and F17 run in "Integration tier (limits)" on their own kind cluster; `WITH_LIMITS` defaults to `WITH_OPENMETER` in the dev profile | The whole tier takes about 50 min, over the job's 45 min limit; the required check stays "User journeys" | yes (parallel job, user, 2026-12-11) |
| 22 | 34 | Migration `00032_person_models.sql` | `00039_person_models.sql` (first 00033) | Main's open PR #238 took 00032. Main then gained 00037 and 00038, and #252 claims 00035 and 00036. Goose refuses out-of-order migrations (`internal/store/migrate.go`), so 00033 would fail on a database that has run 00038 | yes (renumber ours, user, 2026-12-11; to 00039, user, 2026-12-14) |
| 24 | 37 | A `PUT` changing provider, base URL or key is a 422 naming the field | A body naming `provider` gets the schema's generic 422 (the input has no provider field); an empty `baseURL` counts as a change; new reason `MsgAISettingsModelOnly`; in person mode a shared-mode row contributes only its model | Naming `provider` needs a new input field (contract change); a shared row's address must never receive a person's token | no (controller ruling) |
| 24 | 37 | AdminAI shows the identity and only the model field in person mode | Only the generated type gains `identity`; the UI change is Slice 28 Task 46 | No Slice 24 task covers the UI | no (controller ruling) |
| 24 | 38 | `gateway.Config{..., PersonModels, PackAPI}`; `wiring.AI` sets `Credentials`, `wiring.AgentModel` sets the proxy's; hand the seams to apps, admin, chat; proxy `LimitSeen` set; files include `servercmd/controller.go` and `wiring_test.go` | No `Config.PackAPI` (the pack client is built in `wiring.PersonModels`); `gateway.NewServer` sets both credential seams through `wirePersonMode` with a new `personCredentials` that reads the platform default per call; only `ai.Service` and the proxy take person mode (apps, admin, chat in Tasks 39, 40, 46); `LimitSeen` stays nil until Task 44; `controller.go` untouched; tests in `personmode_test.go` files | The broker is built after the AI service; nothing consumes `PackAPI` or `LimitSeen` until Task 44 | no (controller ruling) |
| 24 | 38 | Slice 23 proxy contract | `/models` asks the broker first and answers 401, 403 or 503 as chat does; a spend-limit 429 is sent whole with `Content-Length` and flushed before `LimitSeen`; new log event `ai.access_check_failed` (cause at Warn, never a token) | Slice 23 checkpoint carries | no (controller ruling) |
| 24 | 38 | Q20: skip the start self-test in person mode and run it on the first person's call | Never runs in person mode, so `GET /api/ai/status` has no `selfTest` there (no UI reads it today) | The plan step only asked for "skipped"; a first-call self-test is a follow-up if still wanted | no (controller ruling; follow-up) |
| 25 | 39 | Modify `chat/chat.go` so the `Models` seam takes the caller's list; tests in `apps/agent_test.go` and `chat/chat_test.go` | `chat.go` unchanged: the seam keeps `func(ctx) []string` and reads the person from ctx; a new `AgentConfig.Person` seam built by `personAgentModels`; tests in `internal/gateway/personagent_test.go` | Smaller change; the person already travels in ctx | no (controller ruling) |
| 25 | 39 | T11: `mode` stays `platform` | `login` for a person with no allowed model, for one who must sign in again, and for everyone while `ai.agent.enabled` is false | An empty or unusable list has nothing to offer; a 401 would sign the UI out | no (controller ruling) |
| 25 | 39 | T11 adds no refusal; reading the list calls nothing else | Person mode asks the agent token broker before the list: 403 `MsgAgentBrowserOnly` (token with no model caller), 403 `MsgAIAccessBlocked`, 503 `MsgAIAccessUnavailable`; `getAgentStatus` lists 403 and 503, so the OpenAPI file changes on every install (docs only, shared mode still 200) | A refused person must not start a list refresh (checkpoint C5) | no (controller ruling) |
| 25 | 39, 40 | Spec and plan silent on `ai.agent.enabled: false` in person mode | Agent surfaces follow the switch: status and pods answer `login`, the proxy 503; their default is the agent model with no `ai.model` fallback; `ai.Service` and proxy credentials keep the fallback | Status and pods said `platform` while every call failed (checkpoint C1) | yes (2026-12-11) |
| 25 | 40 | T12 and Q23: mode stays `platform`, never `login` | `login` with no model, base URL or key env when the owner's list has no visible id or the agent switch is off; `platform` kept for no row with the agent on | A pod with no usable model has nothing to call | no (controller ruling) |
| 25 | 40 | The wiring func reads `store.PersonModels.Get` and filters with `personmodels.Visible`; files: reconciler, agent, controller.go, wiring.go | `wiring.AgentPodModels` gates `personmodels.PodModels` and `personmodels.Ordered` (the `Allowed` rule, default first) over `aisettings.AgentModelOf` | One copy of the rule for gateway and controller (checkpoint C6) | no (controller ruling) |
| 25 | 41 | `go source.Refresh(detached ctx, ...)` | Also a 30 s timeout (`personmodels.RefreshTimeout`), a `sync.WaitGroup` and a test-only `Server.refreshes`; the sign-in refresh skips `Source`'s in-flight guard and `RetryGap` | Bounded background work; tests wait for it instead of sleeping | no (controller ruling) |
| 25 | docs | contracts.md T11, T12 | Also T2 consumers, the `person_models` consumers and promises, the proxy route and `agentproxy.Proxy` citations, and four `patterns.md` citations | Citations had drifted | n/a |
| 27 | 44 | T15: the pack's answer, a 403 included, is returned as a problem with the same status | Pack 401, a redirect, any other non-2xx under 400 and an undecodable 2xx become 503 with a Warn `ai.limits_unavailable` carrying the status; 400, 403, 404 and other 4xx/5xx keep their status | A 401 signs the admin out of Tapas, but it refuses Tapas's token, not the session | yes (2026-12-11) |
| 27 | 44 | T15: the pack's answer is returned | The pack's plain-text body is dropped; the title is a `reasons` text chosen by status | Problem titles come from `internal/reasons`; the body never leaves Tapas | yes (2026-12-11) |
| 27 | 44 | T14: `enabled` false in shared mode; no errors named | Also `enabled: false` when the pack's limits are off (any pack 404, cached); access off or blocked is 403, not 401; a token that may not call a model is 403 `MsgAILimitNoCaller`; anything else 503 | Same 401 reason; the UI needs a quiet answer when limits are off | no (controller ruling) |
| 27 | 43 | `MyLimit`, `Forward`; path is one of the client's constants | Also exported `ErrLimitsOff` for a 404; `Forward` allows by method and path (`forwardRoutes`) and refuses before building a request | Checked against the pack's eight routes | no (controller ruling) |
| 27 | 44 | Global constraints name four reasons and the log events | Eight more `MsgAILimit*` reasons; two Warn events `ai.limit_unavailable` and `ai.limits_unavailable` (person and cause, never a token or body) | Each refusal needs a distinct title; a 503 needs a recorded cause | no (controller ruling) |
| 27 | 44 | List shape: `default` is null when none | `default` is left out; `groups` and `people` generate as `Array or null` | huma cannot mark a struct field nullable | no (controller ruling) |
| 27 | 44 | T15: Tapas adds no check of its own | No amount check, but schema bounds before the pack is called: `limit` required and at most 64 characters, `group` and `subject` 1 to 512, `name` at most 512, body at most 4 KiB (422 or 413) | Size limits on input forwarded to another service | no (controller ruling) |
| 27 | 44 | Cache in `server.go`; files `apps/limit.go`, `admin/limits.go`, `server.go`, `wiring.go`; no `authn` change | New `internal/gateway/limit.go` wired in `personmode.go`; new `gateway.Config.PackAPI` (required with `PersonModels`), `wiring.PackAPI`, `apps.Config.Limit`, `admin.API.Limits`; `authn` session-only entry for the admin routes, checked again in the handler and in `Forward` | Keeps the cache and forwarder out of the server file; session-only enforced in three places | no (controller ruling) |
| 27 | 44 | T14: cached per person for a few seconds; `LimitSeen` drops the entry | TTL 5 s; limits-off is cached, errors are not; a per-person generation counter stops a read in flight during `Seen` from being stored; the cache is read before the broker | A just-revoked person may see their own figures for up to 5 s | no (controller ruling) |
| 28 | 47 | (not in the plan) | New task: person-mode chat states for blocked, provider-down and `login`, and pi's error message without the raw JSON | Slices 25-28 together leave a person-mode chat showing the setup screen or raw JSON; must be fixed before person mode is turned on | yes (2026-12-11) |
| 28 | 45 | Shared mode unchanged | Chat reads `GET /api/ai/limit` only after a spend-limit refusal, so shared mode makes no new request | Dark by default | yes (2026-12-11) |
| 28 | 46 | Admin settings navigation | A Limits section of Settings > AI, shown only in person mode, with no route or nav item of its own; it reads the identity from the `GET /api/admin/ai` that page already makes | Main's settings redesign groups the admin pages; shared mode asks the pack nothing and the Settings nav makes no extra request | yes (2026-12-11; section in place of the page 2026-12-14) |
| 28 | 45 | `useModelLimit`, refetched when a reply fails | Also one recheck 5.5 s later for a spend refusal that meets a cached "not over"; the bare error is hidden while the first read is pending | Each replica caches the limit for 5 s; one alert for screen readers | no (controller ruling) |
| 28 | 45 | Notice shown in place of the bare error | No Try again button on the notice; any retry-type failure while over shows the notice | The proxy refuses every call while the person is over | no (controller ruling) |
| 28 | 46 | A 403 renders the screen read-only with the pack's reason | A list 403 replaces the screen with the title; a write 403 shows above that form with the list kept | With a list 403 there is nothing to show | no (controller ruling) |
| 28 | 46 | `AdminAI` in person mode: identity and only the model field | Also a "Saved." status, the leftover shared-mode key shown as unused, and the address sent from `config.baseURL` | The server compares against the config's address | no (controller ruling) |
| 28 | 47 | Shared mode unchanged | One `GET /api/auth/agent-access` when the agent status is `login` (chat home and Settings), to tell person mode apart; a broker error there falls back to the shared wording | The agent status carries no person-mode flag; avoids a contract change | no (controller ruling) |
| 28 | 47 | Shared mode unchanged | Chat errors in pi's `<status>: <json>` form show the JSON `message`; a 403 or 503 agent status replaces the composer and the setup banner in either mode | The brief asks for every chat error; in shared mode only a proxy or ingress 503 reaches it | no (controller ruling) |
| 28 | 47 | Wording for `login` | The own-key form is also hidden in person-mode `login` | Person mode never uses a stored key | no (controller ruling) |
| 30 | 49 | The test brings up "the pack's kind-dev profile and Tapas in person mode in one cluster" | The harness changes the pack's running dev install from outside: the usage collector is re-rendered with helm template and auth.trustedClients = [{nebari-frontend-spa, account}, {tapas, llm-models}]; `kubectl set env` gives the dev key manager LLM_TRUSTED_CLIENTS = [{tapas, llm-models}] only and LLM_KEYCLOAK_SPA_CLIENT_ID. So the two lists differ, unlike one chart value. Tapas's gateway Deployment is patched with the pack gateway CA (SSL_CERT_FILE) and host aliases for llm-internal.local and llm.local. Proxy paths use app API tokens read from their Secrets. | The dev key manager comes from manifests, not the chart, and the profile already trusts the SPA client for the collector. The pack's listener cert is self-signed and its hosts have no cluster DNS. No pack or Tapas source changed. | n/a (harness only) |
| 30 | 49 | Journey 6: Tapas chat is refused | The chat path is checked as a 200 SSE stream whose error event carries the 429 spend_limit_exceeded. The 429 status itself is asserted on the proxy with the chat app's token. | Tapas chat streams its answer and passes the model's error inside the stream | n/a (controller ruling) |
| 30 | 49 | Journey 3: rows "with dollar amounts" | Dollar amounts come from OpenMeter's cost query per priced feature, grouped by user (preferred_username), surface and agent, as the usage console reads them. The request count is grouped by subject. | The cost query's dimensions are the meter's; the usage console uses user | n/a (controller ruling) |
| 30 | 49 | Journey 10 "via make e2e-ai"; the slice's `shared` validation row (`make e2e-ai` ok) | The two e2e-ai tests run directly on the person-models cluster after `person-models-up.sh shared`. The validation row is NOT met: TestDiagnosisPlansAndMCP fails on the pre-existing colored-traceback bug (podspec.go:60, rules.go:18). | `make e2e-ai` needs `up`, whose `--force-conflicts` needs Helm 4, and the host has 3.18.2. The failure predates this epic. | no (needs a decision: fix the rule in a follow-up, or accept PARTIAL) |
| 30 | 49 | **Rating:** routine | Dispatched as complex (Opus implementer, Fable checkpoint) | Two dev stacks with separate Keycloaks had to share one cluster and realm; the work had open integration questions | n/a (controller ruling) |
| 28 | 45-47 | Slice 28 built by this plan's tasks | Slice 28 is Johnny's #250 (rebased onto 27 with 25 and 26 merged, d7426cf5). The Slice 28 rows above (Tasks 45-47) describe the dropped implementation, which is kept only locally. Task 47's person-mode chat states and the pi refusal-JSON handling are not in #250 | The UI is Johnny's | yes (user: "drop ours, ui work is johnny's") |
| 31 | 50 | `openmeter.meters.tagDimensions` not named in Task 50's files | Turned on in powershift#69 | Journeys 3 and 3b need it; the stored meters matched the old config, so the Job only added keys; one way, recorded in the powershift runbook | yes (2026-12-14) |
| 31 | 50 | Validation rows `token` and `key manager` (403 on `/api/keys`) | Not run as written: the token row is covered by Tapas's own tokens; the 403 is not checked | Both need a token minted with javo-javo's client secret, which is not handled outside Tapas | n/a (reported) |
| 32 | 51 | Step 1: build the Tapas image from the stack's top branch | Tapas 0.5.21, already deployed, with a values change only | Slices 19-26 merged to main and shipped in 0.5.21, which applied 00039; none of journeys 1-3d needs Slice 27; no image change, and going back is a revert | yes (2026-12-14) |
| 32 | 51 | Journeys 1 and 3c need two people with different model lists | Temporary test users ps-test-a and ps-test-b and PassthroughModel openrouter-test (group llm-test, openai/gpt-5-nano), powershift#71 | Every real user is in /llm, which serves every model; kept for Slice 33 | yes (2026-12-14) |
| 32 | 51 | Journey 3c: "gets an explanation" tagged `platform/explain` | Checked with Describe it (`platform/draft`) | Explain needs a failed app; the same person-model rule picks the model | n/a (reported) |
| 33 | 52 | `limits.enabled` at a calendar month boundary (B2b) | Turned on 2026-12-15 with a temporary personal entry for the one person over the default from December's shared-key traffic, removed 2027-01-01 | With nothing stored nobody is limited, and only that person was over $50 | yes, 2026-12-15 |
| 33 | 52 | Limits set through the limits API | Set by the user on Tapas's admin Limits page | Needs an `llm-usage-admins` sign-in | yes, 2026-12-15 |
| 34 | 53 | Journey 9 narrated by a powershift scale-down or NetworkPolicy block | On kind (`TAPAS_E2E_PM_OUTAGE=1`), with a throwaway OTLP collector for the metrics | Keeps metering on powershift running | yes, 2026-12-15 |
