# Business approvals for apps

**Date:** 2026-12-11
**Issue:** nebari-dev/tapas#248 (related: #247 model API in apps, #195, #202)
**Switch:** `appApprovals.enabled`, off by default

## Intent

An app runs a business workflow that needs other people to decide. Example: Alice asks the purchase app for a £1,200 laptop; an AI step summarises it (#247); Bob, her manager, approves; Carol, in finance, approves; an AI step writes the order. Tapas gives the app one thing: an approvals API. The app asks named people or groups to decide, each approver decides on the Activity page in Tapas, and the app learns the outcome. The app owns every other step.

## Decisions on the issue's questions

| Question | Answer | Why |
|---|---|---|
| How an app names an approver | A person by their Tapas id (the `X-Tapas-Id` the proxy sends the app), or a provider group (Keycloak group, as in `X-Tapas-Groups`). No app-defined roles. | Both are names the app already sees. Groups are managed in the identity provider, so "finance" stays current without a new admin screen. An app that wants roles maps them to people or groups itself. |
| Who runs the workflow | The app. Tapas stores requests and decisions only; approving runs nothing in Tapas. | Tapas cannot know an app's steps (AI calls, writing an order). Keeping it out means approving a request can never change anything in Tapas. |
| Relation to the plans service | A separate kind: new package `internal/approvals`, new tables, new routes. It shares the Activity page and the sidebar count. Plans are untouched. | A plan belongs to one owner, is found by a secret handle, applies a built-in Tapas action, never expires and is deleted a day after its decision. Business approvals have many deciders, a public id, an expiry, no action and must stay readable while the app polls. Sharing the store would mean loosening `plans.Get`'s owner check, the rule that keeps agents from acting through someone else's approval. |
| Relation to #195 (approving app deployments from chat) | That is an agent proposing a Tapas action, so it stays a plan. Not affected. | Same reason. |

## API

All routes exist only with `appApprovals.enabled`; off, they answer 404.

| Route | Who | What |
|---|---|---|
| `POST /api/approval-requests` (`createApprovalRequest`) | An app's own read-write token, not a coding agent's | Create a request. 201 with the request. |
| `GET /api/approval-requests/{id}` (`getApprovalRequest`) | The app that created it, or a person named on any step | The request, its steps and decisions. Apps poll this. |
| `POST /api/approval-requests/{id}/cancel` (`cancelApprovalRequest`) | The app that created it | Withdraw a pending request. |
| `GET /api/approval-requests` (`listApprovalRequests`) | A person (session or personal token), not an app token | Requests waiting for the caller now: pending, not expired, and the current step names them or one of their groups. Oldest first. |
| `POST /api/approval-requests/{id}/decide` (`decideApprovalRequest`) | A browser session only | `{"decision": "approve" \| "decline", "comment": "..."}` on the current step. |

Create body:

```json
{
  "title": "Laptop for Alice, £1,200",
  "details": "Plain text, up to 8000 characters (an AI summary goes here).",
  "requestedBy": "<Tapas id of Alice, from X-Tapas-Id>",
  "steps": [
    {"approvers": [{"person": "<Tapas id of Bob>"}]},
    {"approvers": [{"group": "finance"}]}
  ],
  "expiresInSeconds": 604800,
  "callbackPath": "/approvals/callback",
  "externalRef": "PR-42"
}
```

- Steps run in order. Any one approver of a step decides that step. "Bob, then Carol" is two steps; "any one of finance" is one step naming the group.
- 1 to 5 steps, 1 to 10 approvers per step. Title 1 to 200 characters; details up to 8000; comment up to 2000; externalRef up to 200.
- `expiresInSeconds` from 60 to 30 days; default 7 days.
- `requestedBy` is optional and is what the app says; Tapas shows it as "named by the app".

The request as returned:

```json
{
  "id": "...", "state": "pending", "step": 0,
  "title": "...", "details": "...", "externalRef": "PR-42",
  "app": {"name": "purchases", "displayName": "Purchases", "owner": "<id>"},
  "requestedBy": {"id": "<id>", "displayName": "Alice"},
  "steps": [
    {"approvers": [{"person": "<id>", "displayName": "Bob"}],
     "decision": {"decision": "approve", "by": "<id>", "byName": "Bob", "comment": "ok", "at": "..."}},
    {"approvers": [{"group": "finance"}]}
  ],
  "createdAt": "...", "expiresAt": "...", "decidedAt": "..."
}
```

States: `pending` → `approved` (last step approved), `declined` (any step turned down), `expired`, or `cancelled`. Each step stores its one decision.

## Data model

`approval_requests`: id (random, 128 bits), app namespace, app object name, app short name, app owner, requester, title, details, external ref, callback path, state, current step, steps (JSON: approvers and decisions), created/expires/decided times, and `callback_due`/`callback_attempts` for delivery.

`approval_approvers`: (request id, step, kind `person`|`group`, name). It is the index the inbox reads: the requests whose current step names this person, or one of these groups.

`approval_deciders`: (request id, person) for each decision, so the inbox query leaves out what a person decided before it applies its limits.

Every state change is one compare-and-set on (id, state `pending`, current step), so two people deciding the same step at once give one decision and one 409.

## Who may do what

- **Create:** only an app's own token with read-write scope, from an app that is not a coding agent (no agent caps). A person's own token, a session, a job's token and a coding agent's token are refused: the request must name the app that asks, and an agent proposes through plans. Named people must exist; groups are not checked, since a group may have nobody signed in yet.
- **Decide:** only a browser session (the route joins `authn.sessionOnlyRoutes`, and the handler checks again), and only a person named on the current step, by id or by a group in their session's groups. The app cannot decide: its token is refused. Tapas never takes a decision "on behalf of" anyone: the decider is always the session's person. The person the app names as `requestedBy` cannot decide their own request, even when a group names them.
- **Read:** the creating app (namespace, object name and owner match its token), and people named on any step. Anyone else gets 404, the same as a missing id.
- **Cancel:** only the creating app.
- **One step per person:** a person who decided one step of a request cannot decide another, even when a later step names them or their group (Bob in finance cannot approve as manager and as finance).
- **Cap:** at most 200 pending requests per app and 1000 across all of one owner's apps (checked in the insert's transaction, under the owner's lock row); more answers 429. An inbox lists at most 200, at most 20 of them from one owner's apps, counted after leaving out what the person asked for or decided, so no owner can crowd out the others.
- **One host:** with `sharing.allowOneHost` and apps on the UI's host, another person's app would run its script on the UI's origin, where it could post a decision with the approver's session cookie. The config refuses `appApprovals.enabled` in that setup; it needs an apps host or subdomains. Text with bidirectional control characters is refused, so a title cannot read other than it shows.
- **Whose app:** a request records its app's owner and owner's name; the card shows "Dave's app" so an app cannot pass for another by its display name. A read or cancel needs the app's namespace, object name and owner to match, since an object name is unique only while its app exists.

## The app learns the outcome

- **Polling:** `GET /api/approval-requests/{id}` with its token.
- **Callback:** with `callbackPath`, after every change (a step decided, the final outcome, expiry), the gateway POSTs `{"id": "...", "state": "...", "step": n}` to the app itself: the app's own backend address, as the app proxy reaches it, at the app's path prefix plus `callbackPath`. Only a path is accepted (starts with `/`, no `//`, no `..`, no scheme or host), so the gateway can only ever call the app that asked. No credential is sent and redirects are not followed.
- **The callback is a nudge, not proof.** Anyone who can open the app could POST the same body to that path, so the app must read the request with its token before acting. The docs and the sample say so.
- **Delivery:** `callback_due` is set in the same transaction as the change. A loop on each gateway replica claims due rows (compare-and-set on `callback_due`, so one replica sends), posts with a 5 s timeout (2 s to connect), at most 3 per app per round and 8 at once, clears it on 2xx, and otherwise retries with a growing wait, up to 10 attempts. A stopped app misses callbacks and polls on start.

## Expiry and retention

A pending request past `expiresAt` reads as `expired` at once and cannot be decided. A janitor each minute records it as `expired` (audited, callback queued). Decided, expired and cancelled requests are deleted 30 days after they end, so an app has a month to read the outcome.

## Audit

One row each, in the same transaction as the change, object kind `approval`, name the request id, namespace and owner of the app:

- `approval.create` (actor: the app's owner, via the app's token; detail: app, title, steps)
- `approval.approve` and `approval.decline` (actor: the decider, via session; detail: step, title, whether a comment was given)
- `approval.cancel` (the app's owner, via the token), `approval.expire` (system:gateway)

The details and comment text stay out of the audit log: they are the app's business content, readable by the app and the approvers only.

## Notice to approvers

In the product: the Activity item in the sidebar counts waiting requests and agent plans together; Home's "New updates" lists them; the Activity page shows them under "Waiting on you", after the agent plans, with Approve, Turn down and an optional comment. Each new request also logs `approval.requested` (request id, app, approver count; no names or text), so an operator can route it to chat. Email to approvers is not in this change: Tapas has no per-person email sender today (job notices go to operator channels).

## Activity page

The page keeps agent plans as they are and lists requests from apps after them under "Waiting on you". A card shows the app, the title, who asked ("as the app says"), the details as plain text (never rendered as HTML or Markdown), the steps with who decided and what they said, the expiry, a comment box, and Approve and Turn down. `/approvals/requests/{id}` shows one card, for a link the app can print.

## Failure modes

| Failure | Result |
|---|---|
| Switch off | Routes 404; no janitor; the UI shows no section. |
| Two approvers decide one step together | One wins; the other gets 409 with the request's state. |
| Decide after expiry, cancel, or the outcome | 409. |
| Not named on the current step, the requester, or decided an earlier step | 403. |
| App token decides | 403 (session only). |
| Unknown person named | 422 naming the approver. |
| App or owner over the pending cap | 429. |
| App stopped or callback fails | Retries, then logged `approval.callback_failed`; polling still works. |
| App deleted | Its pending requests are no longer readable by any app; they expire as usual. |
| Group renamed in the IdP | Members of the new name cannot decide; the request expires. |

## Not in this change

- Email or chat messages to approvers (see Notice).
- AI steps: the sample flow runs without them until #247 lands.
- Roles defined by the app owner.
- Jobs creating requests.
