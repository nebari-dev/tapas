# Review: Per-person model cost: attribution, agent breakdown and spend limits

## Verdict
I would not build this exactly as written. The approach is sound: a checker in front of the pack's model routes, spend kept in memory and read from OpenMeter, limits in a ConfigMap only the key manager writes, and tags trusted only from Tapas tokens. Most of the first review's fixes hold up. The biggest remaining problem is in Tapas (F1). Person mode makes every model call depend on the agent token broker, so the existing "turn off coding agents acting for you" control and the admin's agent-access block now also cut off chat and every platform feature. A blocked person is told to sign in again, and signing in again can never fix it. That changes an existing, audited control without saying so, and someone has to decide how it should behave. The second blocker (F2) is that the fix for frozen API-key groups (old F5) only moved the freeze point: groups are now frozen at the person's last visit to the key manager or Tapas, so someone who is demoted and then uses only API keys keeps the higher limit.

## Findings

### F1: In person mode, agent-access revoke and admin block cut off chat and every platform AI feature, and the "sign in again" message cannot fix the block
**Severity:** major
**Block:** yes
**Where:** D13, T2, T9/T10 ("`ErrSignInAgain` is 401 with `reasons.MsgModelSignInAgain`"); `internal/gateway/authn/agentaccess.go:223-241, 262-283`; `internal/gateway/agenttoken/agenttoken.go:174-183`
**How it fails:** Today `DELETE /api/me/agent-access` is described as "Turn off coding agents acting for you, until you next sign in", and the admin route "Stop coding agents acting for a person until allowed again". In person mode, every model call (explain, title, chat, pi apps) gets its bearer from `Broker.Token`. (1) A person who uses the self-service revoke for privacy also loses chat and explain, which the route's wording does not warn about. (2) An admin blocks person P from agent access, meaning only "no agents act as P at Frames". `Broker.Wanted` now answers false at every sign-in, so P never gets an offline token stored, and every chat or explain call answers 401 `MsgModelSignInAgain`. P signs in and gets the same 401 every time. The control silently becomes a ban on all AI, with a message that sends P round in circles.
**Smallest fix:** Decide the coupling explicitly. Either (a) document that in person mode agent access is model access: reword both routes and Settings, and map `ErrBlocked`/no-row-because-blocked to its own message (for example `MsgModelAccessBlocked`) instead of `MsgModelSignInAgain`; or (b) split the switches: let the model service ignore the agent-access block, or give the broker a per-service flag so that blocking stops Frames but not the person's own model calls. Add the chosen behaviour as a journey row.
**Basis:** observed (read `agentaccess.go:223-300` route summaries and handlers, `authn.go:749-779` `WantsOfflineToken`/`KeepOfflineToken`, `agenttoken.go:174-183` `Wanted`; `grep -n -i 'revok\|block' spec` finds no treatment)

### F2: API-key calls still use stale groups: "current groups" are the groups at the person's last key-manager or Tapas visit, kept indefinitely
**Severity:** major
**Block:** yes
**Where:** P13, P17, P11 ("The checker uses `currentGroups` for an API-key call"), Design Risks row "Recording groups on every token..."
**How it fails:** Alice is in `/power` (group limit $1000; default $50). She opens the key manager once, mints a key, and the identity ConfigMap records `groups: ["/power", ...]`. An admin then removes her from `/power` in Keycloak. She never opens the key manager or Tapas again and calls `llm.<domain>` only with her API key. The record changes only when a token the key manager sees carries different groups, so it keeps `/power` and the checker applies $1000 for the rest of the deployment's life. This is the old F5 scenario, which the user decided to fix ("never frozen groups"), with the freeze moved from mint time to last visit. The Design Risks row covers only "never seen", not "seen once, then changed".
**Smallest fix:** Store `recordedAt` with each record and have the checker ignore records older than N days (falling to the person entry, then the default), so stale groups can only lower a limit, never raise it. Alternatively, have the key manager resolve a key owner's groups from the Keycloak admin API (a service account with `view-users`) on a timer. Add the demotion case to the `check.Owners` test row.
**Basis:** observed (spec P17 "only when what a token carries differs from what is stored"; `key-manager/internal/identity/lookup.go` has no other group source) for the mechanism; inferred for the impact. Falsify by showing a path that refreshes a record without a new token from that person.

