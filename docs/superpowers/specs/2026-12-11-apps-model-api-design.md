# Regular apps call the model API

**Date:** 2026-12-11
**Issues:** nebari-dev/tapas#247, nebari-dev/tapas#196 (the same request from a user: an app that runs automated workflows on powershift should use the platform's model instead of its own model server)
**Builds on:** nebari-dev/tapas#202 (per-person model cost: spec `docs/superpowers/specs/2026-12-10-per-person-model-cost-design.md` on branch `spec/per-person-model-cost`, stack #245, #224, #227, #228, #230, #231, #232, #242)

## Intent

A regular app (not a chat or coding-agent app) can call the gateway's model endpoint, `/api/ai/openai/v1`, with its own app token, so it can run AI steps (for example summarising a request between two business approvals, #248). It covers apps, which #133 (model access for jobs) does not; jobs come in through #202's job tokens, and both reach the same endpoint. The owner turns it on for the app; the admin decides which templates allow it and can turn the whole feature off. The app never holds a model key. It gets the same model list, request limits and audit line as a coding-agent app.

## Today

`apps.AgentTokens` (`internal/gateway/apps/apiaccess.go`) gives an app token `AgentCaps.Model` only when the template sets `agentModel` and both the app and the template are private. The proxy admits a caller only when `authn.ViaAgentModelToken` is true (`internal/gateway/server.go`). A regular app, or any shared app, is refused with 403.

## Decisions (the issue's open questions)

