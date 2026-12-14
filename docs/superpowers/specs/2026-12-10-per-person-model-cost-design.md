# Per-person model cost: attribution, agent breakdown and spend limits

**Date:** 2026-12-10
**Epic:** nebari-dev/tapas#202
**Model routing:** on
**Repos:** nebari-dev/tapas (primary, holds this spec), nebari-dev/llm-serving-pack, openteams-ai/powershift.openteams.app
**Related:** nebari-dev/tapas#133 (model access for jobs and headless agent runs), nebari-dev/tapas#132 (job connector calls)

## Intent

On the powershift deployment we need to know, and limit, what each Keycloak user spends on models: through Tapas chat, through coding-agent apps, through jobs, and through anything else they point at the model endpoint. Today Tapas sends every model call under one shared API key, so OpenMeter bills all of Tapas to that key's owner and cannot say who spent what.

What the user wants:

- Every model call Tapas makes for a person goes out under that person's Keycloak identity, never a shared key, so OpenMeter attributes it to the right person.
- Tapas learns which models a person may use from the llm-serving pack instead of from a static config list, and offers those in chat and to agents.
- Cost can be broken out by agent: where it ran (chat, coding-agent app, job, platform features), which agent (pi, ...), and which instance (app, job, run). The motivating question: "pi as a coding agent cost $X, pi in chat cost $Y" for one person, and "this job cost $Z".
- What a person and all of their agents spend is capped, and they are stopped when they exceed it. The cap holds for **everything** the person sends to the model endpoint, not only what goes through Tapas (user, 2026-12-10).

## Current state (verified 2026-12-10)

