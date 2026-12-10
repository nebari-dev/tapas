# Review: Per-person model cost: attribution, agent breakdown and spend limits

## Verdict
Not as written. The overall shape is right: OpenMeter holds spend, the key manager holds limits, and a header-only checker sits in front of the model routes. But three gaps need fixing before the plan is cut. First, the trusted-client rule (P14, with no audience check) turns every token the Tapas broker mints for any service into a key-manager credential, and that credential can mint a permanent API key. Second, the checker's cache-miss path can silently never enforce, because of Envoy's default 200 ms ext_proc timeout combined with `failOpen: true`. Third, platform features in person mode still call the admin's fixed model under the person's token, so they break for anyone outside that model's group. The biggest reason is F1: it opens a path from a short-lived token bound to one service to a permanent model credential, across a trust boundary the spec never considers.

## Findings

### F1: Trusting `azp` alone lets any Tapas broker token, including Frames tokens, mint permanent API keys and forge tags
**Severity:** critical
**Block:** yes
**Where:** P14, P1 to P6 "tags kept only when ... `auth_client` is in `auth.trustedClients`", Q42 ("no audience requirement"), T1 ("this design does not make the pack require that audience")
**How it fails:** On powershift the Tapas broker already mints tokens for `frames` (`apps/pack-values/javo.yaml:111-118`, audience `frames`, `minTokenScope: read`), and the Frames server receives them. By the spec's own assumption (Q36), those tokens carry `azp: javo-javo`. With `auth.trustedClients: [javo-javo]`, the key manager's validator accepts any token whose `azp` is listed, and P14 adds no audience check. It applies that rule to every `/api/` route, including `POST /api/keys` (`key-manager/internal/api/handler.go:54`). So Frames, anything that logs a Frames-bound token, or any future `agentTokens.services` entry can call `POST /api/keys` as the person and get an API key that never expires, and so outlives the 5-minute token. The same token is also accepted on `llm-internal`, which has no audience check (`apps/pack-values/nebari-llm-serving.yaml:28-29`, `audience: ""`). The collector would then keep whatever `x-llm-usage-*` tags that service sets, which breaks the anti-goal "a pod can set its own surface/agent/instance tags" for any holder of a Tapas-minted token.
**Smallest fix:** Make trust depend on `azp` and `aud` together. For tokens from `MoreClientIDs`, the key manager also requires that `aud` contains a configured model audience (`LLM_TRUSTED_AUDIENCE`). It also limits them to `GET /api/models` and `/api/limits*`, never `/api/keys`. Add `auth_audience` to the access log (P3) and have the collector keep tags only when both `azp` and `aud` match. mem0 is unaffected, because neither check touches untrusted clients.
**Basis:** observed (`shared/oidc/validator.go:378-385` at 1ed63251 accepts on `azp` alone; `key-manager/internal/api/handler.go:50-55` puts key minting behind the same middleware; `auth.go:280-282` adds an audience only when `OIDCAudience` is set; powershift pack values set it empty; Tapas broker services in `javo.yaml`). Inferred: Frames tokens carry `azp: javo-javo`. Falsify by decoding a Frames broker token on powershift (the Q36 spike).

### F2: On a cache miss the checker can exceed Envoy's ext_proc timeout, so limits are silently never enforced and the fail-open counter stays at zero
**Severity:** major
**Block:** yes
**Where:** P11, P10 `spend.Total`, Q46, Design Risks row "Summing one cost query per priced feature"
**How it fails:** Envoy Gateway's `ExtProc.MessageTimeout` defaults to 200 ms (`api/v1alpha1/ext_proc_types.go:75-79`, read at v1.6.3; the pin is v1.9.1), and the spec never sets it. On a cache miss, which happens every "few seconds" per subject per replica, the checker runs `Features` plus one cost query per priced feature, and for API keys an owner lookup as well. Suppose that takes 250 ms. Envoy times out the message and, because `failOpen: true`, lets the request through. If the checker runs the queries on the stream's context, they are cancelled, the spend cache is never filled, and the next request misses again. The person is never refused. Envoy made the fail-open decision, not the checker, so `llm.limit.fail_open` does not move: journey 9 passes while limits do nothing.
**Smallest fix:** Keep spend off the request path. The checker answers from the last known spend for the subject and refreshes it in the background on a context that is not the stream's, which gives one refresh per subject and bounded staleness. Set `messageTimeout` explicitly in the policy, and expose the age of the spend figure as a metric. Alternatively, run one cost query grouped by `subject` across all subjects on a timer, rather than per-subject queries per request.
**Basis:** observed (EG v1.6.3 `ext_proc_types.go:75-92`; the spec does not mention `messageTimeout`). Inferred: the latency and the v1.9.1 default. Falsify by timing `spend.Total` for one subject against the bundled OpenMeter on powershift, and reading `ext_proc_types.go` at v1.9.1.

