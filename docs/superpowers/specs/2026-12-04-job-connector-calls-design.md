# Jobs that make approved connector calls

**Date:** 2026-12-04
**Issue:** nebari-dev/tapas#132 (follow-on: #133, scheduled agent workflows with model access)
**Model routing:** on
**Scope:** Kubernetes executor only

## Intent

A person who has connected a connector (GitHub, Gmail, ...) should be able to say, in one chat message to a coding agent, "every night at 3am, refresh my checklist with my GitHub reviews" or "every Monday at 8am, email me my focus areas for the week", approve **one** plan, and have it run as an ordinary Tapas job: run history, retries and failure notices in the Jobs UI, and no further approvals per run.

Today this is impossible without platform-admin knowledge. On powershift (2026-12-04) a pi agent built it only by hand-rolling a daemon inside an interactive app that had to stay running, because a job cannot call a connector tool. The verified state of the code is recorded in #132; the facts that shape this design:

- Connector tools are served on the gateway's own `/mcp` endpoint (`internal/mcp/server.go`), through the connector broker. The agent helper in coding agent pods only forwards to it with the app's token (`internal/agenthelper/agenthelper.go:40-41`).
- `Caller.MayUseConnectors` refuses any job token (`internal/connectors/caller.go:44-50`), by decision D15 in `docs/superpowers/plans/2026-11-26-connectors.md:86`: "the job's code could make it act". This design narrows D15; it does not reverse it.
- Connector calls use the person's own OAuth connection to the connector, sealed in the vault and refreshed with its refresh token (`internal/connectors/vault/vault.go:171-182`), not the sign-in offline token. A connection can become `needs_reauth`.
- Every tool has an admin-set mode: `read` runs at once, `write` becomes a plan per call, `off` is hidden; a tool with no mode is `write` (`internal/connectors/connectors.go:18-38`).
- Every connector call is checked against the organisation's Rego rules, evaluated by OPA embedded in the gateway (`internal/connectors/policy`, `internal/connectors/policy/opa`). Any deny denies, else any require_approval asks, else allow; it fails closed.
- The plan catalog has app actions and the hidden connector-call action, but nothing that creates or changes a job (`internal/actions/proposal.go`).
- A run's outcome is derived from how its pod ended (`internal/jobs/status/run.go`); jobs already notify their owner on failure by default (`model.JobNotify`).
- Jobs get their owner's API token when their template sets `apiToken` (`internal/controller/jobs/reconciler.go:1034`); `jobs-python` does not.

## Goals

1. **A job may carry a list of connector calls it will make.** Each entry names a connector tool. Reads and writes are both allowed: a workflow that sends the owner an email is a normal case.
2. **A job may carry its own guardrails: job rules.** The model in the interactive session with the user chooses them; they are enforced deterministically by OPA on every call the job makes, not by the judgement of whatever runs in the job. They express argument constraints ("only to the owner", "only repos in nebari-dev or openteams-ai", "at most N calls per run"). In this spec job rules are built-in templates only: Tapas writes their wording and logic, and the model picks templates and supplies their parameters. Every write tool on the call list needs at least one.
3. **One approval.** The agent proposes one plan that creates (or changes) the job together with its call list and job rules. The approval page shows the schedule, the command, each call, each job rule's title and description, the rules' examples as plain allowed/denied cases, and that the job runs as its owner. Once approved, runs make those calls with no further approval.
4. **Job rules can only narrow.** Org rules and job rules both apply; a deny from either wins. A job rule cannot allow a call the org rules deny or a call off the call list, and cannot affect any other job or any interactive caller.
5. **Fail at proposal, not at 3am.** A plan is refused when it is proposed, naming the problem, if a job rule names an unknown template, has bad parameters, or is applied to a tool the template does not cover; if a write tool has no rule; or if an allowed example would be refused by the org rules.
6. **The grant cannot drift.** A change to what the job runs or when (its command and run-defining fields, its schedule), an admin mode change of a listed tool, or a change of the owner's email voids the grant; the job makes no connector calls until a new plan is approved. Calls and rules change only through an approved plan. The owner may remove the call list directly, with no plan. A job's own token cannot propose plans.
7. **The job's code never holds a credential.** A job with a call list gets the same agent helper sidecar coding agent pods have (same container, same address `127.0.0.1:7690`, same `/mcp` path), so a script written against the helper in an agent app runs unchanged as a job.
8. **Clear failures.** A refused call, an org rule that requires approval (no one is there to approve), and a lapsed connection are recorded against the run. The run fails with a specific reason (`ConnectorCallRefused`, `ConnectorNotConnected`, naming the tool or rule) and the owner gets the job's existing failure notice; for a lapsed connection it links to `/settings/connections`.
9. **Admins can write org rules about jobs.** The policy input gains the job and run, so an org rule can treat a scheduled job differently from an interactive agent ("scheduled jobs may not send email outside the org").
10. **Traced.** Every connector call a job makes produces an OpenTelemetry span (job, run, connector, tool, outcome) and refusal counts, through the existing `internal/telemetry` package. No collector, or an unreachable one, never stops anything.
11. **Agents know the supported way.** `internal/controller/workspace/agents_guide.md` gains a section on scheduled work that uses connectors, so an agent takes the plan path instead of hand-rolling a daemon or asking for a PAT.
12. **Contracts updated.** `docs/architecture/contracts.md` records the new job field, the new plan action, the policy input change, and the narrowing of D15.

## Non-goals

- **Model access for jobs and headless agent runs.** Tracked in #133, which builds on this. This spec's enforcement point must be reusable by #133 unchanged.
- **The Docker executor** (compose deployments). Kubernetes only.
- **Free-form Rego job rules.** Deferred (review round 2, F3): they would ask people to read Rego and need a memory bound first. A later decision, possibly with #133.
- **Trying job-call input in the policy evaluate endpoint.** Follow-up issue.
- **Agents editing org rules.** The org rule set (`tapas.rules.*` from git, `tapas.admin.*`) stays admin-owned. An agent may draft org rules as a PR to the rules repository for an admin to review; that needs no feature. Editing org rules inside Tapas, if ever, is its own admin-only plan.
- **A new UI for editing grants.** UI changes are limited to the approval page, a read-only view of the calls and job rules on the job page, and a button there to remove the call list.
- **Changing jobs that have no call list.** Their pods, tokens and behaviour stay exactly as today.

## Anti-goals (a failure even if it technically works)

- The job, or an agent running in it, can widen its own grant or rules without a new human approval.
- A job rule can loosen an org rule.
- The approval page asks a non-technical person to read Rego to know what they are approving.
- The approval page presents an agent's own description of a rule as if Tapas vouched for it.
- An upgrade relaxes an organisation's existing "a person approves each" rules for jobs without an admin acting.
- A connector-capable credential is readable by the job's code.
- A run fails silently, or with only a generic exit-code failure, when the cause was a refused call or a lapsed connection.

## Constraints

- D15's reason still holds: code in a job must not be able to act through the owner's connections beyond what the owner approved for that job.
- Org rules fail closed today; job rules must too.
- Approvals follow the existing plan model (`POST /api/plans`, approved by the owner in the browser).
- Each change to a contract updates `docs/architecture/contracts.md` in the same PR (`AGENTS.md`).
- **Rollout:** when the work is finished, deploy it to the powershift cluster from the feature branch and test it there before merging to `main`, so rolling back means redeploying `main`. Changes to powershift's GitOps config are made only with the user's go-ahead.

## Approaches

How a job reaches connector tools:

- **A. Give the job the agent helper (chosen).** Job pods with a call list get the same native sidecar coding agent pods have; it holds the job's token and forwards `/mcp`. The gateway accepts a job's calls only when they are on its approved list and pass the job rules and org rules. Chosen because the code never holds the credential, scripts move unchanged from an agent app to a job, and the helper already has the model route #133 needs.
- **B. The job's API token in its environment.** Simplest, but the job's code can read the owner's token and use the rest of the API with it, and it does nothing for #133.
- **C. A short-lived connector-only credential minted per run.** A tighter credential than B, but a new token kind and minting path for what A already achieves by keeping the token out of the code.

Where argument constraints live:

- **Job rules as Rego, enforced by OPA (chosen), in this spec as built-in templates only.** One deterministic mechanism, chosen and parameterised by the interactive model, checked at proposal, shown to the person in Tapas's own wording with examples, and reusable unchanged by #133's unattended agents. Free-form model-written Rego was considered and deferred after review (no memory bound; the person would have to read Rego).
- **Exact pinned argument values.** Easy to read, but too weak for real guardrails ("recipient in our domain") and would mean building the enforcement point twice when #133 arrives.

What should write a Monday email's content: plain templating in a script is enough for this spec; a model is #133.

## Decided in conversation