Versions: powershift runs llm-serving-pack chart 4a88735 with images sha-b3a34f9 (`apps/pack-apps/nebari-llm-serving.yaml`); llm-serving-pack origin/main is 1ed63251 (it moves daily, including a Go module rename in #143; the plan records the pin it builds on). Powershift is several releases behind main, so the plan needs a pack upgrade on powershift before any of this lands. Envoy AI Gateway v1.1.0, Envoy Gateway v1.9.1 (`apps/pack-apps/envoy-ai-gateway.yaml:33`, `apps/apps/envoy-gateway.yaml:19`). Tapas 0.5.5 on powershift.

**Tapas**

- Models come from config, not discovery. `ai.model` serves the platform features (explain, suggest, draft, title); `ai.agent.model` plus `ai.agent.models` is the fixed list chat and coding agents may use (`internal/config/config.go:416-447`). A request naming any other model gets the default (`internal/ai/agentproxy/agentproxy.go:48`). Pi's `models.json` in a chat or agent pod is written from that list (`internal/chatbridge/bridge.go:68`).
- One shared key. The admin's key is held by the gateway (`internal/ai/aisettings`). Chat and coding-agent pods call the gateway's `/api/ai/openai/v1` (`agentproxy.Route`) with their app token; the gateway adds the admin's key (`agentproxy.go:200`). When the admin sets no agent model, a person may store their own key (`internal/gateway/apps/agent.go`).
- Limits: only `ai.dailyTokensPerUser`, a per-person daily token count over the platform features (`internal/ai/budget.go`). Agent spend is "capped by the admin at the provider" (`agentproxy.go:3-5`).
- The agent token broker (`internal/gateway/agenttoken`) keeps each person's sealed Keycloak offline token and mints short-lived tokens for listed services (`agentTokens.services`). Agent kind today is only `app` (`agenttoken.go:59-61`).
- Jobs cannot call a model today; that is #133.

**llm-serving-pack (origin/main)**

- Two endpoints per model: external `llm.<domain>` with API keys, internal `llm-internal.<domain>` with Keycloak JWT plus per-model group authorization (`operator/internal/controller/reconcilers/auth.go:231-330`).
- The JWT policy copies `preferred_username`, groups and (with metering) `sub` into `X-Auth-User`, `X-Auth-Groups`, `X-Auth-Subject`. Each listener strips caller-sent copies first, so a filter after authentication may trust them (`listener_headers.go`; `docs/.../extending-the-gateway.md` C2).
- Usage: the Envoy access log goes over OTLP to the pack's usage collector, then to the bundled OpenMeter. API-key calls are attributed to the key creator's `sub` through the key manager's `/internal/v1/key-owners/{clientID}` (`charts/nebari-llm-serving/files/usage-collector.yaml:105-158`). So OpenMeter already totals one person's keys and tokens under their `sub`.
- No per-user quotas (`README.md:350`). `extending-the-gateway.md` documents attaching an external processor "that enforces usage limits" to the model routes, with C1-C4 and notes (runs after authN, before authZ; refuse with 429 to keep the usage event; `failOpen: false` makes its availability the models'; OpenMeter's API is unauthenticated and namespaces are admitted with `openmeter.networkPolicy.apiClientNamespaces`).
- `/v1/models` on each endpoint aggregates every route on that hostname (`architecture.mdx:341`). It is not filtered by the caller's groups (verified in the spike, checks file C2).
- The key manager's `GET /api/models` filters models by the caller's groups (`key-manager/internal/api/handler.go:52,105`). It lists a PassthroughModel as its provider only, not the declared model ids inside it (`key-manager/internal/models/watcher.go:16-24`; Q22).
- The usage console is read-only and restricted to Keycloak group `llm-usage-admins`.

**powershift**: the access log format carries `client_id`, `auth_user`, `auth_subject`, `auth_groups`, model and token counts (`apps/manifests/networking/envoyproxy.yaml`), but no agent tag. Tapas reaches the external endpoint with a key minted in the key manager (`apps/pack-values/javo.yaml:98-105`).

## Goals

1. **Per-person attribution.** In the new Tapas mode, every model call Tapas makes on a person's behalf (chat, coding-agent apps, platform features, and job calls once #133 adds them) reaches the pack's internal endpoint with a short-lived Keycloak token for that person, and OpenMeter bills it to their `sub`.
2. **Per-person model list.** Tapas asks the pack which models a person may use (at sign-in and when a pod starts) and offers exactly those in chat and to that person's agents.
3. **Agent breakdown.** Every model call from Tapas carries three tags recorded in the usage event next to the person: surface (`chat`, `app`, `job`, `platform`), agent (the agent template, e.g. `pi`), and instance (app id, or job id). The tags are set by the Tapas gateway from the caller's own Tapas credential, never taken from what a pod sends. The pack keeps tags only from tokens whose `azp` and `aud` both match a listed trusted client (Q2, Q47). Per-run tags are #133's (Q6).
4. **Spend limits enforced at the gateway**, on both pack endpoints, for every caller (Tapas, direct curl with a token, API keys, mem0 as its own subject). Over the limit is a 429 with a clear message, and it wins over a 403 for a model the person may not use, because the checker runs before authorization (Q31). Spend is in dollars across all models, as OpenMeter prices it.
5. **One spend counter.** OpenMeter is the single source of truth for spend; no second counter. The limits themselves (default, group, person) are stored by the pack's key manager, not as OpenMeter entitlements, which at the bundled version count one feature in meter units (Q7, Q25, Q35, Q40).
6. **Group limits per member.** A person's effective limit is their personal override if set, else the highest limit among their groups, else the default.
7. **Limits API and admin page in the pack.** Pack admins (`llm-usage-admins`) set the default, group limits and personal overrides through an API and a simple admin page. A person can read their own spend, limit and reset time through the same API.
8. **Tapas UI.** Tapas shows a person over their limit what they spent, their limit and when it resets. Tapas offers an admin screen for limits that calls the pack API with the signed-in admin's own token; it confers no extra power.
9. **Jobs ready.** The Tapas proxy accepts a job's token and tags its calls `job` with the job id, so #133 inherits attribution and limits unchanged. Jobs whose token has the `connectors` scope are out of scope until #133 (Q29).
10. **Fail open.** If OpenMeter cannot be reached, model calls go through and the failure is logged and counted.
11. **OpenTelemetry.** The limit checker, the limits API and Tapas's per-person model path emit spans and counters (checks, refusals, fail-open) over OTLP with standard semantic conventions and `OTEL_*` env vars. No endpoint, or an unreachable one, never stops anything.
12. **Shared-key mode kept.** Deployments without llm-serving keep today's behaviour.
13. **Breakdown visible to admins.** The pack's usage console (admin-only) can group and filter cost by surface and agent, and by instance, so an admin can answer "pi coding agent $X vs pi chat $Y" and "this job cost $Z" without raw OpenMeter queries. A person's own breakdown in Tapas is a follow-up (builder check #1, user 2026-12-10).

## Non-goals

- **Pooled group budgets** (a team sharing one pot). Possibly later; the limits data model must not rule them out (store limits by kind: person, group, default).
- **The rest of #133**: job model route through the helper, headless agent runs, approving model use in a job's plan, per-run caps, spend in run history.
- **Exact enforcement.** Spend is recorded when a request ends, so overshoot is up to: (requests in flight when the person crosses the limit) x (their cost), plus what is spent during the checker's spend refresh interval and OpenMeter's ingest lag. It grows with concurrency and is not bounded by time alone. Accepted for now; a per-person in-flight cap is a follow-up issue (review F6).
- **Invoicing, plans or price management** beyond what the pack already does.
- **Using the AI Gateway QuotaPolicy.**
- **Per-run tags and keeping jobs running past a stale sign-in.** A stored sign-in older than `api.tokens.groupsMaxAge` (7 days) means "sign in again" for every surface; jobs and run ids are #133's (Q6, Q28).
- **mem0 spend on the person's bill.** mem0 calls models with its own token and is limited as its own subject; carrying the person's identity through mem0 is a follow-up issue (Q32).

## Anti-goals (a failure even if it technically works)

- A person can avoid their limit by switching path: an API key, a direct token, or a Tapas route that still uses a shared key.
- A person can move spend onto someone else's bill, or a pod can set its own surface/agent/instance tags.
- Spend and limits shown in two places disagree (a second counter beside OpenMeter).
- An OpenMeter outage takes down all model access.
- A Tapas admin gains the power to change pack limits without being a pack admin.
- Turning the feature on breaks a deployment that uses the shared-key mode.

## Constraints

- The limit checker attaches with an `EnvoyExtensionPolicy` and must respect the pack's C1-C4 and the external-processor notes in `extending-the-gateway.md` (do not commit anything before authorization; refuse with 429; several replicas and a PDB).
- OpenMeter's API is unauthenticated; only admitted namespaces may reach it.
- Model ids are matched exactly, not aliased (powershift `docs/architecture/contracts.md:15`).
- Versions above. OpenMeter is v1.0.0-beta.234 as bundled; its API at that tag was read for Q35.
- powershift: reading is free; any change to the repo or cluster needs the user's approval (another session also deploys there). Tapas changes are tested on powershift from the branch before merging to main.

## Approaches

| | Approach | Trade-offs | Outcome |
|---|---|---|---|
| A | Envoy AI Gateway QuotaPolicy (v1.1.0 `api/v1alpha1/quota_policy.go`): CEL cost over token counts, buckets keyed by a header such as `X-Auth-Subject`, 429 when exceeded | In-path, no lag, no new code. But per model (no single total across models), windows of at most 1 day (no monthly budget), limits live in Kubernetes YAML (GitOps change to raise one person), a second counter that drifts from OpenMeter, and needs the Envoy rate-limit service plus Redis, which powershift does not run | Rejected |
| B | A small limit checker in front of the pack's model routes that reads the person's spend from OpenMeter and their limit from the pack's limits store, cached for a few seconds, 429 if over | One dollar figure per person across all models and callers, the number the usage console shows; any period; overrides without redeploy. Overshoot bounded by ingest lag; a new component; must pick fail-open or fail-closed | **Chosen** (user, 2026-12-10) |
| C | Enforce in Tapas only | Cheapest, but does not stop curl, API keys or mem0, against the user's "everything they send" | Rejected |

## Decisions made in the design conversation

| # | Decision | Source |
|---|---|---|
| D1 | The cap covers everything a person sends to the model endpoint | user |
| D2 | Approach B: OpenMeter holds spend; the pack's key manager holds limits; a checker in front of the pack's routes enforces | user (limits store revised from OpenMeter entitlements after Q35, user, 2026-12-10) |
| D3 | Pack admins set limits; the pack exposes an API so Tapas can build a UI too | user |
| D4 | Group limits set each member's limit now; pooled limits maybe later | user |
| D5 | Agent breakdown by job (all its runs), and by agent across surfaces ("pi coding agent $X, pi chat $Y") | user |
| D6 | This work makes all Tapas model traffic per-person and tagged, and lets the proxy accept job tokens; the rest of #133 stays in #133 | user |
| D7 | OpenTelemetry on the new pieces | user |
| D8 | Effective limit: personal override, else highest group limit, else default | proposed, approved in playback |
| D9 | Monthly budget period | proposed, approved in playback |
| D10 | Fail open when OpenMeter is unreachable | proposed, approved in playback |
| D11 | Limit checker and limits API live in llm-serving-pack, off by default; limits API in the key manager; admin routes need `llm-usage-admins` | proposed, approved in playback |
| D12 | Tapas gets a new model mode "per person via Keycloak" beside shared-key mode; in it the admin key and people's own keys are not used for platform traffic, and `dailyTokensPerUser` is off | proposed, approved in playback |
| D13 | Tapas gets model tokens from the agent token broker for every surface, with the model endpoint listed as a service; no stored offline token means "sign in again" | proposed, approved in playback |
| D14 | Tapas reads the per-person model list from the key manager's `GET /api/models` with the person's token; the pack changes it if it lists only providers | proposed, approved in playback |
| D15 | Tags are set by the Tapas gateway; untagged traffic from outside Tapas still counts against the person's limit | proposed, approved in playback |
| D16 | Tapas calls the pack's limits API with the signed-in admin's own token | proposed, approved in playback |

## Delivery

An epic in nebari-dev/tapas tracks this work. Each slice of the plan gets one issue in the repo that slice changes, as a sub-issue of the epic (cross-org sub-issues are supported). Each slice PR closes its own slice issue, so progress shows on the epic. Issue and epic text is shown to the user before anything is created.

**Speed: parallelize (user, 2026-12-10).** The plan maximises parallel work. After the spike slice (Q36-Q39, a hard gate), slices run as independent streams, each in its own worktree and branch, built and tested against the contracts in Program Design with fakes rather than waiting on each other. Suggested streams, for the plan to confirm from the dependency graph:

- Pack, usage data: access-log fields, collector tags and `subject`, meter dimensions (P2-P5)
- Pack, key manager: limits store and API, identity recorder, trusted clients, `GET /api/models` ids, admin page (P6-P9, P13, P14, P17)
- Pack, limit checker and chart wiring (P10-P12), against the shared limits types
- Pack, usage console breakdown (P18)
- Tapas, person-mode core: `authn` constructors and tags, provider credential, proxy, agent-access coupling (T1-T10, T18)
- Tapas, per-person model list (T11-T13), against P7
- Tapas, limits screen and over-limit messages (T14-T17), against P8

Streams join at integration slices that run the journeys end to end on kind-dev, then on powershift in the ordered rollout steps (Q50). Implementation is dispatched to parallel subagents per stream where tasks do not share files.

**Slice checkpoints without waiting (user, 2026-12-10).** Every slice gets a checkpoint review: `fable-reviewer` for a slice containing a `complex` task, and an Opus code review (`code-reviewer` on `opus`, reading the slice diff against the spec and plan) for a slice of only `routine` tasks (user, 2026-12-10). When the review reports no blocking finding, the controller commits that slice's own changes (after the fresh-eyes review), opens the stacked PR (closing the slice issue, linked to the epic) and starts the next slice without waiting for the user. Non-blocking findings are fixed or logged in `## Deviations`. The controller stops and asks on: any `Block: yes` finding; any deviation that changes a contract or public interface; the spike gate; any change to the powershift repo or cluster; and creating the epic and issues until the user has approved their text once.

## Program Design
**Scale:** full

Repos and where each was read: Tapas `nebari-dev/tapas` (this worktree, origin/main b5b05955), llm-serving-pack `nebari-dev/llm-serving-pack` (`/home/chuck/devel/nebari-llm-serving-pack`, read with `git show origin/main:` at 1ed63251), powershift `openteams-ai/powershift.openteams.app` (`/home/chuck/devel/powershift.openteams.app`, branch `tapas-0.5.4`). "Qn" names a row of `## Architect Questions`, "Dn" a row of the decisions table.

### Existing patterns
| Pattern | Tag | Source | Promote? |
|---|---|---|---|
| Tapas: features are wired only in `internal/cli/wiring`; `internal/gateway` and `internal/controller` import no feature package | [documented: tapas docs/architecture/patterns.md] | `internal/cli/wiring/wiring.go` | n/a |
| Tapas: an optional feature that is off is a nil component whose methods are safe on nil | [documented: tapas docs/architecture/patterns.md] | `internal/gateway/nebi/tokens.go`, `internal/cli/wiring/wiring.go:148-151` | n/a |
| Tapas: a config section is a typed field of `config.Platform`, checked in `Platform.Validate` with `bad(key, ...)`, never echoing a secret | [documented: tapas docs/architecture/patterns.md] | `internal/config/config.go` | n/a |
| Tapas: HTTP operations are huma operations registered by an `*API` struct; an admin operation is added only through `authn.RegisterAdmin` | [documented: tapas docs/architecture/patterns.md] | `internal/gateway/authn/tokens.go`, `internal/gateway/parity_test.go` | n/a |
| Tapas: who a request acts as is read from the request context by `authn` accessors, never from the body; a package outside `authn` is handed that through a small seam | [documented: tapas docs/architecture/patterns.md] | `internal/gateway/authn/authn.go`, `internal/gateway/server.go:426-427` | n/a |
| Tapas: what an app's token may do as a coding agent is read on every request by `Authenticator.Agents` and carried as `AgentCaps`; code never looks at the app or its template itself | [documented: tapas docs/architecture/patterns.md] | `internal/gateway/apps/apiaccess.go:124-163` | n/a |
| Tapas: `authn` is the only constructor of `agenttoken.Request` | [documented: tapas docs/architecture/contracts.md] | `internal/gateway/authn/agentaccess.go` | n/a |
| Tapas: the agent model proxy sends the provider a fixed, listed set of headers and never the caller's Tapas token or cookies; trace headers are W3C trace context only | [documented: tapas docs/architecture/patterns.md] | `internal/ai/agentproxy/agentproxy.go:198-203` | n/a |
| Tapas: only `internal/store` touches SQL (goose migration, sqlc query file, one Go file per table); unaudited writes are listed in one comment | [documented: tapas docs/architecture/patterns.md] | `internal/store/write.go:32-58` | n/a |
| Tapas: a platform integration some templates opt into is a `Reconciler` field set by wiring from config and carried in `Inputs` | [documented: tapas docs/architecture/patterns.md] | `internal/controller/workspace/reconciler.go:104-112` | n/a |
| Tapas: words a person reads come from the `reasons` catalog; operator log events are `slog` lines with a dotted name | [documented: tapas docs/architecture/patterns.md] | `internal/reasons/messages.go` | n/a |
| Tapas: telemetry is configured only by `OTEL_*` variables and is off with no endpoint; a call is one span plus counters through a small struct (`telemetry.Calls`) | [documented: tapas docs/architecture/patterns.md, contracts.md "`telemetry.Calls`"] | `internal/telemetry/telemetry.go`, `internal/telemetry/calls.go` | n/a |
| Tapas: components are structs with dependencies as fields (interfaces where a fake is needed) and `Now func() time.Time`; tests use real SQLite from `storetest` and `httptest` fakes; unit tests are table-driven | [documented: tapas docs/architecture/patterns.md] | `internal/gateway/nebi/tokens.go:39-50` | n/a |
| Pack: C1-C4 and the external-processor notes (route label, trusted identity headers after authentication, request id on usage events, no extra ClientTrafficPolicy; a processor runs after authentication and before authorization) | [documented: pack docs/src/content/docs/extending-the-gateway.md] | `operator/internal/controller/reconcilers/listener_headers.go:24` | n/a |
| Pack: Gateway kinds are handled as unstructured objects in the operator | [documented: pack docs/architecture/patterns.md] | `operator/internal/controller/reconcilers/auth.go` | n/a |
| Pack: the access-log fields have one source, `examples/usage-access-log.yaml` | [documented: pack docs/architecture/contracts.md] | `examples/usage-access-log.yaml` | n/a |
| Pack: each Go service is its own module at the repo root (`key-manager/`, `openmeter-setup/`, `usage-console/server/`) that reaches common code through `shared/` | [inferred] | `key-manager/go.mod`, `shared/go.mod`, `shared/openmeterapi/client.go` | yes |
| Pack: a key-manager setting is an `LLM_*` environment variable read once in `key-manager/cmd/main.go`, set on the Deployment from a chart value | [inferred] | `key-manager/cmd/main.go:30-53`, `charts/nebari-llm-serving/templates/key-manager-deployment.yaml:65-70` | yes |
| Pack: key-manager handlers are stdlib `http.ServeMux` routes on a `Handler` that depends on narrow interfaces (`ModelLister`, `KeyManager`); errors are plain-text `http.Error` | [inferred] | `key-manager/internal/api/handler.go:30-56` | yes |
| Pack: a pack pod that calls OpenMeter carries the label `llm.nebari.dev/openmeter-client: "true"`, which the pack's NetworkPolicy admits | [inferred] | `charts/nebari-llm-serving/templates/openmeter-networkpolicy.yaml` | yes |
| Pack: the collector pipeline is one Benthos file with a Benthos test file beside it | [inferred] | `charts/nebari-llm-serving/files/usage-collector.yaml`, `usage-collector_benthos_test.yaml` | yes |
| Pack: dollars are computed by OpenMeter at query time, one priced feature per model resource over `llm_tokens` | [inferred] | `openmeter-setup/internal/openmeter/bootstrap.go:91-99`, `usage-console/server/internal/openmeter/usage.go:89-97` | yes |
| Powershift: every cross-component interface is a row of `docs/architecture/contracts.md`; a slice adds the rows it brings in | [documented: powershift docs/architecture/contracts.md] | that file | n/a |

### Component contracts
| Contract | Status | Owner | Consumers | Verified by | Promote? | Notes |
|---|---|---|---|---|---|---|
| T1 Tapas config `ai.identity`, `ai.person.service`, `ai.person.keyManagerURL`, `ai.person.hiddenModels` | new | tapas `internal/config` | wiring, `servercmd`, Helm values, powershift `javo.yaml` | n/a (new) | n/a | Q16, D12, Q61 |
| T2 `authn.ModelRequest`, `authn.SignInModelRequest`, `authn.ModelTags`, `authn.ErrNoModelCaller` | new | tapas `internal/gateway/authn` | the gateway's model credential source (`internal/gateway/modelcreds.go`); the sign-in model-list refresh | n/a (new) | n/a | Q18, Q63 |
| T3 `authn` is the only constructor of `agenttoken.Request`; `AgentRequest`, `AgentRequestFromToken`, `ApprovalRequest` | unchanged | tapas `internal/gateway/authn` | `internal/gateway/mcp.go:82,84,105`, `frames_connector.go:137` | `grep -rn -e 'AgentRequest' -e 'ApprovalRequest' -e 'ErrNoAgent' --include='*.go' --exclude='*_test.go' internal cmd` | n/a | `ModelRequest` is a fourth constructor and `SignInModelRequest` a fifth (Q63), both in the same package, so `TestOnlyAuthnBuildsARequest` holds |
| T4 `agenttoken.Agent.Kind` values and the `agent_kind` field of log event `agent_token.issued` gain `session`, `token`, `job` | changed-compatible | tapas `internal/gateway/agenttoken` | `authn/agentaccess.go:70,95`; operators reading the log | `grep -rn 'agenttoken\.Agent[A-Z]' --include='*.go' --exclude='*_test.go' internal` and `grep -rn 'agent_token.issued' --include='*.go' --exclude='*_test.go' internal` | n/a | the broker logs the kind and otherwise ignores it |
| T5 `authn.AgentCaps` gains `Agent string` and `Chat bool` | changed-compatible | tapas `internal/gateway/authn`, filled by `apps.AgentTokens` | `authn` accessors; the one keyed literal with fields (`apps/apiaccess.go:161`); `gateway/mcp.go:63`, which compares the struct with its zero value | `grep -rn 'AgentCaps{' --include='*.go' --exclude='*_test.go' internal` | n/a | literals are keyed; `Agent` and `Chat` are set only together with `Model`, so a struct that was zero stays zero and `mcp.go:63` decides as before |
| T6 Template setting `agent` (`TemplateSpec.Agent`) | new | tapas `internal/model` | `apps.AgentTokens`; shipped templates `pi`, `chat`, `claude-code` | n/a (new) | n/a | Q5 |
| T7 Headers a model call from `agentproxy` carries to the provider | changed-compatible | tapas `internal/ai/agentproxy`, `internal/ai/aisettings` | the admin's provider (shared mode); the pack's internal endpoint (person mode) | `grep -rn -e 'agentClient(' -e 'req.Header.Set' internal/ai/aisettings/aisettings.go internal/ai/agentproxy/agentproxy.go` | n/a | shared mode sends exactly today's set; person mode sends the person's Keycloak token and the three tag headers |
| T8 `agentproxy.Proxy` and `agentproxy.Upstream` (exported fields) | changed-compatible | tapas `internal/ai/agentproxy` | `aisettings.go:91,200,222`, `wiring.go:451`, `apitest/ai.go:57`, `apitest/fixture.go:365` | `grep -rn -e 'agentproxy\.Upstream' -e 'agentproxy\.Proxy{' --include='*.go' --exclude='*_test.go' internal cmd` | yes | new optional fields; nil keeps today's behaviour |
| T9 `provider.Request` gains `Bearer` and `Headers`; new `provider.SpendLimitError` and sentinels `provider.ErrAccessOff`, `provider.ErrAccessBlocked` (user, 2026-12-10) | changed-compatible | tapas `internal/ai/provider` | `internal/ai/service.go:159` (the one literal); providers `openai`, `anthropic` | `grep -rn 'provider\.Request{' --include='*.go' --exclude='*_test.go' internal` | yes | Q19, Q12 |
| T10 Model proxy route `POST /api/ai/openai/v1/chat/completions`, `GET .../models` | changed-compatible | tapas `internal/ai/agentproxy` | pi and Claude Code in agent and chat pods, through the helper, at the base URL the controller sets (`internal/controller/workspace/agent.go:54`) | `grep -rn 'agentproxy\.Route' --include='*.go' --exclude='*_test.go' internal` | yes | shared mode unchanged; person mode: per-person model list, 403 for an unlisted model (Q21), the pack's 429 and `x-llm-limit` header passed through (Q12), and the token of a job whose template sets `agentModel` admitted (Q44) |
| T11 `GET /api/ai/agent` `models` and chat message `model` | changed-compatible | tapas `internal/gateway/apps`, `internal/gateway/chat` | `ui/src/features/chat/model.ts`, `ComposerTools.tsx`, `ChatSession.tsx` | `grep -rln -e 'useChatModel' -e 'pickChatModel' ui/src` | n/a | `mode` stays `platform`; in person mode `models` is the caller's own list (Q21, Q23) |
| T12 `JAVO_AGENT_MODEL`, `JAVO_AGENT_MODELS`, `JAVO_AGENT_MODE` (implicit) | changed-compatible (implicit) | tapas `internal/controller/workspace` | `pod/files/agents/pi-setup.mjs`, `internal/chatbridge/bridge.go` | `grep -rln -e 'JAVO_AGENT_MODELS' -e 'PiProvider' internal pod/files --include='*.go' --include='*.mjs' --exclude='*_test.go' --exclude='*.test.mjs'` | n/a | same names and shapes; values come from the owner's stored list; mode stays `platform` (Q23) |
| T13 Table `person_models`, `store.PersonModels` and `store.PersonModelList` | new | tapas `internal/store` | gateway model-list source, `apps.AgentConfig`, the workspace reconciler | n/a (new) | n/a | Q21 |
| T14 `GET /api/ai/limit` | new | tapas `internal/gateway/apps` | Tapas UI chat (`LimitNotice`) | n/a (new) | n/a | Q14, Goal 8 |
| T15 `GET /api/admin/ai/limits`; `PUT` and `DELETE /api/admin/ai/limits/default`, `/api/admin/ai/limits/groups`, `/api/admin/ai/limits/people` | new | tapas `internal/gateway/admin` | Tapas UI `AdminLimits.tsx` | n/a (new) | n/a | D16, Q65; a pass-through with the admin's own token; the group or subject travels in the body or query, never the path |
| T16 `GET` and `PUT /api/admin/ai` (Settings > AI) | changed-compatible | tapas `internal/gateway/admin`, `internal/ai/aisettings` | `ui/src/features/settings/admin/AdminAI.tsx`, `queries.ts` | `grep -rln -e 'AiSettings' -e 'adminAi' ui/src --include='*.ts' --include='*.tsx'` | yes | view gains `identity`; in person mode only `model` may change (Q20) |
| T17 Tapas telemetry for model calls (`telemetry.ModelCalls`) | new | tapas `internal/telemetry` | operators; journey 11 | n/a (new) | n/a | Q24, D7 |
| T18 `GET /api/auth/agent-access` and `GET /api/admin/people/{name}/agent-access`: `AgentAccess` gains `allAI`; the five agent-access operations' summaries and descriptions are reworded | changed-compatible | tapas `internal/gateway/authn` (`agentaccess.go`) | generated UI client; `ui/src/features/settings/AgentAccess.tsx`, `Settings.tsx`, `admin/AdminAgents.tsx`, `admin/queries.ts`, `ui/src/lib/queries.ts`, `ui/src/app/AppShell.tsx` | `grep -rln 'AgentAccess' ui/src --include='*.ts' --include='*.tsx'` | n/a | Q57; routes, statuses and existing fields unchanged |
| P1 Tag headers `x-llm-usage-surface`, `x-llm-usage-agent`, `x-llm-usage-instance` | new | pack (usage collector) | Tapas gateway; any client later listed as trusted | n/a (new) | n/a | Q3 |
| P2 C2 caller identity headers gain `x-auth-client` (the token's `azp`) and `x-auth-audience` (its `aud`) | changed-compatible | pack operator (`listener_headers.go`, `auth.go`) | usage collector, limit checker, deployments that built on C2 | `git grep -n -i -e 'x-auth-' -e 'x-llm-client-id' origin/main -- operator/internal/controller/reconcilers/listener_headers.go` | n/a | Q2, Q47; stripped from callers like the other four, set from the verified token |
| P3 Access-log fields (`examples/usage-access-log.yaml`) gain `auth_client`, `auth_audience`, `usage_surface`, `usage_agent`, `usage_instance` | changed-compatible | pack `examples/usage-access-log.yaml` | the collector pipeline and its test file, `operator/.../usage.go`, `dev/` scripts and manifests, docs, the journey suite; powershift `apps/manifests/networking/envoyproxy.yaml` | `git grep -l "usage-access-log" origin/main -- . ':!docs/superpowers'` (pack) and `grep -n 'auth_subject' apps/manifests/networking/envoyproxy.yaml` (powershift) | n/a | a log without the new fields is read as untagged (Q33, Q47) |
| P4 Usage events `llm.request` and `llm.tokens`: `data` gains `surface`, `agent`, `instance`, `subject` | changed-compatible | pack `charts/nebari-llm-serving/files/usage-collector.yaml` | OpenMeter meters, usage console server, journey suite | `git grep -l -e 'llm_tokens' -e 'llm_requests' origin/main -- . ':!docs/superpowers' ':!*_test.go' ':!*.test.*'` | yes | Q3, Q27; `subject` is the id the event is billed to, repeated in `data` so a meter can group by it |
| P5 Meters `llm_tokens` and `llm_requests` `groupBy` gain `surface`, `agent`, `instance`, `subject` | changed-compatible | pack `charts/.../nebari-openmeter/templates/config.yaml` | `openmeter-setup`, usage console server, docs, journey suite | `git grep -l -e 'llm_tokens' -e 'llm_requests' origin/main -- . ':!docs/superpowers' ':!*_test.go' ':!*.test.*'` | yes | Q4, Q27; history risk Q37 |
| P6 Chart value `auth.trustedClients` (list of `{clientId, audience}`) | new | pack chart | the collector (whose tags it keeps) and the key manager (whose tokens it accepts on a few routes), each through an env variable | n/a (new) | n/a | Q2, Q42, Q47: one list for both; a token is a trusted client's only when its `azp` and its `aud` both match one entry |
| P7 Key-manager REST API: `GET /api/models` entries gain `Models` | changed-compatible | pack `key-manager/internal/api`, `internal/models` | `frontend/src/hooks/useModels.ts`, `frontend/src/lib/types.ts`, `dev/usage-tracer/server.py`, journey suite (`tests/journeys/llm_journeys/keys.py`); new: Tapas | `git grep -l -e '/api/keys' -e '/api/models' -e '/api/me' origin/main -- frontend/src usage-console dev tests/journeys ':!*.test.*'` | n/a | Q22; PascalCase like the other fields, because `ModelInfo` has no JSON tags |
| P8 Limits API `GET /api/limits/me`, `GET /api/limits`; `PUT` and `DELETE /api/limits/default`, `/api/limits/groups`, `/api/limits/people` | new | pack `key-manager/internal/api` | key-manager frontend; Tapas gateway | n/a (new) | n/a | Q13, D11, Q65: the group or subject travels in the body (`PUT`) or query (`DELETE`), never the path |
| P9 Limits store | new | pack key manager | key manager (writes), limit checker (reads) | n/a (new) | n/a | Q7, Q41: one ConfigMap in the pack's namespace, written only by the key manager |
| P10 `shared/limits` (`Set`, `Effective`, `Period`) and `shared/spend` (`Total`) | new | pack `shared/` | key manager, limit checker | n/a (new) | n/a | Q8, Q9 |
| P11 Limit checker: external processor on the model routes, and its refusal (429, header `x-llm-limit: exceeded`, OpenAI error body `type: "spend_limit_exceeded"`, no `Retry-After`) | new | pack `limit-checker/`, chart | every caller of both endpoints; Tapas keys off the header | n/a (new) | n/a | Q11, Q12, Q31 |
| P12 Chart values `limits.enabled` (default false) and `limits.*` | new | pack chart | installs; powershift pack values | n/a (new) | n/a | Q11; the chart fails to render when `limits.enabled` is set without `usage.enabled` and `openmeter.enabled` (Q53) |
| P13 `GET /internal/v1/key-owners/{clientID}`: the answer gains `currentGroups`, `groupsRecorded` and `groupsRecordedAt`, and `subject` is filled from the recorded username when the key has no creator subject | changed-compatible | pack `key-manager/internal/identity` | usage collector (chart and `dev/manifests` copies), `dev/usage-tracer/server.py`; new: limit checker (the key manager's NetworkPolicy must admit it) | `git grep -l 'key-owners' origin/main -- . ':!docs/superpowers' ':!*_test.go'` | yes | Q10, Q51, Q58, Q59; `groups` (as of the key's minting) keeps its meaning for the collector |
| P14 Key-manager bearer check, and `shared/oidc.Config` gains `Trusted` | changed-compatible | pack `key-manager/internal/api/middleware.go`, `shared/oidc` | the SPA, journey suite `BrowserLogin`; `oidc.Config` literals in `key-manager/cmd/main.go:154` and `usage-console/server/cmd/openmeter-api/main.go:88`; new: Tapas | `git grep -n -e 'LLM_KEYCLOAK_SPA_CLIENT_ID' -e 'oidc\.Config{' origin/main -- key-manager charts usage-console shared ':!*_test.go'` | n/a | Q42, Q47: a trusted client's token (`azp` and `aud` both matching) is accepted on the model list and limits routes only, never on `/api/keys` |
| P15 OpenMeter `POST /api/v3/openmeter/features/{id}/cost/query` and `GET /api/v3/openmeter/features` | unchanged | OpenMeter (external, v1.0.0-beta.234-nebari.1) | usage console server, `openmeter-setup`; new: `shared/spend` | `git grep -l 'openmeterapi' origin/main -- '*.go' ':!*_test.go'` | yes | Q9 |
| P16 Pack telemetry: counters `llm.limit.checks`, `llm.limit.refusals`, `llm.limit.fail_open`, one span per check, `OTEL_*` only | new | pack `limit-checker/`, key manager | operators; journeys 9 and 11 | n/a (new) | n/a | Q24 |
| P17 Key manager's record of each person's current groups and username | new | pack key manager | limits API (names), `key-owners` answer (`currentGroups`) | n/a (new) | n/a | Q51, Q55: a second ConfigMap beside the limits one, written only by the key manager and only when a person's groups or name change |
| P18 Usage console server API under `/api/v1/<tenant>`: `/spend`, `/receipts`, `/receipts/count`, `/stream/traffic` gain grouping and filters by surface, agent and instance | changed-compatible | pack `usage-console/server/internal/openmeter` | `usage-console/console/src/pages/spend.tsx`, `state/traffic-feed.ts`, `data/catalog.ts`, `components/gw/receipt-drawer.tsx` | `git grep -n -e '/spend' -e '/receipts' origin/main -- usage-console/console/src ':!*.test.*'` | yes | Goal 13, Q54; journey 3b |
| S1 Powershift row "Usage access log" | changed-compatible | powershift `apps/manifests/networking/envoyproxy.yaml` | the pack's usage collector | `grep -n 'auth_subject' apps/manifests/networking/envoyproxy.yaml` | n/a | gains the five P3 fields; lost when NIC regenerates the file (Q33) |
| S2 Powershift Keycloak setup: model audience scope and client on `javo-javo` | new | powershift `apps/pack-manifests/keycloak-setup/setup.sh` | Tapas agent token broker | n/a (new) | n/a | Q17; mirrors steps 7-10 for Frames |
| S3 Powershift rows "PassthroughModel openrouter" and "Tapas model key Secret" | changed-compatible | powershift `apps/pack-values/javo.yaml`, RUNBOOK section 11 | Tapas gateway | `grep -n -e 'baseURL' -e 'agentTokens' apps/pack-values/javo.yaml` | n/a | Tapas moves from the external endpoint with a key to the internal endpoint with per-person tokens; the Secret is no longer read in person mode |

**T1 config.** `ai.identity` is `shared` (default) or `person`. `shared` is today's behaviour, byte for byte. With `person`, load fails naming the key when: `ai.provider` is not `openai` (`ai.provider`); `ai.baseURL` is empty (`ai.baseURL`, it is the pack's internal endpoint); `agentTokens.enabled` is false (`agentTokens.enabled`); no `agentTokens.services` entry is named `ai.person.service` (`ai.person.service`); `ai.person.keyManagerURL` is not http or https with a host, or carries a user, query or fragment (`ai.person.keyManagerURL`). In person mode the admin's key and people's own keys are never sent (D12), `ai.dailyTokensPerUser` is ignored (D12), and `ai.agent.models` is ignored in favour of each person's list. `ai.person.hiddenModels` is a list of exact model ids (an embeddings model, for example) that are never offered in chat or to agents and never picked as a default (Q61); it is read only in person mode. The broker service named here is used for the model endpoint and the key manager alike (Q17); this design does not make the pack require that audience.

**T2 `authn.ModelRequest`.** `ModelRequest(ctx, service)` reads only the request context that `RequireUser` fills under `/api/`. It answers an `agenttoken.Request` and the `ModelTags` for the call:

| Caller | `Agent.Kind`, `Agent.ID` | `TokenScope` | Tags (surface, agent, instance) |
|---|---|---|---|
| Browser session | `session`, "" | `read-write` | `platform`, the feature name, "" |
| Personal API token | `token`, the token id | the token's scope | `platform`, the feature name, "" |
| App token with `AgentCaps.Model` | `app`, `<namespace>/<object name>` | the token's scope | `chat` when `AgentCaps.Chat` else `app`; `AgentCaps.Agent`; the app id |
| Job token of a job whose template sets `agentModel` | `job`, the job's row id | the token's scope | `job`; the job template's `agent`; the job id |

Anything else (an app token without the `Model` cap, a shared app's token, a job whose template does not set `agentModel`, no person) is `ErrNoModelCaller` and the zero values. Tags are built from the verified credential and Tapas's own constants only, never from a header or body (Goal 3). For surface `platform` the agent tag is the feature's name as `ai.Service` already names it in its `ai.call` log line (Q43): `explain`, `suggest`, `draft`, `title`, and likewise `palette` and `admin`, the two other features in the code today; `ModelRequest` leaves it empty and `ai.Service` passes the name to `Credentials.For`. Job tokens (Q44): admitted only in person mode and only for a job whose template sets `agentModel`, which `authn` learns through the new seam `Authenticator.JobModels`, read on every request like `Agents`; the scope rule is unchanged, so a job token below `read-write` is refused on the `POST` before the proxy is reached, and one of scope `connectors` everywhere under `/api/` (Q29). In shared mode the proxy refuses every job token, as today.

**T5, T6 caps and the template's `agent`.** `TemplateSpec.Agent` is an optional short name (lowercase letters, digits and hyphens, at most 32), validated with the template; the shipped `pi` and `chat` templates set `pi`, `claude-code` sets `claude-code`. `apps.AgentTokens` copies it into `AgentCaps.Agent` and sets `AgentCaps.Chat` when the template's `kind` is `chat`, under the same conditions as the other caps and only when `Model` is set: `connectorCaller` treats any non-zero `AgentCaps` as a coding agent (`internal/gateway/mcp.go:63`), so a template that sets `agent` alone must still give zero caps. A template without `agent` tags its calls with an empty agent.

**T7 headers.** Shared mode: unchanged, and `TestAgentCallCarriesOnlyTraceContext` still passes unmodified. Person mode: `Content-Type`, `Authorization: Bearer <the person's Keycloak token from the broker>`, `Accept: text/event-stream` when streaming, the three P1 headers (each left out when its value is empty), and the W3C trace context as today. Still never the caller's Tapas token, cookies or `baggage`. The admin's key is not sent. A second test pins the person-mode set.

**T9, T10 calls and refusals.** `provider.Request.Bearer`, when set, replaces the provider's configured key for that call, and `Headers` are added to it; both are empty in shared mode. The `openai` provider answers `*provider.SpendLimitError` for a 429 that carries `x-llm-limit: exceeded`, and `*provider.RateLimitedError` for any other 429, as today; the `anthropic` provider is unchanged. In person mode, when the call names a model that is not in the person's list (title and suggest name the admin's agent model today), `ai.Service` calls the person's default model, `Credential.Model`, instead (Q60). In the proxy and in `ai.Service`, person mode: the broker's `ErrSignInAgain` means no model call leaves Tapas and is answered, from the proxy, 403 with `reasons.MsgAIAccessBlocked` for a person an admin blocked and 401 with `reasons.MsgAIAccessOff` for anyone else (Q57, Q66, see T18); `ErrUnavailable` is 503; a model not in the person's list is 403 `permission_denied` (shared mode keeps swapping in the default); the upstream's status, body and `x-llm-limit` header are passed through, so a 429 from the checker reaches the agent as it is and is logged with outcome `spend_limit`.

**T11, T12, T13 model list.** `person_models` holds one row per person: the model ids the key manager listed for them and when. Reading it never calls the key manager (Q52): the gateway refreshes a row in the background after a sign-in stores the person's offline token, and when a read finds the row missing or older than the refresh age (`personmodels.RefreshAge`, 1 hour; user, 2026-12-10). A failed refresh keeps the stored row, is logged as `ai.model_list_refresh_failed` and counted. The stored row keeps every id the key manager listed; `Source.For` leaves out the ids in `ai.person.hiddenModels` (Q61). `personmodels.Default(platform, list)` is the one rule for a person's model (built as `personmodels.Allowed`, which also applies it with no stored list: a platform default listed in `ai.person.hiddenModels` gives no model at all; see Deviations, Slice 23): the platform default (`ai.agent.model`, else `ai.model`) when the list has it, else the list's first id; with no stored list, the platform default alone; it is given the list without hidden ids, so it never picks one. `GET /api/ai/agent` answers `model` and `models` from it in person mode, chat's `model` check (422 `ChatModelNotAllowed`) and the proxy's 403 use the same list, and platform features call the person's default model when the call names none (Q49, journey 3c). The controller reads the row when it builds a pod (`JAVO_AGENT_MODEL`, `JAVO_AGENT_MODELS`); with no row the app stays in mode `platform` with the platform default and no `JAVO_AGENT_MODELS` (Q52), never `login`. A change reaches a running pod at its next start, as today.

**T14, T15 limits in Tapas.** `GET /api/ai/limit` answers `{enabled, over, spent, limit, source, resetsAt}` for the caller: `enabled` false and nothing else in shared mode; otherwise the pack's `GET /api/limits/me` answer, fetched with the caller's broker token and cached per person for a few seconds in each replica. The proxy drops that cache entry when it relays a 429 with `x-llm-limit` (Q14). The admin routes are registered with `authn.RegisterAdmin`, are session-only, and forward to the pack's limits API, a person's `name` included, with the signed-in admin's own broker token (kind `session`); the pack's answer, a 403 included, is returned as a problem with the same status (D16, journey 8). Tapas stores no limit and adds no check of its own. `PUT /api/admin/ai/limits/groups` takes `{"group", "limit"}` and `PUT .../people` takes `{"subject", "limit", "name"}`; `DELETE` takes `group` or `subject` as a query parameter (Q65). `packapi.Client.Forward` is given the path, the query values and the body separately and escapes every value itself, so a group path such as `/org/team-a` or a crafted subject cannot change the route it calls.

**T18 agent access covers all AI in person mode (Q57).** In person mode the agent-access switch means "no AI acts under your identity": no Frames, no agents, no chat, no platform features. The broker's rules do not change: a blocked person has no stored token and none is stored for them. `AgentAccess.allAI` is true in person mode, and Settings (`AgentAccess.tsx`), the admin's form (`AdminAgents.tsx`) and the operations' summaries and descriptions say what the switch covers in each mode. The credential source asks `Broker.Status` when the broker answers `ErrSignInAgain`, and there are two answers (Q66). A blocked person (`Status.Blocked`) gets `MsgAIAccessBlocked`, which says an admin turned their AI access off and never tells them to sign in again. Everyone else with no usable stored sign-in, whether they revoked it themselves or it aged out, gets `MsgAIAccessOff`: "Your AI access is off. Sign in again to turn it back on." No mark of a self-revoke is stored; signing in stores a token again and AI works, as today. `MsgAIAccessOff` is the only sign-in-again text in person mode.

**P1 to P6 tags.** A tag value is at most 128 characters of `[A-Za-z0-9._:/-]`; the collector drops a malformed value and keeps the event (Q3). The collector keeps tags only when the request came by token (`access_path` `jwt`) and one `auth.trustedClients` entry matches both `auth_client` and `auth_audience` (the token's `aud` names the entry's audience); otherwise the three event fields are empty strings (Q2, Q47, D15). `surface` and `agent` are meter dimensions; `instance` is a meter dimension holding the app id or job id; no run id is recorded (Q4, Q6). Untagged traffic is billed and limited exactly as tagged traffic.

**P7 models.** A passthrough entry's `Models` is the list of declared model ids from `spec.models`; an LLMModel entry's `Models` is its one `ModelName`. Existing fields keep their values.

**P8 limits API.** All routes need the bearer the other `/api/` routes need. `GET /api/limits/me` answers `{"subject", "spent", "limit", "source", "group", "periodStart", "resetsAt", "currency": "USD", "over"}`: `spent` and `limit` are decimal strings, `limit` is `null` for no limit, `source` is `person`, `group`, `default` or `none`. The admin routes need a group in `LLM_LIMITS_ADMIN_GROUPS` (default `llm-usage-admins`, compared with the configured group form) and answer 403 otherwise. `GET /api/limits` answers `{"default": {"limit"}, "groups": [{"group", "limit"}], "people": [{"subject", "username", "limit"}]}`. `PUT /api/limits/default` takes `{"limit"}`, `PUT /api/limits/groups` `{"group", "limit"}` and `PUT /api/limits/people` `{"subject", "limit", "name"}`, where `limit` is `"<decimal>"` or `null` (an entry that says "no limit") and `name` is optional and kept for display (Q51); each answers the entry. `DELETE /api/limits/default` removes the default (as `PUT` with `null` does not: no default means "no limit" from the default), and `DELETE /api/limits/groups?group=...` and `DELETE /api/limits/people?subject=...` name the entry in the query (Q65), so a nested group path needs no path escaping; a person row's `username` in `GET /api/limits` is the recorded username when there is one, else that name; a negative or unparseable amount is 400. `DELETE` removes the entry and answers 204 whether or not it existed; a `PUT` or `DELETE` without its `group` or `subject` is 400. People are keyed by `sub` (Q13). With `limits.enabled` false the routes answer 404.

**P9 limits store.** One ConfigMap in the pack's namespace, named from the chart's full name with the suffix `-limits`, with one data key `limits.json` holding the `Set` below as JSON. Only the key manager writes it (Q41): each write reads the object, changes one entry and updates it with the object's `resourceVersion`, and a conflict is retried. A missing ConfigMap or key is an empty `Set`. The limit checker reads and watches that one object and never writes it; its Role names only this ConfigMap. The key manager already holds ConfigMap rights in the namespace (`charts/nebari-llm-serving/templates/key-manager-role.yaml`).

**P14 bearer check.** `LLM_TRUSTED_CLIENTS` (from `auth.trustedClients`) is passed to the validator as `Trusted`. With `ClientID` set, a token is accepted when its `azp` is `ClientID` (and `AcceptAudience` behaves as before), or when its `azp` and `aud` both match one `Trusted` entry; the middleware marks the second kind as a trusted client's (Q47). A trusted client's token may call only `GET /api/models`, `GET /api/limits/me` and the limits admin routes, where the admin group is still required; on every other `/api/` route, `/api/keys` and `/api/me` included, it gets 403. With `ClientID` empty every client in the realm is accepted as today, and a token that matches a `Trusted` entry is still held to those routes. The usage console passes no `Trusted` and is unchanged. On every accepted token the middleware hands the person's `sub`, groups and `preferred_username` to the identity record (P17).

**P13, P17 current groups.** The key manager records, for each `sub` whose token it sees, the groups and username that token carried (Q51). Each record carries `recordedAt`, the last time a token confirmed it (Q58). `key-owners` answers them as `currentGroups` with `groupsRecordedAt`, with `groupsRecorded` false and neither field when the owner has never been seen; `username` is the recorded one when there is one. A key minted before the pack stored creator subjects has none (`key-manager/internal/secrets/manager.go:23-25`): for such a key the key manager looks the creator's username up in the record and answers that person's `subject`, so the checker limits it, and the collector bills it, as that person; with no record for the username the answer is as today, an empty subject, and the key is its own subject (Q59). The checker uses `currentGroups` for an API-key call only when `groupsRecordedAt` is within 7 days (a checker setting, the same length as Tapas's `api.tokens.groupsMaxAge` default); with none recorded, or an older record, it uses no groups at all, so the person entry and then the default apply; the groups frozen on the key at minting are never used for a limit. The record is one ConfigMap in the pack's namespace, named from the chart's full name with the suffix `-identities`, with one data key `identities.json` holding a JSON object from `sub` to `{"username", "groups", "recordedAt"}` (Q55). Only the key manager writes it, with the same read, change, update-with-`resourceVersion` and retry-on-conflict steps as the limits ConfigMap, and only when what a token carries differs from what is stored or the stored `recordedAt` is more than a day old, so a person's repeated requests write at most once a day and a record stays fresh while the person keeps coming. A missing object is an empty record. A failed write is logged and never fails the request.

**P10 effective limit and period.** `Set.Effective(subject, groups)`: the person's entry if there is one; else the highest among the entries of the caller's groups, where "no limit" is higher than any amount; else the default entry; else none, which is no limit (D8). The period is the calendar month in UTC (D9, Q45): `Period(now)` answers the first instant of `now`'s month and of the next, and `resetsAt` is the second. Spend is the sum, over every priced feature, of the feature's cost in the period for the rows whose `subject` dimension is the caller's subject, as OpenMeter prices it (Goal 4, Q9, Q27); `shared/spend` is the only place either the checker or the "my limit" route computes spend.

**P11 checker.** Attached with one `EnvoyExtensionPolicy` in the pack's namespace that selects every model route by the C1 label; it reads request headers only and never the body, and the policy sets `messageTimeout` explicitly from a chart value. Identity: `x-auth-subject` and `x-auth-groups` on the internal endpoint; on the external endpoint `x-llm-client-id`, mapped to the owner's subject and current groups through P13, cached for minutes, with a lookup timeout shorter than `messageTimeout`; an unknown key (404) is limited as its own subject with no groups (Q10, Q51). No request waits on OpenMeter (Q48): a background loop, on its own context, asks each priced feature's cost for the period grouped by `subject` once per interval and keeps every subject's total in memory; a request is answered from that memory, and a subject absent from it has spent nothing. The gauge `llm.limit.spend_age` is the seconds since the last successful refresh. Before the first successful refresh every request passes and is counted as fail-open. When a refresh fails the last totals are kept and used at any age within the current calendar month (UTC), and are dropped at the month boundary, after which requests pass until a refresh for the new month succeeds (Q56). Spend only grows within a month, so an old figure only undercounts: a person already over stays refused, and one who crosses during an outage gets through (D10). Limits are read live from the ConfigMap, so a raised limit applies at once, outage or not. Over the limit: an immediate 429 as in the row. It commits nothing, so the "nothing before authorization" note holds; a person over their limit gets 429 even on a model they may not use (Q31). A failure to learn identity or limit (owner lookup, limits ConfigMap) lets the request through, counts `llm.limit.fail_open` with a `reason`, and logs one line (D10, Q10). The policy sets `failOpen: true`, so model calls go through when no checker pod answers; the checker runs with two replicas and a PodDisruptionBudget (Q46).

**P18 usage console.** The server's usage queries group by `surface`, `agent` and `instance` as well as today's five dimensions; `/spend` accepts them as its grouping dimension, and `/spend`, `/receipts`, `/receipts/count` and `/stream/traffic` accept `surface`, `agent` and `instance` filters with the same any-of semantics as `team` and `model`; a receipt carries the three values. Requests without the new parameters answer as today. Access is unchanged (`llm-usage-admins`). Usage from before the meter change has empty tags.

**P12 chart warnings (Q64).** A model whose usage OpenMeter cannot price costs $0 and so never reaches a limit. With `limits.enabled`, the chart's install notes warn when `openmeter.modelResources` is empty and always name the two cases to check: a model resource with no priced feature, and a PassthroughModel with `catchAll: true`, which routes model ids no price list was written for. The chart sees its values and not the cluster's model objects, so it cannot name the affected models; that gap is a Design Risks row.

### Data models and types

Tapas (Go):

```go
// internal/config
type AICfg struct {
	// ... existing fields ...
	Identity string      `json:"identity"` // "shared" (default) or "person"
	Person   AIPersonCfg `json:"person"`
}
type AIPersonCfg struct {
	Service       string   `json:"service"`       // a name from agentTokens.services
	KeyManagerURL string   `json:"keyManagerURL"` // base URL of the pack's key manager API
	HiddenModels  []string `json:"hiddenModels"`  // ids never offered in chat or to agents, never a default
}

// internal/model
type TemplateSpec struct {
	// ... existing fields ...
	Agent string `json:"agent,omitempty"` // the agent this template runs, e.g. "pi"
}

// internal/gateway/authn
// AgentAccess gains: AllAI bool `json:"allAI"` (the switch covers every model call made as the person)
type AgentCaps struct {
	Deploy, Model, Trusted, Frames bool
	Agent string // the template's agent
	Chat  bool   // the template's kind is chat
}
type ModelTags struct{ Surface, Agent, Instance string }

// internal/gateway/agenttoken
const AgentSession, AgentToken, AgentJob = "session", "token", "job"

// internal/ai/provider
type Request struct {
	// ... existing fields ...
	Bearer  string            // replaces the configured key for this call when set
	Headers map[string]string // added to this call
}
type Credential struct {
	Bearer  string
	Headers map[string]string // the tag headers
	Model   string            // the person's default model; used when the call names none or one not in Models
	Models  []string          // the person's list; nil when none is stored
}
type SpendLimitError struct{}

// internal/store: table person_models (person TEXT PRIMARY KEY, models TEXT NOT NULL (JSON array), fetched_at TIMESTAMP NOT NULL)
type PersonModelList struct {
	Person    string
	Models    []string
	FetchedAt time.Time
}

// internal/ai/packapi
type Limit struct {
	Spent, Limit string // decimal USD; Limit "" when there is none
	Source       string // person, group, default, none
	ResetsAt     time.Time
	Over         bool
}
```

Invariants: `person_models` has at most one row per person and is deleted with the person; its writes are not audited and are added to the store's list of unaudited writes. `Credential.Bearer` is never logged, stored or put in an error. `ModelTags` values are built only in `authn`.

Pack (Go, module `shared`):

```go
// shared/limits
type Amount struct{ r *big.Rat } // decimal USD, marshals as a string
type Kind string                 // "person", "group", "default"
type Entry struct {
	Kind  Kind    `json:"kind"`
	Key   string  `json:"key"`            // subject, group, or "" for default
	Name  string  `json:"name,omitempty"` // username, display only
	Limit *Amount `json:"limit"`          // null: no limit
}
type Set struct {
	Default *Entry           `json:"default,omitempty"`
	Groups  map[string]Entry `json:"groups,omitempty"`
	People  map[string]Entry `json:"people,omitempty"`
}
type Effective struct {
	Limit  *Amount // nil: no limit
	Source string  // person, group, default, none
	Key    string
}

// limit-checker/internal/check
type Caller struct {
	Subject  string
	Groups   []string
	ClientID string // set for an API-key call
}
type Decision struct {
	Refuse   bool
	FailOpen string // "" or the reason
	Spent    limits.Amount
	Limit    *limits.Amount
}

// shared/oidc
type TrustedClient struct {
	ClientID string `json:"clientId"` // must equal the token's azp
	Audience string `json:"audience"` // must be named by the token's aud
}

// key-manager/internal/identity
type Seen struct {
	Subject    string    `json:"-"` // the map key in identities.json
	Username   string    `json:"username"`
	Groups     []string  `json:"groups"`
	RecordedAt time.Time `json:"recordedAt"` // the last time a token confirmed this record
}
type Owner struct {
	// ... existing fields: ClientID, Subject, Username, Groups ...
	CurrentGroups    []string   `json:"currentGroups,omitempty"`
	GroupsRecorded   bool       `json:"groupsRecorded"`
	GroupsRecordedAt *time.Time `json:"groupsRecordedAt,omitempty"`
}
```

Persistence of `Seen`: `identities.json` in the identities ConfigMap (contract P17), keyed by `Subject`. Persistence of `Set`: the JSON above under `limits.json` in the limits ConfigMap (contract P9). Limits are stored by kind (person, group, default), so a pooled kind can be added later without a migration of existing entries (Non-goals).

Usage event `data` (CloudEvents JSON) after the change: the fields of today plus `"surface"`, `"agent"`, `"instance"` (strings, empty when untagged) and `"subject"` (always the event's own subject: the person's `sub`, or the client id for a key with no known owner).

```go
// shared/oidc
type Config struct {
	// ... existing fields ...
	Trusted []TrustedClient // further accepted clients, each by azp and aud together
}
```

### Method signatures

Tapas:

```go
// internal/gateway/authn (agentaccess.go)
var ErrNoModelCaller = errors.New("the request may not call a model as a person")
func ModelRequest(ctx context.Context, service string) (agenttoken.Request, ModelTags, error)
// SignInModelRequest is the request of the person who just signed in, for the model-list refresh
// after their offline token is stored: kind session, scope read-write. It reads no request context.
func SignInModelRequest(person, service string) agenttoken.Request
// Authenticator gains: JobModels func(ctx context.Context, job string) (agent string, ok bool, err error)
//   ok when the job's template sets agentModel; nil admits no job. Filled by wiring.
func ViaModelJobToken(ctx context.Context) bool

// internal/ai (credentials.go)
type Credentials interface {
	// feature is the calling feature's name; it becomes the agent tag.
	For(ctx context.Context, feature string) (provider.Credential, error)
}
// Service gains: Credentials Credentials (nil in shared mode)
type NoBudget struct{}
func (NoBudget) Reserve(ctx context.Context, person string, tokens int) (func(actual int), error)

// internal/ai/agentproxy
// Proxy gains:
//   Credentials func(ctx context.Context) (provider.Credential, error); nil in shared mode
//   Models func(ctx context.Context, person string) ([]string, error); nil in shared mode
//   LimitSeen func(person string); called when a 429 with x-llm-limit is relayed; nil does nothing
//   Calls *telemetry.ModelCalls; nil records nothing

// internal/ai/packapi (client of the pack's key manager)
type Client struct {
	BaseURL string
	HTTP    *http.Client
}
func (c *Client) Models(ctx context.Context, bearer string) ([]string, error)
func (c *Client) MyLimit(ctx context.Context, bearer string) (Limit, error)
// Forward escapes every query value; path is one of the client's own constants.
func (c *Client) Forward(ctx context.Context, bearer, method, path string, query url.Values, body []byte) (status int, answer []byte, err error)

// internal/gateway/personmodels
type Lister interface {
	Models(ctx context.Context, bearer string) ([]string, error)
}
type Tokens interface {
	Token(ctx context.Context, r agenttoken.Request) (agenttoken.Issued, error)
	Status(ctx context.Context, person string) (agenttoken.Status, error) // to tell a block from an old sign-in
}
type Source struct {
	Rows    *store.PersonModels
	Pack    Lister
	Tokens  Tokens
	Service string
	MaxAge  time.Duration
	Hidden  []string // ai.person.hiddenModels
	Now     func() time.Time
}
// Refresh asks the key manager and stores the answer; callers run it in the background.
func (s *Source) Refresh(ctx context.Context, r agenttoken.Request) ([]string, error)
// For answers the stored list without hidden ids (found false when there is none) and never calls the key manager;
// a missing or old row starts one background Refresh for r.
func (s *Source) For(ctx context.Context, r agenttoken.Request) (models []string, found bool, err error)
func Default(platform string, list []string) (model string, ordered []string)

// internal/store (person_models.go)
func (s *Store) PersonModels() *PersonModels
func (p *PersonModels) Get(ctx context.Context, person string) (PersonModelList, error) // ErrNotFound
func (p *PersonModels) Put(ctx context.Context, list PersonModelList) error

// internal/gateway (modelcreds.go)
type modelCredentials struct {
	Tokens  personmodels.Tokens
	Service string
	Models  *personmodels.Source // for Credential.Model
	Default string               // the platform default model
}
func (m modelCredentials) For(ctx context.Context, feature string) (provider.Credential, error) // ai.Credentials
func (m modelCredentials) ForAgent(ctx context.Context) (provider.Credential, error)       // Proxy.Credentials

// internal/telemetry (modelcalls.go)
type ModelCallAttrs struct{ Surface, Agent, Model string }
func NewModelCalls() *ModelCalls
func (c *ModelCalls) Start(ctx context.Context, a ModelCallAttrs) (context.Context, func(outcome string))

// internal/controller/workspace
// Reconciler gains: PersonModels func(ctx context.Context, owner string) (models []string, found bool, err error); nil in shared mode
```

`store.PersonModels` is the table's accessor type, as `store.OfflineTokens` is; `store.PersonModelList` is one row.

Pack:

```go
// shared/limits
func ParseAmount(s string) (Amount, error)
func (s Set) Effective(subject string, groups []string, form oidc.GroupForm) Effective
func Period(now time.Time) (start, end time.Time)

// shared/spend
type Costs interface {
	Features(ctx context.Context) ([]Feature, error)
	BySubject(ctx context.Context, featureID string, from, to time.Time) (map[string]limits.Amount, error)
}
// All sums every priced feature's cost per subject.
func All(ctx context.Context, c Costs, from, to time.Time) (map[string]limits.Amount, error)
// Total is one subject's sum, for the "my limit" route.
func Total(ctx context.Context, c Costs, subject string, from, to time.Time) (limits.Amount, error)

// key-manager/internal/limits
// key-manager/internal/identity
// Recorder's production implementation is ConfigMapRecorder (client.Client, namespace, name);
// Record writes only when s differs from what is stored.
type Recorder interface {
	Record(ctx context.Context, s Seen) error
	Lookup(ctx context.Context, subject string) (Seen, bool, error)
	ByUsername(ctx context.Context, username string) (Seen, bool, error) // for keys with no creator subject
}

// key-manager/internal/limits
// Store's production implementation is ConfigMapStore (client.Client, namespace, name).
type Store interface {
	Load(ctx context.Context) (limits.Set, error)
	Put(ctx context.Context, e limits.Entry) error
	Delete(ctx context.Context, kind limits.Kind, key string) error
}
type Handler struct{ /* Store, spend.Costs, admin groups, group form, Now */ }
func NewHandler(store Store, costs spend.Costs, names identity.Recorder, adminGroups []string, form oidc.GroupForm, now func() time.Time) *Handler
func (h *Handler) RegisterRoutes(mux *http.ServeMux)

// limit-checker/internal/check
type Limits interface{ Current(ctx context.Context) (limits.Set, error) }
type Owners interface {
	// groups are the owner's recorded current groups; nil when none are recorded.
	Owner(ctx context.Context, clientID string) (subject string, groups []string, found bool, err error)
}
// Spend is the in-memory spend of every subject in the current period.
// loaded is false before the first successful refresh of the period that now is in.
type Spend interface {
	Spent(subject string) (amount limits.Amount, age time.Duration, loaded bool)
}
type Checker struct {
	Limits Limits
	Spend  Spend
	Owners Owners
	Form   oidc.GroupForm
	Now    func() time.Time
}
// Decide never calls OpenMeter.
func (c *Checker) Decide(ctx context.Context, who Caller) Decision

// limit-checker/internal/spendcache
type Cache struct {
	Costs spend.Costs
	Every time.Duration
	Now   func() time.Time
}
func (c *Cache) Run(ctx context.Context)                 // refreshes with spend.All every Every until ctx ends
func (c *Cache) Spent(subject string) (limits.Amount, time.Duration, bool) // check.Spend

// limit-checker/internal/extproc
func NewServer(c *check.Checker, metrics *Metrics) *Server // implements Envoy's ExternalProcessorServer
```

`Costs.BySubject` asks the feature's cost query grouped by the `subject` dimension; a subject with no row has spent nothing. For an API key with no known owner the subject is the client id, which is also what the collector bills (Q10).

### Program layout

```text
tapas (nebari-dev/tapas)
~ internal/config/config.go                      AICfg.Identity, AIPersonCfg, validation (config section pattern)
~ internal/model/template.go                     TemplateSpec.Agent and its validation
~ deploy/helm/javo/files/templates/{pi,chat,claude-code}.yaml   agent: ...
~ deploy/helm/javo/values.yaml                   ai.identity, ai.person.* comments (values.yaml is the reference)
~ internal/gateway/agenttoken/agenttoken.go      kinds session, token, job
~ internal/gateway/authn/authn.go                AgentCaps.Agent, AgentCaps.Chat, Authenticator.JobModels, ViaModelJobToken
~ internal/gateway/authn/agentaccess.go          ModelRequest, SignInModelRequest, ModelTags, ErrNoModelCaller; AgentAccess.AllAI; operation texts
~ internal/gateway/apps/apiaccess.go             AgentTokens fills Agent and Chat
~ internal/ai/provider/provider.go               Request.Bearer, Request.Headers, Credential, SpendLimitError
~ internal/ai/provider/openai/openai.go          per-call bearer and headers; 429 with x-llm-limit
+ internal/ai/credentials.go                     Credentials, NoBudget
~ internal/ai/service.go                         fills the request from Credentials; SpendLimitError to a reasons message
~ internal/ai/agentproxy/agentproxy.go           person-mode branch: credential, tags, model list, 403, 429 relay
~ internal/ai/aisettings/aisettings.go           person mode: no key; only model may change
+ internal/ai/packapi/packapi.go                 key manager client (follows internal/memory's HTTP client pattern)
+ internal/gateway/personmodels/personmodels.go  Source (struct with deps as fields, Now; beside agenttoken and nebi, since internal/ai imports no gateway package)
+ internal/store/migrations/000NN_person_models.sql
+ internal/store/queries/person_models.sql
+ internal/store/person_models.go                one Go file per table
+ internal/gateway/modelcreds.go                 broker-backed Credentials (follows mcp.go requestCaller)
~ internal/gateway/server.go                     hands the proxy its seams; refresh after sign-in
~ internal/gateway/apps/agent.go                 GET /api/ai/agent from the person's list; AgentConfig.Models per person
+ internal/gateway/apps/limit.go                 GET /api/ai/limit (huma operation on the apps API)
+ internal/gateway/admin/limits.go               admin pass-through routes (authn.RegisterAdmin)
~ internal/gateway/admin/ai.go                   view gains identity
~ internal/gateway/chat/chat.go                  Models seam takes the caller's list
~ internal/controller/workspace/agent.go         agentModelOf reads the owner's list in person mode
~ internal/controller/workspace/reconciler.go    PersonModels field
+ internal/telemetry/modelcalls.go               follows calls.go
~ internal/reasons/messages.go                   MsgAIAccessOff, MsgAIAccessBlocked, MsgAISpendLimit, MsgModelNotAllowed; agent-access texts for person mode
~ ui/src/features/settings/AgentAccess.tsx, ui/src/features/settings/admin/AdminAgents.tsx   wording when allAI
~ internal/cli/wiring/wiring.go                  builds every new component; nil in shared mode
~ internal/cli/servercmd/gateway.go, controller.go
+ ui/src/features/chat/LimitNotice.tsx (+ test)  over-limit state
~ ui/src/features/chat/ChatSession.tsx, queries.ts
+ ui/src/features/settings/admin/AdminLimits.tsx (+ test)
~ ui/src/features/settings/admin/AdminAI.tsx, queries.ts
~ ui/openapi.json, ui/src/api/*.gen.ts           generated
~ docs/architecture/contracts.md, patterns.md; site/src/content/docs/admin/ai.md

llm-serving-pack (nebari-dev/llm-serving-pack)
+ shared/limits/limits.go                        (shared module pattern)
+ shared/spend/spend.go
~ shared/openmeterapi/client.go                  only if the cost query needs a new helper
~ key-manager/internal/models/watcher.go         ModelInfo.Models
+ key-manager/internal/limits/{handler.go,store.go}   Handler on narrow interfaces, like internal/api; ConfigMapStore
~ shared/oidc/validator.go                       Config.Trusted
~ key-manager/internal/api/middleware.go         trusted-client route rule; hands each token to identity.Recorder
~ key-manager/internal/identity/lookup.go        Owner.CurrentGroups, GroupsRecorded
+ key-manager/internal/identity/record.go        Recorder, ConfigMapRecorder
~ usage-console/server/internal/openmeter/{usage.go,filter.go,spend.go,receipts.go,stream.go}, internal/model/types.go   three more dimensions (Q54)
~ usage-console/console/src/pages/{spend.tsx,spend-data.ts,traffic.tsx}, state/traffic-feed.ts, data/mock.ts
~ key-manager/cmd/main.go                        LLM_LIMITS_* env, routes, OTel
+ limit-checker/go.mod, Dockerfile               own module at the repo root, like key-manager/
+ limit-checker/cmd/main.go                      entry point: gRPC server, env config, OTel
+ limit-checker/internal/check/check.go
+ limit-checker/internal/spendcache/cache.go     background refresh (Q48)
+ limit-checker/internal/extproc/server.go
+ limit-checker/internal/sources/{limits.go,owners.go}
~ operator/internal/controller/reconcilers/auth.go            claimToHeaders gains azp to X-Auth-Client and aud to X-Auth-Audience
~ operator/internal/controller/reconcilers/listener_headers.go  CallerIdentityHeaders gains x-auth-client and x-auth-audience (a test asserts both are stripped)
~ charts/nebari-llm-serving/templates/NOTES.txt   unpriced-model and catchAll warnings with limits on (Q64)
~ examples/usage-access-log.yaml                 five fields (`auth_client`, `auth_audience`, `usage_surface`, `usage_agent`, `usage_instance`)
~ charts/nebari-llm-serving/files/usage-collector.yaml (+ its Benthos test)
~ charts/nebari-llm-serving/charts/nebari-openmeter/templates/config.yaml   meter groupBy
+ charts/nebari-llm-serving/templates/limit-checker-{deployment,service,pdb,serviceaccount,role,rolebinding}.yaml
+ charts/nebari-llm-serving/templates/limit-checker-extensionpolicy.yaml
~ charts/nebari-llm-serving/templates/key-manager-{deployment,networkpolicy,role}.yaml
~ charts/nebari-llm-serving/values.yaml          limits.*, auth.trustedClients
+ frontend/src/components/LimitCard/, frontend/src/components/LimitsAdmin/, frontend/src/hooks/{useMyLimit,useLimits}.ts
~ frontend/src/App.tsx, frontend/src/lib/types.ts
~ docs/src/content/docs/{extending-the-gateway.md,usage.mdx,configuration.mdx}; docs/architecture/contracts.md
~ tests/journeys/ (limits and tags)

powershift (openteams-ai/powershift.openteams.app), each change with the user's approval, in this order (Q50, B2b, B2c, B4)
1 ~ apps/pack-apps/nebari-llm-serving.yaml       chart and image pin: the pack upgrade, limits still off
2 ~ apps/manifests/networking/envoyproxy.yaml    five access-log fields
  ~ apps/pack-manifests/keycloak-setup/setup.sh  model audience scope and client on javo-javo
  ~ apps/pack-values/nebari-llm-serving.yaml     auth.trustedClients: [{clientId: javo-javo, audience: <the model audience>}]
3 ~ apps/pack-values/javo.yaml                   ai.identity: person, ai.baseURL: llm-internal, ai.person.*, agentTokens.services entry
                                                 (first check that every Tapas user is in a model group, B2a)
4   key manager                                  count the keys with no creator subject (Q59); then, through the limits API,
                                                 explicit person entries for service subjects (mem0's client), before step 5
5 ~ apps/pack-values/nebari-llm-serving.yaml     limits.enabled: true, at a calendar month boundary (UTC), never before step 3
~ docs/architecture/contracts.md, docs/RUNBOOK.md   with each step
```

### Call stacks

```text
Production (Tapas, person mode): agent or chat pod calls a model
  POST /api/ai/openai/v1/chat/completions  (app or job token, through the pod's helper)
    → authn.RequireUser (token liveness, AgentCaps; for a job token, Authenticator.JobModels)
    → agentproxy.Proxy.chat
      → Proxy.Credentials(ctx)                       internal/gateway/modelcreds.go
        → authn.ModelRequest(ctx, service)           request and tags from the verified token
        → agenttoken.Broker.Token                    cache, else Keycloak refresh and exchange
          (ErrSignInAgain → Broker.Status: blocked → MsgAIAccessBlocked, else MsgAIAccessOff; no call leaves Tapas)
      → Proxy.Models(ctx, person)                    personmodels.Source.For → store.PersonModels.Get; never the key manager
        (model not listed → 403; no stored list: only the platform default is listed)
      → memory recall (unchanged)
      → telemetry.ModelCalls.Start
      → POST <ai.baseURL>/chat/completions           Bearer person token, x-llm-usage-* headers
        → pack gateway: JWT check → limit checker → group authorization → model
      → relay status, body and x-llm-limit; on 429 with the header: Proxy.LimitSeen(person)

Production (Tapas, person mode): platform feature
  POST /api/ai/explain (and suggest, draft, title, ask)   session or personal token
    → apps AI handler → ai.Service.run
      → Service.Credentials.For(ctx, feature)        same source as above; tags surface platform, agent the feature name;
                                                     Credential.Model from personmodels.Default
      → provider (openai).Generate                   Request.Bearer, Request.Headers
        → 429 with x-llm-limit → *provider.SpendLimitError → reasons.MsgAISpendLimit

Production (Tapas): model list
  sign-in second callback → authn.mounter.KeepOfflineToken → Broker.Keep
    → go personmodels.Source.Refresh(authn.SignInModelRequest(person, service))
                                                     Broker.Token → packapi.Client.Models → store.PersonModels.Put
  GET /api/ai/agent → apps.API → personmodels.Source.For   (stored list; a missing or old row starts a background Refresh)
  workspace reconciler → agentModelOf → Reconciler.PersonModels → store.PersonModels.Get

Production (Tapas): limit status and admin
  GET /api/ai/limit → apps.API → Broker.Token (authn.ModelRequest) → packapi.Client.MyLimit
  GET, PUT, DELETE /api/admin/ai/limits/... → authn.RegisterAdmin guard → Broker.Token → packapi.Client.Forward
    → pack key manager /api/limits/...               the pack decides; its 403 is relayed

Production (Tapas): Settings > AI
  PUT /api/admin/ai → admin.API → aisettings.Live.Save
    (person mode: a change to provider, base URL or key is a FieldError; the model is saved)

Shared mode (Tapas): every stack above is today's; Credentials, Models and LimitSeen are nil.

Production (pack): limit check
  Envoy ext_proc stream (request headers)
    → extproc.Server.Process
      → check.Checker.Decide
        → Owners.Owner (API key only)                key manager /internal/v1/key-owners/{clientID}, cached; owner's current groups
                                                     when recorded within 7 days; subject from the recorded username for a key without one
        → Limits.Current                             the limits ConfigMap, watched and cached
        → limits.Set.Effective
        → Spend.Spent                                memory only; never OpenMeter
      → continue, or immediate 429 with x-llm-limit: exceeded

Production (pack): spend refresh (background, own context)
  spendcache.Cache.Run → every interval: spend.All
    → OpenMeter GET features, then one cost query per priced feature grouped by subject
    → swap the in-memory totals; set gauge llm.limit.spend_age
    (a failed refresh keeps the totals; a new calendar month drops them)

Production (pack): usage console breakdown
  GET /api/v1/<tenant>/spend?... → Server.authenticated → Server.spend → Server.usage
    → OpenMeter meter and cost queries grouped by the eight dimensions → filter and group by surface, agent or instance

Production (pack): limits API
  every /api/ request → api.AuthMiddleware (validator; trusted-client route rule) → identity.Recorder.Record
    → identities ConfigMap, written only when the person's groups or name changed
  GET /api/limits/me → api.AuthMiddleware → limits.Handler.me
    → Store.Load → limits.Set.Effective → spend.Total (OpenMeter)
  PUT, DELETE /api/limits/... (group or subject in body or query) → api.AuthMiddleware → limits.Handler (admin group check) → Store.Put or Delete
    → ConfigMapStore: get, change one entry, update with resourceVersion (retry on conflict)

Production (pack): usage event with tags
  Envoy access log (OTLP) → usage collector: normalize (tags kept only for a trusted auth_client)
    → identify → events → OpenMeter ingest → meters llm_tokens, llm_requests

Entry point limit-checker/cmd/main.go
  main → env config → OTel setup (no endpoint: no export) → sources → check.Checker → extproc.NewServer → gRPC serve
```

### Component trees and DI

```text
tapas servercmd (gateway process)
  wiring.AgentTokenBroker(...)                      *agenttoken.Broker (exists; nil when agentTokens is off)
  wiring.PersonModels(cfg, db, broker)              *personmodels.Source; nil in shared mode
    Rows   = db.PersonModels()
    Pack   = &packapi.Client{BaseURL: ai.person.keyManagerURL}   (as personmodels.Lister)
    Tokens = broker                                              (as personmodels.Tokens)
  wiring.AI(...)                                    *ai.Service
    Credentials = modelCredentials{broker, service, PersonModels}   nil in shared mode
    Budget      = ai.NoBudget{} in person mode, *ai.DBBudget in shared mode
  wiring.AgentModel(...)                            *agentproxy.Proxy
    Upstream    = aisettings.Live.Upstream          (no key in person mode)
    Credentials, Models, LimitSeen, Calls           set in person mode, nil otherwise
  gateway.Config{AgentModel, AgentTokens, PersonModels, PackAPI}
    apps.API   ← PersonModels (agent status), PackAPI + broker (limit)
    admin.API  ← PackAPI + broker (limits pass-through)
    chat.API.Models ← PersonModels
    authn.Authenticator.Agents = apps.AgentTokens(...)           fills Agent and Chat
    authn.Authenticator.JobModels = wiring (job's template: agentModel, agent)   nil in shared mode

tapas servercmd (controller process)
  workspace.Reconciler{PersonModels: reads db.PersonModels()}    nil in shared mode

pack limit-checker main
  check.Checker{
    Limits: sources.Limits  (watches the limits ConfigMap)       as check.Limits
    Spend:  spendcache.Cache{Costs: shared/spend client over shared/openmeterapi}   as check.Spend; main starts go Cache.Run(ctx)
    Owners: sources.Owners  (HTTP to the key manager)            as check.Owners
  } → extproc.Server

pack key-manager main
  identity.Recorder = ConfigMapRecorder (the identities ConfigMap)   given to api.AuthMiddleware, identity.Handler and limits.Handler
  limits.NewHandler(store = ConfigMapStore, costs spend.Costs, names = Recorder, adminGroups, form, now)
  oidc.Config{ClientID: SPA client, Trusted: LLM_TRUSTED_CLIENTS}
  mux: api.Handler.RegisterRoutes + limits.Handler.RegisterRoutes, both behind api.AuthMiddleware
```

Tapas UI:

```text
ChatSession
  ├─ useModelLimit()            query GET /api/ai/limit; refetched when a reply fails
  └─ LimitNotice {spent, limit, resetsAt}     shown when enabled and over; replaces the bare error

Settings > Admin
  ├─ AdminAI                    in person mode shows identity and only the model field
  └─ AdminLimits                useAdminLimits() GET /api/admin/ai/limits
       ├─ default, group and person rows {key, limit}
       └─ save and remove → PUT, DELETE; a 403 from the pack renders the screen read-only with the pack's reason
```

Pack key-manager frontend:

```text
App
  ├─ KeysCard (exists)
  ├─ LimitCard                  useMyLimit() GET /api/limits/me
  └─ LimitsAdmin                shown when /api/me groups include an admin group; useLimits() GET, PUT, DELETE /api/limits

Pack usage console:

SpendPage                       grouping gains surface, agent, instance; filters for the three
Traffic (traffic-feed)          the same three filters; a receipt shows its surface, agent and instance
```

### Test approach and seams
| Boundary | Seam | Real/fake | Level | Proves |
|---|---|---|---|---|
| Tapas to Keycloak | `personmodels.Tokens` (the broker); `authprovider.OfflineMinter` under it | fake `Tokens` in unit tests; real broker with the fake OpenID provider over `httptest` in gateway tests | unit, integration | each surface gets the person's token; a self-revoked person and one whose sign-in aged out both get `MsgAIAccessOff` (401 from the proxy), a blocked person `MsgAIAccessBlocked` (403), on the proxy and in `ai.Service`, and no upstream call is made; after a new sign-in both work (journey 3d) |
| `authn.ModelRequest` | request context built by `RequireUser` | real `authn` with `apitest` fixture, real SQLite | integration (table-driven per caller kind) | kind, scope and tags per caller; a job is admitted only when its template sets `agentModel`; a pod-sent tag header changes nothing; journeys 3 and 4 |
| Proxy to the pack endpoint | `Proxy.Credentials`, `Proxy.Models`, `Upstream.Client` | `httptest` upstream; fake credential func | unit | exact person-mode header set; 403 for an unlisted model; 429 and `x-llm-limit` relayed; shared mode byte-identical (existing tests unmodified, journey 10) |
| Platform features to the provider | `ai.Credentials` | fake `Credentials`; `httptest` OpenAI server | unit | bearer and tags per call, agent tag is the feature name; a person whose list lacks `ai.model` is served by their default model, also when title or suggest names the admin's agent model (journey 3c, Q60); `SpendLimitError` only with the header; no start self-test in person mode |
| Tapas to the key manager | `personmodels.Lister`, `packapi.Client` | `httptest` key manager | unit | `Models` parsing including passthrough `Models`; `MyLimit`; `Forward` relays status and body |
| Person model list | `store.PersonModels`, `personmodels.Lister` | real SQLite from `storetest`, and Postgres where the suite runs both; fake `Lister` | integration | put and get; `For` never calls the key manager; a failed refresh keeps the stored list and is counted; no row gives the platform default and mode `platform`; default model rule; hidden ids are never listed and never the default (Q61); controller env from the row (Q52) |
| Tapas admin limits routes | huma operations in `apitest` | real gateway, `httptest` key manager | integration | admin-only, session-only (parity test), pack 403 relayed; a group path with slashes and a subject with reserved characters reach the pack as one escaped value (journey 8, Q65) |
| Tapas UI | generated API client | mocked client (vitest) | unit | `LimitNotice` over-limit state (journey 7); `AdminLimits` read-only on 403 |
| Tapas telemetry | `telemetry.ModelCalls` | in-memory OTel exporter; no endpoint; unreachable endpoint | unit | span and counters present; nothing blocks without a collector (journey 11) |
| Effective limit | `limits.Set.Effective` (pure) | real | unit (table-driven) | override, highest group, default, none, "no limit" entries (journey 5) |
| Checker and key manager to the limits ConfigMap | `check.Limits`, `limits.Store` | fake in unit tests; `ConfigMapStore` against controller-runtime's fake client, and the real object in kind | unit, integration | round trip of the JSON; conflict retried; missing object is an empty set; cached read; a store failure fails open and is counted |
| Checker to OpenMeter | `check.Spend`, `spend.Costs` | fake `Spend` for `Decide`; fake `Costs` for `spendcache.Cache`; `httptest` OpenMeter for the client | unit | `Decide` makes no OpenMeter call; one grouped query per feature per interval; sum across features; before the first refresh requests pass with counter and log; with OpenMeter down the last totals are used at any age within the month, so a person under their limit passes and one already over stays refused; totals are dropped at the month boundary; the age gauge moves (journey 9) |
| Checker to the key manager | `check.Owners` | fake; `httptest` key manager | unit | key owner mapped; current groups used when recorded within 7 days, mint-time groups never; none recorded or an older record falls to person entry then default; a key with no creator subject is limited as the person its recorded username names (Q58, Q59); 404 limits the key itself; failure fails open (Q10, Q51) |
| Envoy to the checker | `extproc.Server` over gRPC | in-process gRPC client in unit tests; real Envoy in kind-dev | unit, journey suite | headers-only processing; the 429 shape; token and API-key identity (journey 6); with the checker scaled to zero, model calls succeed (`failOpen: true`) |
| Limits API and bearer check | `limits.Handler` with `limits.Store`, `spend.Costs`, `identity.Recorder`; `api.AuthMiddleware` with a fake validator | fakes | unit | routes, admin group check, bodies, optional `name`, 404 when off; a trusted client's token (both `azp` and `aud`) reaches the model list and limits routes and gets 403 on `/api/keys` and `/api/me`; `azp` alone is refused; groups, username and `recordedAt` recorded per token, at most one write a day when nothing changed, and a failed write not failing the request; group and subject taken from body or query, 400 without them (journey 5, Q65) |
| Collector tags | the Benthos pipeline | real pipeline under `usage-collector_benthos_test.yaml` | unit | tags kept only when `auth_client` and `auth_audience` both match on the token path; malformed dropped; `subject` in every event's `data`, taken from the recorded username's person for a key without a creator subject (Q59); old log format still maps |
| Operator headers | `buildJWTSecurityPolicy`, `CallerIdentityHeaders` | real, existing reconciler tests | unit | `azp` and `aud` copied to `X-Auth-Client` and `X-Auth-Audience`; a test asserts both are in `CallerIdentityHeaders` and stripped from callers (Q62) |
| Usage console breakdown | `Server` over its OpenMeter client | `httptest` OpenMeter; mock mode in the UI (vitest) | unit | grouping and filters by surface, agent and instance; requests without them answer as before (journey 3b) |
| Chart guard and notes | `helm template` | real chart | unit | `limits.enabled` without `usage.enabled` and OpenMeter fails the render (Q53); with limits on the notes carry the unpriced-model and `catchAll` warnings (Q64) |
| End to end | the pack journey suite; powershift | real | journey, narrated | journeys 1, 2, 3, 6, 8, 9 |

### Rollout
<!-- lint-slices: rollout-predates-rule (rationale: plan written on 2026-12-10, before the Flag rule; every slice is still dark on a default install behind the flags below, the deviations are in the plan's Deviations table, and the powershift rollout slice deploys with person mode off first) -->

| Flag | Config path | Default | Off means | Turned off mid-flight | Removal |
|---|---|---|---|---|---|
| Person model mode | tapas `ai.identity` (`shared` or `person`), with `ai.person.*` | `shared` | Every model call uses the admin's key as today; no person-mode component is built (`wiring.PersonModels` is nil), the start self-test runs | Calls go back to the admin key at the next start; stored per-person lists stay in `person_models`, unused; a person-mode Settings > AI save keeps the shared row | Kept: shared mode stays a supported mode |
| Usage recording | pack `usage.enabled` | false | No collector, no events, no identity record (`LLM_IDENTITIES_CONFIGMAP` unset) | Recording stops; meters keep past events | Kept (existing value) |
| Spend limits | pack `limits.enabled` | false | No checker, no ext_proc on the model routes, no limits API env (`/api/limits/*` answers 404), no LimitCard | Requests stop being checked at the next rollout; the limits ConfigMap stays | Kept: limits are opt-in |
| Meter tag dimensions | pack `openmeter.meters.tagDimensions` | false | Meters keep today's groupBy keys, no meters hook Job, the console hides tag filters and groupings | One-way: stored meters keep the keys; the console hides them again | Kept: one-way by OpenMeter's design |
| Trusted clients for agent tags | pack `auth.trustedClients` | `[]` | `LLM_TRUSTED_CLIENTS` not rendered; every event is untagged | Tags stop at the next rollout; past events keep theirs | Kept |

## Design Risks

| Assumption | Why it is risky | Cheapest check | Spike result (checks file) |
|---|---|---|---|
| Keycloak puts `azp` (the Tapas client), `groups` and the model audience in an exchanged token (Q36) | Tag trust (Q2), group authorization and the broker's exact-audience rule all depend on it; without `azp` no Tapas call is ever tagged | On powershift, decode a token the broker mints for Frames today and read `azp`, `aud`, `groups` | C1 pass: `azp` `javo-javo`, `aud` the requested audience, `groups` `["/llm"]` (full path) |
| A Tapas broker token's `azp` is the Tapas client and its `aud` the model audience, so one `auth.trustedClients` entry matches both (Q42, Q47) | The key manager pins `azp` to its own SPA client only with `keyManager.keycloak.pinClientAudience: true` (default false; `charts/nebari-llm-serving/templates/key-manager-deployment.yaml:63-70`), and review decision F1 is fully closed only with the pin on; if an exchanged token carries another `azp`, or Envoy forwards `aud` in a form the collector does not read, the model list and limit routes get 401 or tags are dropped | Same decode as the first row; after the pack change, `curl` the key manager's `/api/models` and `/api/keys` on powershift with a broker-minted token (200, then 403) | C1 pass for the claims; the key-manager curl waits for Slice 31 |
| A feature's cost query can be grouped by the new `subject` dimension, and that is enough to total one person (Q27) | The dimension exists only for events ingested after the change, so spend earlier in the rollout month is not counted against anyone; and the cost query's `group_by_dimensions` is only known to work for today's five dimensions (`usage-console/server/internal/openmeter/usage.go:14`) | In kind-dev, after the meter change, send one call and run a cost query grouped by `subject`; decide at rollout whether to start limits at a month boundary | C3 pass: a feature cost query groups by a new dimension |
| Adding `groupBy` dimensions to the config-declared meters keeps past usage queryable (Q37) | The meters back every dollar figure the usage console shows; a rebuilt meter could lose or hide history | In kind-dev add one dimension to `llm_tokens`, restart OpenMeter, query a window from before the change | C3 pass for history; an upgrade that changes `groupBy` crash-loops OpenMeter, so Slice 6 adds a pre-upgrade meter update (user, 2026-12-10) |
| The checker's per-request cost is small and a dead checker does not hold requests (Q39, Q48) | It sits in front of every model call on both endpoints; a cold owner lookup is the one network call left on the request path and must finish inside `messageTimeout` | In kind-dev attach a stub processor, measure added latency, kill it, time the next model call | C4 pass: no measurable added latency; checker at 0 replicas or no Service gives 200 with no hang; a hung checker untested |
| The model list the key manager gives a person matches what the gateway will authorize (Q38) | Tapas would offer a model the gateway then refuses, or hide one it allows | As a user outside a model's group, compare `GET /api/models` with a call to that model on `llm-internal` | C2 pass: absent from the list and 403 agree; the list is per resource (Slice 8), and `/v1/models` on `llm-internal` is not group-filtered |
| One grouped cost query per priced feature per interval returns every subject of the month in time (Q48) | The answer grows with people times keys; a slow or paged answer stretches the interval and the overshoot | Count priced features and distinct subjects on powershift and time `spend.All` against the bundled OpenMeter | not a spike check |
| Recording groups on every token the key manager sees is cheap and current enough (Q51) | A person who uses only API keys and never opens the key manager or Tapas has no record, so their group limit never applies; and the record is one ConfigMap, which tops out around 5,000 people at about 200 bytes each (the 1 MiB object limit), the point to move it to a database (Q55) | Count key owners on powershift with no key-manager sign-in in the last month; watch the ConfigMap's size against the number of realm users | not a spike check |
| Journey 9 as written ("model calls succeed" with OpenMeter unreachable) holds for the person the check uses (Q56) | A person already over their limit at the last refresh stays refused through the outage, so the narrated check passes only with a person under their limit, or after a checker restart | State the person's standing in the journey's narration; the automated test covers both cases | not a spike check |
| Every model a person can call has a price in OpenMeter (Q64) | Usage on a model resource with no priced feature, or on an id reached through a `catchAll` passthrough with no price, costs $0 and never counts toward a limit; the chart can only warn in its notes because it does not see the cluster's models | On powershift, list model resources and declared ids against OpenMeter's features and prices before `limits.enabled`; the usage console already marks unpriced tokens | not a spike check |
| A username names one person, for keys minted before creator subjects were stored (Q59) | A Keycloak username can be renamed and reused; resolving an old key through the recorded username could bill and limit the wrong person | The rollout step counts such keys on powershift; if there are few, re-mint them instead of relying on the lookup | not a spike check |
| The `EnvoyExtensionPolicy` fields this design relies on (label selector on generated HTTPRoutes, header-only processing mode, immediate responses, `failOpen`, `messageTimeout`) behave as described at Envoy Gateway v1.9.1 | The pack's own page says the processor notes "follow from where Envoy Gateway and Envoy AI Gateway put their filters" and must be rechecked on upgrade | Read the policy's API types at the pinned Envoy Gateway tag before the checker slice; confirm with the kind-dev stub above | C5 pass from source (applied only with named `targetRefs` in C4; first applied by label in Slice 15): label selection needs `processingMode.request: {}` set explicitly and `namespaces.from` plus a ReferenceGrant across namespaces; `go-control-plane/envoy v1.39.0`, OpenTelemetry v1.43.0 |

## Builder Check Calls

Questions from the builder check (2026-12-10) settled without the user, marked as the author's calls for review.

| # | Question | Call | Basis |
|---|---|---|---|
| B2a | Will people without model groups lose chat in person mode? | Not on powershift: `/llm` is a Keycloak realm default group and every user is in it (powershift PRs #27, #28). The rollout slice checks the group membership of every Tapas user before switching | answered by the project |
| B2b | Order of switching on Tapas person mode and pack limits | Tapas person mode first, limits second, at a calendar month boundary (UTC); never limits while Tapas is still on the shared key, or the key owner's limit cuts Tapas off for everyone | author's call |
| B2c | Service subjects (mem0) under the default limit | Each known service subject (mem0's client) gets an explicit person override set in the rollout slice, so memory does not stop mid-month on the default | author's call |
| B4 | Pack upgrade on powershift and pack release timing | The powershift pack upgrade is the epic's first powershift slice, done after the spike. Pack changes go through normal llm-serving-pack PR review and image builds; Tapas slices are built and tested against kind-dev in parallel, and branch-tested on powershift only after the pack slices they depend on are released there. Powershift changes need the user's approval at each step | author's call |
| B5 | If the spike falsifies Q36 or Q37 | Hard gate after the spike: no later slice starts until it reports. A failed check comes back to the user for a design change; the plan assumes no fallback | author's call |
| B-a | Feature names `palette` and `admin` (architect, second pass) | Tagged by feature name like the other four, the same rule as Q43 | author's call |
| B-b | Job tokens in shared mode (architect, second pass) | Admitted only in person mode; shared mode stays as today (Goal 12) | author's call |

## Review Decisions

Adversarial review 2026-12-10 (`2026-12-10-per-person-model-cost-design.review.md`). Decisions by the user, 2026-12-10.

| Finding | Severity | Block | Decision | Reason |
|---|---|---|---|---|
| F1 Trusting `azp` alone lets any Tapas broker token mint permanent API keys and forge tags | critical | yes | fix | Trust needs `azp` and `aud` together; trusted-client tokens may only read models and limits, never `/api/keys`; tags kept only when both match |
| F2 Checker cache miss can exceed Envoy's ext_proc timeout; limits silently never enforced | major | yes | fix | No OpenMeter call on the request path: one grouped spend query per interval in the background, answers from memory, explicit `messageTimeout`, a spend-age metric |
| F3 Platform features call the admin's fixed model under the person's token | major | yes | fix | Platform features use the per-person default model; journey 3c |
| F4 Limits on while Tapas is on the shared key cuts everyone off; mem0 hits the default | major | no | fix | Builder check calls B2b and B2c carried into the design: Tapas person mode first, then limits; service subjects get explicit overrides |
| F5 API-key calls use the owner's groups frozen at mint time | major | no | fix | Key manager records a person's current groups (and username) each time it sees their token; key calls use those, else person entry or default, never frozen groups (also builder check #3) |
| F6 Overshoot bound wrong; concurrent requests unbounded | major | no | fix wording, accept risk | Real bound stated in Non-goals; per-person in-flight cap is a follow-up issue |
| F7 Pods start in `login` mode with no stored model list (all apps at cutover) | major | no | fix | With no stored list, keep `platform` mode and the platform default; the proxy still enforces the per-person list |
| F8 Key-manager outage fails model calls through the list refresh | minor | no | fix | Serve the stored list on refresh failure, count it, refresh in the background |
| F9 `limits.enabled` without usage metering enforces nothing | minor | no | fix | The chart fails on that combination |
| F10 Admin page cannot name a person keyed by `sub` | minor | no | fix | Username recorded with groups (F5 mechanism); Tapas's pass-through sends the name too |

Adversarial review round 2, 2026-12-10 (`2026-12-10-per-person-model-cost-design.review-2.md`). Decisions by the user, 2026-12-10.

| Finding | Severity | Block | Decision | Reason |
|---|---|---|---|---|
| R2-F1 Agent-access revoke and admin block cut off chat and platform AI; "sign in again" cannot fix a block | major | yes | fix (couple) | In person mode the agent-access switch means "no AI acting under your identity": no Frames, no models, no agents. Routes, Settings and admin wording say so; a blocked or revoked person sees an "AI access off" message (own reason code), never "sign in again". The broker keeps its rule of storing no offline token for a blocked person. A split was rejected: it would weaken that rule and leave agents spending on models while "not acting for you" |
| R2-F2 "Current groups" for API-key calls are frozen at the last visit | major | yes | fix | Each identity record carries `recordedAt`; records older than 7 days (as `api.tokens.groupsMaxAge`) are ignored for limits, falling to the person entry then the default; stale groups can only lower a limit |
| R2-F3 Legacy keys with no `creatorSubject` escape the person's limit | major | no | fix | Checker and collector resolve an empty subject through the recorded username; a rollout step counts such keys on powershift |
| R2-F4 Title and suggest name the admin's agent model | major | no | fix | In person mode `ai.Service` swaps a named model not in the person's list for the person's default; journey 3c covers title and suggest |
| R2-F5 Non-chat models (embeddings) offered in chat and to pi | minor | no | fix | A Tapas setting lists model ids hidden from chat and agents (powershift hides the embeddings id); the default is never a hidden id |
| R2-F6 Program layout omits `x-auth-audience` | minor | no | fix | Layout matches P2/P3; a reconciler test asserts both new headers are stripped from callers |
| R2-F7 Sign-in refresh needs a broker request outside `authn` | minor | no | fix | A fifth named constructor in `authn` for the sign-in refresh, listed in T3 |
| R2-F8 Unpriced models cost $0 and escape limits | minor | no | fix | The chart warns when limits are on and a model resource has no priced feature or a passthrough has `catchAll`; listed in Design Risks |
| R2-F9 Nested group paths do not fit the `{group}` path segment | minor | no | fix | Group and subject travel in the query or body, not the path; `packapi.Client.Forward` escapes values it did not build |

## Journeys

| # | Item | Proof | Check method | Evidence |
|---|------|-------|--------------|----------|
| 1 | Chat lists only the models a person's Keycloak groups allow | On powershift, user A (in a model's group) sees it in the chat model picker; user B (not in it) does not, and a direct chat request for it is refused | narrated: two browser sessions, screenshots of both pickers, plus the refused request's response | |
| 2 | A chat message is billed to the person, not a Tapas key | One chat message by user A produces an OpenMeter event with subject = A's `sub`, surface `chat`, agent `pi`, and no Tapas API key client id | narrated: send message, then OpenMeter events query transcript filtered by request id | |
| 3 | Pi coding-agent cost and pi chat cost show separately for one person | After user A uses pi chat and a pi coding-agent app, an OpenMeter query grouped by surface and agent for A's `sub` shows two rows (`chat/pi`, `app/pi`) with dollar amounts | narrated: OpenMeter query transcript; automated: Tapas proxy test asserting the tag headers per surface | |
| 3b | An admin sees the agent breakdown in the usage console | The usage console, grouped by surface and agent for user A, shows `chat/pi` and `app/pi` with dollar amounts matching journey 3's query | narrated: usage console screenshot beside the query transcript | |
| 3c | Platform features work for a person outside the platform model's group | User B, not in `ai.model`'s group but allowed another model, gets an explanation; the call uses B's default model and is tagged `platform/explain` | automated: `ai.Service` test with a person list lacking `ai.model`; narrated on powershift | |
| 3d | Turning off agent access turns off AI under that identity | In person mode, after the person's own revoke and after an admin block, chat and explain answer with an "AI access off" message: for a self-revoke (or an aged-out sign-in) "Your AI access is off. Sign in again to turn it back on.", for a block "turned off by an admin" and no model call leaves Tapas; after allow and sign-in, both work again | automated: proxy and `ai.Service` tests for revoked and blocked persons; narrated on powershift | |
| 4 | A job's calls carry the job tag and are limited like any other | A call through the proxy with a job token carries surface `job` and the job id; with A over limit it is refused with 429 | automated: proxy test with a job token (tags and 429 passthrough); narrated on powershift once #133 lands | |
| 5 | Admin sets default, group and personal limits; effective limit follows the rule | Through the limits API and the admin page: default $D, group G $g > $D, override for A; A in G gets the override, B in G gets $g, C in no group gets $D; for someone in two groups the higher wins | automated: limits API tests for each case; narrated: admin page screenshots | |
| 6 | Over-limit person is refused on every path; others keep working | With A over limit: Tapas chat, a coding-agent app, `curl` to `llm-internal` with A's token, and `curl` to `llm` with A's API key all get 429; user B's identical requests get 200 | narrated: curl transcripts for all four of A's paths and B's, plus Tapas screenshots; automated: checker tests for token and API-key identity | |
| 7 | Tapas explains the cut-off | Over limit, Tapas chat shows spent, limit and reset date taken from the limits API, not a bare error | narrated: screenshot; automated: UI test of the over-limit state | |
| 8 | Tapas limits screen respects pack admin rights | A Tapas admin in `llm-usage-admins` changes a limit from Tapas and the pack API shows it; a Tapas admin not in the group cannot change it (read-only or hidden, and the API refuses) | narrated: both sessions with screenshots and the API's refusal | |
| 9 | OpenMeter outage fails open | With OpenMeter unreachable from the checker, a person under their limit at the last refresh (or anyone after a checker restart) gets 200 while a person already over stays refused; with the checker itself unreachable every model call succeeds (`failOpen: true`); fail-open counters, the spend-age gauge and log lines show it | automated: checker test with OpenMeter down; narrated: powershift scale-down or NetworkPolicy block transcript with metric value | |
| 10 | Shared-key deployments unchanged | Tapas with the shared-key mode config passes its existing AI and agent proxy tests and a dev deployment chats as before | automated: existing test suites plus a test that the new mode is off by default | |
| 11 | Telemetry optional and present | With no `OTEL_EXPORTER_OTLP_ENDPOINT`, or an unreachable one, journeys 2 and 6 still pass; with one configured, spans for limit checks and model calls appear | automated: tests with no and unreachable endpoint; narrated: trace screenshot from powershift LGTM | |

## Architect Questions

Raised by the architect (questions pass, 2026-12-10). "Pick" is the architect's recommendation; the Answer column is the user's.

| # | Item | Answer |
|---|---|---|
| Q1 | Scale `full`: three repos, two or more new components, new or changed contracts on both sides | Accepted: architect's pick (user, 2026-12-10) |
| Q2 | How the pack knows tag headers came from Tapas (a direct caller could set them). (a) copy the token's `azp` to a header, keep tags only from listed trusted clients; (b) Tapas signs tags, collector verifies; (c) accept self-reported tags. Pick (a) | (a) trust tags only from tokens whose `azp` is a listed client; depends on Q36 (user, 2026-12-10) |
| Q3 | Tag headers: three pack-named headers `x-llm-usage-surface`, `x-llm-usage-agent`, `x-llm-usage-instance`, length and charset limited, dropped (not rejected) when malformed. Pick: as proposed | Accepted: architect's pick (user, 2026-12-10) |
| Q4 | Which tags are meter dimensions: surface and agent; instance as a dimension for app/job id; run id event data only, to bound cardinality. Pick (c) | Accepted: architect's pick (user, 2026-12-10) |
| Q5 | The `agent` tag for chat (chat runs from template `chat`, journey 3 expects `chat/pi`). (a) new template field e.g. `spec.agent: pi`; (b) hard-map `chat` to `pi`; (c) use template name, journey says `chat/chat`. Pick (a) | Accepted: architect's pick (user, 2026-12-10) |
| Q6 | Run id: job tokens are per job, run id only reaches the pod as `JAVO_RUN_ID`. (a) job id only now, run id left to #133; (b) accept pod-sent run id, gateway checks it against the job's runs; (c) per-run tokens. Pick (a) or (b); (a) changes Goal 3 and journey 4 | (a) job id only now; run id tagging moves to #133 (user, 2026-12-10) |
| Q7 | Where limits are stored. (a) OpenMeter entitlements per person; (b) overrides in OpenMeter, default and group elsewhere; (c) all three kinds in a key-manager-owned store (ConfigMap or CR), OpenMeter holds spend only. Pick (c) | (c) all three kinds of limit in a key-manager-owned store; OpenMeter holds spend only (user, 2026-12-10) |
| Q8 | Effective limit computed by the checker per request from `x-auth-groups` (API keys: owner lookup) plus stored limits; one shared Go function in the pack's `shared/` used by checker and "my limit" route. Pick (a) | Accepted: architect's pick (user, 2026-12-10) |
| Q9 | Checker reads spend from OpenMeter directly (per-feature cost queries summed, cached seconds), not via the key manager, to keep the key manager out of the hot path. Pick (a) | Accepted: architect's pick (user, 2026-12-10) |
| Q10 | API-key callers: owner lookup cached for minutes; lookup failure fails open with a counter; 404 limits the key itself as its own subject, as the collector bills it | Accepted: architect's pick (user, 2026-12-10) |
| Q11 | Checker packaging: new Go module and image `limit-checker/`; `EnvoyExtensionPolicy` templated by the chart with the C1 selector; gated by `limits.enabled` (default false), which also admits its namespace to OpenMeter. Pick (a) | Accepted: architect's pick (user, 2026-12-10) |
| Q12 | 429 shape: OpenAI error body `type: "spend_limit_exceeded"` plus header `x-llm-limit: exceeded`, no `Retry-After`; Tapas keys off the header (today any 429 becomes a provider rate limit) | Accepted: architect's pick (user, 2026-12-10) |
| Q13 | Limits API: `GET /api/limits/me`; admin (`llm-usage-admins`) `GET /api/limits`, `PUT/DELETE /api/limits/default`, `/groups/{group}`, `/people/{subject}`; people keyed by `sub`, USD decimal strings, `null` = no limit | Accepted: architect's pick (user, 2026-12-10) |
| Q14 | Tapas learns "over limit" by calling `GET /api/limits/me` with the person's broker token after a 429 with the Q12 header, not by parsing pi's relayed error. Pick (a) | Accepted: architect's pick (user, 2026-12-10) |
| Q15 | Admin page in the key manager frontend (beside "my keys" and "my limit"), not the usage console | Accepted: architect's pick (user, 2026-12-10) |
| Q16 | Tapas config: `ai.identity: shared \| person` (default `shared`), `ai.person.service` naming the broker service, key manager URLs; validation like `frames` (requires `ai.provider: openai`, `agentTokens.enabled`, a listed service). Pick (a) | Accepted: architect's pick (user, 2026-12-10) |
| Q17 | One broker service and audience for both the model endpoint and the key manager. Record whether the pack should start requiring that audience, which would break mem0's token unless it gets it too. Pick (a) | Accepted: architect's pick (user, 2026-12-10) |
| Q18 | New `authn.ModelRequest(ctx, service)` covering session, personal token, app token and job token, new agent kinds `session`, `token`, `job`; returns the tags too. Leaves `AgentRequest` (Frames) unchanged. Pick (a) | Accepted: architect's pick (user, 2026-12-10) |
| Q19 | Platform features seam: `provider.Request` gains a per-call bearer and tag headers, filled from a new `Credentials` interface (nil in shared mode). Pick (a) | Accepted: architect's pick (user, 2026-12-10) |
| Q20 | Calls with no person (start self-test): skip at start, run on first person's call, rather than keep an admin key. Settings > AI in this mode changes the model only. Pick (a) | Accepted: architect's pick (user, 2026-12-10) |
| Q21 | Model list: gateway fetches at sign-in and on demand, stores per person with fetched-at; controller and `GET /api/ai/agent` read it. Default model = platform default if allowed, else first allowed. Proxy refuses (403) an unlisted model in person mode instead of swapping it. Pick (a) | Accepted: architect's pick (user, 2026-12-10) |
| Q22 | Key manager `GET /api/models` lists a passthrough as its provider only; add a `models` array of declared ids per passthrough entry (compatible). Pick (a) | Accepted: architect's pick (user, 2026-12-10) |
| Q23 | Pods keep `JAVO_AGENT_MODE=platform` in person mode; no pod contract change | Accepted: architect's pick (user, 2026-12-10) |
| Q24 | Telemetry names: Tapas follows its existing pattern; pack counters `llm.limit.checks`, `llm.limit.refusals`, `llm.limit.fail_open`, one span per check (a new pack pattern) | Accepted: architect's pick (user, 2026-12-10) |
| Q25 | Challenge: the pack prices at query time per model resource; no dollar-valued feature exists for an entitlement. Drop "entitlements" from Goal 5 (Q7c) or emit a dollar meter (a second pricing source) | Drop entitlements; limits per Q7(c); no dollar meter (user, 2026-12-10) |
| Q26 | Challenge: OpenMeter customers exist only for people who minted a key; default and group limits have no home in OpenMeter | Resolved by Q7(c): limits do not need OpenMeter customers (user, 2026-12-10) |
| Q27 | Challenge: cost queries group by team, user, api_key, model, model_resource; `sub` is not a dimension. Either the cost query filters by subject (unverified) or `subject` becomes a dimension | `subject` becomes a meter dimension, as relayed to the user (user, 2026-12-10; the table first recorded only "architect's pick") |
| Q28 | Challenge: the broker refuses a stored sign-in older than `api.tokens.groupsMaxAge` (default 7 days). In person mode, chat, platform features and scheduled jobs stop for anyone who has not signed in for a week | Keep the 7-day rule; a person signs in again; jobs are #133's problem (user, 2026-12-10) |
| Q29 | Challenge: job tokens with scope `connectors` cannot get a broker token (`AtLeast` is false with `connectors`); Goal 9 needs a broker rule change or such jobs are out of scope until #133 | Jobs with connector scope are out of scope until #133 (user, 2026-12-10) |
| Q30 | Challenge: Goal 3 "never from what a pod sends" vs. the run id (see Q6) | Resolved by Q6(a): no pod-sent values (user, 2026-12-10) |
| Q31 | Challenge: the checker runs before authorization, so an over-limit person gets 429 even on a model they may not use (instead of 403). Spec should say 429 wins | Accept: 429 wins over 403 for an over-limit person; stated in the spec (user, 2026-12-10) |
| Q32 | Challenge: mem0 calls models with its own service token when Tapas recalls or learns for a person; that spend is billed to mem0 and outside the person's cap. Accept (mem0 has its own limit) or name it a gap | Accept: mem0 is its own subject with its own limit; follow-up issue to carry the person's identity through mem0 (user, 2026-12-10) |
| Q33 | Challenge: on powershift the access-log format lives in NIC's `envoyproxy.yaml`, dropped on regen; new tag (and `azp`) fields must be added there and in the pack's example; a regen silently drops tags | Accepted: architect's pick (user, 2026-12-10) |
| Q34 | Version drift: pack origin/main moved past the recorded commit; powershift needs a pack upgrade first | Fixed in Current state (origin/main 1ed63251, upgrade slice needed) |
| Q35 | Risk: OpenMeter v1.0.0-beta.234 can hold one dollar limit per person across features | Checked 2026-12-10, `api/openapi.yaml` at v1.0.0-beta.234: falsified. Metered entitlements are per `featureKey` in meter units; no cost endpoint |
| Q36 | Risk: Keycloak token exchange puts `azp` (Tapas client), `groups` and the audience in the exchanged token. Check by decoding a broker token for Frames on powershift | Verify in the plan's first slice (spike) (user, 2026-12-10) |
| Q37 | Risk: adding `groupBy` dimensions to config-declared meters keeps history. Check in kind dev | Verify in the plan's first slice (spike) (user, 2026-12-10) |
| Q38 | Risk: AI Gateway `/v1/models` on `llm-internal` and key manager `GET /api/models` agree per person. Check as a user outside a model's group | Verify in the plan's first slice (spike) (user, 2026-12-10) |
| Q39 | Risk: per-request external processor latency acceptable and fail-open works in practice. Check with a stub processor in kind dev, kill it | Verify in the plan's first slice (spike) (user, 2026-12-10) |
| Q40 | Simpler alternative: OpenMeter is the one spend counter; the three kinds of limit live in a key-manager-owned ConfigMap or CR (Q7c); checker sums per-feature cost. Changes Goal 5 and D2 wording | Adopted; Goal 5 and D2 reworded (user, 2026-12-10) |
| Q41 | OPEN (P9): Q7(c) said "ConfigMap or CR". Which holds the limits? Persistence of `limits.Set` and the checker's RBAC depend on it | ConfigMap, written only by the key manager (user, 2026-12-10) |
| Q42 | OPEN (P14): the key manager pins accepted tokens to its own SPA client's `azp` (`key-manager-deployment.yaml:68-69`, `shared/oidc/validator.go:382-385`), so a Tapas broker token is refused on `/api/models` and `/api/limits`. Admit Tapas by a list of accepted clients, or by the Q17 audience? | A list of accepted clients, the same trusted-client list Q2 uses; no audience requirement (user, 2026-12-10) |
| Q43 | OPEN (T2): surface `platform` has no agent template. Is its `agent` tag empty, or the feature name (explain, suggest, draft, title)? | The feature name: `explain`, `suggest`, `draft`, `title` (user, 2026-12-10) |
| Q44 | OPEN (T2): the proxy refuses job tokens today, and a token below `read-write` may not POST under `/api/` (`internal/auth/token/token.go:95-108`). Which job tokens are admitted: every job, or only jobs from a template with `agentModel`? May a `read` job token post to the model route? | Only jobs whose template sets `agentModel`; existing scope rule unchanged, so a `read` job token may not post (user, 2026-12-10) |
| Q45 | OPEN (P10): the monthly period's boundary: calendar month in UTC? | Calendar month, UTC (user, 2026-12-10) |
| Q46 | OPEN (P11): `failOpen` on the `EnvoyExtensionPolicy` when checker pods are unreachable: `true` (matches D10 and the outage anti-goal) or `false` (what "several replicas and a PDB" was written for)? | `failOpen: true`, plus two replicas and a PodDisruptionBudget (user, 2026-12-10) |
| Q47 | Review F1: trusted-client rule | `azp` and `aud` must both match for a trusted client; trusted-client tokens may call only `GET /api/models`, `GET /api/limits/me` and the admin limit routes (admin still needs `llm-usage-admins`), never `/api/keys`; the access log adds the audience and the collector keeps tags only when both match (user, 2026-12-10) |
| Q48 | Review F2: spend off the request path | The checker refreshes spend for all subjects with one cost query grouped by `subject` per interval, on its own context; requests are answered from memory; `messageTimeout` set explicitly; a spend-age gauge (user, 2026-12-10) |
| Q49 | Review F3: platform model | Platform features in person mode use `personmodels.Default` for the person (user, 2026-12-10) |
| Q50 | Review F4: rollout order and service subjects | Program layout's powershift section orders Tapas person mode before `limits.enabled` and sets explicit overrides for service subjects (mem0) (user, 2026-12-10) |
| Q51 | Review F5 and F10: current groups and names for key callers | The key manager records `sub` -> current groups and `preferred_username` on every token it sees; the checker resolves an API key to its owner's `sub` and uses the recorded groups; with none recorded, person entry then default; frozen mint-time groups are never used for limits. `PUT /api/limits/people/{subject}` takes an optional `name` (user, 2026-12-10) |
| Q52 | Review F7 and F8: model list availability | No stored list: `platform` mode with the platform default; refresh failure serves the stored list, counts the failure and refreshes in the background, never on the request (user, 2026-12-10) |
| Q53 | Review F9: chart guard | The chart fails when `limits.enabled` is set without `usage.enabled` and OpenMeter (user, 2026-12-10) |
| Q54 | Builder check #1: breakdown viewer | Usage console server and UI gain grouping and filters by surface, agent and instance (Goal 13); no Tapas view now (user, 2026-12-10) |
| Q55 | OPEN (P17, from Q51): where the key manager keeps each person's current groups and username. A second ConfigMap beside the limits one, written only when a person's groups or name change, would match Q41 | A second ConfigMap beside the limits one, written by the key manager only when a person's groups or name change; record in Design Risks that a ConfigMap tops out around 5,000 people (about 200 bytes each), the point to move to a database (user, 2026-12-10) |
| Q56 | OPEN (P11, from Q48): how old the in-memory spend may get during a long OpenMeter outage: use it at any age (people over at the last refresh stay refused), or fail open for everyone past a cut-off age, and what age | Use the last known spend at any age within the current month; reset at the calendar month boundary (UTC). Spend only grows within a month, so a stale figure only undercounts: people already over stay refused, anyone who crosses during an outage gets through (D10). Limits are read live, so a raised limit applies at once (user, 2026-12-10) |
| Q57 | Review R2-F1: agent-access switch in person mode | Couple: the switch covers all AI under the person's identity; `ErrBlocked` and a revoked person map to a new reason ("AI access off") instead of `MsgModelSignInAgain`; route summaries and descriptions and Settings text reworded for person mode; journey 3d (user, 2026-12-10) |
| Q58 | Review R2-F2: stale recorded groups | Identity records carry `recordedAt`; the checker ignores records older than 7 days for limits (person entry then default) (user, 2026-12-10) |
| Q59 | Review R2-F3: keys without `creatorSubject` | Resolve through the recorded username in the checker and the collector; powershift rollout step counts such keys (user, 2026-12-10) |
| Q60 | Review R2-F4: named platform models | In person mode `ai.Service` replaces a named model not in the person's list with `Credential.Model` (user, 2026-12-10) |
| Q61 | Review R2-F5: non-chat models | New Tapas setting for model ids hidden from chat and agents; `personmodels.Default` never picks a hidden id (user, 2026-12-10) |
| Q62 | Review R2-F6: audience header in layout | Program layout matches P2/P3 (`X-Auth-Audience` set and stripped; five access-log fields); stripping test (user, 2026-12-10) |
| Q63 | Review R2-F7: sign-in refresh constructor | Fifth named `authn` constructor for the sign-in refresh, kind `session`, listed in T3 (user, 2026-12-10) |
| Q64 | Review R2-F8: unpriced models | Chart warning for unpriced resources and `catchAll` passthroughs with limits on; Design Risks row (user, 2026-12-10) |
| Q65 | Review R2-F9: group and subject in limits API | Carried in query or body, not path; `Forward` escapes values it did not build (user, 2026-12-10) |
| Q66 | OPEN (T18, from Q57): telling a self-revoked person from one whose sign-in aged out (no lasting mark after `Revoke`) | One message for both: "Your AI access is off. Sign in again to turn it back on." No new stored mark. An admin block keeps its own message ("turned off by an admin"), from `Broker.Status` `Blocked` (user, 2026-12-10) |
