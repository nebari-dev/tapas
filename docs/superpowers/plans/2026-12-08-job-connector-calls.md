# Jobs that make approved connector calls Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A person approves one plan, proposed by their coding agent, that creates a Kubernetes job together with the connector calls it may make and built-in job rules that guard them; the job's runs then make those calls through an agent helper sidecar with no further approval, and every refusal fails the run with a specific reason.

**Architecture:** A new token scope `connectors`, minted by the jobs controller for a job with a call list, lives only in an `agent-helper` native sidecar on the run's pod; the helper forwards `/mcp` with the run's row id. The connector broker gains a grant step (call list, void checks), a call-count step, and job rules (three built-in Rego templates compiled once in `policy/opa`) evaluated beside the org rules, which now see `input.grant`, `input.job`, `input.run` and, for a job's call only, `input.who.email`. A plan action `job-connectors` writes the job and its grant in one approval; refusals land in `job_run_refusals`, which the controller overlays on the run's derived outcome.

**Tech Stack:** Go (module `github.com/nebari-dev/javo`), goose + sqlc on SQLite and Postgres, OPA (embedded, already in `go.mod`), go-sdk (MCP), huma, OpenTelemetry Go v1.47.0 (already in `go.mod`), React + vitest, Astro docs site, kind e2e (`go test -tags e2e`).

**Spec:** `docs/superpowers/specs/2026-12-04-job-connector-calls-design.md`. Executors read the spec beside this plan. Where a task says "the spec's test row X", that row of the spec's "Test approach and seams" table is the test list and its assertions; where it names a type or signature, the spec's "Data models and types" or "Method signatures" block is the exact source, and the paragraph under "Component contracts" with that contract's name is the behaviour. `Qn` is a row of the spec's "Architect Questions".

## Journeys

Copied verbatim from the spec.