### F3: In person mode, platform features call the admin's fixed model under the person's token and fail for anyone outside that model's group
**Severity:** major
**Block:** yes
**Where:** T1, T2 (surface `platform`), T11 (the default-model rule covers only agents and chat), call stack "platform feature"
**How it fails:** `ai.Service.run` sends `modelOf(c, b)`: the call's model, otherwise the backend's `ai.model` (`internal/ai/service.go:127-132,159`). `agentTitle` passes the admin's agent model (`internal/gateway/apps/agent.go:246`). In person mode the request now carries person B's Keycloak token. If B is not in the `access.groups` of `ai.model`, the pack's group authorization answers 403, the `openai` provider returns a generic error, and explain, suggest, draft, title, palette and admin all show "AI unavailable" to B for good. The spec picks a per-person default for chat and agents ("platform default when the list has it, else the first id") but not for platform features, and no journey covers a person outside the default model's group using them.
**Smallest fix:** Apply `personmodels.Default` in `Credentials.For` or `Service.run` in person mode, so platform features use the platform model when the person's list has it and the first listed model otherwise. Add a journey row: a person outside the `ai.model` group gets an explanation.
**Basis:** observed (`service.go:127-132,159`, `apps/agent.go:246`, `auth.go:298-300` group authorization on internal routes).

