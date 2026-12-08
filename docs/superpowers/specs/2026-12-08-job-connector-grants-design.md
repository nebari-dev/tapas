# Scheduled jobs that call connector tools: design

**Date:** 2026-12-08
**Issue:** nebari-dev/tapas#132. Follow-ups: #141 (try a rule against a job's call), #133 (headless agent runs in jobs).
**Keeps:** decision D15 of `docs/superpowers/plans/2026-11-26-connectors.md`. A job's token is still refused by connectors. A job gets a narrower right: the tools its owner granted it, nothing else.

## Intent

A person with GitHub connected asks their coding agent for "every night at 3am, refresh my checklist with my GitHub reviews". The agent writes a script, makes the job, and proposes one plan that grants the job `github.search_issues`. The person approves it once. Every night the job runs, calls that one tool as its owner through the gateway, and its run history and failure notices show in the Jobs UI. The job never sees the GitHub token, and its code holds no Tapas token either.

## Decisions

G1. **The grant is part of the job's spec**: `spec.connectors: [{connector: "github", tools: ["search_issues"]}]`. At most 8 connectors and 32 tools per connector. Tools are sorted and de-duplicated. Each tool must be one the admin set to `read` (`connectors.tool_modes`). An enabled connector the owner may use (`ActUseConnector`) is required. Reason: a write would need an approval at 3am that nobody can give.

G2. **Who sets it.** There are three ways, and all of them run the same checks:
- `connectors` in the create body. This is read only when the job is made, like `env`.
- `PUT /api/jobs/{name}/connectors`, by the job's owner only. A personal token or the browser may call it. An app's or job's own token may not, and neither may a coding agent's, even one its owner trusts (a grant outlives the trust).
- The catalog action `grant-job-connectors`. A coding agent proposes it, and the owner approves it in the browser.

`PUT /api/jobs/{name}` keeps the grant the job has. A grant counts as a credential the job holds (`envvars.holdsCredentials`). Once a job holds one, a coding agent can no longer change the job's code, size, env or grant itself. It must ask the person, as it must for a job that holds a secret today.

G3. **The plan pins the job.** When the plan is made, `grant-job-connectors` stores the job's id and `version` in the plan's parameters (the id too, since a job deleted and made again under its name starts its versions over). Applying it is refused when the job changed since (`JobChangedSinceAsked`). The plan's summary shows what the job runs (command or file, template, schedule) next to the tools. So the approval covers what the owner saw: the job's command or file path, template and schedule. It does not pin the contents of the file in the home folder, which the owner's own apps (a coding agent included) can still change, as for any job; the changed code is still held to the granted read tools. Changing the grant after that needs a new approval or the owner's own request (G2).

G4. **A token for connector calls only.** `token.ScopeConnectors` (`"connectors"`) allows no API route, not even GET. The controller makes one per job with a non-empty grant (`<job>.job-connectors` bundle) and revokes it when the grant is emptied or the job is deleted. A job token of this scope is wanted (`JobTokenWanted`) only while the job's grant is non-empty, and that is checked on every request.

G5. **The token lives in a sidecar.** A run of a job with a grant gets the agent helper as a native sidecar. The helper holds the connectors token and serves only `/mcp` at `127.0.0.1:7690`. It adds `Tapas-Job-Run: <run handle>` from the pod's own label. The job's container gets `TAPAS_MCP_URL=http://127.0.0.1:7690/mcp` and no token. The job's code calls the helper without credentials.

G6. **The broker's job path.** `Caller.MayUseConnectors` is unchanged, so a job token is still refused there (D15). A caller whose token has scope `connectors` and a job id is a *job caller* instead. The broker loads the job's live grant and its run on every call. It refuses the call (answering as an unknown tool) when:
- the job is gone,
- the `Tapas-Job-Run` header names no run of this job that is going now,
- the tool is not in the grant, or
- the admin's mode for the tool is not `read` now.

The org policy is then asked as for any read. Its input gains `job`, `run` and `grant`. `require_approval` denies a job's call (nobody is there to approve), and so does `deny`. A job's call never becomes a plan. `tools/list` for a job caller lists only its granted tools, and none of Tapas's own tools.

G7. **Policy input.** These fields are set only for a job's call; otherwise they are absent:
- `input.job`: `{id, name}`
- `input.run`: `{id, trigger}` (`schedule` or `manual`)
- `input.grant`: `{connectors: [{connector, tools}]}`

`input.agent` is `{kind: "job", token: <the job token id>}` for a job's call, and `agent.kind` is `person` or `agent` for any other, so a rule can never mistake a job for the person. The strict OPA input schema names the new fields.

G8. **Runs record their calls.** The table `job_run_tool_calls(run_id, connector, tool, outcome, calls, last_at)` gets one row per (run, connector, tool, outcome), counted up on each call in the same step that writes the audit row. The audit row's detail gains `job` and `run`. `GET /api/jobs/{name}` shows each run's calls (`connectorCalls`).

G9. **A lapsed connection fails the run.** When the controller records a finished run (any outcome but cancelled, timed out or lost) that has a `not_connected` call, it records the run as `Failed` with reason `ConnectorNotConnected`. The message names the connectors and the page to reconnect at (`/settings/connections`). This holds even when the script caught the error and exited 0, because the job did not do its work. The failure then takes the existing notify path (`internal/jobs/notify`), whose text comes from the reason's catalog entry.

G10. **The job page shows the dependency.** `JobDetail.connectors` lists each granted connector with its display name, tools and the owner's connection status (`active`, `needs_reauth` or `not_connected`). The UI shows it with a link to reconnect.

## Not in this change

From the issue's item 3:
- Defaulting tool modes from `ReadOnlyHint` for well-known connectors.
- Structured rate-limit errors.
- `node` in the jobs templates.

They are listed in the PR as follow-ups.

## Threats and answers

- *The job's code acts through the owner's connections beyond the grant.* It can reach only the helper, and the gateway checks every call against the live grant and read mode (G6). Writes never run.
- *The grant changes without the owner.* Only the owner's own requests or an approved plan set it (G2), and a plan whose job changed since it was asked is refused (G3).
- *The token leaks from the pod.* The token is only in the sidecar. It allows no API route. It works only while a run of its job is going, and only for the grant.
- *Another job's or app's token.* Scope `connectors` is minted only by the controller for a job with a grant. Any other workload token is refused as before (D15).