| # | Item | Proof | Check method | Evidence |
|---|------|-------|--------------|----------|
| 1 | One message, one approval | A pi agent proposes one plan for the nightly GitHub sync; the approval page lists schedule, command, calls, job rules with examples, and "runs as you"; one approval creates the job, with no secret, folder grant or running app | narrated: pi session on a dev cluster with GitHub connected; screenshot of the approval page; `GET /api/jobs/NAME` showing the grant || PASS (2026-12-11, powershift, rollout image 730d444): a pi agent proposed one plan for `nightly-pr-checklist` (nightly 2am America/New_York, `github__search_issues`); the owner's screenshot of the approval page shows schedule, command, the call (Reads), "No rules. The job only reads." and "Runs as you"; one approval at 16:43:03Z; `GET /api/jobs/nightly-pr-checklist` shows `connectors.valid: true`, approved by the owner. That agent had the old guide and had created the job before proposing (see Deviations); a `creates: true` plan from the new guide is Journey 12's. |
| 2 | It runs unattended | "Run now" and a scheduled run both end Succeeded; the script's output file holds GitHub results; `GET /api/plans` shows no new pending plans | automated: `test/e2e/job_connectors_test.go` with a fake MCP connector (built like `connectorstest`); narrated: the real GitHub run on the dev cluster || PASS. automated: Slice 15 `RunsUnattended` (kind, 2026-12-11). narrated: on powershift, Run now 2026-12-11 16:45:45-16:45:59Z Succeeded (pod with the agent helper, three `POST /mcp` allowed, report rewritten with 71 PRs) and the scheduled run 2026-12-12 07:00:00-07:00:14Z Succeeded on v0.5.16 (report rewritten at 07:00:11Z, 67 PRs); `GET /api/plans` shows no pending plan. |
| 3 | Writes work within the job's rules | The fake connector records `send_message` to the owner; a run with another recipient is refused, naming the rule that refused it: the org rule when both refuse (kind loads `email.rego`), the job rule when only it does (Q87) | automated: `job_connectors_test.go` (write allowed, write denied) || PASS. automated: Slice 15 `WriteWithinRules` and `WriteOutsideRulesRefused` (kind, 2026-12-11). |
| 4 | Calls not on the list are refused | A call to an unlisted tool is refused; the run reason is `ConnectorCallRefused` and names the tool | automated: broker unit test plus `job_connectors_test.go` || PASS. automated: Slice 9 broker tests and Slice 15 `UnlistedToolRefused` (kind, 2026-12-11); Slice 14 `TestARefusedCallInTheLastAttemptFailsTheRecordedRun`. |
| 5 | Org rules still win | With an org rule that denies (and one that requires approval), the listed call is refused and the run gives the org rule's reason, even when job rules allow it | automated: `internal/connectors/broker` table tests plus one e2e case || PASS. automated: Slice 9 broker table tests; Slice 15 `OrgRuleWins` (deny and require_approval, kind, 2026-12-11). |
| 6 | The rules can't be quietly changed | After a change to the job's command (or other run-defining fields), the next run's calls are refused until a new plan is approved; calls and rules cannot be changed except by an approved plan (a direct write is 4xx); proposing the job action with the job's token gets 403 | automated: gateway tests plus `job_connectors_test.go` || PASS. automated: Slice 10 `GrantVoid` tests (a moved connector voids too) and Slice 12 gateway tests (a `PUT` with `connectors` is 422, `valid` read from `GrantVoid`); Slice 15 `CommandChangeVoids` and `ToolModeChangeVoids` (kind, 2026-12-11). |
| 7 | Broken rules are caught when proposed | Proposing an unknown template, bad template parameters, a template on a tool it does not cover, a write tool with no rule (or only `max-calls-per-run` where an argument-checking template covers the tool), or an allowed example the org rules refuse gets 422 naming the problem | automated: plan action tests || PASS. automated: Slice 11 plan action tests (`job-connectors` refusals at propose; the 2026-12-10 evidence). narrated: on powershift every Gmail tool lists its schema, and a Gmail plan's `recipient-is-owner` and `max-calls-per-run` rules got their examples at propose (final review M7). |
| 8 | A lapsed connection gets a clear notice | With the connection marked `needs_reauth`, the run reason is `ConnectorNotConnected` and the failure notice links to /settings/connections; after reconnecting, the next run succeeds | automated: e2e case; narrated: screenshot of the notice || PASS. automated: Slice 14 `TestTheExampleNoticeShowsTheReconnectLink` and Slice 15 `LapsedConnection` (kind). narrated: on powershift 2026-12-12, GitHub disconnected: Run now 08:21:43-08:21:56Z Failed, reason `ConnectorNotConnected`, notice "A connector is not connected" naming `github__search_issues` and https://powershift.openteams.app/settings/connections (owner's screenshot); reconnected: Run now 08:23:52-08:24:06Z Succeeded. The notice's "What you can do" shows `/settings/connections` as text; the run log links it. |
| 9 | Admins can write rules about jobs | An org rule on the job input denies the job's call but allows the same call from an interactive agent token | automated: `internal/connectors/policy/opa` tests plus broker test || PASS. automated: Slice 6 `policy/opa` tests with `TestTheExamplesRegoTestsPass` and `TestTheExamplesDecideCalls`, and the broker test (2026-12-09). |
| 10 | Calls are traced | An in-memory exporter receives one span per call with job, run, connector, tool and outcome; with `OTEL_EXPORTER_OTLP_ENDPOINT` unset or unreachable, the e2e run still succeeds | automated: telemetry unit test; narrated: the e2e run with an unreachable endpoint || PASS. automated: Slice 8 telemetry unit test; Slice 15 `UnreachableCollector` (kind). narrated: powershift Tempo has a `connector.call` span per run, child of the gateway's `POST /mcp`, with connector, tool, job name and id, run id, mode, policy effect and outcome: trace ee786dfa (Run now, `ok`), 67e9c206 (scheduled, `ok`), 1f7d0646 (`denied_not_connected`), 246c53ed (`ok`). |
| 11 | Other jobs are unchanged | A job with no call list gets the same pod spec as before (no `agent-helper` container) | automated: controller pod spec golden test plus the existing `jobs_test.go` passing || PASS. automated: Slice 13 `TestJobWithoutConnectorsPodIsUnchanged` (golden specs) and `TestCustomCommandJob`; Slice 15 `TestCustomCommandJob` and `TestJobGetsASecret` (`TestSampleJob` fails as on `main`, #241). narrated: on powershift after the deploy with job plans off, no app pod restarted and another person's scheduled job succeeded (`numis-hunt-scan` at 2026-12-11 16:15:47Z). |
| 12 | Agents know the supported way | A fresh pi agent asked for the nightly sync reads the new `agents_guide.md` section and proposes the plan, with no daemon and no PAT | narrated: transcript of a pi session || PASS. automated: Slice 17 `TestAgentsGuideExamplesAreProposalsTheActionTakes` and the guide text tests. narrated: owner's screenshot 2026-12-11: a fresh pi chat in a pod with the new guide, asked for a 9am Gmail review job, proposed plan `q1oLexPboH5QVJabdi_7Ew` ("Create job morning-gmail-review", `creates: true`, `gmail__search_threads` capped at 5 per run) with no daemon, no token and no plain job first; the owner declined it. |

## Global Constraints

- Kubernetes executor only. A plan for a job on any other executor is refused at proposal with 409 (Q23); host runs never get the helper.
- No new Go or npm dependency. `make test-local` passes after every slice: go-sdk and OPA stay out of `local` builds (`_local.go` twins; `jobs/grants.go` is `!local`).
- `ui/openapi.json` and `ui/src/api/` are regenerated (`make openapi`, `cd ui && pnpm gen:api`) in the slice that changes an HTTP operation.
- Names, exactly: token scope `connectors`; plan action id `job-connectors`; headers `Tapas-Run`, `Tapas-Run-Attempt`; helper flag `--run`; helper address `127.0.0.1:7690`, path `/mcp`; token bundle `<job>.job-connectors`; route `DELETE /api/jobs/{name}/connectors`; audit action `job.connectors.remove`; void reasons `job-changed`, `tool-mode-changed`, `owner-email-changed`; run reasons `ConnectorCallRefused`, `ConnectorNotConnected`, `OwnerSignInNeeded`; templates `recipient-is-owner` (`tool`), `repo-in-orgs` (`tool`, `orgs`), `max-calls-per-run` (`tool`, `n`); Rego package root for templates `tapas.job`.
- Telemetry names: span `connector.call`; counter `tapas.connector.refusals`; attributes `tapas.job.name`, `tapas.job.id`, `tapas.run.id`, `tapas.connector`, `tapas.tool`, `tapas.tool.mode`, `tapas.outcome`, `tapas.policy.effect`, `error.type`. Never arguments, results, tokens or connector text.
- Migration `internal/store/migrations/00031_job_run_connectors.sql`, both tables, schema exactly as the spec's SQL block.
- Limits: 16 calls and 16 template uses per job; job rule evaluation timeout 2 s; at most 20 refusal rows per run and attempt; proposal rate limit per person: burst 5, one more every 10 s, answered 429 with `Retry-After`.
- A job without `Connectors` gets the pod, token and behaviour it gets today, byte for byte (Journey 11).
- Words a person reads come from `internal/reasons`; every Go test is table-driven with behaviour-named test functions; errors wrap with `%w`.
- Commit prefixes as in history (`feat(<area>):`, `fix:`, `docs:`, `test:`); no em dashes anywhere; no AI attribution. One PR per slice on `nebari-dev/tapas`, stacked on the previous slice's branch; do not merge.
- Rollout: after the last code slice, deploy the stack's top branch to powershift and test there before anything merges to `main`; any change to powershift's GitOps config waits for the owner's go-ahead.

## Review Focus

1. A recipient field given as one string holding several addresses (`"me@x.org, them@y.org"`), with a display name (`"Me <me@x.org>"`), or in another case (`ME@X.ORG`): `recipient-is-owner` checks every address it can parse, compares addresses case-insensitively, and denies anything it cannot parse; a second address that is not the owner's denies. (Task 9 tests.)
2. The owner opens the job form and saves it unchanged, or the job's `env` map comes back in another key order: the grant stays valid; `RunsDigest` is computed from canonical JSON (map keys sorted) of the normalised stored fields. (Task 5 tests.)
3. `repo-in-orgs` with `orgs: ["nebari-dev"]` and a call naming owner `Nebari-Dev`, `nebari-dev-evil` or `nebari-dev/../x`: the first is allowed (GitHub logins compare case-insensitively), the others are denied (whole-name match only). (Task 9 tests.)
4. Two pending `job-connectors` plans that both create a job of the same name, approved one after the other: the second approval answers 409 and writes nothing; it never overwrites the first job's grant. (Task 17 tests.)
5. A call list naming the same tool twice, 17 calls, or 17 template uses: refused at proposal with 422 naming the problem, never stored. (Task 16 tests.)

---

## Slice Map
| # | Slice | Repos | PRs | Depends on | Journeys |
|---|---|---|---|---|---|
| 1 | Checks against live connectors and kind | tapas | #176 | - | none (rationale: check-only; confirms tool names, the native sidecar's effect on run outcome and a connector e2e path before code depends on them) |
| 2 | Architecture registries for this change | tapas | #178 | Slice 1 | none (rationale: docs of promoted patterns and contracts as they are today) |
| 3 | The `connectors` token scope | tapas | #179 | Slice 2 | none (rationale: a scope nothing mints yet; locks the security boundary first) |
| 4 | The grant on the job row | tapas | #180 | Slice 3 | 6 |
| 5 | Refusal and call-count tables | tapas | #184 | Slice 4 | none (rationale: storage the broker and controller use in later slices) |
| 6 | Org rules see jobs | tapas | #185 | Slice 5 | 5, 9 |
| 7 | Built-in job rule templates | tapas | #191 | Slice 6 | 3, 7 |
| 8 | Connector call tracing | tapas | #192 | Slice 7 | 10 |
| 9 | The broker enforces a job's grant | tapas | #200 | Slice 8 | 3, 4, 5, 9, 10 |
| 10 | The gateway admits a job's connector token | tapas | #201 | Slice 9 | 4, 6 |
| 11 | Plan action `job-connectors` | tapas | #221 | Slice 10 | 1, 6, 7 |
| 12 | Job page data and removing the call list | tapas | #222 | Slice 11 | 1, 6 |
| 13 | The run's pod gets the helper | tapas | #229 | Slice 12 | 2, 11 |
| 14 | Refusals decide the run's outcome | tapas | #233 | Slice 13 | 4, 8 |
| 15 | End-to-end on kind | tapas | #239 | Slice 14 | 2, 3, 4, 5, 6, 8, 10, 11 |
| 16 | Approval page and job page UI (handed to Johnny; not run in this stack) | tapas | tapas#16 | Slice 15 | 1 |
| 17 | Agents guide and user docs | tapas | tapas#17 | Slice 16 | 12 |
| 18 | PowerShift rollout and narrated journeys | tapas | tapas#18 | Slice 17 | 1, 2, 8, 10, 12 |

Merge order: tapas#1 -> tapas#2 -> ... -> tapas#18 (one stack; nothing merges before Slice 18's evidence is in).

---

## Slice 1: Checks against live connectors and kind
**Goal:** The tool names and argument shapes the templates will hard-code, the native sidecar's effect on a batch run's outcome, the `/mcp` session cap, and a way to connect a test person to a fake connector on kind are checked and written into the spec before code depends on them.
**Repos / branches:** tapas: `slice/job-connectors-01-checks` (base: `feat/job-connector-calls`)
**PRs:** tapas#1 "Checks for job connector calls"
**Depends on:** -
**Contracts touched:** none
**Docs updated:** `docs/superpowers/specs/2026-12-04-job-connector-calls-design.md` (Design Risks rows answered; the Q68 launch tables), `docs/superpowers/specs/2026-12-04-job-connector-calls-design.checks.md` (new)
**Advances journeys:** none (rationale: check-only; confirms tool names, the native sidecar's effect on run outcome and a connector e2e path before code depends on them)
**Flag:** n/a (rationale: checks only, no shipped code)
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| record | the checks file has sections C1-C4, each with command, output excerpt and an outcome line | every check has an outcome; `grep -nE 'eyJ|gh[pousr]_|ya29\.' <checks file>` finds nothing |
| gate | C1 and C2 outcomes | pass, or the owner has decided the change to the design |

**Evidence (2026-12-08, staged on 3dbd16c6):** record: the checks file has C1 (GitHub and Gmail), C2, C3, C4 and Appendices A-C, each check with command, output excerpt and an Outcome line; `grep -nE 'eyJ|gh[pousr]_|ya29\.'` finds nothing; 0 em dashes in the spec, checks file and plan. Gate: C1 GitHub passes (37 tools with required `owner` and `repo`, 3 with `repo` optional, 6 search tools excluded, no "owner/repo" string argument); C1 Gmail did not match Q68 (`send_email`, `send_draft` absent; `reply`, `forward` send; drafts and threads imply recipients), so the owner decided the change: Q71 to Q74. C2: the 17th session of one person gets 429 with `Retry-After: 600` across all their tokens (`internal/mcp/server.go:78-81`, `internal/gateway/mcp.go:44`). C3: the native sidecar does not change a run's outcome (Job conditions decide; `observe.go:105-120` is app-only). C4: a test person connects to `connectorstest` on kind by OAuth with dynamic registration and calls a tool through `/mcp`.

**Checkpoint review:** (fable-reviewer, 2026-12-08) C1 blocking: the spec's `recipient-is-owner` rule and test rows still said "to, cc, bcc, reply-to ... or empty", contradicting Q71: fixed. C2 blocking: Q71's non-empty rules were attributed to the controller: put to the owner, who kept them; Deviations row added. C3 major: `fork_repository` without `organization` forks to a personal account: Q72. C4 major: extra GitHub properties left to Task 9: Q73. C5 minor: C3 did not exercise retries or powershift's Kubernetes version: noted in C3. C6 minor: Gmail mode basis cited (`connectors.ModeOf`), empty Gmail tool snapshot on powershift noted for Slices 11 and 18. C7 minor: the shipped `email.rego` send set is stale: Q74, fixed in Task 8. Re-review of the fixes raised one more: the `email.rego` grant example allowed empty recipient lists: now follows Q71 with Task 8 test rows. Fresh-eyes: bare `|` in two table cells escaped as words.

### Task 1: Live tool shapes (Q68) and the session cap (Q29)
**Rating:** complex

**Files:**
- Create: `docs/superpowers/specs/2026-12-04-job-connector-calls-design.checks.md`
- Modify: the spec's Q68 bullet in "Job rules" and the Design Risks rows "The argument shapes Tapas ships ..." and "A job's script shares `/mcp` ..."

**Interfaces:**
- Produces: the C1 table (catalogue id, tool name, every input property, which name recipients or a repository and its owner) that Task 9 turns into `policy.JobTemplates()` `Covers`.

- [ ] **Step 1: C1.** On a dev cluster with Gmail and GitHub connected for a test person, list each connector's tools through the gateway `/mcp` (`tools/list` with a personal token, `jq '.result.tools[] | {name, inputSchema}'`). For `google-gmail` record `send_email`, `send_message`, `send_draft` (or the names the server actually uses) with every property; for `github` every tool whose input has separate repository owner and name properties, and list the search tools excluded. Write the table into the checks file and the spec's Q68 bullet; if a named tool does not exist, stop and ask the owner which tool replaces it.
- [ ] **Step 2: C2 (Q29).** Against `apitest` (or the dev cluster), open 17 `/mcp` sessions with one person's tokens; record the status of the 17th and the idle time-out. Write the outcome into the Design Risks row and, if 429, add one sentence to the checks file naming how many sessions one run's script may hold (the guide in Task 28 states it).
- [ ] **Step 3: Commit** `docs: check connector tool shapes and the mcp session cap`.

### Task 2: Native sidecar outcome (Q28) and a connector on kind (Q32)
**Rating:** complex

**Files:**
- Modify: the checks file (C3, C4); the spec's Design Risks rows "A native sidecar on a batch run's pod ..." and "The e2e can connect a test person ..."

**Interfaces:**
- Produces: C3's answer to whether `internal/executor/kube/observe.go:105-120` must skip the `agent-helper` init container (Task 23 acts on it); C4's recipe (kind values for `connectors.internalHosts`, how the person's connection is made or seeded) that Task 25 uses.

- [ ] **Step 1: C3.** Read `internal/executor/kube/observe.go:105-120`. On kind (`JAVO_CLUSTER=kind make up`), run a job whose pod carries a native sidecar (`restartPolicy: Always` init container running `sleep infinity`) by hand-editing one run's pod spec in a scratch test; record the run's outcome for an exit 0 and an exit 1 main container.
- [ ] **Step 2: C4.** Deploy `internal/connectors/connectorstest` in kind as a Service, register it as a connector with an admin token, and connect a test person once (OAuth through `connectorstest/authserver.go`, or a seeded vault row); record each command.
- [ ] **Step 3: Gate.** If C3 shows the sidecar turns an exit-0 run into a failure, record the exact init-container status the executor sees; Task 23 then filters it. If C4 cannot connect a person, stop and ask the owner.
- [ ] **Step 4: Commit** `docs: check native sidecar outcome and a kind connector`.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 2: Architecture registries for this change
**Goal:** Every pattern and contract the owner promoted in this spec is written down, as it is before the change, so every later slice is reviewed against it and updates it in its own PR.
**Repos / branches:** tapas: `slice/job-connectors-02-registries` (base: `slice/job-connectors-01-checks`)
**PRs:** tapas#2 "Document the patterns and contracts job connector calls build on"
**Depends on:** Slice 1
**Contracts touched:** none
**Docs updated:** `docs/architecture/patterns.md` (The broker is a pipeline of steps, one method per file; the first step that answers ends the call, and every call ends with an outcome for one audit row; A catalog action that is not an app's is built by the gateway from a component, joined through `apps.Config.ExtraActions`, and its refusals become API problems in the gateway; a `local` build returns none; A value only the store may set rides in the stored job JSON beside the spec a person writes (`MadeBy`); the rule for the mark is in `internal/store/madeby.go` and nowhere else; A run's outcome is derived by pure functions in `internal/jobs/status` from what the executor saw; the controller alone writes run rows and job status, the gateway never does; Org rules are `deny` and `require_approval` partial sets with METADATA title and description, compiled strict against a closed input schema, with the built-ins that reach outside the gateway removed; anything that is not a well-formed answer denies; A job's token is made by the controller, kept in a bundle of the job, and is live only while a `token.JobCheck` says the job still wants a token of that scope; Who may call connector tools (D15): a personal token or a private coding agent app's token; any other app's or job's token is refused; A person's username, email and display name are for display only and never used in an authorization decision), `docs/architecture/contracts.md` (`connectors.Caller` and `MayUseConnectors` (D15, narrowed); `policy.Input` and the rules' input schema: `who.email`, `grant`, `job`, `run`; `actions.Planned` gains optional `job` (plan JSON, stored plan body); `model.Job.Connectors` and the stored job JSON; The `MadeBy` rule: an approved `job-connectors` plan gives the job the proposing agent's mark only when it changes what the job runs; `GET /api/jobs/{name}` `JobDetail` gains `connectors`; Audit action `connector.call` detail gains `job`, `run`, `jobPolicy`, `jobPolicyRules`; Shipped example org rules and the admin policy docs)
**Advances journeys:** none (rationale: docs of promoted patterns and contracts as they are today)
**Flag:** n/a (rationale: docs only)
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| entries | `grep -c '^### ' docs/architecture/patterns.md docs/architecture/contracts.md` | patterns 35 + 8 = 43; contracts grows by 8 |
| lint | `python3 -I ~/.claude/skills/program-design-slices/lint-slices.py docs/superpowers/plans/2026-12-08-job-connector-calls.md --spec docs/superpowers/specs/2026-12-04-job-connector-calls-design.md` | exit 0 |

**Evidence (2026-12-08, staged on 63693074):** entries: patterns 45, contracts 80. The base after the rebase onto main had patterns 37 (not 35) and contracts 72, so each file gains 8, as planned. Lint: exit 0. Task 3 review: one fix round, which re-verified all 16 citations against the rebased code (for example, `Caller` now lists `Frames`, `ServiceToken` and `Notify`); re-review ADDRESSED. No secrets or emails in the added lines; 0 em dashes. No checkpoint review, because the slice has no complex task.

### Task 3: Write the promoted entries
**Rating:** routine

**Files:**
- Modify: `docs/architecture/patterns.md`, `docs/architecture/contracts.md`

**Interfaces:**
- Produces: one `### <name>` entry per `Promote? = yes` row of the spec's two tables, title verbatim. Later slices edit these entries in the PR that changes them.

- [ ] **Step 1:** In `patterns.md`, one entry per promoted pattern row: title = the row's Pattern text, body = its Source column, `**Confirmed:** 2026-12-04 (spec: docs/superpowers/specs/2026-12-04-job-connector-calls-design.md)`. The D15 and person-fields entries describe today's rule; Slices 9 and 6 amend them.
- [ ] **Step 2:** In `contracts.md`, one entry per promoted contract row with `**Owner:**`, `**Consumers:**` (with the row's Verified-by command, re-run now), `**Promises:**` describing current behaviour from the code the row cites, `**Since:**` 2026-12-04 with the spec path. Write today's promise, not the change.
- [ ] **Step 3:** Run the Validation rows.
- [ ] **Step 4: Commit** `docs: registry entries for job connector calls`.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 3: The `connectors` token scope
**Goal:** The token store can create and load a token of scope `connectors`, which `/api/` refuses for every method and path and which no person can pick.
**Repos / branches:** tapas: `slice/job-connectors-03-scope` (base: `slice/job-connectors-02-registries`)
**PRs:** tapas#3 "Token scope connectors"
**Depends on:** Slice 2
**Contracts touched:** `token.Scope` gains `connectors` and `Personal()`
**Docs updated:** `docs/architecture/contracts.md` (new entry for the scope)
**Advances journeys:** none (rationale: a scope nothing mints yet; locks the security boundary first)
**Flag:** n/a (rationale: merged before the flag existed; see the spec's Rollout and Q90)
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| unit | `go test -count=1 ./internal/auth/token/... ./internal/config/... ./internal/gateway/authn/...` | ok |
| local | `make test-local` | ok |

**Evidence (2026-12-08, on 54e7d153):** unit: `ok` for `internal/auth/token`, `internal/config`, `internal/gateway/authn`. local: `make test-local` ok (`cli/wiring`, `gateway`, `store`, `test/localbuild`). Step 4 grep: no `.Valid()` caller left that would take `connectors` from a person. Task 4 review (opus): spec compliant; 0 Critical, 0 Important, 5 Minor deferred in the ledger (the refusal message wording for a `connectors` token and an end-to-end middleware test go to Task 15; a `connectors` token without a job is refused by Task 11's `TestMayUseConnectors` row).

**Checkpoint review:** (fable-reviewer, 2026-12-08) no blocking findings. C1 minor: a `connectors` token with no job now loads, and `LiveCaller` does not call `Allows`, so on `/mcp` it would pass `MayUseConnectors` as a personal token; nothing mints one (all four mint sites checked), and Task 11 already has the row that refuses it. C2 minor: `GET /api/tokens` lists a person's job tokens, so once Slice 13 mints a `connectors` token the `TokenView.scope` enum (`authn/tokens.go:33`) is wrong: ruled into Task 23 (add `connectors` to the enum, regenerate). C3 minor: the `/api/` refusal reads "can only read": Task 15 now names the message and a `RequireUser` test with a real token. Undeclared deviations: none of substance (the brief cited `config.go:170`; the line is 168).

### Task 4: `ScopeConnectors`, `Personal()` and the `Allows` branch
**Rating:** complex

**Files:**
- Modify: `internal/auth/token/token.go` (scope constants, `Valid`, `Allows`, `AtLeast`, `Elevated`), `internal/config/config.go:170` (`minTokenScope`), `internal/gateway/authn/tokens.go:169` (personal token create)
- Test: `internal/auth/token/token_test.go`, `internal/config/config_test.go`, `internal/gateway/authn/tokens_test.go`

**Interfaces:**
- Produces: `token.ScopeConnectors Scope = "connectors"`; `func (s Scope) Personal() bool`. `Valid()` true for it; `Allows(method, path)` false for every method and path when the scope is `connectors`, checked before the "any valid scope may read" rule; `AtLeast` false with it on either side; `Elevated` false.

- [ ] **Step 1: Failing tests**, table-driven: `TestConnectorsScopeIsStoredAndLoaded` (create then load through the real token store); `TestConnectorsScopeAllowsNothingUnderAPI` with rows GET, HEAD, POST, PUT, DELETE on `/api/jobs`, `/api/apps`, `/api/plans`, `/api/tokens`; `TestPersonalScopes` (`read`, `propose`, `read-write`, `admin` true; `connectors` and `""` false); `TestConnectorsScopeIsNeverAtLeast`; `TestPersonalTokenCreateRefusesConnectorsScope` (422 or the existing bad-scope answer); `TestMinTokenScopeRefusesConnectors` (config load error naming `agentTokens.services[].minTokenScope`).
- [ ] **Step 2:** `go test ./internal/auth/token/... ./internal/config/... ./internal/gateway/authn/...`. Expected: FAIL.
- [ ] **Step 3:** Implement as the spec's paragraph "`token.Scope` gains `connectors` and `Personal()`" says; switch the two callers from `Valid()` to `Personal()`.
- [ ] **Step 4:** Re-run. Expected: PASS. `grep -rn '\.Valid()' --include='*.go' --exclude='*_test.go' internal/config internal/cli internal/controller internal/gateway` shows no remaining caller that would accept `connectors` from a person.
- [ ] **Step 5:** Add the scope's entry to `contracts.md`. **Commit** `feat(token): a connectors scope that the API refuses`.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 4: The grant on the job row
**Goal:** A job row can carry an approved call list and job rules that only the store sets, that survive spec writes, that keep the proposing agent's `MadeBy` mark, and whose digest tells when the job changed under them.
**Repos / branches:** tapas: `slice/job-connectors-04-job-grant` (base: `slice/job-connectors-03-scope`)
**PRs:** tapas#4 "Store a job's approved connector calls"
**Depends on:** Slice 3
**Contracts touched:** `model.Job.Connectors` and the stored job JSON, The `MadeBy` rule: an approved `job-connectors` plan gives the job the proposing agent's mark only when it changes what the job runs
**Docs updated:** `docs/architecture/contracts.md` (`model.Job.Connectors` and the stored job JSON; The `MadeBy` rule: an approved `job-connectors` plan gives the job the proposing agent's mark only when it changes what the job runs), `docs/architecture/patterns.md` (A value only the store may set rides in the stored job JSON beside the spec a person writes (`MadeBy`); the rule for the mark is in `internal/store/madeby.go` and nowhere else: `Connectors` added)
**Advances journeys:** 6
**Flag:** n/a (rationale: merged before the flag existed; see the spec's Rollout and Q90)
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| unit | `go test -count=1 ./internal/model/... ./internal/store/...` | ok |
| postgres | `make test-postgres` | ok |
| local | `make test-local` | ok |

**Evidence (2026-12-08, on 0bce507f):** unit: `ok` for `internal/model`, `internal/store`, `store/dbtime`, `store/storetest`. postgres: `make test-postgres` exit 0 (`JAVO_TEST_DB=postgres`, `internal/store` ok in 11.5 s, backup and agenttoken ok). local: `make test-local` exit 0. Task 5 review (opus): spec compliant, 0 Critical, 0 Important, 4 Minor deferred; two controller rulings (`params.tool` is the full `<slug>__<tool>`; `Env` sorted inside the digest). Task 6 review (opus): one Important (a caller-built digest could void a grant at approval) and a table-driven miss, fixed in round 1 (the store computes `RunsDigest`; empty and nil slices hash alike); re-review ADDRESSED. `TestScheduledBackupsRunAndPrune` fails under `-race` on a clean checkout too (fixed 3.5 s timeout for three `@every 1s` backups); not touched here.

**Checkpoint review:** (fable-reviewer, 2026-12-08) no blocking findings. C1 minor: `Validate` asked for a rule only when `Mode` is exactly `"write"`, so an unknown mode passed unguarded (the broker treats unknown as write): fixed, any mode but `read` or `write` is refused. C2 minor: no test pinned the digest's bytes, so a JSON tag change would void every stored grant silently: golden row added. C3 minor: two tests were not table-driven: fixed. C4 minor: a rule use could name a tool not in `Calls`: refused. Undeclared deviations: the two Task 5 rulings (`params.tool` form, `Env` sorted in the digest) were only in plan text: rows added. Every spec writer (`UpdateJobSpec` through `jobKind.writeSpec`) checked to keep the grant; no code outside `internal/store` reads the spec column.

### Task 5: `model.JobConnectors`, `Validate` and `RunsDigest`
**Rating:** complex

**Files:**
- Modify: `internal/model/job.go`, `internal/model/person.go:22-23` (the comment on `Email` names the one exception: the grant's copy, Q47)
- Test: `internal/model/job_test.go`

**Interfaces:**
- Produces: `Job.Connectors *JobConnectors`; types `JobConnectors`, `JobConnectorCall`, `JobRuleUse`, `JobRule`, `JobRuleExample`, `RunRefusal` exactly as the spec's `internal/model/job.go` block; `func (j *Job) RunsDigest() string`; `func (c *JobConnectors) Validate() error`.

- [ ] **Step 1: Failing tests.** `TestJobConnectorsValidate` rows: nil calls; duplicate `Tool`; 17 calls; 17 rule uses; a `write` call with no rule use; `Described` length differs from `Rules`; `Plan` set without `ApprovedBy`; a valid one. `TestRunsDigest` rows, each against a base job: command, engine, source path, template, kernel, parameters, environment, an env value, cron expression, time zone changed: digest differs; paused flag, overlap rule, starting deadline, display name changed: digest equal; schedule added and removed: differs; Review Focus 2: the same `env` in another slice order (`JobSpec.Env` is `[]EnvVar`; saving the job form reorders it by name) and a job round-tripped through JSON give the same digest. `Validate` also refuses a rule use whose `params` has no string `tool`, and a `write` call with no use whose `params.tool` equals its `Tool` (the full `<slug>__<tool>` name).
- [ ] **Step 2:** `go test ./internal/model/...`. Expected: FAIL.
- [ ] **Step 3:** Implement. `RunsDigest` is hex SHA-256 of `json.Marshal` of an unexported struct holding exactly the fields the spec's "`model.Job.Connectors`" paragraph lists (maps marshal with sorted keys; `Env` is a sorted copy by `Name`). Limits 16/16 as constants beside `Validate`. `Mode` is compared with the literal `"write"` (`model` cannot import `internal/connectors`).
- [ ] **Step 4:** Re-run. Expected: PASS.
- [ ] **Step 5: Commit** `feat(model): a job's approved connector calls and their digest`.

### Task 6: `store.Jobs.Grant`, `DropConnectors`, `JobExtras.Connectors` and the `MadeBy` case
**Rating:** complex

**Files:**
- Modify: `internal/store/jobs.go` (`jobSpec` carries `Connectors`; `UpdateSpec` keeps the stored value; `Grant`; `DropConnectors`; `JobExtras.Connectors`), `internal/store/madeby.go`
- Test: `internal/store/jobs_test.go`, `internal/store/madeby_test.go`

**Interfaces:**
- Consumes: `model.JobConnectors`, `Validate` (Task 5).
- Produces: `func (j *Jobs) Grant(ctx, actor model.Actor, id string, version int64, c model.JobConnectors, fn func(*model.Job) error) (model.Job, error)` (applies `fn` to the spec and sets `Connectors` in one `mutate`, with `RunsDigest` computed by the store from the job after `fn`, never taken from the caller (ruled at Task 6), `ErrConflict` when `version` moved); `func (j *Jobs) DropConnectors(ctx, actor, id string, version int64) (model.Job, error)` (audit action `job.connectors.remove`); `JobExtras.Connectors *model.JobConnectors` on create. Audit rows: `Grant` writes the job update action the jobs API writes today with a `connectors` detail.

- [ ] **Step 1: Failing tests:** `TestUpdateSpecKeepsConnectors` (a callback that sets or clears `Connectors` does not change the stored value); `TestGrantWritesSpecAndConnectorsTogether`; `TestGrantRefusesAStaleVersion` (`ErrConflict`, nothing written); `TestDropConnectors` (gone; idempotent; audit row `job.connectors.remove`); `TestCreateWithConnectors`; `TestGrantRefusesInvalidConnectors` (a `Validate` failure); `TestMadeByKeptThroughGrant` rows: `Grant` and `CreateWith` with `ProposedBy` set keep or set that mark even when the actor is the owner in the browser; with `ProposedBy` empty the existing rule applies; a later owner `UpdateSpec` takes the mark off as today. Run on both engines.
- [ ] **Step 2:** Run `go test ./internal/store/...` and `make test-postgres`. Expected: FAIL.
- [ ] **Step 3:** Implement per the spec's paragraphs "`model.Job.Connectors`" and "The `MadeBy` rule".
- [ ] **Step 4:** Re-run both. Expected: PASS.
- [ ] **Step 5:** Update the two contracts and the `MadeBy` pattern entry. **Commit** `feat(store): grant and drop a job's connector calls`.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 5: Refusal and call-count tables
**Goal:** The store records connector calls Tapas refused for a run and counts calls forwarded per run and tool, so two replicas cannot both pass a call limit, and both go when the run goes.
**Repos / branches:** tapas: `slice/job-connectors-05-run-tables` (base: `slice/job-connectors-04-job-grant`)
**PRs:** tapas#5 "Tables for a run's refused and forwarded connector calls"
**Depends on:** Slice 4
**Contracts touched:** Table `job_run_refusals` and `store.Jobs.RefuseRun`, `RunRefusals`, Table `job_run_calls`, `store.Jobs.RunCalls` and `AddRunCall`
**Docs updated:** `docs/architecture/contracts.md` (both tables)
**Advances journeys:** none (rationale: storage the broker and controller use in later slices)
**Flag:** n/a (rationale: merged before the flag existed; see the spec's Rollout and Q90)
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| unit | `go test -count=1 -race ./internal/store/...` | ok |
| postgres | `make test-postgres` | ok, including the concurrent `AddRunCall` test |
| sqlc | `make generate-sql && git diff --exit-code internal/store` | no diff after generation |

**Evidence (2026-12-09, on 09f4455b):** unit: `go test -count=1 -race ./internal/store/...` ok for `store`, `dbtime`, `storetest` with `-skip TestScheduledBackupsRunAndPrune`; that test alone fails ("1 backups on disk after three runs with keep=2"), as it does on a clean checkout. postgres: `make test-postgres` exit 0, including `TestAddRunCallOneOfTwoConcurrentWins`. sqlc: `make generate-sql` then `git diff --exit-code internal/store` exit 0 (this machine has no `shasum`; run with a `sha256sum` shim, pinned checksum still checked). local: `make test-local` exit 0. Task 7 review (opus): migration equals the spec SQL plus a goose Down; spec compliant; 0 Critical, 0 Important, 6 Minor deferred in the ledger.

**Checkpoint review:** (fable-reviewer, 2026-12-09) no blocking findings. C1 minor: a refusal or count written after its run was pruned or purged is never deleted (no foreign key, as the spec's SQL has it): accepted as a bounded limit and written in the contract entry; Task 15 refuses an unknown run before any write. C2 minor: refusal order follows the writing replica's clock and the cap keeps the first 20 to arrive: accepted and written in the contract (it changes which reason a failed run shows, never whether it fails). C3 minor: two concurrency tests and one `switch tc.name` were not table-driven: fixed. C4 minor: `personLockSQL`'s comment named only person locks: now names both users. Compare-and-set and the 20-row cap verified under concurrency on both engines.

### Task 7: Migration 00031 and both tables' store methods
**Rating:** complex

**Files:**
- Create: `internal/store/migrations/00031_job_run_connectors.sql`, `internal/store/queries/job_run_refusals.sql`, `internal/store/queries/job_run_calls.sql`, `internal/store/run_refusals.go`, `internal/store/run_calls.go`
- Modify: `internal/store/jobs.go` (`PruneRuns`, `Purge` delete both tables' rows for the runs they remove), `internal/store/write.go` (add `RefuseRun` and `AddRunCall` to the list of writes that are not audited)
- Test: `internal/store/run_refusals_test.go`, `internal/store/run_calls_test.go`

**Interfaces:**
- Produces: `RefuseRun(ctx, model.RunRefusal) error`; `RunRefusals(ctx, runID, attempt string) ([]model.RunRefusal, error)` (ordered by `at`); `RunCalls(ctx, runID, tool string) (int, error)` (0 when no row); `AddRunCall(ctx, jobID, runID, tool string, was int) (bool, error)` (insert when `was == 0` and no row, else update `WHERE calls = was`; `false` when another writer moved it).

- [ ] **Step 1: Failing tests:** refusals written and read by run and attempt, another attempt's rows not returned; the 21st refusal for one run and attempt is not stored (no error); `AddRunCall` from 0, from N, with a stale `was` (false, count unchanged); `TestAddRunCallOneOfTwoConcurrentWins` (two goroutines at the same `was`, exactly one `true`, both engines, `-race`); `PruneRuns` and `Purge` remove both tables' rows of removed runs and keep others'.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Write the migration with the spec's SQL exactly; queries for both engines; `make generate-sql`; the two Go files. Cap at 20 by counting in the same transaction.
- [ ] **Step 4:** Re-run on both engines. Expected: PASS.
- [ ] **Step 5:** Add both tables' entries to `contracts.md`. **Commit** `feat(store): run refusal and call count tables`.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 6: Org rules see jobs
**Goal:** Org rules can tell a job's call from an interactive one (`input.grant`, `input.job`, `input.run`, and the grant's copy of the owner's email), an interactive call's input is byte for byte what it is today, and the shipped examples show admins how to let a job's owner-only send through.
**Repos / branches:** tapas: `slice/job-connectors-06-policy-input` (base: `slice/job-connectors-05-run-tables`)
**PRs:** tapas#6 "Org rule input for jobs"
**Depends on:** Slice 5
**Contracts touched:** `policy.Input` and the rules' input schema: `who.email`, `grant`, `job`, `run`, Connector policy rules as admins read them: `POST /api/admin/connector-policies/evaluate`, Shipped example org rules and the admin policy docs
**Docs updated:** `docs/architecture/contracts.md` (`policy.Input` and the rules' input schema: `who.email`, `grant`, `job`, `run`; Shipped example org rules and the admin policy docs), `docs/architecture/patterns.md` (A person's username, email and display name are for display only and never used in an authorization decision: the grant's copy is the one exception), `site/src/content/docs/admin/connector-policy.md`
**Advances journeys:** 5, 9
**Flag:** n/a (rationale: merged before the flag existed; see the spec's Rollout and Q90)
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| unit | `go test -count=1 ./internal/connectors/policy/... ./internal/gateway/connectors/...` | ok |
| rego | `go test -count=1 -run TestTheExamples ./internal/connectors/policy/opa/` | ok (runs the examples' own Rego tests) |
| docs | `make docs` | builds |

**Evidence (2026-12-09, on 324645bb):** unit: `ok` for `connectors/policy`, `policy/opa`, `gateway/connectors`. rego: `TestTheExamplesRegoTestsPass` and `TestTheExamplesDecideCalls` pass (the row first named `TestExamples`, which matched no test). docs: `make docs` built 46 pages (Node 22.23.4 and pnpm 10.34.7 installed on the dev machine for it). local: `make test-local` exit 0. Gmail's `input.where.connector` is the slug `gmail` (`broker/checkpolicy.go:68`). Task 8 review (opus): spec compliant, golden input verified against HEAD's `policy.go`; one Important fixed in round 1 (the `email.rego` grant variant now denies any argument outside the tool's C1 property list, so `replyTo` or `To` cannot add a recipient); Frames kept strict by owner decision Q76; re-review ADDRESSED. Open for the owner: a job's `update_draft` may rewrite a draft's body without naming recipients (the spec allows it).

**Checkpoint review:** (fable-reviewer, 2026-12-09) no blocking findings. C1 minor: the email example matched addresses by exact string, so it would refuse a case variant the `recipient-is-owner` template allows: now compared without case, display names still refused (fails closed), docs say so. C2 minor: the docs' main input example still showed `send_email` with a string `to`: fixed. C3 minor: `addressed` was a union expression the policies page cannot describe: now a literal set. C4 minor: one test looped over unnamed bodies: now named subtests. Three undeclared deviations recorded below. Outside this slice: `ui/src/features/settings/admin/AdminPolicies.tsx:265` and `ui/mock/main.ts:670-673` still show `send_email`, left for the UI slice. The duplicate-key dependency on `namesOnce` is to be checked at the Slice 9 checkpoint.

### Task 8: Input fields, schema, shipped examples and docs
**Rating:** complex

**Files:**
- Modify: `internal/connectors/policy/policy.go` (`Who.Email`, `Grant`, `Job`, `Run`, `Input` fields), `internal/connectors/policy/opa/opa.go` (closed input schema gains them), `deploy/policy/examples/email.rego` (`send` set to the live sending tools, Q74), `email_test.rego`, `frames.rego`, `frames_test.rego`, `site/src/content/docs/admin/connector-policy.md` (jobs, the four inputs, the write mode's meaning for a job, the `require_approval` line at :26 per Q24)
- Test: `internal/connectors/policy/opa/opa_test.go`, `internal/connectors/policy/opa/schema_test.go`, `internal/gateway/connectors/policies_test.go`

**Interfaces:**
- Produces: `policy.Grant{Plan, By}`, `policy.Job{Name, ID}`, `policy.Run{ID, Trigger, Calls}`, `Input.Grant`, `Input.Job`, `Input.Run` (all `omitempty` pointers), `Who.Email` (`omitempty`), JSON names as the spec's block.

- [ ] **Step 1: Failing tests** (the spec's test row "Org rules and the input"): a `not input.approval` rule asks approval for a job's write and the shipped `input.grant` variant allows an owner-only send; the variant denies when any one of the recipient fields to, cc, bcc is someone else (one row each, Q60, Q74); the variant denies `send_message` with `draftId`, `reply` or `forward` with empty or absent `to`, and `reply` with empty or absent `cc` or `replyAll` true (one row each, Q71); a rule on `input.job` denies the job and allows an interactive agent (Journey 9); a deny keyed on phase `apply` fires for a job's write whose `agent.name` is the proposing agent's (Q61); `TestInteractiveInputIsUnchanged`: the marshalled input of an interactive call equals a golden copy taken before this change (no `email`, `grant`, `job`, `run` keys); a rule referring to `input.grant.plan` compiles strict; the evaluate endpoint still answers as before (unchanged contract).
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement the fields and schema; in `email.rego` the `send` set becomes the live sending tools `send_message`, `reply` and `forward`, and the `input.grant` variant checks `to`, `cc` and `bcc` of those and of `create_draft` and `update_draft` and follows Q71's fail-closed rules (Q74); write the `input.grant` variants and their Rego tests in the two example files; update the admin docs page. Before changing `email.rego`'s match, confirm which value `input.where.connector` carries for Gmail (the slug `gmail` or the catalogue id `google-gmail`) and keep the match on that value.
- [ ] **Step 4:** Re-run the Validation rows. Expected: PASS.
- [ ] **Step 5:** Update the contract and pattern entries. **Commit** `feat(policy): org rules can tell a job's call by its grant`.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 7: Built-in job rule templates
**Goal:** Tapas ships three job rule templates, compiled once, that word themselves, derive their own examples, refuse what they do not cover, and decide a call deterministically and fail closed.
**Repos / branches:** tapas: `slice/job-connectors-07-job-rules` (base: `slice/job-connectors-06-policy-input`)
**PRs:** tapas#7 "Built-in job rule templates"
**Depends on:** Slice 6
**Contracts touched:** Job rules: built-in templates, the tools and arguments each knows, and `policy.JobChecker`
**Docs updated:** `docs/architecture/contracts.md` (Job rules), `docs/architecture/patterns.md` (Org rules are `deny` and `require_approval` partial sets with METADATA title and description, compiled strict against a closed input schema, with the built-ins that reach outside the gateway removed; anything that is not a well-formed answer denies: job templates follow it in their own compiler)
**Advances journeys:** 3, 7
**Flag:** n/a (rationale: merged before the flag existed; see the spec's Rollout and Q90)
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| unit | `go test -count=1 ./internal/connectors/policy/...` | ok |
| bench | `go test -run '^$' -bench BenchmarkCheckJob ./internal/connectors/policy/opa/` | one `CheckJob` with three uses under 1 ms/op on the dev machine; result pasted (Q30) |
| local | `make test-local` | ok (OPA stays out of `local`) |

**Evidence (2026-12-09, on d0fb5a2f plus staged Task 9):** unit: `ok` for `connectors/policy` and `policy/opa` (the templates' own `_test.rego` files run inside). bench: `BenchmarkCheckJob-16 6334 332324 ns/op` (0.33 ms, i7-1360P), under 1 ms (Q30). local: `make test-local` exit 0. Task 9 first returned NEEDS_CONTEXT: `Derive` could not label examples truly; owner decision Q77 (`Derive` takes the owner's email; examples carry `Calls`). Task 9 review (opus, every tool and argument list diffed against C1 by script): spec compliant; one Important fixed in round 1: `recipient-is-owner` let any display name precede the owner's address, so a CRLF `Bcc:` header, a second address or a group list passed (observed through `CheckJob`); a display name may now hold only ASCII letters, digits, space and `. ' _ -`. Same round: the denied example's outsider is never in `orgs`, the same template twice on one tool is refused, a typed-nil checker denies, the evaluation error wraps with `%w`. Re-review ADDRESSED; probes with control characters in a display name and several `<...>` groups were denied (a trailing newline on a bare address was not: found at the checkpoint, fixed there). Step 5 (checks file C5): 3 of 5 realistic requests end with `max-calls-per-run` as the only rule on a write tool on powershift's modes, 2 of 5 on the catalogue's defaults. `Describe` refuses a covered tool with an empty listed schema, so Slice 11 must pass the `tools/list` schemas. Owner decision Q78 ("check them"): `repo-in-orgs` allows `sub_issue_write` only with `method` `remove` or `reprioritize` (`sub_issue_id` names no repository), and an `owner:branch` `base` must name an owner in `orgs`.

**Checkpoint review:** (fable-reviewer, 2026-12-09) C1 major, blocking: nothing enforced Q70; `Describe` ignored `UsedTool.Mode`, so a cap alone on `send_message` was approved and a probe mailed an outside address through `EvaluateJob`. Fixed as the spec's call stack has it: `Describe` refuses a write tool with no use, and a covered write tool with no use of a covering template. C2 minor: `trim_space` accepted CR LF, tabs and other whitespace around an address (the earlier evidence wrongly said a trailing newline was denied): only ASCII spaces are trimmed now. C3 minor: a `subject` holding CR LF passed: a control character in `subject`, or a `subject` that is not a string, now denies. Re-review (opus) ADDRESSED with probes; its one Minor (the `sub_issue_write` method rule was a deny-list, so `" add"` or no method passed the template, though the server rejects them) fixed as an allow-list. Carried to Slice 9: `Describe` judges coverage by `UsedTool.Catalog`, so the job action must pass the connector's real catalogue id; a custom connector with no catalogue id pointing at Gmail or GitHub would pass with a cap alone. Non-ASCII line breaks (U+2028) in `subject` are allowed: a header line ends only at CR LF and non-ASCII header text is encoded, inferred (Gmail is closed source).

### Task 9: Template catalog, Rego, `JobRules` and `EvaluateJob`
**Rating:** complex

**Files:**
- Create: `internal/connectors/policy/jobtemplates.go`, `internal/connectors/policy/opa/jobrules.go`, `internal/connectors/policy/opa/jobtemplates/recipient_is_owner.rego`, `repo_in_orgs.rego`, `max_calls_per_run.rego` and a `_test.rego` beside each
- Modify: `internal/connectors/policy/policy.go` (`JobRuleUse`, `JobTemplate`, `TemplateParam`, `TemplateTool`, `JobChecker`, `UsedTool`, `Example`, `EvaluateJob`)
- Test: `internal/connectors/policy/jobtemplates_test.go`, `internal/connectors/policy/opa/jobrules_test.go`, `internal/connectors/policy/policy_test.go`

**Interfaces:**
- Consumes: Slice 1's C1 table for `Covers`; `policy.Input` (Task 8).
- Produces: `policy.JobTemplates() []JobTemplate`; `policy.JobChecker` (`Describe`, `Derive`, `CheckJob`); `policy.EvaluateJob(ctx, c JobChecker, uses, in) Decision` (nil checker with any use denies; an error, timeout or malformed answer denies); `opa.NewJobRules(opa.JobConfig) (*JobRules, error)`, `opa.JobConfig{Timeout}` (0 = 2 s). Signatures exactly as the spec's `internal/connectors/policy` and `policy/opa` blocks. Each template's Rego is a `deny` set under `package tapas.job.<id>` reading `input` and the use's parameters from `data.params`, never from built Rego text.

- [ ] **Step 1: Failing tests** (the spec's test row "Job rules and Rego"): per template an allowed and a denied case; `recipient-is-owner` denies on each of to, cc, bcc (one row each), denies `send_message` with `draftId`, denies `reply` or `forward` with empty or absent `to`, denies `reply` with empty or absent `cc` or `replyAll` true (Q71) and Review Focus 1 rows (several addresses in one string, display name, case); `repo-in-orgs` Review Focus 3 rows; `fork_repository` without `organization` denied and with `organization` outside `orgs` denied (Q72); a `head` of the form `owner:branch` with the owner outside `orgs` denied, `parent_owner` outside `orgs` denied, `parent_repo` given with a `parent_owner` outside `orgs` denied, a Table B tool (`repo` optional, for example `list_issue_types`) with `owner` outside `orgs` denied, `reviewers` not checked (Q73); `max-calls-per-run` denies at `input.run.calls == n` and allows at `n-1`; an argument the template does not know denies at `CheckJob`; `Describe` refuses an unknown template, bad parameters (missing, wrong type, `n < 1`, empty `orgs`), a tool the template does not cover, and a listed schema with a property the template does not know, each with an error naming it; `Describe` titles and descriptions are Tapas's own wording built from parameters (golden strings); `Derive` gives one allowed and one denied example per use and for `recipient-is-owner` one denied per recipient field (Q31); a template cannot read `data.tapas.rules` or `data.tapas.admin` (compile error at `NewJobRules` with a deliberately bad test template); a 2 s timeout denies (test with `JobConfig{Timeout: time.Nanosecond}`); `EvaluateJob` with a nil checker denies. Plus `BenchmarkCheckJob`.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement. Every template's `tool` parameter is the full call name `<slug>__<tool>`, as `JobConnectorCall.Tool` (ruled at Task 5); the Rego compares it with the call's connector slug and tool from `input.where`. Templates compiled once in `NewJobRules` with the org rules' input schema, strict, and the same removed built-ins as `opa.go:270-308`. Address parsing in `recipient-is-owner`: split on commas, take the part inside `<...>` when present, lower-case ASCII letters only (Rego's `lower` folds Unicode, so the Kelvin sign U+212A would equal `k`: Slice 6 checkpoint re-review), deny on anything left that is not one address, and deny any non-ASCII address.
- [ ] **Step 4:** Re-run with the bench. Expected: PASS.
- [ ] **Step 5: Guardrail coverage check** (Design Risks row "Three templates cover ..."): in the checks file, write the template uses for the spec's two Intent examples and three more real requests; record how many end with `max-calls-per-run` as their only rule on a write tool.
- [ ] **Step 6:** Add the contract entry and pattern note. **Commit** `feat(policy): built-in job rule templates`.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 8: Connector call tracing
**Goal:** A component that starts one OpenTelemetry span per connector call and counts refusals exists, with no-op behaviour when no endpoint is set.
**Repos / branches:** tapas: `slice/job-connectors-08-telemetry` (base: `slice/job-connectors-07-job-rules`)
**PRs:** tapas#8 "Tracing for connector calls"
**Depends on:** Slice 7
**Contracts touched:** OpenTelemetry span and refusal counter for connector calls
**Docs updated:** `docs/architecture/contracts.md` (the span and counter)
**Advances journeys:** 10
**Flag:** n/a (rationale: merged before the flag existed; see the spec's Rollout and Q90)
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| unit | `go test -count=1 ./internal/telemetry/...` | ok |

**Evidence (2026-12-09, on 1a1e207d plus staged Task 10; recorded on the Slice 9 branch):** unit: `go test -count=1 -race ./internal/telemetry/...` ok. local: `make test-local` exit 0. Task 10 review (sonnet): spec compliant; one Important fixed in round 1 (a non-`ok` outcome left the span status Unset: it is now Error with the outcome as description) and the span kind set to client (it wraps an outbound call); re-review ADDRESSED. `go mod tidy` moved `go.opentelemetry.io/otel/metric` from indirect to direct; no module or version changed. No Fable checkpoint: the slice's one task is routine.

### Task 10: `telemetry.Calls`
**Rating:** routine

**Files:**
- Create: `internal/telemetry/calls.go`
- Test: `internal/telemetry/calls_test.go`

**Interfaces:**
- Produces: `telemetry.CallAttrs{JobName, JobID, RunID, Connector, Tool, Mode}`; `NewCalls() *Calls` (uses the global tracer and meter providers `internal/telemetry` installs); `(*Calls).Start(ctx, CallAttrs) (context.Context, func(outcome, effect string))`. Names from Global Constraints. Job and run attributes are set only when non-empty. `error.type` is the outcome when the outcome is not success. The counter `tapas.connector.refusals` is incremented with attribute `tapas.outcome` when `effect` is a refusal (`deny`, `require_approval`, or an outcome the broker marks refused).

- [ ] **Step 1: Failing tests** with an in-memory span exporter and a manual metric reader: one span named `connector.call` with the attribute set for a job call; no `tapas.job.*` for an interactive call; no attribute holds an argument value (the test passes arguments-looking strings through `Tool` only and checks the attribute set is exactly the listed keys); one counter increment per refusal; with the default no-op providers `Start` returns and the end func is safe.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Re-run. Expected: PASS.
- [ ] **Step 5:** Contract entry. **Commit** `feat(telemetry): spans and refusal counts for connector calls`.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 9: The broker enforces a job's grant
**Goal:** The connector broker admits a job's caller, makes only its listed calls while the grant holds, applies job rules and org rules (with `input.grant`, never `input.approval`), enforces the per-run call count, records refusals against the run, and traces every call.
**Repos / branches:** tapas: `slice/job-connectors-09-broker` (base: `slice/job-connectors-08-telemetry`)
**PRs:** tapas#9 "Connector broker: enforce a job's grant"
**Depends on:** Slice 8
**Contracts touched:** `connectors.Caller` and `MayUseConnectors` (D15, narrowed), Org rules and a job's call: `input.grant`, never `input.approval`, Audit action `connector.call` detail gains `job`, `run`, `jobPolicy`, `jobPolicyRules`, Run reasons `ConnectorCallRefused`, `ConnectorNotConnected`, `OwnerSignInNeeded`, `mcp.Broker` interface, Connector broker: structured content of a policy denial
**Docs updated:** `docs/architecture/contracts.md` (`connectors.Caller` and `MayUseConnectors` (D15, narrowed); Org rules and a job's call; Audit action `connector.call` detail gains `job`, `run`, `jobPolicy`, `jobPolicyRules`; Run reasons), `docs/architecture/patterns.md` (Who may call connector tools (D15): a personal token or a private coding agent app's token; any other app's or job's token is refused: narrowed to admit a job's `connectors` token; The broker is a pipeline of steps, one method per file; the first step that answers ends the call, and every call ends with an outcome for one audit row: `grant` and `count` added)
**Advances journeys:** 3, 4, 5, 9, 10
**Flag:** n/a (rationale: merged before the flag existed; see the spec's Rollout and Q90)
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| unit | `go test -count=1 -race ./internal/connectors/... ./internal/mcp/... ./internal/reasons/...` | ok |
| local | `make test-local` | ok |

**Evidence (2026-12-10, on b819e6e5 plus staged Tasks 11 to 13):** unit: `go test -count=1 -race` ok for every package under `connectors`, `mcp`, `reasons` and `telemetry`. local: `make test-local` exit 0. all: `go vet ./...` clean; `internal/gateway` and `internal/cli` tests ok (the only outside user of `broker.Config` is `gateway/mcp.go`). Task 11 review (opus): spec compliant, 0 Critical, 0 Important; `MayUseConnectors` is stricter than the spec's wording (a `connectors` token must match `Caller.Job.ID` and have no App), which also closes Slice 4's checkpoint C1; a row now pins the no-App rule. Task 12 review (opus): spec compliant; one Important fixed in round 1 (a fixed cap of 8 lost adds failed parallel calls of one tool: 40 parallel calls now all go through, and a limit of 10 lets exactly 10 through); `propose` fails closed for a job; a job's write that times out keeps the "may have been made" warning; re-review ADDRESSED. Ruling: a connector's confirmation form stays declined for a job's write (fails closed; Slice 15 will show if it blocks a send). Task 13: owner decisions Q79 (the span's end func takes `telemetry.CallEnd` with the verified job, run and mode) and Q80 (the refusal counter counts only `denied_*` outcomes); a job's lapsed connection ends `denied_not_connected` and a changed connector `denied_grant`. Task 13 review (opus): spec compliant, 0 Critical, 0 Important; the interactive golden tests were checked against the pre-task code; its five minors fixed in round 2. Invalid arguments (`tool_error`) write no refusal row, per spec. The evidence first said refusals before `grant` write none per spec: the spec exempts only a missing `Tapas-Run` header and a run that is not the job's; the checkpoint found the gap and Q81 closed it.

**Checkpoint review:** (fable-reviewer, 2026-12-10) C1 major, blocking: `grant` ran after `authorize`, so a job's call refused there (a deleted or disabled connector, an owner who lost access, an unlisted tool on a slug that is no connector) wrote no refusal row and did not fail the run. Owner decision Q81: `grant` is split into `grantRun` (run, void, list; right after `identify`) and `grantPin` (pinned connector, mode; after `authorize`); four refusal-table rows pin it. C2 minor: `tools/list` hid Tapas's own tools only when `Caller.Job` was set: now also for any `connectors` token. C3 minor: a call is counted before `forward` opens the connection, so a call that never reaches the connector still uses one of the run's calls: accepted (the spec's order), noted for the user docs on #174. Six undeclared deviations recorded below, all stricter or additive. Re-review (opus) ADDRESSED, with no path from a job's call to `forward` that skips a check; two stale comments fixed. A tool name that cannot be split, or is too long, is still refused in `identify` before the run is confirmed and writes no row, as the spec has it.

### Task 11: `JobCaller`, `JobGrant`, `JobPlanned` and the reasons
**Rating:** complex

**Files:**
- Modify: `internal/connectors/caller.go` (`JobCaller`, `Caller.Job`, `MayUseConnectors`), `internal/connectors/connectors.go:18-21` (the write mode's comment, Q24), `internal/mcp/server.go:1-8` (the package comment's "only proposes" text, Q24), `internal/reasons/catalog.go`, `internal/reasons/messages.go`
- Create: `internal/connectors/job.go`
- Test: `internal/connectors/connectors_test.go`, `internal/reasons/catalog_test.go`

**Interfaces:**
- Produces: `connectors.JobCaller{ID, Run, Attempt}`; `Caller.Job *JobCaller`; `connectors.JobGrant`, `JobPlanned`, `VoidJobChanged`, `VoidToolMode`, `VoidOwnerEmail` exactly as the spec's `internal/connectors/job.go` block; reason codes `ConnectorCallRefused`, `ConnectorNotConnected` (its `todo` names `/settings/connections`), `OwnerSignInNeeded`; message codes for each refusal cause listed in the spec's "`job_run_refusals`" paragraph (not on the list, void grant with each of the three void reasons, job rule, org rule, org rule asks approval, connector changed, lapsed connection, sign-in too old).

- [ ] **Step 1: Failing tests:** `TestMayUseConnectors` rows: personal token, private agent app token (as today), a job's `connectors` token with `Job` set (admitted), a job's ordinary API token (refused), a `connectors` token without `Job` (refused); reasons catalog test that every new code has title, what and todo, and `ConnectorNotConnected`'s todo contains `/settings/connections`.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement; fix the two Q24 comments to say a job's listed write runs under its one approved plan.
- [ ] **Step 4:** Re-run. Expected: PASS.
- [ ] **Step 5: Commit** `feat(connectors): job callers, grants and refusal reasons`.

### Task 12: The `grant` and `count` steps
**Rating:** complex

**Files:**
- Create: `internal/connectors/broker/grant.go`, `internal/connectors/broker/count.go`
- Modify: `internal/connectors/broker/broker.go` (`Config.Jobs`, `JobPolicy`, `Trace`; the `Jobs` and `CallTracer` interfaces; the step list for a job's call), `internal/connectors/broker/identify.go` (admits a job caller), `internal/connectors/broker/propose.go` (skipped for a job's call), `internal/connectors/broker/tools.go` (a job caller is offered only its listed tools; none while the grant is void)
- Test: `internal/connectors/broker/grant_test.go`, `internal/connectors/broker/tools_test.go`

**Interfaces:**
- Consumes: `connectors.JobGrant` (Task 11).
- Produces: `broker.Jobs` and `broker.CallTracer` interfaces and `Config` fields exactly as the spec's `internal/connectors/broker` block. For a job's call the steps are `identify, grant (run, void, list), authorize, grant (pin, mode), token, resolve, count(read), checkPolicy, count(add), forward` (Q81; first written `identify, authorize, grant, ...`); the phase is `read` for a call stored with mode `read` and `apply` for mode `write`. `grant` refuses: nil `Jobs`; `Grant` error; run not of the job; `Void != ""` (message per void reason); tool not on the list; connector id or URL differs from the pinned one. `count` (add) retries read-evaluate-add when `AddRunCall` returns false.

- [ ] **Step 1: Failing tests** with a fake `broker.Jobs` and the fake forwarder (the spec's test rows "Broker and the job's grant" and the count half of "Broker and the connector"): a listed read and a listed write are forwarded once with no plan (Journeys 2, 3); unlisted tool refused naming the tool (Journey 4); each void reason refused; changed connector refused; `tools/list` for a job caller has only its listed tools and none when void; `max-calls-per-run` style: with a fake whose count is at `n`, the call is refused; a lost `AddRunCall` race re-reads and re-evaluates; a refused call adds nothing (Q63); a connector failure after forwarding still counted.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Re-run with `-race`. Expected: PASS.
- [ ] **Step 5: Commit** `feat(broker): a job's call runs only under its grant`.

### Task 13: Job rules and org rules in `checkPolicy`; audit, refusal rows and spans in `record`
**Rating:** complex

**Files:**
- Modify: `internal/connectors/broker/checkpolicy.go`, `internal/connectors/broker/record.go`, `internal/connectors/broker/broker.go` (`Call` starts the span), `internal/mcp/broker.go` (`tools/list` for a job caller is the broker's tools alone)
- Test: `internal/connectors/broker/checkpolicy_test.go`, `internal/connectors/broker/audit_test.go`, `internal/connectors/broker/trace_test.go`, `internal/mcp/broker_test.go`

**Interfaces:**
- Consumes: `policy.EvaluateJob`, `policy.Input` with `Grant`, `Job`, `Run`, `Who.Email` (Tasks 8, 9); `telemetry.CallAttrs` through `broker.CallTracer` (Task 10).
- Produces: for a job's call `checkPolicy` always evaluates both rule sets and records both; any deny refuses; org `require_approval` refuses (no one to approve) with its own message; the input carries `grant{plan, by}`, `job`, `run` with `calls`, `who.email` from `JobConnectors.OwnerEmail`, `agent` from `ProposedBy`/`ProposedByName`, `agent.token` the connector token's id, and never `approval`. Audit detail gains `job`, `run`, `jobPolicy`, `jobPolicyRules`. On a refusal `record` calls `Jobs.Refuse` with the run's id and attempt; a connector's own failure is not a refusal. The denial's structured content keeps today's shape (unchanged contract).

- [ ] **Step 1: Failing tests** (the spec's test row "Broker and job rules" and "Tracing"): table over (job rules allow, deny, error) x (org rules allow, deny, require_approval): allowed only when both allow; both decisions in the audit detail (Journey 5); a job's input has no `approval` key (Q41); an interactive call's input and audit detail unchanged from today (golden); refusal rows written for every refusal cause and not for an upstream error; one span per call with job, run, connector, tool, outcome, and none of the arguments (Journey 10); a nil `Trace` traces nothing; an org rule on `input.job` denies a job's call and allows the same call from an interactive token (Journey 9); a job rule denial's structured content has today's denial shape. A job's call with a duplicate argument key is refused by the same `namesOnce` check as an interactive one, before any rule runs (the `email.rego` grant variant relies on it; Task 8 review M4).
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Re-run with `-race`, then `make test-local`. Expected: PASS.
- [ ] **Step 5:** Update the contract and pattern entries. **Commit** `feat(broker): job rules beside org rules, refusals recorded per run`.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 10: The gateway admits a job's connector token
**Goal:** The gateway accepts a job's `connectors` token on `/mcp` only, ties each call to a run of that job, backs the broker with the store's view of the grant, refuses a paused token with `OwnerSignInNeeded` recorded, and wires job rules and tracing in.
**Repos / branches:** tapas: `slice/job-connectors-10-gateway-mcp` (base: `slice/job-connectors-09-broker`)
**PRs:** tapas#10 "Gateway: a job's connector token on /mcp"
**Depends on:** Slice 9
**Contracts touched:** `token.JobCheck` as `jobs.JobTokenWanted` answers it, `authn.Authenticator.LiveCaller` error for a token paused by sign-in age, `/mcp` for a job's connector token: `tools/list` offers only the job's listed connector tools, The internal host serves `/mcp`, The local build imports no go-sdk and no OPA
**Docs updated:** `docs/architecture/contracts.md` (`/mcp` for a job's connector token; The internal host serves `/mcp`: the stale entry fixed, Q25), `docs/architecture/patterns.md` (A job's token is made by the controller, kept in a bundle of the job, and is live only while a `token.JobCheck` says the job still wants a token of that scope: scope `connectors` added; the internal host entry fixed, Q25)
**Advances journeys:** 4, 6
**Flag:** n/a (rationale: merged before the flag existed; see the spec's Rollout and Q90)
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| unit | `go test -count=1 -race ./internal/gateway/...` | ok |
| local | `make test-local` | ok |
| all | `go vet ./... && go test ./internal/...` | ok |

**Evidence (2026-12-10, on 00d9a761 plus staged Tasks 14 and 15):** unit: `go test -count=1 -race ./internal/gateway/...` ok for every package but two, neither from this slice: `apps` fails with a data race inside viper (gitleaks' scanner config, `viper.go:2099`), which fails the same way on a clean `origin/main`; `authn` failed once on timing under load (load average 9) and passed alone. local: `make test-local` exit 0. all: `go vet ./...` clean; `go test ./internal/...` 155 packages ok, one failure, `internal/files` `TestDecodeListingByteCap` ("unexpected end of JSON input"), which also fails on a clean `origin/main`. Task 14 review (opus): spec compliant, 0 Critical, 0 Important; ruling: `GrantVoid` also voids on a moved connector (deviation row); the job's message names a moved connector. Task 15 review (opus): spec compliant, 0 Critical, 0 Important; `Caller.Job.ID` comes only from the stored token; `Tapas-Run` is bounded at 64 characters and `Tapas-Run-Attempt` at 253; a paused token writes `OwnerSignInNeeded` only against a run confirmed to be its job's; ruling: with connectors off a `connectors` token is refused on `/mcp` before any MCP method runs. The gateway's own refusal of a paused token is not audited, traced or counted (the spec's call stack).

**Checkpoint review:** (fable-reviewer, 2026-12-10) no blocking findings. C1 major, for Slice 11: `GrantVoid` reads connectors from the store only, but the built-in Frames connector (`builtin-frames`) is never a store row, so a grant listing a Frames tool would be void from birth and refuse every call of the job; a job's token is also refused by the Frames connector at run time. Settled at Slice 11 (owner question). C2 minor: a paused job token reads the whole grant and writes a row per HTTP request, not per call (bounded by the 20-row cap): accepted. C3 minor: `Grants.Grant` accepts any run of the job, whatever its state, so the per-run cap rests on the helper dropping run headers from the job's own code: carried to Slice 13 as a test. Four undeclared deviations recorded below.

### Task 14: `GrantVoid`, `Grants` and `JobTokenWanted`
**Rating:** complex

**Files:**
- Create: `internal/gateway/jobs/grantvoid.go` (every build), `internal/gateway/jobs/grants.go` (`//go:build !local`)
- Modify: `internal/gateway/jobs/tokens.go`
- Test: `internal/gateway/jobs/grants_test.go`, `internal/gateway/jobs/tokens_test.go`

**Interfaces:**
- Consumes: `store.Jobs` (Slices 4, 5), `connectors.JobGrant`, `connectors.ModeOf`.
- Produces: `GrantVoid(ctx, db *store.Store, job *model.Job) (string, error)`; `JobGrants(db *store.Store) *Grants` with `Grant`, `RunCalls`, `AddRunCall`, `Refuse` satisfying `broker.Jobs` structurally; `JobTokenWanted` answers scope `connectors` per the spec's paragraph.

- [ ] **Step 1: Failing tests** over `storetest` (the spec's test row "Broker and the job's grant", real side): `GrantVoid` rows: unchanged (""), command changed, cron changed, time zone changed, paused and resumed (""), a listed tool's admin mode changed, set to `off`, its connector deleted, owner's email changed; `Grant` refuses a run id of another job and of no run; `JobTokenWanted` for `connectors`: wanted while `Connectors` set (also when void), not after `DropConnectors`, not after delete, not for a new job of the same name with another id.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Re-run, then `make test-local`. Expected: PASS.
- [ ] **Step 5: Commit** `feat(gateway): the store's view of a job's grant`.

### Task 15: `tokenVerifier`, `LiveCaller`'s sign-in error and wiring
**Rating:** complex

**Files:**
- Modify: `internal/gateway/authn/authn.go` (`ErrSignInAgain`; `LiveCaller` wraps it with `token.ErrInvalid` and returns the record), `internal/gateway/mcp.go` (`tokenVerifier(live, roles, refusals broker.Jobs)`: for a `connectors` token read `Tapas-Run` and `Tapas-Run-Attempt`, refuse a missing or foreign run without recording, record `OwnerSignInNeeded` against the named run on `ErrSignInAgain`; `connectorCaller` sets `Caller.Job`), `internal/gateway/server.go` (wire `Grants`, `Config.JobPolicy`, `Config.CallTrace` into `broker.Config`), `internal/cli/wiring/connectors_policy.go` and its `_local.go` twin (`opa.NewJobRules`; nil in `local`), `internal/cli/servercmd/gateway.go:326` (pass `JobPolicy` and `CallTrace: telemetry.NewCalls()` beside `ConnectorPolicy`)
- Test: `internal/gateway/mcp_test.go`, `internal/gateway/authn/authn_test.go`

**Interfaces:**
- Consumes: Task 14's `Grants`; Task 9's `opa.NewJobRules`; Task 10's `telemetry.NewCalls`.
- Produces: `authn.ErrSignInAgain`; `gateway.Config.JobPolicy policy.JobChecker`, `gateway.Config.CallTrace broker.CallTracer` (nil in `local` builds and when connectors are off).

- [ ] **Step 1: Failing tests** (the spec's test row "`/mcp` token check"): a `connectors` token works on `/mcp` and gets 403 on `/api/jobs` GET; a request without `Tapas-Run` is refused and writes no refusal row; a run id of another job is refused; with a fake clock past `groupsMaxAge` the call answers 401 and one `OwnerSignInNeeded` row is written for the named run; `tools/list` with a job token lists only its listed tools and no Tapas tool; calling a Tapas tool answers 403; the existing `LiveCaller` caller still answers 401 for every other invalid token; through `RequireUser` with a real stored `connectors` token, `GET /api/jobs` answers 403 with a message from `internal/reasons` that fits a job's connector token, not `MsgTokenReadOnly` (Slice 3 checkpoint C3).
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement and wire. Fix the stale contracts and patterns entries for the internal host (Q25).
- [ ] **Step 4:** Re-run the Validation rows. Expected: PASS.
- [ ] **Step 5: Commit** `feat(gateway): admit a job's connector token on /mcp`.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 11: Plan action `job-connectors`
**Goal:** A coding agent proposes one plan that creates or changes a job with its call list and template rules; everything that would fail at 3am is refused at proposal with a reason, and one approval writes the job and its grant together.
**Repos / branches:** tapas: `slice/job-connectors-11-plan-action` (base: `slice/job-connectors-10-gateway-mcp`)
**PRs:** tapas#11 "Plan action job-connectors"
**Depends on:** Slice 10
**Contracts touched:** Plan action `job-connectors` on `POST /api/plans`, `actions.Planned` gains optional `job` (plan JSON, stored plan body), `authn.WorkloadTokenWrites` (`createPlan` stays)
**Docs updated:** `docs/architecture/contracts.md` (Plan action `job-connectors` on `POST /api/plans`; `actions.Planned` gains optional `job` (plan JSON, stored plan body)), `docs/architecture/patterns.md` (A catalog action that is not an app's is built by the gateway from a component, joined through `apps.Config.ExtraActions`, and its refusals become API problems in the gateway; a `local` build returns none: the job action and its rate limit added)
**Advances journeys:** 1, 6, 7
**Flag:** n/a (rationale: merged before the flag existed; see the spec's Rollout and Q90)
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| unit | `go test -count=1 -race ./internal/actions/... ./internal/connectors/broker/... ./internal/gateway/...` | ok |
| openapi | `make openapi && cd ui && pnpm gen:api && pnpm typecheck` | ok; generated diff committed |
| local | `make test-local` | ok |

**Evidence (2026-12-10, on 157a4b58 plus staged Tasks 16-18):** unit: `go test -count=1 -race ./internal/actions/... ./internal/connectors/broker/... ./internal/gateway/...` ok for every package but two, neither from this slice: `apps` fails with the viper data race in gitleaks' config (#32, also on `main`); `internal/gateway` `TestTicketsPerSessionAreRateLimited` failed once under load (its bucket refilled during a 4.5 s run) and passed 3 of 3 alone. openapi: `make openapi && cd ui && pnpm gen:api && pnpm typecheck` ok; generated diff staged. local: `make test-local` exit 0. Task 16 review (opus): spec compliant; I1 (no org check at propose) fixed by running `checkPolicy` in the plan phase, a hold refusing too (fix round 2); six minors fixed. Task 17 review (opus): C1 (agent without deploy rights on an API-token template) and C2 (a stale plan approved onto a remade job) found by probe and fixed; I1 fixed by the `JobPin` (Q83); re-review clean, falsifiers refused. Task 18 review (opus): spec compliant, 0 Critical, 0 Important; accepted: a job's or app's token can drain its owner's proposal bucket (limit before token check, the spec's order); `runsOnKubernetes` is a type check that fails safe.

**Checkpoint review:** (fable-reviewer, 2026-12-10) C1 major, block: the propose-phase hold refusal (Task 16 fix round 2) blocked every job listing a Gmail send under the shipped `email.rego`; owner decided Q84 (deny refuses, hold passes), fixed with a test against the shipped `email.rego`. C2 minor: the Deviations row for the propose check gave a wrong reason; rewritten. C3 minor: the spec's `JobPlanned` block lacked Q83's fields and `JobPin`; added. Four undeclared deviations recorded. Holds up: the stale-plan pin in both apply paths, nothing from the proposer trusted at approval, who may propose and approve, strict parsing, wiring and the local twin.

### Task 16: `actions.JobPlan` and `JobAction.Plan`
**Rating:** complex

**Files:**
- Modify: `internal/actions/catalog.go` (`JobPlan`, `JobPlanCall`, `JobPlanRule`, `JobPlanExample`, `Planned.Job`), `internal/actions/proposal.go` (the action id; hidden from generic propose tools)
- Create: `internal/connectors/broker/jobaction.go`
- Test: `internal/connectors/broker/jobaction_test.go`

**Interfaces:**
- Consumes: `policy.JobChecker` (`Describe`, `Derive`), `policy.Evaluate`, `connectors.JobPlanned`, `broker.run` in `phasePlan`.
- Produces: `broker.JobWriter` interface; `(*Broker).JobAction(callerOf, jobs JobWriter, supported bool) *JobAction` with `Info`, `Plan`, `Apply`, `PlanAudit`, exactly as the spec's block; `actions.Planned.Job *JobPlan` (`json:"job,omitempty"`).

- [ ] **Step 1: Failing tests** with a fake `JobWriter` and fake `JobChecker` (the spec's test row "Plan action and the jobs API", unit half; Journey 7): every `Describe` refusal reaches the agent as a 422 whose words come from `internal/reasons` (the templates' own errors are plain strings, as the org engine's are; Task 9 review M5); a job using the same template twice on one tool is refused (Task 9 fix); a call list naming any built-in Frames tool (`frames__*`, read or write) is refused (Q82); a `GrantVoid` row with `ConnectorID: "builtin-frames"` pins that such a grant would be void; 422 rows: unknown template, bad parameters, template on an uncovered tool, a listed schema with an unknown property, a `write` tool with no rule (Q64), a `write` tool with only `max-calls-per-run` where an argument-checking template covers it, while the same use passes for an uncovered write tool (Q70), a body carrying `examples` (Q69), a body with an unknown field, an allowed derived example the org rules deny or hold, naming it, an owner with no verified email when a rule needs one, Review Focus 5 rows (duplicate tool, 17 calls, 17 uses); 403 rows: another person's job, a non-agent workload token, `owner` naming someone else, a coding agent binding a secret; 409 rows: `supported` false, connectors off, owner not connected; 404: a tool off or unknown; derived examples are evaluated with `grant` set, `job`, `run`, the tool's phase, `agent` as the proposer and `who.email` from the owner's row; `Planned.Job` carries schedule, command, template, runs-as, calls with connector name and mode, secret names, rules in Tapas's words, derived examples; every other action's `Planned` marshals with no `job` key.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement `Plan` per the spec's call stack "an agent proposes the job".
- [ ] **Step 4:** Re-run. Expected: PASS.
- [ ] **Step 5: Commit** `feat(broker): plan a job with connector calls`.

### Task 17: `JobAction.Apply`, `jobs.API.PlanJob` and `ApplyJob`
**Rating:** complex

**Files:**
- Modify: `internal/connectors/broker/jobaction.go`, `internal/gateway/jobs/jobs.go` (`PlanJob`, `ApplyJob` beside `createFor` and `update`, reusing their checks and `envvars.AgentCreate`)
- Test: `internal/connectors/broker/jobaction_test.go`, `internal/gateway/jobs/plan_test.go` (through `apitest`)

**Interfaces:**
- Consumes: `store.Jobs.Grant`, `CreateWith(JobExtras.Connectors)` (Task 6); `model.Job.RunsDigest` (Task 5).
- Produces: `jobs.API.PlanJob(ctx, target, body) (connectors.JobPlanned, error)` (writes nothing); `jobs.API.ApplyJob(ctx, target, body, pin connectors.JobPin, c) error` (Q83). `Apply` repeats every `Plan` check as the approving owner, compares connector pins (409) and the job's version (409 `MsgJobChanged`, Q50), fills `Plan`, `ApprovedBy`, `ApprovedAt`, `OwnerEmail`, `RunsDigest`, `ProposedBy`, `ProposedByName`, then writes job and grant in one transaction.

- [ ] **Step 1: Failing tests** (integration half of the same test row): one approval creates the job with its grant and keeps the agent's `MadeBy` (Q46); changing an existing job's command through the plan writes both; version moved between plan and approve gives 409 and writes nothing; a connector's URL changed gives 409; Review Focus 4 (two create plans for one name: the second approval 409, the first job's grant untouched); the job form's own refusals (bad cron, unknown template) come back as 422 at plan time; a plan whose job body has `"env": []` and no parameters gives a grant that is not void right after approval (Task 6 review I1); `ProposedBy` is the proposing agent's short name, and the job's built run is in that agent's lock (`MakerOf` finds the app), not just `MadeBy` set (Task 6 review M5).
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Re-run. Expected: PASS.
- [ ] **Step 5: Commit** `feat(jobs): apply an approved job-connectors plan`.

### Task 18: Gateway wiring, rate limit and the token rule
**Rating:** complex

**Files:**
- Modify: `internal/gateway/mcp.go` (`jobActions(b, roles, jobs, supported, limit)`, the wrapper takes the per-person bucket and maps refusals to problems), `internal/gateway/mcp_local.go` (twin returns none), `internal/gateway/server.go` (`ExtraActions` gains `jobActions(..., executor is Kubernetes, ratelimit.NewBuckets(...))`), `internal/gateway/apps/plans.go` only if the non-agent workload token refusal for this action needs a hook there (Q20; `WorkloadTokenWrites` itself unchanged)
- Test: `internal/gateway/plans_jobs_test.go`, `internal/gateway/workload_tokens_test.go`

**Interfaces:**
- Consumes: Tasks 16-17.
- Produces: the action reachable at `POST /api/plans` with action `job-connectors`.

- [ ] **Step 1: Failing tests:** the sixth proposal at once by one person gets 429 with `Retry-After`, another person is unaffected; a job's own token proposing gets 403 (Journey 6); a coding agent app token gets 201; the action is absent from the generic propose tools' list; `WorkloadTokenWrites` test unchanged and passing.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement and regenerate OpenAPI and the UI client.
- [ ] **Step 4:** Re-run the Validation rows. Expected: PASS.
- [ ] **Step 5:** Update contract and pattern entries. **Commit** `feat(gateway): offer the job-connectors plan action`.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 12: Job page data and removing the call list
**Goal:** `GET /api/jobs/{name}` shows a job's calls, rules, examples and whether the grant still holds, and the owner can remove the call list from a browser session with no plan.
**Repos / branches:** tapas: `slice/job-connectors-12-job-api` (base: `slice/job-connectors-11-plan-action`, #221)
**PRs:** tapas#12 "Job API: show and remove connector calls"
**Depends on:** Slice 11
**Contracts touched:** `GET /api/jobs/{name}` `JobDetail` gains `connectors`, `DELETE /api/jobs/{name}/connectors` (browser session only), `authn.sessionOnlyRoutes` gains the job connectors path
**Docs updated:** `docs/architecture/contracts.md` (`GET /api/jobs/{name}` `JobDetail` gains `connectors`; `DELETE /api/jobs/{name}/connectors` (browser session only); `authn.sessionOnlyRoutes` gains the job connectors path)
**Advances journeys:** 1, 6
**Flag:** n/a (rationale: merged before the flag existed; see the spec's Rollout and Q90)
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| unit | `go test -count=1 ./internal/gateway/...` | ok, `parity_test.go` included |
| openapi | `make openapi && cd ui && pnpm gen:api && pnpm typecheck` | ok; generated diff committed |

**Evidence (2026-12-10, on fdf49bba plus staged Task 19):** unit: `go test -count=1 ./internal/gateway/...` ok, `parity_test.go` included and unchanged. openapi: `make openapi && cd ui && pnpm gen:api && pnpm typecheck` ok, regenerated files match the staged ones. local: `make test-local` exit 0. Task 19 review (opus): spec compliant, 0 Critical, 0 Important; the detail never carries the plan handle or stored email; `valid` comes from `GrantVoid` per read and an error is a 500; the DELETE refuses every token before its scope and in the handler, and a probe of path and method variants found no bypass; a `PUT` with `connectors` is 422 with the list unchanged. Minors fixed: tests table-driven, the 409 branch tested, contracts list.

**Checkpoint review:** (fable-reviewer, 2026-12-10) C1 major, block: `recipient-is-owner` examples in the detail carry the owner's address, against "never the stored email"; owner decided Q85 (show examples as approved, no `ownerEmail` field), pinned by a test with a real `recipient-is-owner` example. C2 minor: the DELETE can answer 409 when the job was saved meanwhile; recorded. Holds up: the session-only boundary in both layers with path variants, owner-only, one source for validity (`GrantVoid` in the detail and the broker), the controller's token revocation through `JobTokenWanted`, and Journey 6's direct write refused.

### Task 19: `JobDetail.connectors` and `DELETE .../connectors`
**Rating:** complex

**Files:**
- Modify: `internal/gateway/jobs/view.go` (`JobDetail.connectors`), `internal/gateway/jobs/jobs.go` (`removeConnectors`, registered with `Security: authn.SessionOnly`), `internal/gateway/authn/authn.go` (`sessionOnlyRoutes` entry; `IsJobConnectorsChange`)
- Test: `internal/gateway/jobs/jobs_test.go`, `internal/gateway/parity_test.go` (unchanged, must pass)

**Interfaces:**
- Consumes: `GrantVoid` (Task 14), `store.Jobs.DropConnectors` (Task 6).
- Produces: `JobDetail.connectors` (absent without a call list; calls, rules' title and description, examples, approved by and at, `valid`, `voidReason`; never the plan handle or the stored email); the DELETE route (204 whether or not there was a list; owner only, not a platform admin; any API token 403).

- [ ] **Step 1: Failing tests** (the spec's test row "Removing the call list", API half): detail shows calls and `valid: true`; after a command change `valid: false`, `voidReason: job-changed`; the response holds no `ownerEmail` or `plan`; session DELETE removes the list (204) and a second gives 204; a personal token, an agent token and a job token each get 403; another person and a platform admin get 403 or 404 as other owner-only job routes answer; the parity test passes; a direct `PUT /api/jobs/{name}` body with a `connectors` field does not change the stored list (Journey 6).
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement; regenerate the OpenAPI document and UI client.
- [ ] **Step 4:** Re-run the Validation rows. Expected: PASS.
- [ ] **Step 5:** Contract entries. **Commit** `feat(jobs): show and remove a job's connector calls`.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 13: The run's pod gets the helper
**Goal:** A run of a job with a call list gets the `agent-helper` native sidecar holding a `connectors` token and sending the run's id and attempt on `/mcp`, while every other job's pod is unchanged.
**Repos / branches:** tapas: `slice/job-connectors-13-run-pod` (base: `slice/job-connectors-12-job-api`)
**PRs:** tapas#13 "Run pods with the agent helper for connector calls"
**Depends on:** Slice 12
**Contracts touched:** Agent helper: sends the run's row id and attempt on `/mcp`, drops incoming ones, `workspace.HelperUnit` (shared helper unit builder), A run's pod: `agent-helper` sidecar and no token in the main container, when the job has a call list, `workload.RunState` gains `Attempt`
**Docs updated:** `docs/architecture/contracts.md` (Agent helper: sends the run's row id and attempt on `/mcp`, drops incoming ones, with the stale "Agent helper route `/frames`" text fixed to list `/mcp`, Q25; `workspace.HelperUnit` (shared helper unit builder); A run's pod: `agent-helper` sidecar and no token in the main container, when the job has a call list)
**Advances journeys:** 2, 11
**Flag:** n/a (rationale: merged before the flag existed; see the spec's Rollout and Q90)
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| unit | `go test -count=1 ./internal/agenthelper/... ./internal/cli/podcmd/... ./internal/controller/... ./internal/executor/... ./internal/workload/...` | ok (envtest via `make test` if the controller tests need it) |
| journey 11 | `go test -count=1 -run TestJobWithoutConnectorsPodIsUnchanged ./internal/controller/jobs/` | ok |
| existing | `JAVO_CLUSTER=kind make up && KUBECONFIG=.dev/kubeconfig JAVO_E2E_TARGET=kind go test -tags e2e -count=1 -run '^(TestSampleJob|TestCustomCommandJob)$' ./test/e2e/` | ok (Journey 11's second half) |

**Evidence (2026-12-10, on 06bcb785 plus staged Tasks 20-23):** unit: `go test -count=1 ./internal/agenthelper/... ./internal/cli/podcmd/... ./internal/controller/... ./internal/executor/... ./internal/workload/...` (envtest 1.37.0) ok. journey 11: `TestJobWithoutConnectorsPodIsUnchanged` ok; its golden specs (plain, `apiToken`, scheduled) were written from the code before Task 23 and rebuilt independently by the reviewer from that code, byte-identical (sha256 recorded in the ledger). existing (kind e2e, a separate cluster `javo-e2e` on ports 8950/8951 with Helm v4.3.1, as `scripts/dev/up.sh` needs it): `TestCustomCommandJob` ok; `TestSampleJob` fails, not from this slice: it takes the first template with a sample and wants `jobs-python`, but `jobs-command` has had a sample since 20b20814 (files untouched by this branch). Task 20 review (opus): clean; a raw-HTTP probe found no way for a client's `Tapas-Run` or `Tapas-Run-Attempt` to reach the gateway (case, repeats, trailers, `Connection`, WebSocket, underscores). Task 21: the golden agent app specs pass on the original and the refactored code. Task 22 review (opus): clean; `lastPod` and `Attempt` share one ordering. Task 23 review (opus): clean; the main container cannot reach the token (no shared PID namespace, no service account token, no secret volume); minors fixed, including dropping the token on any executor that is not Kubernetes.

**Checkpoint review:** (fable-reviewer, 2026-12-10) C1 major: removing the call list mid-run deleted the Secret a retry pod's helper needs; owner decided Q86 (revoke now, delete the bundle once no run is active), fixed with tests. C2: the kind e2e row had not run when the review began; it ran afterwards (evidence above). C3 minor: a job's main container lacked `JAVO_MCP_URL`, which an agent app's gets; ruled to add it on pods with a call list (Goal 7). Seven undeclared deviations recorded. Holds up: the Journey 11 goldens (rebuilt from the base independently), helper headers on both sides from shared constants, attempt naming, token isolation, the token lifecycle, host runs, agent-made jobs still reach `127.0.0.1:7690`, and the OpenAPI enum.

### Task 20: Helper run headers and the `--run` flag
**Rating:** complex

**Files:**
- Modify: `internal/agenthelper/agenthelper.go` (`RunHeader`, `AttemptHeader`, `Config.Run`, `Config.Attempt`), `internal/cli/podcmd/agent_helper.go` (`--run`; attempt from the pod's name via the downward-API env var the controller sets, `TAPAS_POD_NAME`)
- Test: `internal/agenthelper/agenthelper_test.go`, `internal/cli/podcmd/agent_helper_test.go`

**Interfaces:**
- Produces: on `/mcp` only, with `Run` set, the helper sets `Tapas-Run` and `Tapas-Run-Attempt`; it always drops incoming headers of those names; without `Run` it sends neither.

- [ ] **Step 1: Failing tests** (the spec's test row "Helper"): with `Run` set both headers reach the upstream; incoming values are replaced, not appended; without `Run` neither header reaches upstream even if the client sent them; other routes unchanged.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Re-run. Expected: PASS.
- [ ] **Step 5: Commit** `feat(agenthelper): name the run on /mcp`.

### Task 21: Extract `workspace.HelperUnit`
**Rating:** routine

**Files:**
- Modify: `internal/controller/workspace/agenthelper.go` (`HelperUnit`; `addAgentHelper` calls it)
- Test: `internal/controller/workspace/agenthelper_test.go`

**Interfaces:**
- Produces: `workspace.HelperUnit(runner podspec.Image, env []workload.Env, args ...string) (workload.Unit, workload.Volume, workload.Mount)`.

- [ ] **Step 1:** Capture today's agent app pod spec in a test as the expected value (`TestAgentAppHelperUnchanged`); run it. Expected: PASS before the change.
- [ ] **Step 2:** Extract `HelperUnit`; `addAgentHelper` calls it.
- [ ] **Step 3:** Re-run. Expected: PASS, same spec.
- [ ] **Step 4: Commit** `refactor(workspace): one builder for the agent helper unit`.

### Task 22: `RunState.Attempt` on Kubernetes
**Rating:** complex

**Files:**
- Modify: `internal/workload/state.go`, `internal/executor/kube/run.go:34` (newest pod's name), `internal/executor/supervise/batch.go:329` (leave `""`)
- Test: `internal/executor/kube/run_test.go`

**Interfaces:**
- Produces: `workload.RunState.Attempt string`.

- [ ] **Step 1: Failing test:** with two pods of one run (first failed, second running), `Attempt` is the second pod's name; with none, `""`.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement (newest by creation time, ties by name).
- [ ] **Step 4:** Re-run. Expected: PASS.
- [ ] **Step 5: Commit** `feat(kube): report a run's newest attempt`.

### Task 23: `syncConnectorToken` and the helper in `planRun`
**Rating:** complex

**Files:**
- Modify: `internal/controller/jobs/reconciler.go` (`syncConnectorToken`: mint scope `connectors` into bundle `<job>.job-connectors` when `Connectors` is set, revoke and delete it when not; `Inputs.Connectors`), `internal/controller/jobs/build.go` (`planRun` adds `HelperUnit(..., "--run", run)` and `TAPAS_POD_NAME` from the downward API when `Inputs.Connectors` is set; the main container gets no connector token and keeps a template's own API token as today), `internal/executor/kube/observe.go` only if Slice 1's C3 showed the sidecar changes the outcome
- Test: `internal/controller/jobs/build_test.go`, `internal/controller/jobs/reconciler_test.go`, `internal/controller/jobs/testdata/` (golden pod specs)

**Interfaces:**
- Consumes: Tasks 20-22, `token.ScopeConnectors` (Task 4).
- Produces: the run pod contract from the spec's paragraph "A run's pod".

- [ ] **Step 1: Failing tests** (the spec's test row "Run pod"): `TestJobWithoutConnectorsPodIsUnchanged` compares against golden specs written from `main` before this change for a plain job, a job with `apiToken`, and a scheduled job (Journey 11); a job with `Connectors` has an `agent-helper` init container with `restartPolicy: Always`, args include `--run <run id>`, env holds the token from the bundle, and the main container has no connector token in env or mounts; `syncConnectorToken` mints once, keeps the token across reconciles, and revokes and deletes the bundle after `DropConnectors`; a host-executor run never gets the helper; `GET /api/tokens` lists the job's token with scope `connectors`, and the `TokenView.scope` enum (`internal/gateway/authn/tokens.go:33`) includes `connectors`, with `ui/openapi.json` and `ui/src/api/` regenerated (Slice 3 checkpoint C2).
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run the Validation rows, the kind e2e row included. Expected: PASS.
- [ ] **Step 5:** Contract entries (fix the stale helper-route text). **Commit** `feat(jobs): run pods carry the agent helper for connector calls`.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 14: Refusals decide the run's outcome
**Goal:** A run whose last attempt had a refused connector call ends `Failed` with that refusal's specific reason, whatever its exit code, and the owner's failure notice says why.
**Repos / branches:** tapas: `slice/job-connectors-14-run-outcome` (base: `slice/job-connectors-13-run-pod`)
**PRs:** tapas#14 "Refused connector calls fail the run"
**Depends on:** Slice 13
**Contracts touched:** Run reasons `ConnectorCallRefused`, `ConnectorNotConnected`, `OwnerSignInNeeded`, `status.DeriveRun`
**Docs updated:** `docs/architecture/contracts.md` (Run reasons), `docs/architecture/patterns.md` (A run's outcome is derived by pure functions in `internal/jobs/status` from what the executor saw; the controller alone writes run rows and job status, the gateway never does: refusals are a second pure overlay)
**Advances journeys:** 4, 8
**Flag:** n/a (rationale: merged before the flag existed; see the spec's Rollout and Q90)
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| unit | `go test -count=1 ./internal/jobs/... ./internal/controller/jobs/...` | ok |

**Evidence (2026-12-10, on 1b12ce10 plus staged Task 24):** unit: `go test -count=1 ./internal/jobs/... ./internal/controller/jobs/...` (envtest 1.37.0) ok; `./test/helm/` ok (the notice test). journeys 4, 8: `TestARefusedCallInTheLastAttemptFailsTheRecordedRun` (exit 0 and exit 1 with a refusal end `Failed` with its reason; an earlier attempt's refusal leaves a success) and `TestTheExampleNoticeShowsTheReconnectLink` (an empty run message still carries `/settings/connections` through `todo`) ok. Task 24 review (opus): spec pass, no Critical or Important. Minors: a finished Job whose pod is gone before the controller looks has no attempt name, so its refusals are not read (accepted in Design Risks); a refusal written after the run is recorded is not applied; job code that writes `RunOutOfMemory` to its termination log keeps its refusal out of the notice (follow-up); the notice test uses `TemplateVars`, not the production escaper (checked by hand); the store-error retry has no seam to test.

**Checkpoint review:** (fable-reviewer, 2026-12-10) no blocking findings. C1 minor: a run that ends `Lost` after a refused call (the runner dies without a usable termination message) keeps `RunLost`, as the spec says, so the notice does not name the refusal; with the forged `RunOutOfMemory` case this goes to one follow-up (which outcomes a refusal may replace is the owner's call). Holds up: the signature, the overlay applied exactly once, fail-safe on a store error, the last-attempt rule, the first-refusal order, the kept reasons, the notice surviving the production escaper (read by hand), and the docs.

### Task 24: `status.WithRefusals`, the reconciler overlay and the notice
**Rating:** complex

**Files:**
- Modify: `internal/jobs/status/run.go` (`WithRefusals`; `EmittedReasons` lists the three), `internal/controller/jobs/reconciler.go` (after `DeriveRun`, read `RunRefusals(run.ID, state.Attempt)` and apply `WithRefusals` before `RecordRun`)
- Test: `internal/jobs/status/run_test.go`, `internal/controller/jobs/reconciler_test.go`, `internal/jobs/notify/notify_test.go`

**Interfaces:**
- Consumes: `store.Jobs.RunRefusals` (Task 7), `workload.RunState.Attempt` (Task 22).
- Produces: `status.WithRefusals(run model.Run, lastAttempt []model.RunRefusal) model.Run`.

- [ ] **Step 1: Failing tests** (the spec's test row "Run outcome"): exit 0 with a refusal in the last attempt is `Failed` with the first refusal's reason; exit 1 likewise; an earlier attempt's refusal alone does not change a succeeded run (Q51); cancelled, timed out, lost and out of memory keep their own reason; no refusals gives `DeriveRun`'s result unchanged. Notify: the chart's default notice template rendered with `ConnectorNotConnected` contains `/settings/connections` (Design Risks row "The notice shows the reconnect link").
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Re-run. Expected: PASS.
- [ ] **Step 5:** Contract and pattern entries. **Commit** `feat(jobs): a refused connector call fails the run with its reason`.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 15: End-to-end on kind
**Goal:** The whole path, from proposal to approved job to scheduled and manual runs that call a fake connector, is proven on a kind cluster, refusals and lapsed connections included.
**Repos / branches:** tapas: `slice/job-connectors-15-e2e` (base: `slice/job-connectors-14-run-outcome`)
**PRs:** tapas#15 "End-to-end test for job connector calls"
**Depends on:** Slice 14
**Contracts touched:** none
**Docs updated:** none
**Advances journeys:** 2, 3, 4, 5, 6, 8, 10, 11
**Flag:** introduces connectors.jobs
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| e2e | `JAVO_CLUSTER=kind make up && KUBECONFIG=.dev/kubeconfig JAVO_E2E_TARGET=kind go test -tags e2e -count=1 -v -run '^TestJobConnectors' ./test/e2e/` | ok; every subtest named |
| regress | same with `-run '^(TestSampleJob|TestCustomCommandJob|TestJobGetsASecret)$'` | ok |
| flag-off | `go test -count=1 -run 'TestJobConnectorPlansAreOffByDefault' ./internal/config/ && go test -count=1 -run 'TestAJobPlanWhileJobPlansAreOffSaysSo|TestApprovingAJobPlanWhileJobPlansAreOffSaysSo' ./internal/gateway/` | ok: the setting is off by default; with it off, proposing and approving are 409 `MsgJobPlansOff` and no job is written |

**Evidence (2026-12-11, on dc72828f plus staged Tasks 25-26, kind cluster `javo-tapas-s15` from a worktree of its own, Helm v4.3.1):** e2e: `go test -tags e2e -count=1 -timeout 90m -v -run '^TestJobConnectors' ./test/e2e/` ok (544 s), every subtest named and passing: RunsUnattended, WriteWithinRules, WriteOutsideRulesRefused, UnlistedToolRefused, OrgRuleWins (deny, require_approval), CommandChangeVoids, ToolModeChangeVoids, JobTokenCannotPropose, LapsedConnection, AgentProposedJobKeepsLandlock, UnreachableCollector, NewestAttemptMatches. The release's user values are equal before and after. regress: `TestCustomCommandJob` and `TestJobGetsASecret` ok; `TestSampleJob` fails as on `main` (it wants `jobs-python` first; `jobs-command` has had a sample since 20b20814). `make test-local`, `go vet ./...`, `go vet -tags e2e ./test/e2e/` clean. No feature code changed. Task 25 review (sonnet): 4 Important fixed in round 1 (the fake only deployed with `JAVO_E2E_GIT`, so the suite could pass all skipped; no catalog id, so job templates did not cover it; recorded calls were not attributable; `Fatalf` on a parent test). Task 26 review (opus): no Critical or Important; round 1 restored prior values on each helm change, and made RunsUnattended, CommandChangeVoids and NewestAttemptMatches prove their journeys fully. Minors left: the restore is exact for leaf keys only (every caller passes a leaf), and the OTel cleanup assumes no collector was configured before (`up.sh` configures none). Follow-ups filed: #236, #237.

**Checkpoint review:** (fable-reviewer, 2026-12-11) no blocking findings; its own rerun of `TestJobConnectors` and `TestFakeConnector` on kind passed (393 s). C1 major: the regress row is not green (`TestSampleJob`, red on `main`), recorded as a deviation for the owner. C2 minor: Journey 2's output file is checked through the run log, recorded as a deviation. C3 minor: `make e2e-full` keeps its 40 minute timeout while gaining a serial suite of several minutes; not measured. C4 minor: two comments named the old deploy script, fixed. C5 minor: the suite leaves the fake registered as `gmail` on a kind cluster; the failure message says how to remove it. Holds up: every subtest proves its claim (void, token refusal and attempt match both ways), the release is restored, no feature code changed, it cannot skip silently on kind, no secrets in logs, `up.sh` changes are kind-only.

### Task 25: Fake connector on kind
**Rating:** routine

**Files:**
- Create: `test/e2e/manifests/fake-connector.yaml` (or the form Slice 1's C4 recipe names)
- Modify: the kind values the dev scripts use for `connectors.internalHosts`

**Interfaces:**
- Produces: a fake MCP connector reachable in-cluster with tools `send_message` (write) and a read tool, recording each call for the test to read; a helper in the e2e package that connects a test person to it.

- [ ] **Step 1:** Apply C4's recipe as checked-in manifests and a `connectFake(t, person)` helper.
- [ ] **Step 2:** A smoke subtest lists the fake's tools through `/mcp` with a personal token. Expected: PASS.
- [ ] **Step 3: Commit** `test(e2e): a fake connector on kind`.

### Task 26: `TestJobConnectors`
**Rating:** complex

**Files:**
- Create: `test/e2e/job_connectors_test.go`

**Interfaces:**
- Consumes: Task 25's helpers; the plan action through `POST /api/plans`; approval through a browser-session client as `jobs_test.go` does.

- [ ] **Step 1: Write subtests** (the spec's test row "Whole path"): `RunsUnattended` (Journey 2: manual and scheduled runs Succeeded, the fake saw the read, no new pending plans); `WriteWithinRules` and `WriteOutsideRulesRefused` (Journey 3); `UnlistedToolRefused` (Journey 4: run `Failed`, `ConnectorCallRefused`, tool named); `OrgRuleWins` with a deny rule and with a `require_approval` rule (Journey 5); `CommandChangeVoids`, `ToolModeChangeVoids` and `JobTokenCannotPropose` (Journey 6); `LapsedConnection` (Journey 8: `needs_reauth` gives `ConnectorNotConnected`; reconnect; next run Succeeded); `AgentProposedJobKeepsLandlock` (Q46); `UnreachableCollector` (Journey 10: gateway with `OTEL_EXPORTER_OTLP_ENDPOINT=http://127.0.0.1:1`, run Succeeded); `NewestAttemptMatches` (Design Risks: the header attempt equals `RunState.Attempt` after a retried run).
- [ ] **Step 2:** Run the e2e row. Expected: PASS; on a failure fix the code in the slice that owns it (record a Deviations row) and re-run.
- [ ] **Step 3:** Run the regression row. Expected: PASS.
- [ ] **Step 4: Commit** `test(e2e): jobs that make approved connector calls`.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 16: Approval page and job page UI
**Goal:** The approval page shows a `job-connectors` plan in Tapas's own words (schedule, command, secrets, each call, each rule, derived examples as allowed and denied cases, "runs as you", the file note) with no Rego anywhere, and the job page shows the grant read-only with a button to remove it.
**Repos / branches:** tapas: `slice/job-connectors-16-ui` (base: `slice/job-connectors-15-e2e`)
**PRs:** tapas#16 "UI: approve and view a job's connector calls"
**Depends on:** Slice 15
**Contracts touched:** none
**Docs updated:** none
**Advances journeys:** 1
**Flag:** behind connectors.jobs
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| ui | `cd ui && pnpm typecheck && pnpm test` | ok |
| look | run the app (`make up`), open an approval and a job page with the fixtures' data | screenshots pasted |
| flag-off | `cd ui && pnpm test`, with fixtures of a plan list and a job with no `connectors` | ok: the plan list and job page render as before; nothing new shows without a job plan or a grant |

### Task 27: `JobConnectorsPlan` and the job page section
**Rating:** routine

**Files:**
- Create: `ui/src/features/approvals/JobConnectorsPlan.tsx`, `ui/src/features/approvals/JobConnectorsPlan.test.tsx`
- Modify: `ui/src/features/approvals/copy.tsx` (case for `job-connectors` passing `plan.planned.job`), `ui/src/features/jobs/JobDetail.tsx` (read-only calls, rules, examples, approved by and at; a "not valid" banner with the void reason; "Remove connector access" calling the DELETE), `ui/src/features/jobs/JobDetail.test.tsx`

**Interfaces:**
- Consumes: generated types for `Planned.job` and `JobDetail.connectors` (Slices 11, 12).

- [ ] **Step 1: Failing tests** (the spec's test row "Approval page and job page"): fixture plan renders schedule, command, secret names, each call with connector name and mode, each rule's title and description, examples under "Allowed" and "Denied", "Runs as you", and the sentence that the script file's contents are not covered (Q18); no element contains `package ` or `deny` Rego text; a write call covered only by `max-calls-per-run` shows that its arguments are not checked (Design Risks row "Three templates ..."); job page renders the grant and the void banner, and the remove button calls `DELETE /api/jobs/{name}/connectors` after a confirm.
- [ ] **Step 2:** `cd ui && pnpm test`. Expected: FAIL.
- [ ] **Step 3:** Implement; words from the existing approvals copy style.
- [ ] **Step 4:** Re-run the Validation rows. Expected: PASS.
- [ ] **Step 5: Commit** `feat(ui): approve and view a job's connector calls`.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 17: Agents guide and user docs
**Goal:** A coding agent asked for scheduled work that uses a connector takes the `job-connectors` plan path, and a person can read how it works.
**Repos / branches:** tapas: `slice/job-connectors-17-guide` (base: `slice/job-connectors-16-ui`)
**PRs:** tapas#17 "Agents guide: scheduled work with connectors"
**Depends on:** Slice 16
**Contracts touched:** API guide (`AGENTS.md`): new section on scheduled work that uses connectors
**Docs updated:** `docs/architecture/contracts.md` (API guide entry), `site/src/content/docs/using/jobs.mdx`
**Advances journeys:** 12
**Flag:** n/a (rationale: docs; they say the plans are off until the install turns them on)
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| unit | `go test -count=1 ./internal/controller/workspace/... ./internal/gateway/ -run 'AgentsGuide'` | ok |
| docs | `make docs` | builds |

**Evidence (2026-12-11, on aab80b5e plus staged Task 28):** unit: `go test -count=1 ./internal/controller/workspace/... ./internal/gateway/ ./internal/connectors/broker/ -run 'AgentsGuide'` ok (workspace has no guide test; the guide's own tests are in `gateway` and `broker`). docs: `make docs` builds. `make test-local` ok. journey 12: `TestAgentsGuideExamplesAreProposalsTheActionTakes` parses every `json job-connectors` block of the real guide with the action's own strict reader, and the gateway test names `job-connectors`, every template id with its parameters, the helper address, and the no-daemon and no-token lines. Task 28 review (sonnet): spec pass, no Critical or Important; round 1 said the connector prefix is the install's own name (templates cover by connector kind), said where a tool's mode shows (`annotations.readOnlyHint`, the write note), and quoted the refusal for a write tool with no rule. The quoted texts were checked against `broker/tools.go`, `opa/jobrules.go` and `reasons/messages.go`.

### Task 28: The guide section and the jobs page
**Rating:** routine

**Files:**
- Modify: `internal/controller/workspace/agents_guide.md`, `site/src/content/docs/using/jobs.mdx`
- Test: `internal/gateway/agents_guide_test.go`

**Interfaces:**
- Consumes: the action's body shape (Task 16), template ids and parameters (Task 9), helper address (Global Constraints), Slice 1's session note.

- [ ] **Step 1: Failing test:** the guide names `job-connectors`, each template id, `http://127.0.0.1:7690/mcp`, and says not to run a daemon in an app or ask for a personal access token.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Write the section: when to use it, the body with one worked example per Intent example, which tools need which template, what a refusal looks like, that the job's script gets no credential. Add a "Jobs that use connectors" section to `jobs.mdx` for people: what the approval shows, removing access, what voids a grant, the sign-in age note (Q19).
- [ ] **Step 4:** Re-run the Validation rows. Expected: PASS.
- [ ] **Step 5: Commit** `docs: guide agents to scheduled work with connectors`.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Slice 18: PowerShift rollout and narrated journeys
**Goal:** The stack's top branch runs on powershift and the narrated journeys have evidence before anything merges to `main`.
**Repos / branches:** tapas: `slice/job-connectors-18-rollout` (base: `slice/job-connectors-17-guide`)
**PRs:** tapas#18 "Evidence for job connector calls on powershift"
**Depends on:** Slice 17; Slice 16 (tapas#253) merged, for Task 29's UI and `contracts.md` steps
**Contracts touched:** `actions.Planned` (`JobPlanRule` gains `tool`, changed-compatible); `GET /api/jobs/{name}` (`JobRuleView` gains `template` and `tool`, changed-compatible)
**Docs updated:** `docs/superpowers/plans/2026-12-08-job-connector-calls.md` (Journeys Evidence column); `docs/architecture/contracts.md` (`actions.Planned`, `GET /api/jobs/{name}` and `DELETE /api/jobs/{name}/connectors` entries); the spec (a Q row for the rule's `tool`)
**Advances journeys:** 1, 2, 8, 10, 12
**Flag:** dark connectors.jobs, flips connectors.jobs
**Validation:**
| Step | Command / action | Expected |
|---|---|---|
| unit | `go test -count=1 ./internal/connectors/... ./internal/gateway/...` and `cd ui && pnpm typecheck && pnpm test` | PASS, with the rule's `tool` asserted on the plan and on the job detail |
| ui-warning | `uncheckedWrites` test: calls `google-gmail__send_message` (recipient rule) and `gmail__send_message` (call cap only) | `gmail__send_message` is flagged; the job page shows the warning too |
| journeys | every Journeys row | Evidence cell filled with a fresh result, none failing |
| rollback | the owner's note of how powershift goes back to `main` | recorded |
| flag-off | deploy `main` to powershift with `config.connectors.jobs.enabled` unset; an agent's job-connectors proposal | refused with `MsgJobPlansOff`; existing jobs, apps and connector calls unchanged |
| flag-on | set `config.connectors.jobs.enabled: true` on powershift only, then walk the journeys (check a Gmail proposal first: final review M7) | every journey passes; then the chart default changes to on in this slice |

**Evidence (2026-12-11 to 2026-12-12, powershift):** unit: Task 29's `go test` packages and `pnpm typecheck` ok; UI approvals and jobs tests 157 pass (#256), 158 with #261. ui-warning: `does not take a rule on google-gmail__send_message for one on gmail__send_message` passes and fails on the old regex; the job page shows the warning (`JobDetail.test.tsx`). flag-off (openteams-ai/powershift.openteams.app#61, image `deploy-job-connectors-rollout-730d444`, `main` 3fa3fa2a plus #240 and #256): an agent's `job-connectors` proposal answered 409 with `MsgJobPlansOff` and stored nothing; no app pod restarted; a scheduled job of another person succeeded; `tools/list` through the helper listed 167 tools. flag-on (powershift#62): first a Gmail proposal (M7): every Gmail tool has a schema, the plan carried 2 rules and 6 examples and no false warning on the `gmail` slug; declined. journeys: every row of the Journeys table has its evidence. release: v0.5.16 (signed tag on a4fb0f41, image `quay.io/nebari/javo:0.5.16` sha256:6b0f1bdc) deployed by powershift#63 with `config.connectors.jobs.enabled: true` kept there; Argo CD Synced and Healthy, the grant still valid. rollback: restore the previous pins in `apps/pack-apps/javo.yaml` and `apps/pack-values/javo.yaml` (recorded in each powershift PR); removing the `jobs` block refuses new plans and approvals while approved jobs keep running.

### Task 29: Each rule names its tool, and the docs list the UI's calls
**Rating:** routine

From the #253 review (2026-12-11): the approval card finds the write calls with unchecked arguments by matching tool names in each rule's words, which misses a call whose slug ends another slug after a `-` (`gmail` in `google-gmail`). The server knows each rule's tool and drops it (`internal/connectors/broker/jobaction.go:630`).

**Files:**
- Modify: `internal/actions` (`JobPlanRule`), `internal/connectors/broker/jobaction.go`, `internal/gateway/jobs/view.go` (`JobRuleView`), the generated UI client, `ui/src/features/approvals/JobConnectorsPlan.tsx`, `ui/src/features/jobs/JobDetail.tsx`, `docs/architecture/contracts.md`, the spec (Q row)
- Test: `internal/connectors/broker/jobaction_test.go`, `internal/gateway/jobs` detail test, `ui/src/features/approvals/JobConnectorsPlan.test.tsx`, `ui/src/features/jobs/JobDetail.test.tsx`

**Interfaces:**
- Produces: `actions.JobPlanRule.Tool string` (`json:"tool"`) and `JobRuleView.Template string` (`json:"template"`), `JobRuleView.Tool string` (`json:"tool"`): the template id as stored on the grant, and the full call name `<slug>__<tool>` the rule guards, as on the call list.

- [x] **Step 1: Failing tests:** the plan's rules carry their tool, and the job detail's rules their template and tool; `uncheckedWrites` given the `google-gmail` / `gmail` calls above flags `gmail__send_message`.
- [x] **Step 2:** Run. Expected: FAIL.
- [x] **Step 3:** Fill `Tool` where `jobaction.go` builds `JobPlanRule` and `Template` and `Tool` where `view.go` builds `JobRuleView` (from the grant's stored `JobRuleUse`); regenerate the UI client; `uncheckedWrites` compares `rule.tool` with the call's tool instead of matching the rule's words, and the job page passes its rules' templates and tools so it shows the warning too.
- [x] **Step 4:** Run. Expected: PASS.
- [x] **Step 5:** `contracts.md`: `DELETE /api/jobs/{name}/connectors` consumers name `ui/src/features/jobs/queries.ts` (`useRemoveJobConnectors`, used by `JobDetail.tsx`); `actions.Planned` consumers add `ui/src/features/approvals/copy.tsx` and `JobConnectorsPlan.tsx`; `JobPlanRule` lists `tool` and `JobRuleView` lists `template` and `tool`. Add the spec's Q row.
- [x] **Step 6: Commit** `feat(jobs): each job rule names the tool it guards`.

### Task 30: Deploy, run the narrated journeys, file the follow-up
**Rating:** complex

**Files:**
- Modify: this plan's Journeys Evidence column; powershift's GitOps config only with the owner's go-ahead

- [x] **Step 1:** Build the image from the top branch. Ask the owner before any change to powershift's GitOps repo; deploy once they say go.
- [x] **Step 2:** Journey 1: a pi agent proposes the nightly GitHub sync; screenshot the approval page; approve; `GET /api/jobs/NAME` shows the grant.
- [x] **Step 3:** Journey 2 (real GitHub run via "Run now" and the next scheduled slot), Journey 8 (mark the connection `needs_reauth`; screenshot the notice; reconnect; next run Succeeded), Journey 10 (spans in the cluster's trace backend), Journey 12 (a fresh pi session's transcript).
- [x] **Step 4:** Paste evidence for every Journeys row, the automated ones from Slices 4-16's evidence.
- [x] **Step 5:** Draft the follow-up issue (Q67: try job-call input in the policy evaluate endpoint) and show it to the owner; open it only after they approve. Filed as #265 (low priority) on 2026-12-12.
- [x] **Step 6: Commit** `docs: evidence for job connector calls`.

**Checkpoint (controller, after the last task; implementers ignore):** run validation, paste evidence, open PR(s), STOP for go-ahead.

## Deviations
| Slice | Task | Spec or plan said | What was built | Reason | User approved |
|---|---|---|---|---|---|
| 1 | 1 | Q68: `recipient-is-owner` covers google-gmail `send_email`, `send_message`, `send_draft` | Q71: covers `send_message`, `reply`, `forward`, `create_draft`, `update_draft`, fail closed (draftId denied; non-empty `to`; reply needs non-empty `cc`, no replyAll) | The live Gmail server has no `send_email` or `send_draft`; `reply` and `forward` send; drafts and threads imply recipients | yes (2026-12-08) |
| 1 | 1 | `repo-in-orgs` coverage of extra GitHub properties left to Task 9 | Q72 (`fork_repository` needs `organization` in `orgs`), Q73 (optional-repo tools, `parent_owner`/`parent_repo`, `head` owner prefix; `reviewers` unchecked) | Checkpoint review: forks to a personal account and fork heads escape the check | yes (2026-12-08) |
| 1 | 8 | Task 8 edits `email.rego` for the `input.grant` variant only | Q74: Task 8 also fixes the example's `send` set to the live sending tools | The shipped set names tools that do not exist and misses `reply`, `forward` | yes (2026-12-08) |
| 1 | 1 | C1 on a dev cluster with a test person | Run on powershift with the owner's own read token, `tools/list` only | No dev cluster has the connectors connected | yes (2026-12-08) |
| 1 | 2 | C3 by hand-editing one run's pod spec | Four hand-written Jobs on kind, their status fed to `ObserveRun`/`DeriveRun` in a deleted scratch test | Same question answered without a reconciler run; retries not exercised (noted in C3) | n/a (within the brief's scratch test) |
| all | Checkpoint | STOP for go-ahead after each slice | Commit, push and open the stacked PR when task reviews and the Fable checkpoint review approve, then continue | Owner's direction | yes (2026-12-08) |
| 16 | 27 | Slice 16 run in this stack | Handed to Johnny; branch from Slice 12 once its PR is open | Owner's direction: back end and docs here | yes (2026-12-08) |
| 3 | 4 | Spec line 261: "A mount behind `RequireAgentToken` skips the scope's method rule" | Left out of the contract entry | `RequireAgentToken` was removed on 2026-12-05 (patterns.md:58); `/mcp` uses `LiveCaller`, which does not call `Allows`, and Task 15 covers that path | n/a (stale spec text, no behaviour change) |
| 4 | 6 | `Grant` takes `c.RunsDigest` from the caller; spec comment: `ProposedBy` is the agent app's object name | The store computes `RunsDigest` after `fn` (and in `CreateWith`); `ProposedBy` is the short name, `ProposedByName` the app's `Name`; spec comment corrected | A caller-built digest could void a grant at birth (empty vs nil slices); `MadeBy` and `agent.name` are the short name (`authn.go:882`, `caller.go:21`) | n/a (internal signature unchanged; spec comment error) |
| 4 | 5 | Spec invariant "every `write` call has a template use" says nothing of how a use names its tool | `Validate` refuses a rule use without a string `params.tool`, and matches it to a call by the full `<slug>__<tool>` name | The only name the grant carries; short names collide across connectors | n/a (controller ruling, no contract change) |
| 4 | 5 | Review Focus 2: "an `env` map ... canonical JSON (map keys sorted)" | `Env` is `[]EnvVar`; the digest hashes a copy sorted by `Name`, so env order alone does not void a grant | Saving the job form reorders env by name; an unchanged save must not void | n/a (controller ruling, no contract change) |
| 4 | 6 | Spec (as first written): a grant always sets the mark to the plan's proposing agent | Q75: the mark moves to the proposing agent only when the grant changes what the job runs (or creates it); a connectors-only grant keeps the stored mark; rows 32 and 35 of `TestMadeByKeptThroughGrant` re-pinned to Q75 | Otherwise approving agent B's connectors-only plan would run agent A's code under B's limits | yes (2026-12-09) |
| 5 | 7 | Migration `00030_job_run_connectors.sql` | `00031_job_run_connectors.sql`; spec and plan updated | `00030_plans_no_expiry.sql` reached main (PR #154) before the spec; open branches also claim `00031` (`feat/133-agent-jobs`), so the number is reset to main's next free one when the stack is rebased before merge | n/a (numbering only, SQL unchanged) |
| 5 | 7 | Step 3: "Cap at 20 by counting in the same transaction" | Count and insert in one transaction plus a `pg_advisory_xact_lock` per run and attempt on Postgres (SQLite's immediate transactions already serialize) | A bare count under READ COMMITTED lets two writers pass 20 (observed 24 to 29 rows without the lock) | n/a (makes the plan's rule hold; no contract change) |
| 5 | 7 | Interfaces: `RunRefusals` "ordered by `at`" | `ORDER BY at, id` | Deterministic order for equal `at` | n/a |
| 6 | 8 | Q41: `frames.rego` gains the `input.grant` variant | The active Frames rule stays strict; the variant ships commented out (Q76). `email.rego`'s grant variant also denies any argument key outside the tool's C1 property list (Task 8 review I1) | Frames is organisation-wide context; an unknown key (for example `replyTo`) could otherwise add a recipient | yes (2026-12-09, Q76) |
| 6 | 8 | Q71: `reply` needs "`replyAll` not true" | The grant variant denies any `replyAll` present and not exactly `false` (null, a string) | Fails closed on a value the template does not know | n/a (stricter, no contract change) |
| 6 | 8 | Validation row `-run TestExamples` | `-run TestTheExamples` | The old name matched no test and passed without running anything | n/a |
| 6 | 13 | Task 13 Step 1 as first written | Adds a row: a job's call with a duplicate argument key is refused by `namesOnce` before any rule runs | The `email.rego` grant variant relies on it (Task 8 review M4) | n/a (test added to a later task) |
| 7 | 9 | Spec: `Derive(ctx, uses)`; `Example`, `JobRuleExample`, `JobPlanExample` without a call count | `Derive(ctx, uses, ownerEmail)`; the three example types gain `Calls` (Q77) | Examples must evaluate as labelled with the owner's email and the cap's count | yes (2026-12-09, Q77) |
| 7 | 9 | `recipient-is-owner`: take the part inside `<...>` when present | A display name may hold only ASCII letters, digits, space and `. ' _ -`; anything else denies | Header injection, a second address and group syntax passed as display names (review I1) | n/a (stricter) |
| 7 | 9 | Spec silent on the same template used twice on one tool | `Describe` refuses it | Two `repo-in-orgs` uses on one tool made each use's allowed example deny | n/a (stricter) |
| 7 | 9 | Q73: `repo-in-orgs` checks the listed repository fields | Also denies `sub_issue_write` `method: add` and checks an `owner:branch` `base` (Q78) | Owner asked for both to be checked; `sub_issue_id` cannot be resolved, so it fails closed | yes (2026-12-09, Q78) |
| 9 | 13 | Spec: `CallTracer.Start` returns `func(outcome, effect string)`; Task 10: the counter counts `deny`, `require_approval` or a refused outcome | End func takes `telemetry.CallEnd` with the verified job, run and mode (Q79); the counter counts `denied_*` outcomes only (Q80); `telemetry.Calls` (Slice 8) changes on the Slice 9 branch | Spans lacked job and mode and carried an unverified run id; a person's proposal counted as a refusal | yes (2026-12-09, Q79, Q80) |
| 9 | 12 | Spec: a request without `Tapas-Run`, or naming another job's run, is refused | Also refuses an empty attempt (`denied_token`, run not found) | Fails closed; a helper that cannot read its pod name fails every call | n/a (stricter) |
| 9 | 12, 13 | Spec names no outcomes for a job's refusal | New outcomes `denied_grant` (void, unlisted, changed connector) and `denied_not_connected` for a job's call | Every refusal of a job's call starts `denied_`, so audit, refusal row and counter agree (Q80) | n/a (additive) |
| 9 | 11 | Spec: `MayUseConnectors` "also admits such a caller" | Requires scope `connectors`, no App and `Token.Job == Caller.Job.ID` | Fails closed; closes Slice 4 checkpoint C1 | n/a (stricter) |
| 9 | 12 | Task 12 file list | Also changes `forward.go` (a job's write that times out keeps the may-have-acted warning) and `token.go` (`notConnected` takes the call) | Review fixes | n/a |
| 9 | 11, 13 | Message codes for the spec's listed refusal causes | Adds `MsgJobCallToolUnavailable` (tool off, not offered, or not for the owner) | Review M3: a refusal row names the tool | n/a (additive) |
| 9 | 13 | "Any deny refuses" (no order) | When both rule sets deny, the org rule's reason is the message; both are in the audit row | Journey 5 | n/a |
| 9 | 12 | Spec call stack: `identify, authorize, grant, ...` | `grant` split around `authorize` (Q81) | Refusals in `authorize` did not fail the run | yes (2026-12-10, Q81) |
| 10 | 14 | Spec's void list: digest, each listed tool's admin mode (`off` and a deleted connector included), the owner's email | Also voids when the pinned connector's URL changed (reported as `tool-mode-changed`) | The broker's `grantPin` refuses those calls anyway; without it the job page would show a valid grant while every call is refused (Task 14 review) | n/a (stricter) |
| 10 | 15 | `tokenVerifier(live, roles, refusals)` | `tokenVerifier(live, roles, mint, refusals, now, connectorsOn)`: `mint` predates the slice, `now` keeps refusal times on the gateway's clock | Existing code and the broker's clock rule | n/a |
| 10 | 15 | Spec silent on a `connectors` token while connectors are off | `/mcp` answers it 401 with `MsgConnectorsOff` before any MCP method runs | Without a broker nothing keeps the token to its list (Task 15 review M2) | n/a (stricter) |
| 10 | 15 | `gateway.Config.CallTrace broker.CallTracer` | A `gateway.CallTracer` interface with the same method | `server.go` builds under `local`, which has no broker | n/a |
| 10 | 15 | `tokenVerifier` refuses a missing or foreign run | The broker's `grantRun` refuses the call; `initialize` and an empty `tools/list` succeed; the sign-in row is skipped for a missing or overlong attempt | One place decides run membership | n/a |
| 10 | 16 | Q76 assumed a job could hold an approved Frames call | The plan action refuses any built-in Frames tool (Q82) | The Frames connector is not stored and refuses a job's token | yes (2026-12-10, Q82) |
| 11 | 17 | `ApplyJob(..., version int64, ...)` | `ApplyJob(..., pin connectors.JobPin, ...)`: id, version, digest, secret names, API-token setting | A stale plan could write onto a remade job or past a template change (review C2, I1) | yes (2026-12-10, Q83) |
| 11 | 17 | Spec: a coding agent binding a secret or using an API-token template is 403 by `envvars.AgentCreate` | A job-connectors plan refuses the API-token template for any untrusted agent, deploy or not (`MsgJobPlanAgentAPIToken`); secret binding stays with `envvars.Check` | `AgentCreate` only acts for deploy-capable agents (review C1) | yes (2026-12-10, Q83) |
| 11 | 16 | Call stack: per listed call `identify, authorize, token, resolve` only | Also asks the org rules per listed call in phase `propose` (no arguments, no grant): a deny refuses with 403; a hold passes (Q84). An org refusal of a derived example is 422 | Without it an org rule barring an agent at propose never stops a job plan (Task 16 review I1); holds refusing there blocked Gmail jobs (Slice 11 checkpoint C1) | yes (2026-12-10, Q84) |
| 11 | 17 | Brief: tests through `apitest` over HTTP | `apitest.Fixture.JobsAPI()`/`As()` test seam until Task 18 wires the routes | The action is not reachable over HTTP until Task 18 | n/a |
| 11 | 18 | Slice 11 `Contracts touched` lists three contracts | `connectors.Caller` gains `Trusted`, set in `connectorCaller` (contracts.md updated) | The API-token check exempts trusted agents, as the jobs routes do (Q83) | n/a (additive) |
| 11 | 16 | Refusal kinds as they were | New `broker.RefusedUnsupported`, 409 in `refusedStatus` | Connectors off and jobs not on Kubernetes are not the proposal's fault | n/a (additive) |
| 12 | 19 | Spec 374: the detail never holds the stored email | `recipient-is-owner` examples name the owner's address as approved; no `ownerEmail` field | The examples are what the owner approved (Q85) | yes (2026-12-10, Q85) |
| 12 | 19 | Spec 376: DELETE answers 204 | Also 409 `MsgJobChanged` when the version moved between read and write | `DropConnectors(..., version)` refuses a stale write; nothing removed, the owner retries | n/a (spec updated) |
| 12 | 19 | No message codes named for the DELETE's refusals | `MsgJobConnectorsSessionOnly`, `MsgJobConnectorsOwnerOnly` | Existing owner-only messages speak of secrets or proposing | n/a (additive) |
| 12 | 19 | Tests in `jobs_test.go` | `connectors_test.go` and `connectors_conflict_test.go` (package `jobs_test`) | `jobs_test.go` is the internal package and cannot import `apitest` | n/a |
| 13 | 23 | Contracts touched: only `RunState.Attempt`; `TAPAS_POD_NAME` from the downward API | `workload.Env.Attempt bool`, rendered by the kube executor as `fieldRef: metadata.name` | The workload spec had no way to give a unit its pod's name | n/a (additive) |
| 13 | 23 | A host-executor run never gets the helper | `Reconciler.OnKubernetes` (zero value keeps no token), set in the cluster wiring; the token is dropped on every executor that is not Kubernetes | `internal/controller/jobs` is in `local` builds and cannot import the kube package; Docker restores must not keep a live token (Task 23 review M1) | n/a (stricter) |
| 13 | 23 | Modify `syncConnectorToken` | `syncToken`/`dropToken` bodies moved into shared `keepToken`/`dropBundle`, used by both tokens | One mint, keep and revoke path; the API token's behaviour and tests unchanged | n/a |
| 13 | 23 | Spec: the bundle is deleted on the next pass | Revoked at once; the bundle is deleted once no run is active | A retry pod of a running run needs the Secret (checkpoint C1) | yes (2026-12-10, Q86) |
| 13 | 23 | Spec: the main container gets the helper at `127.0.0.1:7690` | Also `JAVO_MCP_URL`, as an agent app's main container has | A script from an agent app runs unchanged as a job (Goal 7, checkpoint C3) | n/a (additive) |
| 13 | 20 | Nothing said about a missing pod name | `--run` with no `TAPAS_POD_NAME` fails at startup | A helper that can only send an empty attempt is refused on every call | n/a (stricter) |
| 13 | 20 | Drop incoming headers of those names | Also names spelled with `_` for `-` | Defence if a proxy ever rewrites `_` to `-` | n/a (stricter) |
| 13 | 20 | Files: `agenthelper.go`, `podcmd/agent_helper.go` | `agenthelper.PodNameEnv`; `internal/gateway/mcp.go` reads the helper's header constants | One definition for both sides | n/a |
| 13 | 23 | Docs entry titled "Agent helper: sends the run's row id and attempt on `/mcp`, drops incoming ones" | Titled "Agent helper: routes, and the run's row id and attempt on `/mcp`" | The old `/frames` entry was gone; the new one also lists the routes (Q25) | n/a |
| 14 | 24 | Notify test in `internal/jobs/notify/notify_test.go` | `TestTheExampleNoticeShowsTheReconnectLink` in `test/helm/notifications_test.go` | Only `test/helm` renders the chart's template | n/a |
| 14 | 24 | Files: `run.go`, `reconciler.go` | Also `deploy/helm/javo/templates/notifications.yaml`: the example webhook body gains `"todo"` | The chart's notice never rendered `reason.todo`, which Q26 relies on for the reconnect link (controller ruling A, additive) | n/a (additive) |
| 14 | 24 | Not stated | A store error reading refusals returns the error; the run is recorded on a later pass | A run with refusals must never be recorded succeeded | n/a |
| 14 | 24 | Read `RunRefusals(run.ID, state.Attempt)` after `DeriveRun` | Skipped when the run has no row id (an old CronJob's run) or no attempt name | Such a run cannot have refusal rows; no attempt name is the accepted Design Risks case | n/a |
| 15 | 25 | Fake as `test/e2e/manifests/fake-connector.yaml`, recipe slug `fake` | `test/e2e/manifests/fakeconnector.yaml`, served from `connectorstest`'s test binary (`TestServe`) by every kind `make up`; registered as slug `gmail`, catalog `google-gmail`, with its own OAuth endpoints and the `connectorstest` static client | `email.rego` and the `recipient-is-owner` template match the catalog; a fake behind `JAVO_E2E_GIT` let the suite pass all skipped | n/a |
| 15 | 25 | Modify the kind values for `connectors.internalHosts` | Every kind install has connectors on, `email.rego` as org rules and the fake as an allowed host | The e2e needs them on the install the validation row brings up; compose is unchanged | n/a |
| 15 | 25 | Not stated | `connectorstest.Connector.AddTool` (additive) | The fake needs `send_message` and `search_messages` | n/a (additive) |
| 15 | 26 | e2e row with the default test timeout | `-timeout 90m`; the suite runs serially for about 6 to 9 minutes with three helm upgrades | The 10 minute default is too short | n/a |
| 15 | 26 | Journey 3: refused "naming the job rule" | Refused naming the rule that refused it: the org rule for a plain other address (`email.rego`), the job rule for an address only it refuses | `email.rego` also refuses a non-owner and an org refusal is reported first | yes (2026-12-11, Q87) |
| 15 | 26 | Undo install changes with `--reuse-values` | `--reset-then-reuse-values`, restoring each key's prior user value | With Helm v4 `--reuse-values` and `key=null` kept rendering a removed rules file | n/a |
| 15 | 26 | Validation `regress`: ok | `TestCustomCommandJob` and `TestJobGetsASecret` ok; `TestSampleJob` fails, as it does on `main` (wants `jobs-python` first; `jobs-command` has had a sample since 20b20814) | Not caused by this work. Owner's call: the test finds `jobs-python` by name instead of by order, in #241 against `main` (passes on kind) | yes (2026-12-11, #241) |
| 15 | 26 | Journey 2: the script's output file holds the results | The run log holds the read's answer (`CALL gmail__search_messages ok ...`) for the manual and the scheduled run | The log shows the result came back to the script; output persistence is covered by the existing job tests | n/a |
| 15 | 25 | Smoke lists the fake's tools | Also calls `search_messages` and checks the recorded call | Stricter | n/a |
| 11-13 | n/a | Constraints: nothing merges to `main` before the powershift rollout (Slice 18) | Slices 2 to 13 merged to `main` first | Merged by the reviewers as the stack was approved | yes (2026-12-11, Q90) |
| 15 | final review | Final-review code fixes (Q88, Q89, M1, rate limit) in #233 (Slice 14); `connectors.jobs` introduced in Slice 14 | In #239 (Slice 15) as a second commit; Slice 15 introduces the flag | #233 merged before the fixes were ready | yes (2026-12-11) |
| 17 | 28 | Base: `slice/job-connectors-16-ui` | Based on `slice/job-connectors-15-e2e` | Slice 16 (UI) is Johnny's (#173) and not built yet; the guide does not depend on it | n/a |
| 17 | 28 | Test: `internal/gateway/agents_guide_test.go` | Text checks there; the example parse test in `internal/connectors/broker/agents_guide_test.go`, with a test-only `ReadJobProposal` in `export_test.go` | The action's reader is unexported in `broker` | n/a |
| 18 | 29, 30 | Branch `slice/job-connectors-18-rollout` stacked on `slice/job-connectors-17-guide`; PR "Evidence for job connector calls on powershift" | Task 29 as #256 from `main`; the deploy from an integration branch `deploy/job-connectors-rollout` (`main` plus #240 and #256); then #240 and #256 merged and release v0.5.16 deployed; this evidence in its own PR | #240 waited on review, and the owner wanted powershift on a released version | yes (2026-12-11) |
| 18 | 30 | flag-off: deploy `main` with the setting unset | The integration branch image with the setting unset | `main` lacked #240 and #256, which the journeys need | yes (2026-12-11) |
| 18 | 30 | flag-on: then the chart default changes to on in this slice | The chart default stays off; only powershift turns job plans on | Owner decision | yes (2026-12-11) |
| 18 | 30 | Journey 1: the approval creates the job | The approved plan gave calls to a job the agent had already created | That pi pod still had the old guide; the new guide's agent proposed `creates: true` (Journey 12) | n/a |
| 18 | 29 | #256 review suggestion: a stored plan's rule without `tool` | Follow-up #261 | Applying it after approval would have changed the reviewed PR; no such plan exists | yes (2026-12-11) |
| 18 | 30 | Journey 8: mark the connection `needs_reauth` | The owner disconnected GitHub in Settings | Both end `ConnectorNotConnected` with the same notice; Slice 15 `LapsedConnection` covers the marked connection | n/a |
| 18 | 30 | Journey 12: a pi session transcript | The owner's screenshot of the chat and its answer | The chat's session file was not found quickly in the pod | n/a |