- Reads and writes are both allowed on the call list; the user approves the list, not each call.
- Guardrails are authored by the interactive model, approved by the person, enforced by OPA.
- Approach A for reaching connectors.
- OpenTelemetry tracing of what jobs (and later agents) do: yes.
- Kubernetes only.
- Model access and headless agent runs are a separate project (#133).

## Left to the builder

Component boundaries, the exact shape of the job field and plan action, where the grant and job rules are stored, how a job's token is recognised by the broker, how refusals reach the run's status, the Rego package and input names for job rules, and test layout, subject to the goals, anti-goals and journeys here.

## Architect Questions

| # | Item | Answer |
|---|---|---|
| Q1 | Scale: full | Accepted as picked (user, 2026-12-04) |
| Q2 | Credential in the job's helper: (a) second connector-only token, new scope / (b) reuse job token / (c) per-run token. Pick (a) | Accepted as picked (user, 2026-12-04) |
| Q3 | Storage of calls and rules: (a) on job row, store-set only / (b) person-editable spec field plus grant digest / (c) new table. Pick (a) | Accepted as picked (user, 2026-12-04) |
| Q4 | Digest of "the command": (a) runsTheSame fields / (b) those plus Environment and Env / (c) command only. Pick (b) | Accepted as picked (user, 2026-12-04) |
| Q5 | Job rule semantics: (a) deny-only plus completeness check / (b) default-deny allow rules. Pick (a) | Accepted as picked (user, 2026-12-04) |
| Q6 | Rego contract: package tapas.job, own compiler, no tapas.lib imports, org built-in limits, no require_approval, size caps, 2 s timeout | Accepted as picked (user, 2026-12-04) |
| Q7 | Example format; also evaluate allowed examples against org rules at proposal. Pick (b) yes | Accepted as picked (user, 2026-12-04) |
| Q8 | Org-rule phase for job calls: (a) writes use apply with approval = grant plan / (b) new phase with no approval. Pick (a) | Accepted, then superseded by Q41 (review F2) |
| Q9 | Policy input: input.job {name,id}, input.run {id,trigger}, absent for interactive callers | Accepted as picked (user, 2026-12-04) |
| Q10 | Add input.who.email (pick) vs model hard-codes the owner's address | Accepted, then amended by Q47 (review F8) |
| Q11 | Tie calls to runs: (a) helper sends run id header / (b) per-run token. Pick (a) | Accepted as picked (user, 2026-12-04) |
| Q12 | Refusals to run status: (a) broker writes refusal rows, controller overlays / (b) helper parses / (c) audit log query. Pick (a) | Accepted as picked (user, 2026-12-04) |
| Q13 | Refused call fails a run that exits 0: (a) yes / (b) only if pod failed. Pick (a) | Accepted as picked (user, 2026-12-04) |
| Q14 | Plan action: one JSON param; one upsert action for jobs with calls, hidden from generic propose tools; owner only; full broker checks at proposal | Accepted as picked (user, 2026-12-04) |
| Q15 | Approval page data: (a) typed optional field on Planned / (b) Changes rows. Pick (a) | Accepted as picked (user, 2026-12-04) |
| Q16 | Enforcement inside the broker as steps (pick) vs wrapper; always evaluate both rule sets and record both (pick) | Accepted as picked (user, 2026-12-04) |
| Q17 | Reword Journey 6: command change voids; calls and rules cannot change without a plan | Accepted; Journey 6 reworded (user, 2026-12-04) |
| Q18 | Script file drift: (a) accept and say so on the approval page / (b) hash the source file. Pick (a) | Accepted as picked (user, 2026-12-04) |
| Q19 | Owner sign-in older than groupsMaxAge (7 days) pauses the token: (a) keep, add reason plus notice / (b) exempt / (c) raise default. Pick (a) | Accepted as picked (user, 2026-12-04) |
| Q20 | Job tokens and POST /api/plans: refuse only the new action for non-agent workload tokens. Pick (b) | Accepted as picked (user, 2026-12-04) |
| Q21 | Helper on job pods: extract shared builder (pick), no route flag | Accepted as picked (user, 2026-12-04) |
| Q22 | OTel: span per broker call for every caller, tapas.* attributes plus error.type, refusal counter, no arguments or results | Accepted as picked (user, 2026-12-04) |
| Q23 | Non-Kubernetes executors: refuse plan at proposal, no new config key | Accepted as picked (user, 2026-12-04) |
| Q24 | Challenge: write mode "plan per call" and "/mcp never applies a change" texts must change | Accepted as picked (user, 2026-12-04) |
| Q25 | Challenge: stale contract and pattern entries about helper routes and internal host; fix in same slice | Accepted as picked (user, 2026-12-04) |
| Q26 | Challenge: notice link only through the reason's todo text; custom templates may omit it | Accepted as picked (user, 2026-12-04) |
| Q27 | Challenge: summary of spec vs code conflicts (Q2, Q8, Q11, Q12, Q18, Q19, Q20) | Accepted as picked (user, 2026-12-04) |
| Q28 | Risk: native sidecar on batch pod may disturb run outcome; check in kind e2e | Accepted as picked (user, 2026-12-04) |
| Q29 | Risk: /mcp session cap of 16 per person shared with jobs; check | Accepted as picked (user, 2026-12-04) |
| Q30 | Risk: per-job Rego compile cost; benchmark | Accepted as picked (user, 2026-12-04) |
| Q31 | Risk: examples may not exercise rules; table test for completeness check | Accepted as picked (user, 2026-12-04) |
| Q32 | Risk: no connector e2e exists; half-day spike with connectorstest in kind | Accepted as picked (user, 2026-12-04) |
| Q33 | Simpler alternative: none; smallest version is Q3(a), Q14 payload (a), Q21 without route flag | Accepted as picked (user, 2026-12-04) |
| Q34 | OPEN: plan action id; proposed `job-connectors` | Accepted as proposed (user, 2026-12-04) |
| Q35 | OPEN: refusal table `job_run_refusals`, its columns, rows deleted with the run (PruneRuns, Purge) | Accepted as proposed (user, 2026-12-04) |
| Q36 | OPEN: reason code for a stale owner sign-in; proposed `OwnerSignInNeeded` | Accepted as proposed (user, 2026-12-04) |
| Q37 | OPEN: run header the helper sends; proposed `Tapas-Run` | Accepted as proposed (user, 2026-12-04) |
| Q38 | OPEN: telemetry names: span `connector.call`, counter `tapas.connector.refusals`, `tapas.*` attribute list | Accepted as proposed (user, 2026-12-04) |
| Q39 | OPEN: listed tool's admin mode moves read to write after approval: current mode picks the phase and off refuses (as designed), or void the grant | Void the grant: any admin mode change of a listed tool voids it; the owner approves again (user, 2026-12-04) |
| Q40 | OPEN: move JobPlanned and JobGrant to internal/connectors with Grants in a !local file (proposed), or to internal/model | Accepted as proposed (user, 2026-12-04) |
| Q41 | Review F2: a job's calls never carry `input.approval`; they carry `input.grant = {plan, by}`. Existing org rules that ask for approval refuse a job's write until an admin allows `input.grant`. Shipped `email.rego` and `frames.rego` gain that variant (for example, sends to the owner only). Proposal-time example checks use the same input as a run, including `input.grant` | Fix (user, 2026-12-04) |
| Q42 | Review F1: the connector-only scope gets its own branch in `Scope.Allows` that refuses every `/api/` request (GET included), and is accepted by token creation and loading; tested | Fix (user, 2026-12-04) |
| Q43 | Review F3: job rules may use only an allowlist of built-ins (comparison, strings, regex, sets, and what the templates need), plus size caps and a per-person proposal rate limit, so agent-written Rego cannot exhaust the gateway | Fix (user, 2026-12-04) |
| Q44 | Review F4: Tapas ships built-in job rule templates for common guardrails (recipient is the owner, repo in these orgs, at most N calls per run); Tapas writes their wording, the agent supplies only parameters. Free-form Rego stays allowed but the approval page labels it "custom rule written by the agent", shows the Rego, and does not present the agent's description as fact | Fix (user, 2026-12-04) |
| Q45 | Review F5: the controller records the run handle before the pod starts (the handle comes from the run id), removing the race | Fix (user, 2026-12-04) |
| Q46 | Review F6 and builder Q1: an agent-proposed job keeps the proposing agent's MadeBy mark through plan approval, so its runs stay under the agent's landlock limits; e2e covers it | Fix (user, 2026-12-04) |
| Q47 | Review F8: the owner's verified email is copied into the grant at approval and rules see that copy; a change of the owner's email voids the grant. `internal/model/person.go:22-23` is updated to say so | Fix (user, 2026-12-04) |
| Q48 | Review F7: the schedule is part of the digest that voids a grant; the approval page shows secret bindings, and the check that stops agents binding secrets runs at proposal | Fix (user, 2026-12-04) |
| Q49 | Builder B3: the owner can remove a job's call list directly in the browser with no plan (removing access needs no approval); the helper and connector token go away | Fix (user, 2026-12-04) |
| Q50 | Builder B4: when an existing job's version changed between proposal and approval, apply refuses and the agent must propose again | Fix (user, 2026-12-04) |
| Q51 | Builder B5 (my call): retries reuse the run handle; only the last attempt's refusals decide the run outcome | My call, accepted with the review fixes (user, 2026-12-04) |
| Q52 | OPEN: phases for a job's call: `read` for a tool approved as read, new phase `job` for one approved as write | Accepted as proposed (user, 2026-12-05) |
| Q53 | OPEN: still add `who.email` for interactive callers (Q10), from the person's row? | No: interactive callers do not get who.email; only the grant copy (Q47) is a rule input (user, 2026-12-05) |
| Q54 | OPEN: template ids and parameters (`recipient-is-owner`, `repo-in-orgs`, `max-calls-per-run`); Tapas derives template examples, the agent writes examples only for custom rules | Accepted as proposed (user, 2026-12-05) |
| Q55 | OPEN: built-in allowlist for custom rules (as proposed in the Job rules paragraph) | Accepted as proposed (user, 2026-12-05) |
| Q56 | OPEN: proposal rate limit: 5 at once, one more every 10 s, per person | Accepted as proposed (user, 2026-12-05) |
| Q57 | OPEN: path `DELETE /api/jobs/{name}/connectors` | Accepted as proposed (user, 2026-12-05) |
| Q58 | OPEN: `max-calls-per-run` needs a shared count: new table `job_run_calls` and `input.run.calls` | Accepted as proposed (user, 2026-12-05) |
| Q59 | OPEN: last attempt for Q51: helper sends pod name in `Tapas-Run-Attempt`; `workload.RunState` gains `Attempt` | Accepted as proposed (user, 2026-12-05) |
| Q60 | Review 2 F1: each template knows the full argument shape of the tools it covers; `recipient-is-owner` checks every recipient field (to, cc, bcc, reply-to); a templated tool refuses arguments the template does not know. Shipped `email.rego` variant fixed the same way | Fix (user, 2026-12-05) |
| Q61 | Review 2 F2 (amends Q52): job writes keep the existing `apply` phase, marked as job calls by `input.grant` and `input.job`, so existing phase-keyed deny rules still fire; `agent.name` is the proposing agent's name | Fix (user, 2026-12-05) |
| Q62 | Review 2 F3 (amends Q43, Q44, Q55): templates only in this spec. No free-form Rego job rules; the custom module, its built-in allowlist and its approval-page Rego view are removed. Free-form rules are a later decision (with a memory bound), possibly with #133 | Fix (user, 2026-12-05) |
| Q63 | Review 2 F4 (amends Q58): `max-calls-per-run` counts per run across all attempts, and counts only calls actually forwarded | Fix (user, 2026-12-05) |
| Q64 | Review 2 F5: every write tool on the call list must have at least one template rule; reads may have none | Fix (user, 2026-12-05) |
| Q65 | Review 2 F6 (replaces Q45): the helper sends the run's row id, which exists before the pod; the run handle is recorded as today | Fix (user, 2026-12-05) |
| Q66 | Review 2 F7 (amends Q48): only cron expression and time zone join the digest; pause and resume do not void the grant | Fix (user, 2026-12-05) |
| Q67 | Review 2 F8: admins cannot try an org rule against a job's call in the evaluate endpoint; accepted for this spec, follow-up issue | Accept risk (user, 2026-12-05) |
| Q68 | OPEN: launch coverage: `recipient-is-owner` for google-gmail `send_email`, `send_message`, `send_draft`; `repo-in-orgs` for github tools taking repo owner and name as arguments, excluding search tools with repos inside a query string | Accepted; the plan includes a task to check the tool names against the live servers (user, 2026-12-06) |
| Q69 | OPEN: may the agent still send its own `examples` now that rules are templates only (keep, checked like derived ones) or drop the field and reword Journey 7 | Drop the agent's `examples` field; Journey 7 reworded (user, 2026-12-06) |
| Q70 | Amends Q64: a write tool needs an argument-checking template whenever one covers that tool; `max-calls-per-run` satisfies the rule only for a write tool no argument-checking template covers | Accepted (user, 2026-12-06) |
| Q71 | Live Gmail check (Slice 1 C1): send_email and send_draft do not exist; send_message (with draftId), reply and forward send mail; recipients can come from a draft or thread. Which tools does recipient-is-owner cover, and how are implied recipients handled? (amends Q68) | Cover send_message, reply, forward, create_draft and update_draft, fail closed: every address in to, cc and bcc must be the owner; send_message with draftId is denied; reply and forward need a non-empty `to`; reply also needs a non-empty `cc` and replyAll not true, because empty lists may fall back to the thread's defaults and default CCs are unknown (user, 2026-12-08, including the non-empty `to` and `cc` rules; relax after a live test send shows how empty lists and default CCs behave) |
| Q72 | Slice 1 C1: `fork_repository` without `organization` forks into the owner's personal account, which repo-in-orgs would not see | `fork_repository` is allowed only with `organization` present and in `orgs` (user, 2026-12-08) |
| Q73 | Slice 1 C1: which other GitHub properties repo-in-orgs checks | repo-in-orgs also covers the 3 tools whose `repo` is optional (owner always checked, repo when given); checks `parent_owner` and `parent_repo` when present; a `head` of the form `owner:branch` must name an owner in `orgs`; `reviewers` are people and teams, not repositories, and are not checked (user, 2026-12-08) |
| Q74 | Slice 1 C1: shipped `deploy/policy/examples/email.rego` send set names tools that do not exist and misses reply and forward | Task 8 fixes the set to the live sending tools (send_message, reply, forward) and the grant variant checks to, cc and bcc of those and of create_draft and update_draft (user, 2026-12-08) |
| Q75 | Follow-up to Task 6: a grant set the mark to the plan's proposing agent on every grant, so agent B's connectors-only plan on agent A's job moved A's code under B's limits | A grant moves MadeBy to the proposing agent only when it changes what the job runs; a connectors-only grant keeps the stored mark (Owner decision, 2026-12-09) |
| Q76 | Task 8: the shipped `frames.rego` grant variant would let any job with an approved Frames call change organisation-wide Frames on every run with no per-change approval | The active rule stays strict, so a job's Frames change is held for approval and refused; the grant variant ships commented out for an admin to enable, so re-applying the example relaxes nothing (user, 2026-12-09) |
| Q77 | Task 9: `Derive(ctx, uses)` never had the owner's email, so `recipient-is-owner`'s allowed example could not name the owner, and an example held only arguments, so `max-calls-per-run`'s denied example (it needs `run.calls = n`) evaluated as allowed | `Derive` takes the owner's verified email; `policy.Example`, `model.JobRuleExample` and `actions.JobPlanExample` gain `Calls`, the `input.run.calls` the example is evaluated with, so the page shows exactly what is evaluated (user, 2026-12-09) |
| Q78 | Slice 7 review: `repo-in-orgs` did not check `sub_issue_write`'s `sub_issue_id` (a global issue id naming no repository) or a `base` of the form `owner:branch` | Check both (user, 2026-12-09). `sub_issue_id` cannot be resolved to a repository inside the rule, so `repo-in-orgs` denies `sub_issue_write` with `method` `add` (it attaches an issue the rule cannot see); `remove` and `reprioritize` act only on the children of a parent in an allowed repository and stay allowed. A `base` on `create_pull_request` or `update_pull_request` containing `:` is read as `owner:branch` and its owner must be in `orgs`, as `head` is |
| Q79 | Slice 9 Task 13: the span starts before `grant` confirms the job and the tool's mode, and `CallTracer` took attributes only at start, so spans lacked the job name and mode and carried the run id the helper claimed | The end func takes `telemetry.CallEnd{Outcome, Effect, JobName, JobID, RunID, Mode}`; the broker sets the verified job and run and the stored mode when the call ends, so the span covers the whole call and never carries an unverified run id (user, 2026-12-09) |
| Q80 | Slice 9 Task 13: `tapas.connector.refusals` counted effect `require_approval`, which for a person means the call became a plan, so every proposal counted as a refusal | The counter counts exactly the outcomes starting `denied_`; every refusal of a job's call has a `denied_` outcome (a lapsed connection included); a person's proposal is not counted (user, 2026-12-09) |
| Q81 | Slice 9 checkpoint: `grant` ran after `authorize`, so a job's call refused there (a deleted or disabled connector, an owner who lost access, an unlisted tool on a connector that does not exist) wrote no refusal row and did not fail the run | `grant` is split: the run, the void check and the list check run right after `identify`; the pinned connector and mode checks stay after `authorize`, which needs the connector. Every refusal of a confirmed job call is then recorded against its run (user, 2026-12-10) |
| Q82 | Slice 10 checkpoint: the built-in Frames connector is not a stored connector, so a grant listing a Frames tool would be void from birth, and the Frames connector refuses a job's token at run time | The `job-connectors` plan action refuses a call list that names any built-in Frames tool, reads included, with a reason from `internal/reasons`; jobs neither read nor change Frames (user, 2026-12-10). This supersedes Q76's mention of a job with an approved Frames call |
| Q83 | Task 17 review: a plan pinned only the job's version, which restarts at 1, so a job deleted and remade under its name (or a template that gained an API token) could be approved stale | The plan stores a `connectors.JobPin` (job id, version, runs digest, secret names, the template's API-token setting); `JobAction.Apply` and `jobs.API.ApplyJob` recompute it and answer 409 `MsgJobChanged` on any difference, nothing written. `JobWriter.ApplyJob` takes the pin in place of `version int64`. A coding agent's job-connectors plan on a template that gives runs an API token is 403 whether or not the agent may deploy (trusted agents exempt, as on the jobs routes) (user, 2026-12-10) |
| Q84 | Slice 11 checkpoint: the plan action asks the org rules about each listed call at propose (Task 16 review I1); refusing a hold there blocked every job listing a Gmail send under the shipped `email.rego`, which holds when there is no grant | A propose-phase deny refuses the job plan (403, the org's words); a propose-phase hold passes, as holds are decided by the derived examples evaluated with `grant` set (Q41). The plan's call stack gains the propose check after `resolve` (user, 2026-12-10) |
| Q85 | Slice 12 checkpoint: examples derived from `recipient-is-owner` carry the owner's address in their arguments, while the job detail promised never to show the stored email | The detail shows the examples exactly as approved, naming the owner's address; it has no `ownerEmail` field and never the plan handle (user, 2026-12-10) |
| Q86 | Slice 13 checkpoint: deleting the connector bundle on the next pass after the call list is removed leaves a retry or replacement pod of a running run stuck on a missing Secret, holding its run slot with no timeout | Revoke the token at once; keep the bundle until the job has no active run, then delete it (user, 2026-12-10) |
| Q87 | Slice 15: with `email.rego` as the org rules, a plain other recipient is refused by the org rule, which is reported before a job rule, so Journey 3's "naming the job rule" cannot hold for it | Journey 3 says the refusal names the rule that refused it; the e2e keeps both cases (user, 2026-12-11) |
| Q88 | Final review C1: the `job-connectors` action is on `main` before the approval page (Slice 16) shows a job plan's schedule, command, calls and rules | A default-off setting gates the action; while it is off, proposing is refused with a clear message; it is turned on once Slice 16 lands (user, 2026-12-11) |
| Q89 | Final review I1: a run with other parameter values calls connectors under the unchanged grant, and `holdsCredentials` does not count a grant, so a platform admin, an untrusted deploy agent or a read-write app token can do it | A job with a connector grant holds credentials, so the coding agent changes nothing about it; a run of such a job with changed parameter values is refused unless started by its owner in the browser. Edit, pause and delete keep their existing callers (owner's token; admin pause and delete) (user, 2026-12-11; narrowed to overrides the same day) |
| Q90 | Final review I2: Slices 2 to 13 merged to `main` before the powershift rollout the Constraints ask for | Recorded as approved; Slice 18 on powershift is the next step after the final-review fixes (user, 2026-12-11) |
| Q91 | Final review M1 and the #239 review: Q81 put the first half of `grant` after `identify`, so a malformed or overlong name was refused without a refusal row; moving it before `identify` then left a grant refusal's audit row without the connector and tool | The first half of `grant` runs before `identify`, so every refused call of a confirmed job is recorded against its run whatever its name. The tool's name is split before it, so the audit row of a grant refusal names the connector and tool; an overlong or malformed name names neither (user, 2026-12-11) |
| Q92 | #253 review: the approval card found the write calls with unchecked arguments by matching tool names in each rule's words, which missed a call whose connector slug ends another's after a `-` (`gmail` in `google-gmail`); the job page could not warn at all | Each rule names the tool it guards: `JobPlanRule` gains `tool`, and the job detail's `JobRuleView` gains `template` and `tool` from the stored rule use. The UI compares tools instead of reading the rules' words, and the job page shows the same warning (user, 2026-12-11) |

## Review Decisions

| Finding | Severity | Block | Decision | Reason |
|---|---|---|---|---|
| F1 connector scope cannot be created or loaded; naive patch opens all GETs | critical | yes | fix | Q42 |
| F2 one standing approval satisfies every `not input.approval` org rule | major | yes | fix | Q41: separate `input.grant`, fail safe on upgrade; reverses Q8 |
| F3 agent-written Rego runs in the gateway before review; resource exhaustion | major | yes | fix | Q43 |
| F4 rule labels and examples written by the same agent as the rules | major | yes | fix | Q44: built-in templates, custom rules labelled |
| F5 run handle recorded after pod start; first call can be lost | major | no | fix | Q45 |
| F6 approval clears MadeBy and lifts the agent's landlock | major | no | fix | Q46 |
| F7 schedule not in digest; secret bindings not shown or checked at proposal | minor | no | fix | Q48 |
| F8 `who.email` as authorization input contradicts internal/model/person.go | minor | no | fix | Q47 |
| R2-F1 `recipient-is-owner` checks only `to`; bcc gets through | critical | yes | fix | Q60 |
| R2-F2 phase `job` and empty agent name escape existing org deny rules | major | yes | fix | Q61 |
| R2-F3 free-form Rego brings back reading Rego; unbounded memory per call | major | yes | fix | Q62: templates only |
| R2-F4 call limit counted per attempt; refused calls count | major | no | fix | Q63 |
| R2-F5 write tool approvable with no rules; script not pinned | major | no | fix | Q64 |
| R2-F6 early run handle makes unstarted runs look started | minor | no | fix | Q65 |
| R2-F7 pausing voids the grant | minor | no | fix | Q66 |
| R2-F8 evaluate endpoint cannot try job-call input | minor | no | accept risk | Q67: follow-up issue |

## Program Design
**Scale:** full

One repo: `tapas` (module `github.com/nebari-dev/javo`). Every decision below is an answered row of `## Architect Questions`; the row is named where it applies. Q41 to Q51 are the review fixes and they replace earlier answers where they differ: Q41 reverses Q8, Q42 corrects Q2's scope, Q43 and Q44 tighten Q5 to Q7, Q47 narrows Q10, Q48 widens Q4. Q52 to Q59 answer the points the review fixes left open. Q60 to Q67 are the second review's fixes: Q61 amends Q52 (no new phase), Q62 removes the custom rules of Q43, Q44 and Q55, Q63 amends Q58, Q65 replaces Q45, Q66 narrows Q48. Q68 to Q70 settle the two points that pass left open and tighten Q64; no open cell remains.

### Existing patterns
| Pattern | Tag | Source | Promote? |
|---|---|---|---|
| Only `internal/store` touches SQL: goose migration, sqlc query file, one Go file per table; a write goes through `mutate` with its audit row; writes that are not audited are listed in one comment | [documented: docs/architecture/patterns.md] | `internal/store/write.go:35-57` | n/a |
| A coding agent's credentials live in the helper sidecar; the helper drops incoming credentials, adds its own, forwards to fixed destinations, logs method and path only | [documented: docs/architecture/patterns.md] | `internal/agenthelper/agenthelper.go:1-11`, `internal/controller/workspace/agenthelper.go:33-86` | n/a |
| `/mcp` checks the bearer token itself through `Authenticator.LiveCaller`, with the liveness checks of `/api/` and no `authn` context values | [documented: docs/architecture/patterns.md] | `internal/gateway/mcp.go:35-55`, `internal/gateway/authn/authn.go:414-441` | n/a |
| HTTP operations are huma operations registered by an `*API` struct's `Register`; every operation accepts API tokens unless its path is in `authn.sessionOnlyRoutes` and its `Security` is `authn.SessionOnly` (a test walks the OpenAPI document) | [documented: docs/architecture/patterns.md] | `internal/gateway/authn/authn.go:524-537`, `internal/gateway/parity_test.go` | n/a |
| The agent-facing MCP server answers a failed tool call as an `isError` result with a `reasons` text, never a Go error or a 5xx | [documented: docs/architecture/patterns.md] | `internal/mcp/server.go:82-98`, `internal/connectors/broker/broker.go:146-150` | n/a |
| A binary built with the tag `local` leaves out go-sdk and OPA; what needs them has a `_local.go` twin, and `test/localbuild` fails on a forbidden import | [documented: docs/architecture/patterns.md] | `internal/gateway/mcp_local.go`, `test/localbuild/localbuild_test.go:73-80` | n/a |
| Words a person reads come from the `reasons` catalog; operator log events are `slog` lines | [documented: docs/architecture/patterns.md] | `internal/reasons/messages.go`, `internal/reasons/catalog.go:652-656` | n/a |
| Components are structs with their dependencies as fields (interfaces where a fake is needed) and a `Now func() time.Time`; tests run against real SQLite from `storetest` | [documented: docs/architecture/patterns.md] | `internal/connectors/broker/broker.go:36-66` | n/a |
| Data a pod needs from the controller travels in its spec | [documented: docs/architecture/patterns.md] | `internal/controller/jobs/build.go:268-276` | n/a |
| Env vars the platform sets use the reserved `JAVO_` prefix; new platform names use `TAPAS_` | [documented: docs/architecture/patterns.md] | `internal/model/secret.go:67-72` | n/a |
| Unit tests are table-driven with behaviour-named test functions | [documented: docs/architecture/patterns.md] | `internal/connectors/policy/opa/examples_test.go:52-86` | n/a |
| Errors wrap with `fmt.Errorf("what: %w", err)` | [documented: docs/architecture/patterns.md] | `internal/controller/jobs/reconciler.go:1072` | n/a |
| The broker is a pipeline of steps, one method per file; the first step that answers ends the call, and every call ends with an outcome for one audit row | [inferred] | `internal/connectors/broker/broker.go:1-7`, `:126-144`, `internal/connectors/broker/record.go:16-32` | yes |
| A catalog action that is not an app's is built by the gateway from a component, joined through `apps.Config.ExtraActions`, and its refusals become API problems in the gateway; a `local` build returns none | [inferred] | `internal/gateway/mcp.go:91-141`, `internal/gateway/mcp_local.go:31`, `internal/gateway/apps/workspaces.go:999-1015` | yes |
| A value only the store may set rides in the stored job JSON beside the spec a person writes (`MadeBy`); the rule for the mark is in `internal/store/madeby.go` and nowhere else | [inferred] | `internal/store/jobs.go:65-69`, `internal/store/madeby.go:9-36`, `internal/model/job.go:172-175` | yes |
| A run's outcome is derived by pure functions in `internal/jobs/status` from what the executor saw; the controller alone writes run rows and job status, the gateway never does | [inferred] | `internal/jobs/status/run.go:1-2`, `:59-93`, `internal/model/job.go:145-146`, `internal/controller/jobs/reconciler.go:725-731` | yes |
| Org rules are `deny` and `require_approval` partial sets with METADATA title and description, compiled strict against a closed input schema, with the built-ins that reach outside the gateway removed; anything that is not a well-formed answer denies | [inferred] | `internal/connectors/policy/opa/opa.go:7-22`, `:270-308`, `internal/connectors/policy/policy.go:109-132` | yes |
| A job's token is made by the controller, kept in a bundle of the job, and is live only while a `token.JobCheck` says the job still wants a token of that scope | [inferred] | `internal/controller/jobs/reconciler.go:1034-1090`, `internal/gateway/jobs/tokens.go:12-35`, `internal/gateway/authn/authn.go:468-480` | yes |
| Who may call connector tools (D15): a personal token or a private coding agent app's token; any other app's or job's token is refused | [inferred] | `internal/connectors/caller.go:44-50`, `docs/superpowers/plans/2026-11-26-connectors.md:86` | yes |
| A person's username, email and display name are for display only and never used in an authorization decision | [inferred] | `internal/model/person.go:22-23` | yes |
| A per-person limit on an expensive request is a `ratelimit.Buckets` field of the component that serves it, answered 429 with `Retry-After` | [inferred] | `internal/gateway/ratelimit/ratelimit.go:46-78`, `internal/gateway/server.go:410-424`, `internal/gateway/apps/workspaces.go:1030` | no |

### Component contracts
| Contract | Status | Owner | Consumers | Verified by | Promote? | Notes |
|---|---|---|---|---|---|---|
| `token.Scope` gains `connectors` and `Personal()` | changed-compatible | `internal/auth/token` | `config` (2 uses), `wiring`, `controller/workspace/apitoken.go`, `authn/tokens.go` (personal token create) | `grep -rn -e '\.Valid()' -e 'token\.Scope(' --include='*.go' --exclude='*_test.go' internal/config internal/cli internal/controller internal/gateway` | n/a | Q2, Q42. In contracts.md |
| `token.JobCheck` as `jobs.JobTokenWanted` answers it | changed-compatible | `internal/gateway/jobs` | `gateway/server.go:334` hands it to `authn.Authenticator.Jobs` | `grep -rn -e 'JobTokenWanted' -e 'token\.JobCheck' --include='*.go' --exclude='*_test.go' internal` | no | Q2 |
| `authn.Authenticator.LiveCaller` error for a token paused by sign-in age | changed-compatible (implicit) | `internal/gateway/authn` | `gateway/mcp.go` (`tokenVerifier`), the only caller | `grep -rn 'LiveCaller' --include='*.go' --exclude='*_test.go' internal` | no | Q19 |
| `connectors.Caller` and `MayUseConnectors` (D15, narrowed) | changed-compatible | `internal/connectors` | `gateway/mcp.go:59` (the one keyed literal), `mcp/broker.go`, `broker/identify.go`, `broker/tools.go` | `grep -rn -e 'MayUseConnectors' -e 'connectors\.Caller{' --include='*.go' --exclude='*_test.go' internal` | yes | Q2, Q16 |
| `policy.Input` and the rules' input schema: `who.email`, `grant`, `job`, `run` | changed-compatible | `internal/connectors/policy`, `internal/connectors/policy/opa` | `broker/checkpolicy.go`, `opa/opa.go`, `opa/trace.go`, `gateway/connectors/policies.go`; rule authors: `deploy/policy/examples/*.rego`, `site/src/content/docs/admin/connector-policy.md` | `grep -rln 'policy\.Input\b' --include='*.go' --exclude='*_test.go' internal` and `grep -rln -e 'input\.who' -e 'input\.agent' -e 'input\.where' -e 'input\.approval' --include='*.rego' --include='*.md' deploy site/src` | yes | Q9, Q41, Q47, Q53, Q61. `who.email` is set only for a job's call; no new phase |
| Connector policy rules as admins read them: `POST /api/admin/connector-policies/evaluate` | unchanged | `internal/gateway/connectors` | `ui/src/features/settings/admin/AdminPolicies.tsx` through `queries.ts` (`useTryConnectorPolicy`) | `grep -rln -e 'connector-policies' -e 'useTryConnectorPolicy' --include='*.go' --include='*.ts' --include='*.tsx' --exclude='*_test.go' --exclude='*.test.tsx' --exclude='*.gen.ts' internal ui/src` | n/a | Q53, Q67. In contracts.md. It builds an interactive caller's input, which gains nothing, so an admin cannot try an org rule against a job's call there: accepted, with a follow-up issue |
| Job rules: built-in templates, the tools and arguments each knows, and `policy.JobChecker` | new | `internal/connectors/policy`, `internal/connectors/policy/opa` | the broker, the job plan action | n/a (new) | n/a | Q5, Q6, Q54, Q60, Q62, Q64, Q68, Q70. Templates only |
| Org rules and a job's call: `input.grant`, never `input.approval` | new | `internal/connectors/broker` | org rule authors; shipped `deploy/policy/examples/email.rego`, `frames.rego` | n/a (new) | n/a | Q41 (reverses Q8), Q61 |
| Plan action `job-connectors` on `POST /api/plans` | new | `internal/connectors/broker` (`JobAction`), wired in `internal/gateway/mcp.go` | coding agents through `agents_guide.md`; the approvals UI | n/a (new) | n/a | Q14, Q20, Q23, Q34, Q43, Q48, Q50, Q56, Q62, Q64, Q69, Q70. The agent sends no examples |
| `actions.Planned` gains optional `job` (plan JSON, stored plan body) | changed-compatible (implicit) | `internal/actions` | `plans`, `gateway/apps/plans.go`, `gateway/apps/actions.go`, `secret_actions.go`, `gateway/mcp.go`, `mcp/server.go`, `broker/action.go`, `broker/propose.go`, `gateway/apitest/plans.go`; UI `ApprovalCard.tsx`, `AppApprovals.tsx`, `ai/Plan.tsx`, `api/index.ts` | `grep -rln -e 'planned\.' -e 'Planned\b' --include='*.go' --include='*.ts' --include='*.tsx' --include='*.mjs' --exclude='*_test.go' --exclude='*.test.*' --exclude='*.gen.ts' internal ui/src pod/files` | yes | Q15, Q44, Q48, Q62 |
| `model.Job.Connectors` and the stored job JSON | changed-compatible (implicit) | `internal/model`, `internal/store` | `store/jobs.go` (`jobSpec`, three sites); readers of a job row: gateway jobs API, jobs controller, backup and restore | `grep -rn -e 'jobSpecOf' -e 'jobSpec{' --include='*.go' --exclude='*_test.go' internal/store` | yes | Q3, Q4, Q39, Q47, Q48 |
| The `MadeBy` rule: an approved `job-connectors` plan gives the job the proposing agent's mark only when it changes what the job runs | changed-compatible (implicit) | `internal/store` (`madeby.go`) | `store/jobs.go:40` (every job create and spec write); the jobs controller reads the mark (`workspace.MadeRun`) | `grep -rn -e 'jobMadeBy' -e 'func madeBy' --include='*.go' --exclude='*_test.go' internal` | yes | Q46, Q75 |
| `GET /api/jobs/{name}` `JobDetail` gains `connectors` | changed-compatible | `internal/gateway/jobs` | `ui/src/features/jobs/JobDetail.tsx`, `NewJob.tsx`, `firstRun.ts`, `index.tsx`, `ui/src/api/index.ts` | `grep -rln 'JobDetail\b' --include='*.go' --include='*.ts' --include='*.tsx' --exclude='*_test.go' --exclude='*.test.*' --exclude='*.gen.ts' internal ui/src` | yes | Journey 1 |
| `DELETE /api/jobs/{name}/connectors` (browser session only) | new | `internal/gateway/jobs` | `ui/src/features/jobs/JobDetail.tsx` | n/a (new) | n/a | Q49, Q57 |
| `authn.sessionOnlyRoutes` gains the job connectors path | changed-compatible | `internal/gateway/authn` | `Authenticator.tokenPrincipal`, `internal/gateway/parity_test.go` | `grep -rln -e 'sessionOnlyRoutes' -e 'SessionOnlyRefusal' --include='*.go' internal` | n/a | Q49. In contracts.md |
| Table `job_run_refusals` and `store.Jobs.RefuseRun`, `RunRefusals` | new | `internal/store` | the broker and the `/mcp` token check (write), the jobs controller (read) | n/a (new) | n/a | Q12, Q35, Q51. Rows go with the run (`PruneRuns`, `Purge`) |
| Table `job_run_calls`, `store.Jobs.RunCalls` and `AddRunCall` | new | `internal/store` | the broker | n/a (new) | n/a | Q63. One row per run and tool, forwarded calls only, over all attempts; rows go with the run |
| Run reasons `ConnectorCallRefused`, `ConnectorNotConnected`, `OwnerSignInNeeded` | new | `internal/reasons`, `internal/jobs/status` | `jobs/notify` (notice text from `title/what/todo`), `gateway/jobs` (run view), `ui/src/features/jobs/JobDetail.tsx` | n/a (new) | n/a | Q13, Q19, Q26, Q36 |
| `status.DeriveRun` | unchanged | `internal/jobs/status` | `controller/jobs/reconciler.go:725` | `grep -rn -e 'DeriveRun' -e 'EmittedReasons' --include='*.go' --exclude='*_test.go' internal` | no | The overlay is a second pure function |
| `workload.RunState` gains `Attempt` | changed-compatible | `internal/workload` | `executor/kube/run.go:34`, `executor/supervise/batch.go:329` (the two places that build one); `jobs/status` | `grep -rn 'RunState{' --include='*.go' --exclude='*_test.go' internal` | no | Q51, Q59 |
| Agent helper: sends the run's row id and attempt on `/mcp`, drops incoming ones | changed-compatible | `internal/agenthelper` | `cli/podcmd/agent_helper.go`, `controller/workspace/agenthelper.go`, agent start scripts and `pod/javo-api` (unchanged callers) | `grep -rln -e 'agenthelper\.' -e '7690' -e 'api.sock' --include='*.go' --include='*.mjs' --include='*.sh' --include='*.md' --exclude-dir=node_modules --exclude-dir=superpowers internal cmd pod site/src` | n/a | Q11, Q25, Q37, Q51, Q65. In contracts.md as "Agent helper route `/frames`", whose text is stale: it says three routes, the code also serves `/mcp` |
| `workspace.HelperUnit` (shared helper unit builder) | new | `internal/controller/workspace` | `workspace.addAgentHelper`, `controller/jobs` (`planRun`) | n/a (new) | n/a | Q21 |
| A run's pod: `agent-helper` sidecar and no token in the main container, when the job has a call list | new | `internal/controller/jobs` | the kube executor; a job's own code at `127.0.0.1:7690/mcp` | n/a (new) | n/a | Goal 7, Journey 11 |
| `/mcp` for a job's connector token: `tools/list` offers only the job's listed connector tools | new | `internal/mcp`, `internal/gateway/mcp.go` | a job's script through the helper | n/a (new) | n/a | Q2 |
| `mcp.Broker` interface | unchanged | `internal/mcp` | `gateway/mcp.go:149` | `grep -rn -e 'mcp\.Broker\b' -e 'Broker Broker' --include='*.go' --exclude='*_test.go' internal` | no | |
| Connector broker: structured content of a policy denial | unchanged | `internal/connectors/broker` | `chatbridge/marks.go`, `pod/files/agents/chat-results.mjs`, MCP clients | `grep -rln -e 'denied_policy' -e 'DeniedOutcome' --include='*.go' --include='*.mjs' --exclude='*_test.go' --exclude='*.test.mjs' internal pod/files` | n/a | In contracts.md. A job rule's denial uses the same shape |
| Audit action `connector.call` detail gains `job`, `run`, `jobPolicy`, `jobPolicyRules` | changed-compatible (implicit) | `internal/connectors/broker` (`callDetail`) | the audit log's readers; nothing in the code parses the detail | `grep -rln 'connector\.call' --include='*.go' --include='*.ts' --include='*.tsx' --include='*.md' --include='*.mdx' --exclude='*_test.go' --exclude='*.gen.ts' internal ui/src site/src` | yes | Q16 |
| `authn.WorkloadTokenWrites` (`createPlan` stays) | unchanged | `internal/gateway/authn` | `gateway/workload_tokens_test.go`, `gateway/agents_guide_test.go` | `grep -rln 'WorkloadTokenWrites' --include='*.go' internal` | no | Q20 |
| OpenTelemetry span and refusal counter for connector calls | new | `internal/telemetry`, `internal/connectors/broker` | operators' collectors | n/a (new) | n/a | Q22, Q38. Span `connector.call`, counter `tapas.connector.refusals`, attributes `tapas.job.name`, `tapas.job.id`, `tapas.run.id`, `tapas.connector`, `tapas.tool`, `tapas.tool.mode`, `tapas.outcome`, `tapas.policy.effect`, `error.type` |
| API guide (`AGENTS.md`): new section on scheduled work that uses connectors | changed-compatible | `internal/controller/workspace` (`agents_guide.md`) | pi, Claude Code, every app with API access | `grep -rln -e 'APIGuideKey' -e 'agents_guide.md' --include='*.go' --exclude='*_test.go' internal` | n/a | Goal 11. In contracts.md |
| Shipped example org rules and the admin policy docs | changed-compatible | `deploy/policy/examples`, `site/src/content/docs/admin/connector-policy.md` | admins copying them; `opa/examples_test.go` | `grep -rln 'input\.approval' --include='*.rego' --include='*.md' deploy site/src` | yes | Q24, Q41, Q60 |
| The internal host serves `/mcp` | unchanged | `internal/gateway` (`Server.forApps`) | the helper's `/mcp` route | `grep -rn 'internalHost' --include='*.go' --exclude='*_test.go' internal/gateway` | n/a | Q25. In contracts.md and patterns.md, both stale: they name `/api/` and `frames.Route` only, the code also lets `/mcp` through (`server.go:576`) |
| The local build imports no go-sdk and no OPA | unchanged | `test/localbuild` | `make test-local`, CI | `grep -n -e 'modelcontextprotocol/go-sdk' -e 'open-policy-agent' test/localbuild/localbuild_test.go` | n/a | In contracts.md |

**`token.Scope` gains `connectors` and `Personal()`.** `ScopeConnectors` is a fifth value that only the jobs controller mints, for a job with a call list. The store must be able to make and read it, and both paths test `Valid()` today (`internal/auth/token/token.go:218`, `:245`), so `Valid()` becomes true for it. `Allows` gets a first branch of its own that answers false for `ScopeConnectors` on every method and path, GET and HEAD included, before the rule that lets any valid scope read (Q42). `Personal()` is true for the four scopes a person may pick; `POST /api/tokens` (`authn/tokens.go:169`) and `agentTokens.services[].minTokenScope` (`config.go:170`) switch from `Valid()` to it, so neither accepts `connectors`. `AtLeast` is false for it on either side. `Elevated` is false. A mount behind `RequireAgentToken` skips the scope's method rule, so its handler still sees the token; it has no agent caps there and `AgentRequest` refuses it.

**`token.JobCheck` as `JobTokenWanted` answers it.** For scope `connectors` the token is wanted while the job exists, is not deleted and has `Connectors` set, whatever its template gives. It stays wanted when the grant is void, so a call gets the refusal that says why and not a bare 401. Every other scope is answered as today.

**`LiveCaller` for a paused token.** When the owner's last sign-in is older than `api.tokens.groupsMaxAge` the error wraps both `token.ErrInvalid` and a new `authn.ErrSignInAgain`, and the token's record is returned with it. The one caller matches `token.ErrInvalid` with `errors.Is`, so it keeps answering 401. No other outcome changes.

**`connectors.Caller` and `MayUseConnectors`.** `Caller` gains `Job *JobCaller` (the job's row id, and the run's row id and the attempt the helper sent), set only for a token whose `Job` is set and whose scope is `connectors`. `MayUseConnectors` also admits such a caller. A job's ordinary API token (from a template's `apiToken`) is still refused. Admission is not permission: the broker's grant step decides each call.

**`policy.Input`.** Four additions, every one absent for interactive callers (Q53), so a rule set that loads today still loads and an interactive call's input is byte for byte what it is today.
- `grant` (`plan`, `by`): the approved plan a job's call runs under and who approved it. Only a job's call has it.
- `job` (`name`, `id`) and `run` (`id`: the run's row id, `trigger`: `schedule` or `manual`, `calls`: how many calls of this tool the run has had forwarded so far, over all its attempts).
- `who.email`: only for a job's call, the owner's verified email as copied into the grant when it was approved (Q47), never the person row's current value. An interactive caller's input has no `who.email`.
- No new phase (Q61, which amends Q52): a listed tool approved in mode `read` is asked in phase `read`, and one approved in mode `write` in the existing phase `apply`, so an org deny rule keyed on a phase fires for a job as it does for a person. What marks a job's call is `grant` and `job`, not the phase.

A job's call never carries `approval` (Q41), so a job's write is the one case of phase `apply` without it. `agent` is the coding agent that proposed the plan, as recorded when it was proposed (its `name` and `app`; both empty when a person proposed it with a personal token), and `agent.token` is the job's connector token's id.

**Org rules and a job's call.** Because a job's call has no `approval`, an existing org rule of the shipped shape (`require_approval ... if { ...; not input.approval }`) asks for approval on a job's write, and `require_approval` on a job's call always refuses: nobody is there to approve. So an upgrade relaxes nothing. An admin who wants jobs to make such a call under their one approval adds a condition on `input.grant` to the rule. The shipped `email.rego` and `frames.rego` gain that variant as a worked example (for the live sending and draft tools `send_message`, `reply`, `forward`, `create_draft` and `update_draft`, a call is let through when `input.grant` is set and it follows Q71's fail-closed rules: every address in `to`, `cc` and `bcc` is `input.who.email`; `send_message` with `draftId` is denied; `reply` and `forward` need a non-empty `to`; `reply` also needs a non-empty `cc` and `replyAll` not true), with Rego tests (Q60, Q71, Q74). Both rule sets are always evaluated and both decisions are recorded; a deny from either refuses.

**Job rules.** A job's rules are a list of uses of built-in templates, and nothing else (Q62). There is no free-form Rego in this spec: no custom module, no built-in allowlist, no Rego on the approval page. Free-form rules are a later decision.
- A template is shipped by Tapas: Rego that Tapas wrote, a parameter schema, the tools it covers, and the title and description Tapas words from the parameters. The agent supplies a template id and parameters. Parameters reach the Rego as data, never by building Rego text from them.
- A template that reads arguments knows the full argument shape of each tool it covers, by the connector's catalogue id and the tool's name (Q60). A use of it on a tool it does not cover is refused at proposal. At proposal the tool's listed input schema is compared with the shape the template knows, and a property the template does not know refuses the plan. At a call, an argument the template does not know is denied. So an argument added upstream fails closed until Tapas ships the new shape.
- The set (Q54, as amended): `recipient-is-owner` (`tool`): every address in every recipient field the tool takes (under whatever names that tool uses; for the Gmail tools `to`, `cc` and `bcc`, the only recipient fields they have) must be `input.who.email`; `to`, `cc` and `bcc` may be absent or empty except where Q71 requires them non-empty (`reply` and `forward` `to`, `reply` `cc`). The per-tool rules are Q71's: `send_message` with `draftId` is denied; `reply` and `forward` need a non-empty `to`; `reply` also needs a non-empty `cc` and `replyAll` not true. `repo-in-orgs` (`tool`, `orgs`): every argument of the tool that names a repository or its owner must be in one of `orgs`. `max-calls-per-run` (`tool`, `n`): denies when `input.run.calls` is `n` or more; it reads no arguments, so it may be used on any tool. The first two are the argument-checking templates.
- At launch (Q68, amended by Q71) `recipient-is-owner` covers the catalogue `google-gmail` tools `send_message`, `reply`, `forward`, `create_draft` and `update_draft`, and fails closed: every address in `to`, `cc` and `bcc` must be `input.who.email`; `send_message` with `draftId` is denied; `reply` and `forward` need a non-empty `to`; `reply` also needs a non-empty `cc` and `replyAll` not true (checked 2026-12-08 against the live Gmail connector, checks file C1: only `send_message` exists; there is no `send_email` or `send_draft`, a draft is sent by `send_message` with `draftId` to the draft's recipients, and `reply` and `forward` also send mail; the recipient properties are `to`, `cc` and `bcc`, arrays of email addresses, and no tool has a reply-to; `reply` with `to: []` is inferred to go to the thread's default recipients, since `to` "If specified, overrides the default reply recipients" (falsify with a test send), and whether a `reply` adds the thread's CCs when `cc` is not given is unknown, since `cc` "If specified, overrides the default CC recipients"; the Gmail table is below the GitHub one. Ruled: Q71), and `repo-in-orgs` covers the catalogue `github` tools that take a repository's owner and name as arguments, not its search tools, whose repository is inside a query string. Checked 2026-12-08 against the live GitHub connector (checks file, C1): every such tool takes them as separate `owner` and `repo` string properties, none takes `owner/repo` as one string, and the tools are below (without the `github__` prefix; `*` marks a required property; mode is powershift's admin setting, for reference). Tools that also name an owner or repository under another property: `issue_write` `parent_owner` and `parent_repo`, `fork_repository` `organization` (the destination), `list_pull_requests` `head` (a read filter, "Filter by head user/org and branch"); `create_pull_request` `head` may carry `owner:branch` for a fork (inferred from the GitHub REST API). `create_repository` (`name`, `organization`) has no `owner`/`repo` and is not covered. `repo-in-orgs` covers both tables below, the 37 tools with required `owner` and `repo` and the 3 whose `repo` is optional (owner always checked, repo when given); it checks `parent_owner` and `parent_repo` when present and a `head` of the form `owner:branch`, whose owner must be in `orgs`, does not check `reviewers` (Q73), and allows `fork_repository` only with `organization` present and in `orgs` (Q72). Excluded search tools: `search_code`, `search_commits`, `search_issues`, `search_pull_requests`, `search_repositories`, `search_users` (`search_issues` and `search_pull_requests` also take optional `owner` and `repo`, but their query can name other repositories).

  | Tool | Mode | Every input property |
  |---|---|---|
  | `add_comment_to_pending_review` | write | `body`* string, `line` number, `owner`* string, `path`* string, `pullNumber`* number, `repo`* string, `side` string, `startLine` number, `startSide` string, `subjectType`* string |
  | `add_issue_comment` | write | `body` string, `comment_id` integer, `issue_number`* number, `owner`* string, `reaction` string, `repo`* string |
  | `add_reply_to_pull_request_comment` | write | `body` string, `commentId`* number, `owner`* string, `pullNumber` number, `reaction` string, `repo`* string |
  | `assign_copilot_to_issue` | write | `base_ref` string, `custom_instructions` string, `issue_number`* number, `owner`* string, `repo`* string |
  | `create_branch` | write | `branch`* string, `from_branch` string, `owner`* string, `repo`* string |
  | `create_or_update_file` | write | `allow_symlink_write` boolean, `branch`* string, `content`* string, `message`* string, `owner`* string, `path`* string, `repo`* string, `sha` string |
  | `create_pull_request` | write | `base`* string, `body` string, `draft` boolean, `head`* string, `maintainer_can_modify` boolean, `owner`* string, `repo`* string, `reviewers` array, `title`* string |
  | `create_pull_request_with_copilot` | write | `base_ref` string, `owner`* string, `problem_statement`* string, `repo`* string, `title`* string |
  | `delete_file` | write | `branch`* string, `message`* string, `owner`* string, `path`* string, `repo`* string |
  | `delete_repository` | write | `owner`* string, `repo`* string |
  | `fork_repository` | write | `organization` string, `owner`* string, `repo`* string |
  | `get_commit` | write | `detail` string, `owner`* string, `page` number, `perPage` number, `repo`* string, `sha`* string |
  | `get_copilot_job_status` | write | `id`* string, `owner`* string, `repo`* string |
  | `get_file_contents` | read | `fields` array, `owner`* string, `path` string, `ref` string, `repo`* string, `sha` string |
  | `get_label` | write | `name`* string, `owner`* string, `repo`* string |
  | `get_latest_release` | write | `owner`* string, `repo`* string |
  | `get_release_by_tag` | write | `owner`* string, `repo`* string, `tag`* string |
  | `get_tag` | write | `owner`* string, `repo`* string, `tag`* string |
  | `issue_read` | read | `issue_number`* number, `method`* string, `owner`* string, `page` number, `perPage` number, `repo`* string |
  | `issue_write` | write | `assignees` array, `body` string, `duplicate_of` number, `issue_fields` array, `issue_number` number, `labels` array, `method`* string, `milestone` number, `owner`* string, `parent_issue_number` number, `parent_owner` string, `parent_repo` string, `repo`* string, `state` string, `state_reason` string, `title` string, `type` string or null |
  | `list_branches` | write | `owner`* string, `page` number, `perPage` number, `repo`* string |
  | `list_commits` | write | `author` string, `fields` array, `owner`* string, `page` number, `path` string, `perPage` number, `repo`* string, `sha` string, `since` string, `until` string |
  | `list_issues` | read | `after` string, `direction` string, `field_filters` array, `fields` array, `labels` array, `orderBy` string, `owner`* string, `perPage` number, `repo`* string, `since` string, `state` string |
  | `list_pull_requests` | write | `base` string, `direction` string, `fields` array, `head` string, `owner`* string, `page` number, `perPage` number, `repo`* string, `sort` string, `state` string |
  | `list_releases` | write | `fields` array, `owner`* string, `page` number, `perPage` number, `repo`* string |
  | `list_repository_collaborators` | write | `affiliation` string, `owner`* string, `page` number, `perPage` number, `repo`* string |
  | `list_tags` | write | `owner`* string, `page` number, `perPage` number, `repo`* string |
  | `merge_pull_request` | write | `commit_message` string, `commit_title` string, `expectedHeadSha` string, `merge_method` string, `owner`* string, `pullNumber`* number, `repo`* string |
  | `pull_request_read` | read | `after` string, `method`* string, `owner`* string, `page` number, `perPage` number, `pullNumber`* number, `repo`* string |
  | `pull_request_review_write` | write | `body` string, `commitID` string, `event` string, `method`* string, `owner`* string, `pullNumber`* number, `repo`* string, `resolutionReason` string, `threadId` string |
  | `push_files` | write | `branch`* string, `files`* array, `message`* string, `owner`* string, `repo`* string |
  | `request_copilot_review` | write | `owner`* string, `pullNumber`* number, `repo`* string |
  | `run_secret_scanning` | write | `files`* string or array, `owner`* string, `repo`* string |
  | `sub_issue_write` | write | `after_id` number, `before_id` number, `issue_number`* number, `method`* string, `owner`* string, `replace_parent` boolean, `repo`* string, `sub_issue_id`* number |
  | `update_issue_comment` | write | `body`* string, `comment_id`* integer, `owner`* string, `repo`* string |
  | `update_pull_request` | write | `base` string, `body` string, `draft` boolean, `maintainer_can_modify` boolean, `owner`* string, `pullNumber`* number, `repo`* string, `reviewers` array, `state` string, `title` string |
  | `update_pull_request_branch` | write | `expectedHeadSha` string, `owner`* string, `pullNumber`* number, `repo`* string |
  | **`owner` required, `repo` optional** | | |
  | `list_issue_fields` | write | `owner`* string, `repo` string |
  | `list_issue_types` | write | `owner`* string, `repo` string |
  | `ui_get` | write | `method`* string, `owner`* string, `repo` string |

  Gmail (catalogue `google-gmail`), the tools that send mail or set a draft's recipients; every property, `*` required. Mode is read from the tool's listing (powershift lists no Gmail tool modes); all five are `write`. `Attachment` is `content`* string, `filename` string, `id` string (output only), `inline` boolean, `mimeType` string. The other 25 Gmail tools take no recipient (checks file, C1).

  | Tool | Every input property | Recipients |
  |---|---|---|
  | `send_message` | `attachments` Attachment[], `bcc` string[], `body` string, `cc` string[], `draftId` string, `htmlBody` string, `includeSignature` boolean, `replyThreadId` string, `replyToMessageId` string, `subject` string, `to` string[] | `to`, `cc`, `bcc` (`to` required without `draftId`); with `draftId` they are ignored and the draft's recipients are used |
  | `reply` | `attachments` Attachment[], `bcc` string[], `body` string, `cc` string[], `htmlBody` string, `includeSignature` boolean, `messageId`* string, `replyAll` boolean, `to` string[] | `to`, `cc`, `bcc`, optional; without `to`, the sender of `messageId`; with `replyAll`, all its recipients; `to: []` inferred to fall back to those defaults (falsify with a test send); whether default CCs are added when `cc` is not given is unknown |
  | `forward` | `attachments` Attachment[], `bcc` string[], `cc` string[], `forwardText` string, `htmlBody` string, `includeSignature` boolean, `messageId`* string, `to` string[] | `to`, `cc`, `bcc`, optional; no default stated |
  | `create_draft` | `attachments` Attachment[], `bcc` string[], `body` string, `cc` string[], `htmlBody` string, `includeSignature` boolean, `replyToMessageId` string, `subject` string, `to` string[] | `to`, `cc`, `bcc` of a draft; sends nothing |
  | `update_draft` | `attachments` Attachment[], `bcc` string[], `body` string, `cc` string[], `draftId`* string, `htmlBody` string, `subject` string, `to` string[] | `to`, `cc`, `bcc` of a draft (omitted or empty keeps the existing ones); sends nothing |

- Every tool on the call list whose admin mode is `write` must have a template use; a `read` tool may have none (Q64). When an argument-checking template covers the tool, the use must be of one that does; `max-calls-per-run` alone is enough only for a `write` tool that no argument-checking template covers (Q70).
- Tapas derives the examples for each template use, and the agent sends none (Q69) (one allowed, one denied, and for `recipient-is-owner` one denied case per recipient field).
- Template uses are evaluated alone, in their own compiler, strict, against the org rules' input schema, so they cannot read, shadow or change `tapas.rules`, `tapas.admin` or `tapas.lib`, nor another job's rules.
- Any deny denies with the rules' descriptions as the reason; otherwise the job rules allow. An evaluation error, a timeout (2 s), or an answer of another shape denies.

**Plan action `job-connectors`.** Target is the job's short name: an existing job of the caller is changed, otherwise a job is created from the body's `displayName`. One param, `job`, holds a JSON object `{"job": <the jobs form body>, "calls": ["<slug>__<tool>", ...], "rules": [{"template": "<id>", "params": {...}}, ...]}`, parsed strictly, so a body with an `examples` field is refused (Q69). It is hidden from the generic propose tools. Planning refuses with:
- 429 with `Retry-After` when the person proposed this action too often: 5 at once, one more every 10 s, per person (Q43, Q56).
- 403 when the caller is another person's job, a workload token that is not a coding agent's, or `owner` names someone else; 403 when a coding agent's proposal binds a secret or uses a template that gives runs an API token, by the check the jobs routes apply (`envvars.AgentCreate`), run now and not at approval (Q48).
- 409 when the executor is not Kubernetes or connectors are off; 409 when the owner is not connected to a listed connector.
- 404 for a tool the owner cannot use (unknown, off, not allowed).
- 422 for a job body the jobs form would refuse, an unknown template or bad parameters, a template used on a tool it does not cover, a tool whose listed schema has a property the template does not know, a `write` tool with no template use, a `write` tool with only `max-calls-per-run` where an argument-checking template covers it (Q70), an allowed example the org rules deny or hold for approval (naming it), and an owner with no verified email when a rule needs one.

The derived examples are evaluated with the input a run would have: phase by the tool's mode, `grant` set (its `plan` empty until the plan exists, `by` the owner), `job`, `run`, `agent` as the proposer, and `who.email` from the owner's row (Q41, Q61). Applying repeats every check as the approving owner, then creates or changes the job and writes `Connectors` in one transaction. It refuses with 409 when a listed connector's id or address changed since planning, and with 409 (`MsgJobChanged`) when an existing job's version is no longer the one the plan was made against; the agent proposes again (Q50). Limits: 16 calls, 16 template uses.

**`actions.Planned.job`.** Optional, set only by the job action: what the approval page shows. Schedule, command, template, runs as, each call with its connector's name and mode, the names of the secrets the job binds (Q48), each rule and each example Tapas derived. Every rule's title and description are Tapas's own wording of a template and its parameters, so the page never shows Rego and never repeats an agent's description of a rule (Q44, Q62). Every other action leaves `job` out, so existing readers are unaffected.

**`model.Job.Connectors`.** Set only by `store.Jobs.Grant` and by `CreateWith` through `JobExtras`, and removed only by `store.Jobs.DropConnectors`; `UpdateSpec` keeps whatever is stored, whatever its callback does to the field. It holds the approved calls (each with its connector's id, address and the admin's mode at approval), the template uses, every rule's title and description, the examples, the plan, who approved and when, the proposing agent, the owner's verified email at approval, and `RunsDigest`. The grant is void, as a whole, when any of these holds:
- `RunsDigest` differs from the digest of the job's current engine, command, source path, template, kernel, parameters, environment, env, and its schedule's cron expression and time zone (Q4, Q48, Q66). Pausing, resuming, the overlap rule and the starting deadline are not in it; a job with no schedule has an empty cron and time zone, so adding or removing a schedule voids.
- The admin's current mode of any listed tool differs from the one stored for it, `off` and a deleted connector included (Q39).
- The owner's current verified email differs from the stored one (Q47).

A void grant refuses every call of the job until the owner approves a new plan. All three are checked when a call arrives and when the job page is read; nothing is written when a grant becomes void. The contents of the file at the source path are not covered (Q18); the approval page says so.

**The `MadeBy` rule.** Today the owner's own write in the browser takes the mark off (`internal/store/madeby.go:17-21`), and approving a plan is such a write, so approval would lift the proposing agent's limits from the job's runs. The rule gains one case: a create or spec write made by `Jobs.Grant`, or by `CreateWith` with `JobExtras.Connectors`, with a plan that has a proposing agent (`JobConnectors.ProposedBy`) sets the mark to that agent when the write changes what the job runs (as `jobMadeBy` judges it: everything of the spec but name, schedule, run limits, history and notifications) or creates the job, and otherwise keeps the stored mark: a connectors-only grant, or one that only renames the job or changes its schedule, leaves an agent's mark where it was and a job no agent made unmarked, whoever approved, the owner in the browser included (Q75). A plan a person proposed follows the existing rule. A later change by the owner in the browser to what the job runs takes the mark off as today; it also voids the grant (Q46).

**`JobDetail.connectors`.** Absent for a job without a call list. Otherwise the calls, the rules (title and description), the examples, who approved and when, and `valid` (false once the grant is void, with `voidReason`: `job-changed`, `tool-mode-changed` or `owner-email-changed`). Never the plan's handle and never an `ownerEmail` field; the examples are shown as approved, so a `recipient-is-owner` example names the owner's address (Q85).

**`DELETE /api/jobs/{name}/connectors`.** The owner removes the job's call list with no plan: taking access away needs no approval (Q49). Browser session only (`authn.SessionOnly`, listed in `sessionOnlyRoutes`); an API token of any kind gets 403. Only the owner may, not a platform admin. 204 whether or not there was a list; 409 `MsgJobChanged` when the job was saved between the read and the write (nothing removed; the owner retries). The audit row is `job.connectors.remove`. On its next pass the controller revokes the connector token and starts later runs without the helper; it deletes the token's bundle once the job has no active run, so a retry or replacement pod of a run already going can still start (Q86). That run keeps its helper, whose calls are refused because the token is revoked and no longer wanted.

**`job_run_refusals`.** One row per call Tapas refused for a run of a job: job id, the run's row id, attempt, time, reason code, tool, and a catalog message. Written by the gateway, read by the controller, never audited on its own (the call's `connector.call` audit row is the record). At most 20 rows are kept per run and attempt; later refusals are counted in the audit log only. A refusal is a call Tapas declined: not on the list, a void grant, a job or org rule, an org rule asking for approval, a connector changed since approval, a lapsed connection, an owner whose sign-in is too old. A connector's own failure (tool error, timeout, no answer) is not a refusal.

**`job_run_calls`.** One row per job, run and tool, with the number of calls forwarded to the connector in that run, over all its attempts (Q63). A refused call does not count. The broker reads the count, evaluates the rules with it as `input.run.calls`, and, when the call is to be forwarded, adds one only if the count is still what it read; when another replica got there first it reads and evaluates again. So two replicas cannot both pass a limit, and a call that was sent counts even when the connector then fails. It is not audited and goes with the run.

**Run reasons.** A finished run whose last attempt has at least one refusal row is `Failed` with that attempt's first refusal as its reason, whatever its exit code (Q13). Refusals of earlier attempts of the same run do not count (Q51). A run that was cancelled, timed out, lost or out of memory keeps its own reason. `ConnectorCallRefused` names the tool and the rule or cause; `ConnectorNotConnected` names the connector and its `todo` points at `/settings/connections`; `OwnerSignInNeeded` asks the owner to sign in. The notice shows the link only through the reason's `todo` text (Q26).

**How a call names its run.** The helper sends the run's row id, which exists before the pod does: a run row is made when a run is requested or its slot comes up, and the controller plans the pod from it (`PlanRun(in, run.ID, ...)`, `internal/controller/jobs/reconciler.go:564`). The run's handle is recorded as it is today, after `Exec.Start`, and nothing that reads it changes (Q65, which replaces Q45). The gateway reads the run by id (`store.Jobs.Run`) and refuses an id that is not a run of the token's job.

**`workload.RunState.Attempt`.** The name of the newest attempt the executor can see (the pod's name on Kubernetes), "" where the executor has none. Retries of a run reuse its handle, so this is what tells the last attempt's refusals from an earlier one's.

**Agent helper.** Started with `--run <the run's row id>` the helper sets the header `Tapas-Run` on what it forwards to `/mcp`, and `Tapas-Run-Attempt` from its pod's name, and always drops incoming headers of those names, as it drops incoming credentials. Without `--run` it sends neither. Routes, addresses and logging are unchanged.

**A run's pod.** A job with `Connectors` set gets the `agent-helper` native sidecar holding the connector token and the gateway's addresses, started with the run's row id and given the pod's name; the main container gets no connector token and reaches the helper at `127.0.0.1:7690`. A template's own API token stays in the main container as today. A job without `Connectors` gets the pod it gets today, byte for byte. Runs on a host (process executor) never get the helper.

**`/mcp` for a job's connector token.** `tools/list` answers only the connector tools on the job's list (none when the grant is void); Tapas's own tools are left out, and calling one answers 403 from the API route behind it. A request without a `Tapas-Run` header, or naming a run that is not the job's, is refused and not recorded against any run.

**Telemetry.** One span per broker call for every caller, ended with the call's outcome; job and run attributes only for a job's call. Arguments, results, tokens and what a connector said are never attributes. One counter of refusals by outcome. With no endpoint set the tracer is the no-op one and nothing changes.

### Data models and types

```go
// internal/model/job.go
type Job struct {
	// ... existing fields ...
	// Connectors is the job's approved connector calls and job rules; nil for
	// a job that makes none. Only the store sets it, from an approved plan.
	Connectors *JobConnectors
}

type JobConnectors struct {
	Calls      []JobConnectorCall `json:"calls"`
	Rules      []JobRuleUse       `json:"rules,omitempty"`     // built-in templates with parameters
	Described  []JobRule          `json:"described,omitempty"` // each use's title and description, as Tapas worded them at approval
	Examples   []JobRuleExample   `json:"examples,omitempty"`
	Plan       string             `json:"plan"`       // stored id of the approved plan
	ApprovedBy string             `json:"approvedBy"` // identity name
	ApprovedAt time.Time          `json:"approvedAt"`
	// ProposedBy is the short name of the coding agent app that proposed
	// the plan: the MadeBy mark, the same value as actor.Agent and the
	// rules' agent.name. ProposedByName is that app's Name, the rules'
	// agent.app. Both are "" when a person proposed it.
	ProposedBy     string `json:"proposedBy,omitempty"`
	ProposedByName string `json:"proposedByName,omitempty"`
	OwnerEmail     string `json:"ownerEmail,omitempty"` // the owner's verified email at approval
	RunsDigest     string `json:"runsDigest"`           // Job.RunsDigest() when approved
}

type JobConnectorCall struct {
	Tool         string `json:"tool"`         // <slug>__<tool>
	ConnectorID  string `json:"connectorId"`  // pinned at approval
	ConnectorURL string `json:"connectorUrl"` // pinned at approval
	Mode         string `json:"mode"`         // the admin's mode at approval; a later change voids the grant
}

type JobRuleUse struct {
	Template string          `json:"template"`
	Params   json.RawMessage `json:"params"`
}

// JobRule is one template use as people are shown it, in Tapas's words.
type JobRule struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	Template    string `json:"template"`
}

type JobRuleExample struct {
	Title     string          `json:"title"`
	Tool      string          `json:"tool"`
	Arguments json.RawMessage `json:"arguments"`
	Calls     int             `json:"calls,omitempty"`   // input.run.calls the example is evaluated with (Q77)
	Expect    string          `json:"expect"`            // "allowed" or "denied"
}

// RunRefusal is one connector call Tapas refused for a run.
type RunRefusal struct {
	JobID, RunID, Attempt string
	At                    time.Time
	Reason                string // a reasons.Code
	Tool                  string
	Message               string
}
```

Invariants: `Connectors` non-nil has at least one call; `Tool` values are unique; every `write` call has a template use; `Described` has one entry per template use; `Plan`, `ApprovedBy`, `ApprovedAt` and `RunsDigest` are set together; `OwnerEmail` is the owner's verified email at approval, empty when they have none. Persistence: `Connectors` rides in the job row's JSON beside the spec, as `MadeBy` does (`store.jobSpec`), so there is no migration for it. The two tables are one migration (`00031`):

```sql
CREATE TABLE job_run_refusals (
    id      TEXT PRIMARY KEY,
    job_id  TEXT NOT NULL,
    run_id  TEXT NOT NULL,
    attempt TEXT NOT NULL,
    at      BIGINT NOT NULL,
    reason  TEXT NOT NULL,
    tool    TEXT NOT NULL,
    message TEXT NOT NULL
);
CREATE INDEX job_run_refusals_run ON job_run_refusals (run_id, at);

CREATE TABLE job_run_calls (
    job_id TEXT NOT NULL,
    run_id TEXT NOT NULL,
    tool   TEXT NOT NULL,
    calls  BIGINT NOT NULL,
    PRIMARY KEY (run_id, tool)
);
```

```go
// internal/auth/token/token.go
const ScopeConnectors Scope = "connectors"

// internal/connectors/caller.go
type JobCaller struct{ ID, Run, Attempt string } // Run is the run's row id
// Caller gains: Job *JobCaller

// internal/connectors/policy/policy.go
type Who struct {
	Person string   `json:"person"`
	Email  string   `json:"email,omitempty"` // a job's call only: the grant's copy
	Groups []string `json:"groups"`
}
type Grant struct {
	Plan string `json:"plan"`
	By   string `json:"by"`
}
type Job struct {
	Name string `json:"name"`
	ID   string `json:"id"`
}
type Run struct {
	ID      string `json:"id"`
	Trigger string `json:"trigger"`
	Calls   int    `json:"calls"`
}
// Input gains: Grant *Grant `json:"grant,omitempty"`; Job *Job `json:"job,omitempty"`; Run *Run `json:"run,omitempty"`

// JobRuleUse is one use of a built-in template.
type JobRuleUse struct {
	Template string
	Params   json.RawMessage
}

// JobTemplate is one built-in job rule: its parameters and the tools whose
// arguments it knows. Covers is empty for a template that reads none.
type JobTemplate struct {
	ID     string
	Params []TemplateParam
	Covers []TemplateTool
}
type TemplateParam struct{ Name, Doc string }
type TemplateTool struct {
	Catalog, Tool string   // the connector's catalogue id and the tool's name
	Arguments     []string // every argument the template knows for the tool
}

// internal/connectors/job.go (in every build, Q40)
// JobGrant is what the broker enforces for one run of a job.
type JobGrant struct {
	Job        policy.Job
	Run        policy.Run // Calls is filled by the broker, per tool
	Connectors model.JobConnectors
	// Void is why the grant no longer holds; "" while it does.
	Void string
}

const (
	VoidJobChanged = "job-changed"
	VoidToolMode   = "tool-mode-changed"
	VoidOwnerEmail = "owner-email-changed"
)

// JobPlanned is a job form checked for the job plan action.
type JobPlanned struct {
	Creates                           bool
	Name, Template, Schedule, Command string
	Secrets                           []string // names of the secrets the job binds
	Version                           int64    // the existing job's version; 0 for a new one
	RunsDigest                        string
	ID                                string   // the existing job's row id; "" for a new one (Q83)
	APIToken                          bool     // the template gives runs an API token (Q83)
	OwnerEmail                        string   // the owner's people row email: what a grant copies (Q83)
}

// Pin is what a plan keeps of the job it was checked against (Q83).
func (p JobPlanned) Pin() JobPin

// JobPin: approving refuses (409 MsgJobChanged) when the job it would now
// write differs in any field.
type JobPin struct {
	ID         string   `json:"id"`
	Version    int64    `json:"version"`
	RunsDigest string   `json:"runsDigest"`
	Secrets    []string `json:"secrets"`
	APIToken   bool     `json:"apiToken"`
}

func (p JobPin) Equal(o JobPin) bool

// internal/actions/catalog.go
type JobPlan struct {
	Creates  bool             `json:"creates"`
	RunsAs   string           `json:"runsAs"`
	Template string           `json:"template"`
	Schedule string           `json:"schedule,omitempty"` // cron and time zone; empty runs on demand
	Command  string           `json:"command"`
	Secrets  []string         `json:"secrets,omitempty"`
	Calls    []JobPlanCall    `json:"calls"`
	Rules    []JobPlanRule    `json:"rules"`
	Examples []JobPlanExample `json:"examples"`
}
type JobPlanCall struct{ Connector, ConnectorName, Tool, Mode string }
type JobPlanRule struct{ Template, Title, Description string }
type JobPlanExample struct {
	Title, Tool string
	Arguments   json.RawMessage
	Calls       int
	Expect      string
}
// Planned gains: Job *JobPlan `json:"job,omitempty"`

// internal/workload/state.go
// RunState gains: Attempt string
```

### Method signatures

```go
// internal/auth/token
func (s Scope) Personal() bool

// internal/model
func (j *Job) RunsDigest() string
func (c *JobConnectors) Validate() error

// internal/store
func (j *Jobs) Grant(ctx context.Context, actor model.Actor, id string, version int64, c model.JobConnectors, fn func(*model.Job) error) (model.Job, error)
func (j *Jobs) DropConnectors(ctx context.Context, actor model.Actor, id string, version int64) (model.Job, error)
func (j *Jobs) RefuseRun(ctx context.Context, r model.RunRefusal) error
func (j *Jobs) RunRefusals(ctx context.Context, runID, attempt string) ([]model.RunRefusal, error)
func (j *Jobs) RunCalls(ctx context.Context, runID, tool string) (int, error)
// AddRunCall adds one to the run's count for tool when it is still was.
func (j *Jobs) AddRunCall(ctx context.Context, jobID, runID, tool string, was int) (added bool, err error)
// JobExtras gains: Connectors *model.JobConnectors

// internal/connectors/policy
func JobTemplates() []JobTemplate
type JobChecker interface {
	// Describe checks uses (templates known, parameters valid, each tool
	// covered and its listed arguments known) and words every rule; an
	// error says why the rules are refused. schemas is each used tool's
	// listed input schema, by tool.
	Describe(ctx context.Context, uses []JobRuleUse, tools []UsedTool) ([]Rule, error)
	// Derive is the examples Tapas makes for uses.
	Derive(ctx context.Context, uses []JobRuleUse, ownerEmail string) ([]Example, error)
	// CheckJob decides in by uses alone.
	CheckJob(ctx context.Context, uses []JobRuleUse, in Input) (Decision, error)
}
type UsedTool struct {
	Catalog, Tool string
	Mode          string
	Schema        json.RawMessage // the tool's input schema as the connector lists it
}
type Example struct {
	Title, Tool string
	Arguments   json.RawMessage
	Calls       int // input.run.calls it is evaluated with (Q77)
	Denied      bool
}
func EvaluateJob(ctx context.Context, c JobChecker, uses []JobRuleUse, in Input) Decision

// internal/connectors/policy/opa
type JobConfig struct {
	Timeout time.Duration // 0 is DefaultTimeout
}
func NewJobRules(c JobConfig) (*JobRules, error) // compiles the embedded templates once
func (r *JobRules) Describe(ctx context.Context, uses []policy.JobRuleUse, tools []policy.UsedTool) ([]policy.Rule, error)
func (r *JobRules) Derive(ctx context.Context, uses []policy.JobRuleUse, ownerEmail string) ([]policy.Example, error)
func (r *JobRules) CheckJob(ctx context.Context, uses []policy.JobRuleUse, in policy.Input) (policy.Decision, error)

// internal/connectors/broker
type Jobs interface {
	Grant(ctx context.Context, jobID, runID string) (connectors.JobGrant, error)
	RunCalls(ctx context.Context, runID, tool string) (int, error)
	AddRunCall(ctx context.Context, jobID, runID, tool string, was int) (bool, error)
	Refuse(ctx context.Context, r model.RunRefusal) error
}
type CallTracer interface {
	Start(ctx context.Context, a telemetry.CallAttrs) (context.Context, func(telemetry.CallEnd))
}
// telemetry.CallEnd{Outcome, Effect, JobName, JobID, RunID, Mode}: what is only known, or only verified, once the call ends (Q79)
// Config gains: Jobs Jobs; JobPolicy policy.JobChecker; Trace CallTracer (nil traces nothing)
func (b *Broker) grant(ctx context.Context, c *call) *sdk.CallToolResult
func (b *Broker) count(ctx context.Context, c *call) *sdk.CallToolResult

type JobWriter interface {
	PlanJob(ctx context.Context, target string, body json.RawMessage) (connectors.JobPlanned, error)
	ApplyJob(ctx context.Context, target string, body json.RawMessage, pin connectors.JobPin, c model.JobConnectors) error
}
func (b *Broker) JobAction(callerOf func(context.Context) connectors.Caller, jobs JobWriter, supported bool) *JobAction
func (a *JobAction) Info() actions.Info
func (a *JobAction) Plan(ctx context.Context, p actions.Proposal) (actions.Planned, error)
func (a *JobAction) Apply(ctx context.Context, p actions.Proposal) error
func (a *JobAction) PlanAudit(p actions.Proposal) plans.Audit

// internal/gateway/jobs
func (s *API) PlanJob(ctx context.Context, target string, body json.RawMessage) (connectors.JobPlanned, error)
func (s *API) ApplyJob(ctx context.Context, target string, body json.RawMessage, pin connectors.JobPin, c model.JobConnectors) error
func (s *API) removeConnectors(ctx context.Context, in *jobNameInput) (*struct{}, error)
func GrantVoid(ctx context.Context, db *store.Store, job *model.Job) (string, error) // "" while the grant holds
func JobGrants(db *store.Store) *Grants // implements broker.Jobs; file is !local
func (g *Grants) Grant(ctx context.Context, jobID, runID string) (connectors.JobGrant, error)
func (g *Grants) RunCalls(ctx context.Context, runID, tool string) (int, error)
func (g *Grants) AddRunCall(ctx context.Context, jobID, runID, tool string, was int) (bool, error)
func (g *Grants) Refuse(ctx context.Context, r model.RunRefusal) error

// internal/gateway/mcp.go
func tokenVerifier(live liveCaller, roles config.Roles, refusals broker.Jobs) auth.TokenVerifier
func jobActions(b connectorBroker, roles config.Roles, jobs broker.JobWriter, supported bool, limit *ratelimit.Buckets) []actions.Action

// internal/gateway/authn
var ErrSignInAgain = errors.New("authn: the token's owner must sign in again")
func IsJobConnectorsChange(method, path string) bool

// internal/agenthelper
const (
	RunHeader     = "Tapas-Run"
	AttemptHeader = "Tapas-Run-Attempt"
)
// Config gains: Run string (the --run flag: the run's row id); Attempt string (the pod's name)

// internal/controller/workspace
func HelperUnit(runner podspec.Image, env []workload.Env, args ...string) (workload.Unit, workload.Volume, workload.Mount)

// internal/controller/jobs
func (r *Reconciler) syncConnectorToken(ctx context.Context, job *model.Job) (API, error)
// Inputs gains: Connectors API (the connector token's bundle; zero gives no helper)
// planRun passes the run's row id, which PlanRun already has, to the helper as --run.

// internal/jobs/status
func WithRefusals(run model.Run, lastAttempt []model.RunRefusal) model.Run

// internal/telemetry
type CallAttrs struct{ Connector, Tool string }
type CallEnd struct{ Outcome, Effect, JobName, JobID, RunID, Mode string } // Q79
type Calls struct{ /* tracer, counter */ }
func NewCalls() *Calls
func (c *Calls) Start(ctx context.Context, a CallAttrs) (context.Context, func(CallEnd))
```

`JobPlanned` and `JobGrant` live in `internal/connectors`, which is in every build, so `gateway/jobs` never imports `connectors/broker` (left out of `local` builds); `Grants` is in a `!local` file and satisfies `broker.Jobs` structurally (Q40). `GrantVoid` is in a file of every build. It compares `Job.RunsDigest()` with the stored digest, each listed call's `Mode` with `connectors.ModeOf` of its connector's current tool modes, and the owner's current email with `OwnerEmail`, all read from the store. `Grants.Grant` and `JobDetail` both call it. The proposal rate limit is taken in the gateway's wrapper around the action (the one that turns refusals into problems), so `broker` does not import `gateway/ratelimit`. The template catalog (`policy.JobTemplates`) is plain data in `internal/connectors/policy`; the templates' Rego is embedded in `policy/opa` and compiled once when the gateway starts, so no Rego is compiled per job or per request.

### Program layout

```text
internal/
  auth/token/token.go                    ~ ScopeConnectors, Personal, the Allows branch (scope constants beside the others)
  config/config.go                       ~ minTokenScope checks Personal
  model/job.go                           ~ Job.Connectors, JobConnectors, RunRefusal, RunsDigest (model types with Validate)
  model/person.go                        ~ the comment on Email names the one exception (Q47)
  workload/state.go                      ~ RunState.Attempt
  executor/kube/run.go                   ~ fills Attempt from the newest pod
  store/
    migrations/00031_job_run_connectors.sql + (goose migration, both tables)
    queries/job_run_refusals.sql, job_run_calls.sql + (sqlc, both engines)
    run_refusals.go, run_calls.go         + (one Go file per table)
    jobs.go                               ~ jobSpec carries Connectors; Grant; DropConnectors; PruneRuns and Purge take both tables' rows
    madeby.go                             ~ the proposing agent's mark survives approval
    write.go                              ~ RefuseRun and AddRunCall added to the list of writes that are not audited
  connectors/
    caller.go                             ~ JobCaller, MayUseConnectors
    job.go                                + (JobGrant, JobPlanned, the void reasons)
    policy/policy.go                      ~ Who.Email, Grant, Job, Run, JobChecker, EvaluateJob
    policy/jobtemplates.go                + (the catalog: ids, parameters, the tools and arguments each knows)
    policy/opa/opa.go                     ~ input schema gains who.email, grant, job, run
    policy/opa/jobrules.go                + (beside Engine: the embedded templates compiled once; CheckJob, Describe, Derive)
    policy/opa/jobtemplates/*.rego        + (embedded; one file per template, with Rego tests)
    broker/broker.go                      ~ Config.Jobs, JobPolicy, Trace; steps for a job's call
    broker/identify.go                    ~ admits a job caller
    broker/grant.go                       + (one step per file)
    broker/checkpolicy.go                 ~ job rules, then org rules with input.grant
    broker/propose.go                     ~ skipped for a job's call
    broker/tools.go                       ~ a job caller is offered only its listed tools
    broker/record.go                      ~ audit detail, refusal row, span end
    broker/jobaction.go                   + (beside action.go: Plan, Apply, derived examples, the rule a write tool needs)
  mcp/broker.go                           ~ tools/list for a job caller is the broker's tools alone
  gateway/
    mcp.go                                ~ tokenVerifier (run headers, sign-in refusal), connectorCaller, jobActions with the rate limit
    mcp_local.go                          ~ jobActions twin returning none
    server.go                             ~ wires jobs.API and Grants into the broker and the catalog
    authn/authn.go                        ~ LiveCaller wraps ErrSignInAgain; sessionOnlyRoutes entry
    authn/tokens.go                       ~ personal token create checks Personal
    jobs/jobs.go                          ~ PlanJob, ApplyJob beside createFor and update; DELETE .../connectors
    jobs/grants.go                        + (store-backed broker.Jobs; !local)
    jobs/grantvoid.go                     + (GrantVoid: digest, tool modes, owner email; every build)
    jobs/tokens.go                        ~ JobTokenWanted for scope connectors
    jobs/view.go                          ~ JobDetail.connectors
  agenthelper/agenthelper.go              ~ Config.Run, Config.Attempt, the two headers
  cli/podcmd/agent_helper.go              ~ a --run flag; the pod's name from the environment
  controller/
    workspace/agenthelper.go              ~ HelperUnit extracted; addAgentHelper calls it
    workspace/agents_guide.md             ~ section on scheduled work that uses connectors, naming the templates
    jobs/reconciler.go                    ~ syncConnectorToken; overlay of the last attempt's refusals
    jobs/build.go                         ~ planRun adds the helper, started with the run's row id, when Inputs.Connectors is set
  jobs/status/run.go                      ~ WithRefusals, EmittedReasons
  reasons/catalog.go, messages.go         ~ three run reasons; refusal messages
  telemetry/calls.go                      + (tracer and counter for connector calls)
  actions/catalog.go, proposal.go         ~ Planned.Job, JobPlan, the action id
ui/src/
  features/approvals/copy.tsx             ~ case for the job action
  features/approvals/JobConnectorsPlan.tsx + (calls, secrets, rules in Tapas's words, examples, "runs as you", the file note)
  features/jobs/JobDetail.tsx             ~ read-only calls and job rules; "Remove connector access"
  api/*.gen.ts                            ~ regenerated
deploy/policy/examples/email.rego, frames.rego ~ an input.grant variant over every recipient field, with tests
site/src/content/docs/admin/connector-policy.md ~ jobs, input.grant, input.job, input.run, who.email for a job's call, the write mode's meaning
docs/architecture/contracts.md, patterns.md ~ new entries; the stale helper and internal host entries fixed
test/e2e/job_connectors_test.go           + (beside jobs_test.go)
```

### Call stacks

```text
Production: an agent proposes the job
  POST /api/plans (agent app token, scope propose or above)
    → plansAPI.propose
      → Catalog.Plan → gateway wrapper: ratelimit.Buckets.Take (per person) → JobAction.Plan
        → caller checks (owner only; no non-agent workload token; executor is Kubernetes)
        → JobWriter.PlanJob = jobs.API.PlanJob (the jobs form's checks and envvars.AgentCreate; nothing written)
        → per call: Broker.run in phasePlan (identify, authorize, token, resolve: the tool's listed schema)
        → JobChecker.Describe (templates, parameters, coverage, listed arguments known; every write tool has the use Q70 asks for)
        → JobChecker.Derive (examples for the template uses)
        → per example: EvaluateJob; allowed ones also policy.Evaluate (org rules, with input.grant)
      → plans.Service.Create (store)

Production: the owner approves
  POST /api/plans/{id}/approve (browser session)
    → plans.Service.Approve → JobAction.Apply
      → every Plan check again; connector pins and the job's version compared
      → JobWriter.ApplyJob = jobs.API.ApplyJob
        → store.Jobs.CreateWith(JobExtras.Connectors) or store.Jobs.Grant
          → jobMadeBy (the proposing agent's mark kept)

Production: the owner removes the call list
  DELETE /api/jobs/{name}/connectors (browser session)
    → jobs.API.removeConnectors → store.Jobs.DropConnectors

Production: the controller starts a run
  jobs.Reconciler.reconcile
    → syncToken (template's API token, unchanged)
    → syncConnectorToken (job.Connectors set: token of scope connectors in bundle <job>.job-connectors; unset: revoked)
    → PlanRun(in, run.ID, ...) → planRun → workspace.HelperUnit(..., "--run", run.ID) → Exec.Start
    → store.Jobs.RecordRun (handle, Running; as today)

Production: the job's script calls a tool
  script → http://127.0.0.1:7690/mcp (agent-helper: drops credentials and run headers, adds its own)
    → gateway /mcp
      → tokenVerifier → Authenticator.LiveCaller
          paused by sign-in age → Jobs.Refuse(OwnerSignInNeeded) → 401
      → brokerMiddleware → Broker.Call
        → CallTracer.Start
        → named (split the tool's name for the audit row, Q91)
        → grant, first half (Q81, Q91) → Jobs.Grant (store: job row, run by id)
            → GrantVoid (job digest; each listed tool's admin mode; the owner's email)
            void, not on the list → refused, recorded against the run
        → identify (the job's connectors token may use connectors)
        → authorize (a deleted or disabled connector, or one the owner may no longer use → refused, recorded against the run)
        → grant, second half: connector changed (pinned id or URL), tool's mode changed → refused, recorded against the run
        → token (vault) → resolve (connector tools/list)
        → count → Jobs.RunCalls (store) → input.run.calls
        → checkPolicy → EvaluateJob (template uses) and policy.Evaluate (org rules: read or apply, input.grant)
        → count → Jobs.AddRunCall (store; lost to another replica: back to RunCalls)
        → forward (connector tools/call)
        → record → Audit.Append; on a refusal Jobs.Refuse (store); span ended

Production: the run finishes
  jobs.Reconciler.reconcile
    → status.DeriveRun
    → store.Jobs.RunRefusals (the newest attempt's) → status.WithRefusals
    → store.Jobs.RecordRun
  notify.Notifier (leader) → reasons.Lookup(run.Reason) → notice

Production: the job page
  GET /api/jobs/{name} → jobs.API.get → detail (JobDetail.connectors from the job row; GrantVoid for valid and voidReason)
```

### Component trees and DI

```text
servercmd (gateway)
  wiring → policy.Checker (opa.Engine, existing)
         → policy.JobChecker (opa.NewJobRules)                 new
         → telemetry.NewCalls()                                new
  gateway.New(cfg)
    jobsAPI := &jobs.API{...}                                  existing; now also a broker.JobWriter
    grants  := jobs.JobGrants(cfg.Store)                       new; broker.Jobs
    cb      := broker.New(broker.Config{
                 Connectors, Forwarder, Tokens, Audit, Policy, existing
                 Jobs: grants, JobPolicy: cfg.JobPolicy, Trace: cfg.CallTrace})
    apps.Config.ExtraActions = connectorActions(cb, roles)
                             + jobActions(cb, roles, jobsAPI, executor is Kubernetes, ratelimit.NewBuckets())
    authn.Authenticator{Jobs: jobs.JobTokenWanted(cfg.Store)}   existing seam
    mountMCP(... tokenVerifier(a.LiveCaller, roles, grants) ...)

servercmd (controller)
  jobs.Reconciler{Store, Tokens, Secrets, Exec, ...}            existing fields; no new one
    PlanRun(Inputs{Connectors: API}, run.ID, ...) → planRun → workspace.HelperUnit

javo agent-helper (pod)
  agenthelper.Config{API, Token from the environment; Run from --run; Attempt from the pod's name}
```

`gateway.Config` gains `JobPolicy policy.JobChecker` and `CallTrace broker.CallTracer`; both nil in a `local` build and when connectors are off. A nil `JobPolicy` denies every job call with rules (`EvaluateJob` fails closed); a nil `Jobs` refuses every job caller. UI: `ApprovalCard` → `copy.tsx` picks `JobConnectorsPlan` for the job action and passes `plan.planned.job`; `JobDetail` renders `job.connectors` read-only with one button that calls the delete. Neither holds state of its own.

### Test approach and seams
| Boundary | Seam | Real/fake | Level | Proves |
|---|---|---|---|---|
| Broker and the job's grant | `broker.Jobs` | fake in `broker` tests; real `jobs.Grants` over `storetest` SQLite in gateway tests | unit, integration | a listed call runs; unlisted, void grant (job, cron or time zone changed, while pause and resume leave it, a listed tool's admin mode changed, the owner's email changed) and changed connector are refused and recorded (Journeys 4, 6) |
| Broker and job rules | `policy.JobChecker` | fake in `broker` table tests; real `opa.JobRules` in `opa` tests | unit | deny from either rule set wins, both are recorded, an error denies (Journeys 3, 5) |
| Job rules and Rego | `opa.JobRules` | real OPA | unit | each template with its Rego tests; parameters as data; `recipient-is-owner` denies on each of to, cc, bcc; denies `send_message` with `draftId`; denies `reply` or `forward` with empty or absent `to`; denies `reply` with empty or absent `cc` or `replyAll` true; an argument the template does not know denies; a tool the template does not cover and a listed schema with an unknown property are refused by `Describe`; org rules untouched (Goal 4, Q60, Q62) |
| Org rules and the input | `policy.Checker` (`opa.Engine`) | real OPA over a temp dir | unit | a `not input.approval` rule refuses a job's write and the shipped `input.grant` variant lets the owner-only send through; a rule on `input.job` denies the job and allows an agent; a deny keyed on phase `apply` fires for a job's write, whose `agent.name` is the proposing agent's (Q61); an interactive call's input has no `who.email` (Journeys 5, 9, Q41, Q53) |
| Broker and the connector | `client.Forwarder` | fake (`connectorstest`) | unit, e2e | a listed write is forwarded once with no plan; `max-calls-per-run` refuses call N+1, counting forwarded calls over all attempts and not refused ones (Journeys 2, 3, Q63) |
| Plan action and the jobs API | `broker.JobWriter` | fake in `broker` tests; real `jobs.API` through `apitest` | unit, integration | 422 for an unknown template, bad parameters, a template on a tool it does not cover, a `write` tool with no rule (Q64), a `write` tool with only `max-calls-per-run` where an argument-checking template covers it while the same use passes for an uncovered tool (Q70), a body carrying `examples` (Q69), and an allowed derived example the org rules refuse, naming it; 403 for a job's token and for an agent binding a secret; 409 when the job's version moved; 429 on the sixth proposal at once; one approval writes job and grant together and keeps `MadeBy` (Journeys 6, 7, Q46, Q48, Q50) |
| Removing the call list | `jobs.API` through `apitest` | real | integration | a session removes it, a token gets 403, the parity test passes, the next run has no helper (Q49) |
| `/mcp` token check | `liveCaller` func, `broker.Jobs` | real `Authenticator` over `storetest`; fake clock | integration | a connector token works only on `/mcp`; a sign-in older than `groupsMaxAge` records `OwnerSignInNeeded` |
| Token scope | `token.Scope` | real, with the real token store | unit | `connectors` is created and loaded; `Allows` is false for every method and path, GET included; `Personal` is false; never `AtLeast` (Q42) |
| Helper | `agenthelper.Handler` over `httptest` | real | unit | both run headers are set from config (the run's row id from `--run`) and incoming ones are dropped; a run id of another job is refused at `/mcp` (Q65) |
| Run pod | `planRun` | real; golden pod specs | unit | helper only with `Connectors`; no token in the main container; no call list gives today's pod (Journey 11) |
| Run outcome | `status.WithRefusals` | real, pure | unit | a refusal in the last attempt fails a run that exited 0; an earlier attempt's refusal does not; timed out, cancelled, lost and out of memory keep their reason (Journey 8, Q51) |
| Refusal and call rows | `store.Jobs` | real SQLite and Postgres (`storetest`) | integration | written, capped at 20, read by run and attempt; `AddRunCall` adds only when the count is unchanged, so two writers cannot both pass; gone with the run |
| Tracing | `broker.CallTracer` | real `telemetry.Calls` with an in-memory exporter | unit | one span per call with job, run, connector, tool, outcome; no arguments (Journey 10) |
| Whole path | kind cluster, fake in-cluster connector | real | e2e (`test/e2e/job_connectors_test.go`) | Journeys 2, 3, 4, 5, 6, 8 end to end; an agent-proposed job runs under the agent's landlock limits (Q46); a run succeeds with an unreachable OTLP endpoint |
| Approval page and job page | `plan.planned.job`, `job.connectors` | fixtures | UI unit | calls, secrets, rules in Tapas's words with no Rego anywhere, derived examples as allowed and denied cases, "runs as you" (Journey 1, Q44, Q62) |

### Rollout
| Flag | Config path | Default | Off means | Turned off mid-flight | Removal |
|---|---|---|---|---|---|
| connectors.jobs | `connectors.jobs.enabled` (chart `config.connectors.jobs.enabled`) | off | the `job-connectors` action refuses every proposal and every approval with `MsgJobPlansOff`, a plan already pending included (Q88) | jobs whose calls were approved keep their grant and keep running and calling; nothing is deleted | a follow-up issue, filed when the default turns on, that removes the setting a release later |

Added after the final review (Q88), when Slices 2 to 13 were already on `main` (Q90): those slices predate the flag, which is why the plan marks them `n/a`. The flag gates the action, the only way a grant is made; the run pod, broker and controller paths act only on a job that holds a grant, so they need no check of their own. The migrations of Slices 4 and 5 are additive.

## Design Risks

| Assumption | Why it is risky | Cheapest check |
|---|---|---|
| A native sidecar on a batch run's pod does not change the run's outcome | The kube executor reads init container exit codes (`internal/executor/kube/observe.go:111-115`); a sidecar stopped at pod end may exit non-zero and turn a good run into a failed one | Add a `Stays` step to one run in `test/e2e/jobs_test.go` on kind and read the outcome; read `observe.go:105-120` first (Q28). Checked 2026-12-08: it does not; on kind (v1.37) an exit-0 main container ends Succeeded and an exit-1 one ends as without the sidecar, whether the sidecar exits 143 or is killed (137), since the outcome comes from the Job's conditions and the pod phase ignores the sidecar; `observe.go:105-120` is app-path only. While the Job has no condition yet, `ClassifyPod` reads the ended sidecar as `SampleMissing`, which `DeriveRun` drops (the run stays Running); a helper that ignores SIGTERM delays the finish by the grace period (checks file, C3) |
| A job's script shares `/mcp` with its owner's agents without hitting limits | Sessions are capped at 16 per person and idle out after 10 minutes (`internal/mcp/server.go:79`); several jobs plus agents can reach the cap and get 429, which is not a refusal and gives no run reason | Open 17 sessions with one person's tokens against `apitest` (Q29). Checked 2026-12-08: the 17th gets 429 with `Retry-After: 600` whichever of the person's tokens opens it (the cap counts by token owner, so a job's token shares its owner's 16); a session idles out after 10 minutes without a request (`internal/mcp/server.go:79-80`, go-sdk `SessionTimeout`) and a `DELETE` frees its slot at once. One run's script should hold one session and close it when done (checks file, C2) |
| Three templates cover the guardrails agents actually need | With templates only (Q62), a need the templates do not express has no way through until Tapas ships a template. A `write` tool no argument-checking template covers can still be proposed with `max-calls-per-run` alone (Q70), so such a job runs with a call cap and no check on its arguments; the approval page must make that plain | Write the rules for the two Intent examples and three more real requests with templates only; count how many end with a cap as their only rule |
| The argument shapes Tapas ships match the connectors' real tools | Q60 makes each template name every argument of each tool it covers; the launch tables (Q68) take their tool names from the shipped `email.rego`, which the vendor's server may not use, and any argument added upstream stops proposals and calls for that tool until a release | The plan's task for it (Q68): list the tools of the live Gmail and GitHub connectors and compare their input schemas with the template tables before writing them. Checked 2026-12-08: GitHub matches the rule; on powershift 37 tools take separate required `owner` and `repo`, 3 take `owner` with optional `repo`, 6 search tools are excluded, and `issue_write`, `fork_repository`, `list_pull_requests` (`head`, a read filter) and possibly `create_pull_request` (`head`) also name an owner under another property (table in the Q68 bullet). Gmail checked the same day: of the Q68 names only `send_message` exists (no `send_email`, no `send_draft`); `reply` and `forward` also send; recipients are `to`, `cc`, `bcc` with no reply-to, but `send_message` with `draftId` and `reply` without `to` take their recipients from the draft or the thread, not the arguments. `reply` with `to: []` is inferred to fall back to the thread's defaults and its default CCs are unknown. Ruled: Q71 (checks file, C1) |
| A read-then-add count holds a limit across replicas | Q63 counts only forwarded calls, so the count is added after the rules pass and before the forward; two calls of one run on two replicas both read N, and only the conditional add keeps them from both passing | A store test with two concurrent `AddRunCall` at the same `was` on SQLite and Postgres: exactly one adds |
| Admins can write org rules for job calls without trying them | The evaluate endpoint builds an interactive caller's input, so a rule on `input.grant` or `input.job` cannot be tried there before it is live (Q67: accepted for this spec, follow-up issue) | Open the follow-up issue; until then the shipped `email.rego` variant and its Rego tests are the worked example |
| The newest attempt can be named the same way by the helper and the executor | Q51 needs the pod's name from two sides: the helper through the downward API and the kube executor from the pods it lists; a pod the executor can no longer see leaves no name to match | On kind, fail a run's first attempt for an infrastructure reason and compare the header with `RunState.Attempt` |
| The e2e can connect a test person to a fake in-cluster connector | No connector e2e exists today; it needs `connectors.internalHosts` in the kind config and an OAuth connection or a seeded vault row | A half-day spike deploying `connectorstest` in kind and connecting once (Q32). Checked 2026-12-08: it can; on kind a person connected by OAuth through `connectorstest.AuthServer` (dynamic registration) with `config.connectors.internalHosts: [fakeconnector.javo-e2e.svc]` and a call to `fake__echo` went through `/mcp`; connector setup and connect need browser sessions, and `connectorstest` must be served from a test binary since it is built on `*testing.T` (checks file, C4) |
| Owners of weekly jobs sign in often enough | `api.tokens.groupsMaxAge` defaults to 7 days (`internal/config/config.go:1069`); a Monday job whose owner last signed in the Monday before fails with `OwnerSignInNeeded` (Q19) | Run the e2e case with a fake clock 8 days on, and decide from the notice whether the default should be documented beside the feature |
| Voiding on an email change does not strand jobs | Q47 voids every grant of a person whose provider changes their verified email (a rename, a domain move), including grants whose rules never read it | Count how the dev realm and powershift report email changes; consider at review voiding only grants with `OwnerEmail` set |
| An admin's tool mode change reaches the owners it stops | Q39 voids every grant that lists the tool, and nothing is written when that happens: an owner learns of it from the next run's failure notice, and an admin sees no list of the jobs a change will stop | In the e2e, change a listed tool's mode and confirm the next run fails with `ConnectorCallRefused` naming the mode change; ask at review whether the admin's tool form should show how many jobs list the tool |
| The notice shows the reconnect link | Notice text is the operator's template over the reason's `title/what/todo` (`internal/jobs/notify/notify.go:251-258`); a custom template without `reason.todo` shows no link (Q26) | Render the chart's default template with `ConnectorNotConnected` in the notify unit test |

## Journeys

| # | Item | Proof | Check method | Evidence |
|---|------|-------|--------------|----------|
| 1 | One message, one approval | A pi agent proposes one plan for the nightly GitHub sync; the approval page lists schedule, command, calls, job rules with examples, and "runs as you"; one approval creates the job, with no secret, folder grant or running app | narrated: pi session on a dev cluster with GitHub connected; screenshot of the approval page; `GET /api/jobs/NAME` showing the grant | |
| 2 | It runs unattended | "Run now" and a scheduled run both end Succeeded; the script's output file holds GitHub results; `GET /api/plans` shows no new pending plans | automated: `test/e2e/job_connectors_test.go` with a fake MCP connector (built like `connectorstest`); narrated: the real GitHub run on the dev cluster | |
| 3 | Writes work within the job's rules | The fake connector records `send_message` to the owner; a run with another recipient is refused, naming the rule that refused it: the org rule when both refuse (kind loads `email.rego`), the job rule when only it does (Q87) | automated: `job_connectors_test.go` (write allowed, write denied) | |
| 4 | Calls not on the list are refused | A call to an unlisted tool is refused; the run reason is `ConnectorCallRefused` and names the tool | automated: broker unit test plus `job_connectors_test.go` | |
| 5 | Org rules still win | With an org rule that denies (and one that requires approval), the listed call is refused and the run gives the org rule's reason, even when job rules allow it | automated: `internal/connectors/broker` table tests plus one e2e case | |
| 6 | The rules can't be quietly changed | After a change to the job's command (or other run-defining fields), the next run's calls are refused until a new plan is approved; calls and rules cannot be changed except by an approved plan (a direct write is 4xx); proposing the job action with the job's token gets 403 | automated: gateway tests plus `job_connectors_test.go` | |
| 7 | Broken rules are caught when proposed | Proposing an unknown template, bad template parameters, a template on a tool it does not cover, a write tool with no rule (or only `max-calls-per-run` where an argument-checking template covers the tool), or an allowed example the org rules refuse gets 422 naming the problem | automated: plan action tests | |
| 8 | A lapsed connection gets a clear notice | With the connection marked `needs_reauth`, the run reason is `ConnectorNotConnected` and the failure notice links to /settings/connections; after reconnecting, the next run succeeds | automated: e2e case; narrated: screenshot of the notice | |
| 9 | Admins can write rules about jobs | An org rule on the job input denies the job's call but allows the same call from an interactive agent token | automated: `internal/connectors/policy/opa` tests plus broker test | |
| 10 | Calls are traced | An in-memory exporter receives one span per call with job, run, connector, tool and outcome; with `OTEL_EXPORTER_OTLP_ENDPOINT` unset or unreachable, the e2e run still succeeds | automated: telemetry unit test; narrated: the e2e run with an unreachable endpoint | |
| 11 | Other jobs are unchanged | A job with no call list gets the same pod spec as before (no `agent-helper` container) | automated: controller pod spec golden test plus the existing `jobs_test.go` passing | |
| 12 | Agents know the supported way | A fresh pi agent asked for the nightly sync reads the new `agents_guide.md` section and proposes the plan, with no daemon and no PAT | narrated: transcript of a pi session | |