### F4: Turning on limits cuts off Tapas, and later mem0, for everyone, because a shared subject gets one person's default limit
**Severity:** major
**Block:** no
**Where:** Goal 4 ("mem0 as its own subject"), Q32, Program layout powershift section, P11 (unknown key limited as its own subject)
**How it fails:** Case 1: powershift sets `limits.enabled: true` while Tapas still uses its external-endpoint key (`javo.yaml:98-105`). The collector bills all Tapas traffic to the subject that minted that key, and the checker applies the default limit to that subject. Once that subject reaches the default (say $20), every chat, agent and platform call from every Tapas user gets 429, and after cutover the minting admin is still over the limit for the rest of the month. Case 2: mem0 calls models with its own token for every person's recall and learning, so it is one subject under the default limit. When it hits the limit, memory stops for everyone. The spec does not order the rollout and does not give service subjects an override.
**Smallest fix:** In the plan, order the powershift steps so that Tapas switches to person mode before `limits.enabled`. Make personal overrides for service subjects (mem0's `sub`, any service-owned key) a required rollout step, or add a chart value listing exempt subjects. Say both in the spec.
**Basis:** observed (`usage-collector.yaml:105-158` bills keys to the creator's `sub`; `javo.yaml:98-105` has Tapas on a minted key). Inferred: mem0 traffic exceeds a per-person default in a month. Falsify by querying mem0's subject spend for the last month in OpenMeter.

### F5: API-key calls use the groups the owner had when the key was minted, so a person can keep a higher or unlimited group limit by switching to an old key
**Severity:** major
**Block:** no
**Where:** P11 identity on the external endpoint, P13 "unchanged", Q10, anti-goal 1
**How it fails:** Alice is in group `power`, which has no limit, and mints an API key. An admin removes her from `power`, so her token calls now get the $20 default and are refused once she passes it. The checker maps her key to her owner record through P13, and that record returns `CreatorGroups` frozen at mint time (`identity/lookup.go:4-7,95`; `secrets/manager.go:26-28`). Her key calls therefore still resolve to `power` and its unlimited entry, and keys have no expiry. That is the "avoid their limit by switching path: an API key" anti-goal, in this exact form.
**Smallest fix:** Have the checker resolve API-key callers to a subject only, and take that subject's groups from the most recent `x-auth-groups` the checker has seen on a token request, or from what the key manager records at each `/api/me`. If neither is known, use person entry, then default, and ignore frozen groups. Alternatively, take the lower of the frozen-group result and the default. Record the choice in P11.
**Basis:** observed (`key-manager/internal/identity/lookup.go:1-7,95`, `secrets/manager.go:26-28,313`).

### F6: The stated overshoot bound is wrong: spend shows up only when a request ends, and concurrent requests are unbounded
**Severity:** major
**Block:** no
**Where:** Non-goals "Overshoot bounded by OpenMeter's ingest lag (seconds to a minute)", Approach B
**How it fails:** The usage event comes from the Envoy access log, which is written when the request ends, so a streaming completion counts only after its last token. A person $0.10 under the limit with an API key starts 200 concurrent long completions. Each one passes the header-time check, and the spend lands minutes later. Overshoot is concurrent requests times cost per request, plus cache TTL, plus ingest lag. That is unbounded, not "seconds to a minute". Pi with parallel tool turns and job fan-out (#133) make this the normal case, not an edge.
**Smallest fix:** State the real bound in Non-goals. If a bound is wanted, add a per-subject in-flight cap in the checker: count on request headers and release on the response, which requires response-header processing. Alternatively, refuse at a fraction of the limit (for example a 95% soft limit).
**Basis:** inferred (access logs are emitted at stream end). Falsify by sending one 60 s streaming call on kind-dev and comparing the request start time with the OpenMeter ingest time of its `llm.tokens` event.

### F7: Pods built before a person's `person_models` row exists start in `login` mode, and every existing app does so at cutover
**Severity:** major
**Block:** no
**Where:** T11 to T13, call stack "model list", controller `Reconciler.PersonModels`
**How it fails:** Only the gateway writes the row: in the background after a new sign-in, and on `GET /api/ai/agent` when the row is stale. The controller only reads it, and with no row the app gets `JAVO_AGENT_MODE=login` (`internal/controller/workspace/agent.go:59-60,66-67`). When powershift switches to person mode, no rows exist. Every coding-agent and chat pod the controller rebuilds comes up in `login` mode, and each one stays there until the owner visits the Tapas UI and then restarts the app ("a change reaches a running pod at its next start"). The same thing happens after a fresh sign-in, because the background refresh races the first app start.
**Smallest fix:** In person mode, keep `mode: platform` and the platform default when there is no row. The proxy already enforces the per-person list (403) and serves `GET .../models`. Alternatively, backfill rows for every person with a stored offline token when the gateway starts in person mode.
**Basis:** observed (`agent.go:41-67`, spec T13 and call stacks: no controller-side refresh).

### F8: If the key manager is down, every Tapas model call may fail, because the model-list refresh runs inside the proxy request
**Severity:** minor
**Block:** no
**Where:** Call stack "agent or chat pod calls a model" (`Proxy.Models` to `personmodels.Source.For`), `Source.For` "refreshes when older than MaxAge"
**How it fails:** A person's row is older than `MaxAge` and the key manager is restarting. `For` mints a broker token and calls `packapi.Client.Models`, which fails. The spec does not say whether `For` then returns the stale list or an error. If it returns an error, every proxy call from that person fails, so a key-manager outage takes down Tapas model access. That contradicts the outage stance behind D10.
**Smallest fix:** Specify that `For` returns the stored list when the refresh fails, logs and counts the failure, and refreshes in the background instead of on the request.
**Basis:** inferred from the spec text. Falsify by finding a sentence in the spec that defines `For`'s behaviour when refresh fails.

### F9: With `limits.enabled` and usage metering off, the checker has no subject and lets every request through
**Severity:** minor
**Block:** no
**Where:** P11, P12
**How it fails:** `X-Auth-Subject` is set only when `UsageMeteringEnabled` (`auth.go:270-277`), and the checker identifies token callers by `x-auth-subject`. An install with `limits.enabled: true` and `usage.enabled: false` lets every request through and logs `fail_open` on every one, with no error at install time.
**Smallest fix:** Make the chart `fail` when `limits.enabled` is true without `usage.enabled` and the bundled OpenMeter.
**Basis:** observed (`operator/internal/controller/reconcilers/auth.go:270-277`).

### F10: Personal overrides are keyed by `sub`, but nothing records a username, so the admin page cannot name the person
**Severity:** minor
**Block:** no
**Where:** P8 (`PUT` takes only `{"limit"}`; `GET /api/limits` answers `username`), `Entry.Name` "display only"
**How it fails:** A pack admin wants to cap "bob", who has never minted a key. Nothing in the key manager maps "bob" to a `sub`, and no write path fills `Entry.Name`. The admin has to obtain Bob's `sub` some other way and paste it in, and the list then shows an empty username. Journey 5's "override for A through the admin page" works only if the tester already knows A's `sub`.
**Smallest fix:** Let `PUT /api/limits/people/{subject}` take an optional `name`, and have Tapas's pass-through fill it, since Tapas knows both the person and their subject. Alternatively, record `preferred_username` against `sub` whenever the key manager sees a token, and offer lookup by username.
**Basis:** observed (spec P8 and `shared/limits` types).

## What holds up
- **One spend counter, limits stored separately (Q7c, Q35, Q40).** The check against the bundled OpenMeter's API showed that entitlements cannot hold one dollar limit across features. Putting limits in a ConfigMap that only the key manager writes, with `resourceVersion` retries, avoids a second counter and keeps a pooled limit kind possible later.
- **Fit with the pack's documented extension points.** The checker attaches by the C1 label. C1 confirms that the webhooks keep every model in the pack's namespace, so one policy covers them all. The checker reads only C2 headers, refuses with 429 so the `llm.request` event is kept, and commits nothing before authorization. All of this matches `extending-the-gateway.md`.
- **Tag trust starts in Tapas.** Tags are built only in `authn` from the verified credential, and `x-auth-client` is stripped from callers like the other C2 headers. The T5 invariant also holds: `Agent` and `Chat` are set only together with `Model`, so `connectorCaller`'s comparison with the zero value at `mcp.go:63` still decides the same way. Only `apiaccess.go:161` builds a non-zero `AgentCaps`.
- **Shared mode is a set of nil seams.** It follows the existing pattern of a feature that is off being a nil component, so tests that already exist cover journey 10 without modification.