### F3: Legacy API keys with no `creatorSubject` are billed to the key, not the person, so their spend escapes the person's limit
**Severity:** major
**Block:** no
**Where:** P11 identity rule, P13; `key-manager/internal/secrets/manager.go:23-25`; `usage-collector.yaml` `events` step (`subject = if this.subject != "" ... else client_id`)
**How it fails:** `CreatorSubject` is "Empty for keys minted before it was recorded". For such a key, `key-owners` answers 200 with `subject: ""`. The collector then bills the key's `client_id`, not the person's `sub`. The spec defines only the 404 case ("an unknown key is limited as its own subject"). With a found owner and an empty subject, the checker either looks up subject "" (spent 0, default limit) or the client id (its own default limit). Either way, Bob, who is over his $50 limit, keeps calling with an old key: its spend never joins his total, and each such key gets its own default limit. This violates anti-goal 1 (avoiding the limit by switching to an API key). Powershift has run older pack releases, so it may well hold keys like this.
**Smallest fix:** In the checker and the collector, resolve an empty `Subject` through the recorded username (P17 already maps `sub` to `username`), or backfill `creatorSubject` in a key-manager migration. Failing either, refuse or flag subject-less keys once `limits.enabled` is set. Add a rollout step that counts them on powershift.
**Basis:** observed (manager.go comment, collector mapping, `lookup.go` returns the owner with an empty Subject); inferred that powershift has such keys. Falsify by listing key metadata on powershift and counting entries without `creatorSubject`.

### F4: Title and suggest name the admin's agent model, so the F3 fix ("person's default when the call names none") misses them
**Severity:** major
**Block:** no
**Where:** T13 last sentence, journey 3c, test row "Platform features to the provider"; `internal/gateway/apps/agent.go:246`, `internal/gateway/apps/ai.go:315,326`, `internal/ai/title.go:46`, `internal/ai/suggest.go:58`
**How it fails:** `Title` and `Suggest` receive `s.cfg.Agent.model(ctx)`, the admin's agent model, and pass it as `call.model`. `Credential.Model` is "used when the call names none", and these calls name one. User B, who is outside that model's group, gets a 403 from the pack on every title and suggestion. Title quietly falls back to `naming.PromptTitle` and suggest returns an empty list, so nothing shows the failure. Journey 3c and its test exercise only explain, so the gap passes review.
**Smallest fix:** In person mode, pass the person's `personmodels.Default` (or `""`) from `apps` to `Title` and `Suggest`. Equivalently, have `ai.Service` swap a named model that is not in the person's list for `Credential.Model`. Extend journey 3c to cover title and suggest.
**Basis:** observed (read the four call sites above)

### F5: The per-person list offers non-chat models, such as the embeddings model, in the chat picker and to pi
**Severity:** minor
**Block:** no
**Where:** P7, T11/T12/T13; powershift `apps/pack-manifests/llm-models/openrouter.yaml:24-27`
**How it fails:** Powershift's OpenRouter passthrough declares `openai/text-embedding-3-small` beside the two chat models. P7 returns every declared id, and Tapas offers "exactly those" (Goal 2). The embeddings id therefore appears in the chat model picker and in pi's `models.json` through `JAVO_AGENT_MODELS`. A person who picks it gets an upstream error on every message. If the platform default is missing from someone's list, `Default` falls back to "the list's first id", which could be a non-chat model.
**Smallest fix:** Filter the list in Tapas to chat-capable ids, either through an admin allow-pattern or by dropping ids the pack marks as embeddings. Alternatively, have P7 carry a per-id kind. At minimum, never choose a non-chat id as `Default`.
**Basis:** observed (powershift manifest; spec P7 "the list of declared model ids")

### F6: Program layout contradicts P2/P3: `x-auth-audience` is missing from the header strip list and the access-log change
**Severity:** minor
**Block:** no
**Where:** Program layout lines `auth.go` "claimToHeaders gains azp to X-Auth-Client", `listener_headers.go` "CallerIdentityHeaders gains x-auth-client", `examples/usage-access-log.yaml` "four fields", versus P2 (two headers) and P3 (five fields)
**How it fails:** A plan built from the layout adds `x-auth-client` only. `x-auth-audience` is then neither set from the token nor stripped from callers, so `auth_audience` in the log is whatever the caller sent. The tag-trust rule (Q47) then depends on `azp` alone. That is exactly the F1 weakness from the first review. A holder of any `javo-javo` token, such as Frames with its `aud=frames` tokens, which `llm-internal` accepts because it checks no audience (setup.sh:108), could send a self-chosen `x-auth-audience` and have its tags kept.
**Smallest fix:** Make the layout match P2/P3: `X-Auth-Audience` in `claimToHeaders` and in `CallerIdentityHeaders`, and five access-log fields. Add a reconciler test asserting that both new headers are stripped.
**Basis:** observed (spec text); inferred exploit. Falsify by checking whether Envoy's `claim_to_headers` overwrites rather than appends a caller-sent header of the same name.