| # | Question | Answer | Why |
|---|---|---|---|
| A1 | Who turns it on? | The app's owner, per app (`App.ModelAccess`), in the browser or with a personal token. Never with an app's or job's own token, not even a coding agent its owner trusts. Anyone who may manage the app (owner, an admin) may turn it off. | The call is made as the owner and spends as the owner. A prompt-injected trusted agent must not be able to open an owner's shared apps to the model, nor share an app whose model access is on with more people (a sharing change that widens who the app reaches is refused to an app's token while it is on). |
| A2 | How does the admin allow or forbid it? | Per template with `modelAccess` (default false), and platform-wide with `ai.agent.apps` (default false). Per app, an admin turns an app's switch off. | Admins already govern apps through templates (`maxApiAccess`, `maxSharing`). A separate admin-only lock per app is not added: the template is the admin's lever, and a follow-up can add a lock if a deployment needs one. |
| A3 | Whose cost does a shared app's call count against? | Always the **app owner's**, whoever is using the app. A **public** app (anyone with the link, signed in or not) gets no model access at all. | The app token is the owner's credential; the gateway cannot verify which viewer is at the other end of the app, so charging "the person using the app" would let an app (or anyone who can make it call) move spend onto someone else's bill, an anti-goal of #202. The owner knowingly turns it on, and the UI says so: "Anyone you share it with can make it spend as you." Viewer-billed calls need a gateway-minted per-viewer credential and are a follow-up. A public app would hand the platform's model to anonymous visitors, so it is refused at every call, also when an app is made public after its switch was turned on. |
| A4 | Which token scope? | The app's API access must be **Read and write** to turn model access on. | A model call is a `POST`, and `RequireUser` refuses a `POST` from a read token (`token.Scope.Allows`). #202 keeps that rule for job tokens (T2), so this design does too rather than carve a model-only exception into the scope contract. A narrower model-only scope is a follow-up. |
| A5 | Same model list, limits and audit? | Yes: the same `agentproxy.Proxy` serves the call, with the same `GET /models`, `MaxRequestBytes`, output cap, forwarded-field list, and `ai.call` log line (`user` is the owner). | One endpoint, one set of rules. |
| A6 | Memory | Off for an app's model access: no recall, no learning. | The proxy adds the owner's memories to a coding agent's prompt. A shared app's viewers could read the owner's memories back, and their prompts would be learned as the owner's. A coding agent (private, owner-only) keeps memory. |
| A7 | Does the app need a restart? | No. The decision is read on every model call (lazily, once per request, only when the request needs it), so turning it off works at once. | Same as agent caps, without a read on the app's other API calls. |

## API and data model

- **Template** `spec.modelAccess` (bool, default false): apps from this template may call the model endpoint when their owner turns it on. Validation refuses it without `apiToken` ("modelAccess needs apiToken"). Sharing is not restricted: `maxSharing` still bounds who can reach the app.
- **App** `modelAccess` (bool, stored in the app's spec JSON, no migration).
- **`PUT /api/workspaces/{name}/model-access?owner=`** body `{"modelAccess": bool}`, answers the workspace. 422 on `modelAccess` when turning it on and the platform switch is off or the template does not allow it, or the app's API access is not Read and write. Turning it on needs the owner (403 otherwise). No restart.
- **Workspace view** gains `modelAccess` (the app's switch) and `modelAccessAvailable` (platform switch on, the template allows it, and the app is not public).
- **Config** `ai.agent.apps` (bool, default false). Off: no app token is admitted by this feature, whatever its switch says.
- **`authn`**: `Authenticator.AppModels func(ctx, token.App) (bool, error)`, a seam like `Agents` (and like #202's `JobModels`), asked once per request and only when `authn.ViaAppModelToken(ctx)` is, so an app's other API calls never read it. It is a separate seam, not a field of `AgentCaps`: `AgentCaps.Model` also opens the agent token broker (`agentRequest`) and marks the caller a coding agent for connectors (`mcp.go`), which a regular or shared app must not get.
- **`apps.AppModels`** fills it: true when the app exists and is not being deleted, its namespace matches, the template sets `modelAccess`, the app's `modelAccess` is on, the app is not public, and the owner may still use the template. The platform switch is applied by wiring (nil seam when off).
- **Proxy**: `Caller` admits `ViaAgentModelToken || ViaAppModelToken`; new optional field `Proxy.NoMemory func(ctx) bool`, true for an app-model call that is not also a coding agent's.

## Who may do what

| Actor | May |
|---|---|
| Admin | Set `modelAccess` on a template; set `ai.agent.apps`; turn any app's switch off. |
| Owner | Turn their app's switch on (within the template and platform switch) and off. |
| A coding agent's token, trusted or not | Nothing new: it cannot turn the switch on. |
| The app | Call `GET /models` and `POST /chat/completions` with its own token, as its owner, while all switches hold. Nothing else changes for it: no broker tokens, no connector agent rights, no memory. |
| Anyone else's token (personal, browser session, another app's, a job's) | Nothing new. |

## Failure modes

| Case | Answer |
|---|---|
| Platform switch off, template without `modelAccess`, app switch off, app public, app deleted, owner lost the template | 403 `permission_denied` from the proxy, on the next request |
| App's token is read-only | 403 `insufficient_scope` from `RequireUser` on the `POST` |
| No platform model (AI off) | 503, as today |
| `AppModels` read fails | the model call is refused (403) and the error logged; the app's other API calls are not affected |
| Person mode (#202) before the rebase step below | The proxy admits the app, the credential source answers `ErrNoModelCaller`, the proxy answers 503: fails closed, never sends with another person's or the admin's key |

## How it lands with the #202 stack

Built on `origin/main`, behind `ai.agent.apps` (off). It touches the stack's files only away from the stack's hunks, so it merges either way round; a trial `git merge` of this branch with `model-cost/23-model-proxy` is part of the check before each push. The one semantic step left after the stack merges (one small PR, or done here if this rebases after #242):

- `authn.ModelRequest`, app case: admit `caps.Model || ViaAppModelToken(ctx)`; for an app-model call the tags are surface `app`, agent the template's `agent` (empty for most regular apps; #202 already says a template without `agent` tags no agent), instance `<namespace>/<object name>`; the person is the token's owner (A3). Spend limits and the agent-access switch are the owner's, by #202's rules.

## Slices (each tested on its own, flag off by default)

1. Gateway admits a regular app's token when the platform, the template and the app allow it: the template and app fields, `ai.agent.apps`, the seam, the accessor, the proxy caller, memory off.
2. Owner switch: `PUT .../model-access`, workspace view fields, template validation.
3. UI switch on the app page, docs, contracts.

## Not done here

Viewer-billed calls (A3), a model-only token scope (A4), an admin-only per-app lock (A2), per-app model choice, a spend or rate limit per app before #202's per-person limits land, and naming the app in the `ai.call` log line (#202's tags carry it; changing the line now would collide with the stack's `audit` calls).