### F7: The sign-in refresh has no `RequireUser` context, so `ModelRequest` cannot build its broker request, and T3's "the test holds" is not established
**Severity:** minor
**Block:** no
**Where:** T3, Call stacks "sign-in second callback → ... → go personmodels.Source.Refresh", Program layout `internal/gateway/server.go "refresh after sign-in"`; `internal/gateway/agenttoken/source_test.go:23`
**How it fails:** `Refresh(ctx, r agenttoken.Request)` needs a `Request`. At the sign-in callback there is no session context yet, and `ModelRequest` "reads only the request context that `RequireUser` fills". If the refresh is wired in `server.go` as the layout says, `server.go` must build a `Request` literal, and `TestOnlyAuthnBuildsARequest` fails, or someone exempts the file. T3 counts four constructors, but this needs a fifth.
**Smallest fix:** Name a fifth constructor in `authn` (for example `SignInModelRequest(person, service)`, kind `session`), called from the mounter through a seam. List it in T3.
**Basis:** observed (test walks every non-authn file for `Request` literals; spec call stack)

### F8: A model with no OpenMeter price costs $0, so it is outside every limit
**Severity:** minor
**Block:** no
**Where:** P10 ("Spend is the sum, over every priced feature..."), Goal 4; `usage-console/server/internal/openmeter/usage.go` ("Unpriced counts the requests ... when no cost query priced the cell's tokens")
**How it fails:** The pack already knows about unpriced usage: a resource with no priced feature, a model with no price, or a `catchAll` passthrough taking any id. With limits on, a person over their limit switches to such a model, by `curl` or by API key, and the checker sees no added spend. Powershift prices all three of its declared ids today, so this hits other installs and later model additions.
**Smallest fix:** Make `limits.enabled` warn or fail when a model resource has no priced feature or a passthrough has `catchAll`. Alternatively, give `limits.unpricedPerToken` a fallback rate for the checker. At minimum, list it in Design Risks.
**Basis:** observed (usage.go comments; bootstrap.go one feature per resource); inferred for other installs

### F9: Nested Keycloak groups cannot be addressed by `/api/limits/groups/{group}`
**Severity:** minor
**Block:** no
**Where:** P8, T15; `shared/oidc/groups.go:38-55` (path form `/org/team-a`)
**How it fails:** With `groupsClaimForm: path`, which is powershift's setting and the chart default, a group limit for `/org/team-a` needs `PUT /api/limits/groups//org/team-a`. The `{group}` wildcard matches one segment, so the request is 404. Writing it as `%2F` depends on the ingress in front of the key manager and on Tapas's `Forward` escaping the value, and the spec specifies neither. A top-level group works only because `Normalize("llm")` adds the slash.
**Smallest fix:** Take the group, and for symmetry the subject, as `{group...}` or as a query or body field. Specify that `packapi.Client.Forward` path-escapes values it did not build itself.
**Basis:** observed (groups.go; powershift `apps/pack-values/nebari-llm-serving.yaml:27`); inferred for ingress decoding

## What holds up
- **Spend off the request path.** One grouped cost query per interval, answers from memory, `failOpen: true`, 429 rather than 403, and a decision that commits nothing. This follows the pack's processor notes (`extending-the-gateway.md` lines 80-120), and the outage semantics (stale totals only undercount within a month) are argued correctly.
- **Tag trust is anchored where tokens actually go.** The broker accepts only a token whose `aud` is exactly the service's (`agenttoken.go:556`). Minted tokens leave the gateway only toward their service: `grep` shows `iss.Token` returned only in `mcp.go:90,110`, and `ServiceToken` is used only by the Frames connector with a fixed service. So `azp`+`aud` together does identify Tapas's gateway (subject to F6).
- **Shared mode is isolated.** It keeps the nil-component pattern, `TestAgentCallCarriesOnlyTraceContext` exists (`aisettings_test.go:364`), and a separate person-mode header test is planned. The Tapas `Verified by` greps (T3, T4, T5, T8, T9, T10) and the pack greps (P2, P3, P13, P14) reproduce as stated.
- **Limits stored by kind in one key-manager-written ConfigMap.** Each write uses `resourceVersion` and retries on conflict, and the checker only reads. This keeps a single writer, avoids a second spend counter, and leaves room for pooled limits later.
