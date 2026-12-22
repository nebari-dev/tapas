# Architecture patterns

The patterns this codebase follows, confirmed against the code. Reviews check changes against them. A change that breaks or extends a pattern updates its entry in the same PR.

### Features are wired only in `internal/cli/wiring`; `internal/gateway` and `internal/controller` import no feature package (test-support packages `apitest` and `gatewaytest` excepted); extension points are interfaces in `internal/ext/*`
`internal/cli/wiring/wiring.go:1-4`, `internal/ext/authprovider/authprovider.go:1-4`

**Confirmed:** 2026-11-30 (spec: docs/superpowers/specs/2026-11-30-agent-token-broker-design.md)

### A provider's optional ability is a second interface in `internal/ext/authprovider` that the host finds by type assertion, never by provider id
`internal/ext/authprovider/authprovider.go:104-110`, `internal/gateway/authn/authn.go:726`

**Confirmed:** 2026-11-30 (spec: docs/superpowers/specs/2026-11-30-agent-token-broker-design.md)

### Only `internal/store` touches SQL (goose migration plus sqlc query file plus one Go file per table); a write goes through `mutate`, which commits its audit row in the same transaction; writes that are not audited are listed in one comment
`internal/store/imports_test.go:13-15`, `internal/store/write.go:32-58`, `internal/store/nebi_tokens.go`

**Confirmed:** 2026-11-30 (spec: docs/superpowers/specs/2026-11-30-agent-token-broker-design.md)

### Identity-provider tokens at rest are sealed by the layer above the store with the sessions key (`tink.AEAD`), stored as `v1.` plus base64, with associated data that binds the value to its row and column; a value that does not open is deleted and the person signs in again
`internal/auth/session/store.go:139-180`, `:273-277`

**Confirmed:** 2026-11-30 (spec: docs/superpowers/specs/2026-11-30-agent-token-broker-design.md)

### A row that changes on every write carries a revision that replicas compare: an integer `version` checked by the update (`ErrConflict`), or a `rev` text that is new on every write
`internal/store/sessions.go:78-97`, `internal/store/migrations/00022_ai_settings.sql:6-7`, `internal/store/ai_settings.go:40`

**Confirmed:** 2026-11-30 (spec: docs/superpowers/specs/2026-11-30-agent-token-broker-design.md)

### Work that spends a rotating refresh token is serialised per key in the process; those that waited re-read what the first one stored and do not ask the provider again
`internal/gateway/authn/revalidate.go:63-96`, `:213-222`; the agent token broker copies the lock (`internal/gateway/agenttoken/cache.go:64-99`, unexported in `authn`) and, under it, reads the row and its cache again (`internal/gateway/agenttoken/agenttoken.go:179`, `:211-222`). Because the broker runs in every replica, it also takes a refresh lease in the database before it spends the token (`store.OfflineTokens.Lease`, judged by the database's clock); a replica that loses re-reads the row until the lease is released or the row rotates, then uses the rotated token (`agenttoken.go:318-361`)

**Confirmed:** 2026-11-30 (spec: docs/superpowers/specs/2026-11-30-agent-token-broker-design.md)

### An optional feature that is off is a nil component whose methods are safe on nil; `internal/cli/wiring` returns nil for it
`internal/gateway/nebi/tokens.go:31-32`, `:110`, `internal/cli/wiring/wiring.go:148-151`

**Confirmed:** 2026-11-30 (spec: docs/superpowers/specs/2026-11-30-agent-token-broker-design.md)

### A config section is a typed field of `config.Platform`, decoded strictly and checked in `Platform.Validate` with `bad(key, ...)` naming the setting and never echoing a secret; what is not in the file (keys, Secrets) is checked at start in `internal/cli/servercmd`
`internal/config/config.go:797-817`, `:902-906`, `:951-957`, `internal/cli/servercmd/memory_cluster.go:17-40`

**Confirmed:** 2026-11-30 (spec: docs/superpowers/specs/2026-11-30-agent-token-broker-design.md)

### HTTP operations are huma operations registered by an `*API` struct's `Register`; an admin operation is added only through `authn.RegisterAdmin`; every operation accepts API tokens unless its path is in `authn.sessionOnlyRoutes` and its `Security` is `authn.SessionOnly` (a test walks the OpenAPI document)
`internal/gateway/authn/tokens.go:65-74`, `internal/gateway/authn/authn.go:413-434`, `:853-873`, `internal/gateway/parity_test.go:27-34`

**Confirmed:** 2026-11-30 (spec: docs/superpowers/specs/2026-11-30-agent-token-broker-design.md)

### Who a request acts as is read from the request context by `authn` accessors (`User`, `APIToken`, `Actor`), never from the request body; a package outside `authn` is handed that through a small seam
`internal/gateway/authn/authn.go:488-491`, `:536-539`, `:760`, `internal/gateway/server.go:475-478`

**Confirmed:** 2026-11-30 (spec: docs/superpowers/specs/2026-11-30-agent-token-broker-design.md)

### `RequireUser` wraps `/api/` only. `/mcp` checks the bearer token itself through `Authenticator.LiveToken`, with the same liveness checks and no `authn` context values; a connector call there that needs a service token builds its request with `Authenticator.AgentRequestFromToken`, which reads the token's caps through `Agents` and `capsOf` as `RequireUser` does. No other mount outside `/api/` takes API tokens
`internal/gateway/server.go`, `internal/gateway/mcp.go` (`tokenVerifier`, `requestCaller`), `internal/gateway/authn/authn.go` (`RequireUser`, `LiveToken`), `internal/gateway/authn/agentaccess.go` (`AgentRequestFromToken`)

**Confirmed:** 2026-11-30 (spec: docs/superpowers/specs/2026-11-30-agent-token-broker-design.md); `RequireAgentToken` 2026-12-02, removed with the Frames endpoint 2026-12-05 (nebari-dev/tapas#31)

### What an app's token may do as a coding agent is read on every request by `Authenticator.Agents` (a private app, a private template its owner may still use) and carried in the request context as `AgentCaps`; code asks through `authn` accessors and never looks at the app or its template itself
`internal/gateway/authn/authn.go:131-141`, `:224-232`, `:455-478`, `internal/gateway/apps/apiaccess.go:124-163`

**Confirmed:** 2026-11-30 (spec: docs/superpowers/specs/2026-11-30-agent-token-broker-design.md)

### Words a person reads come from the `reasons` catalog (`reasons.Msg(MessageCode)`); log events for operators are `slog` lines with a dotted event name; an identity-provider error is logged through `errText`, which drops the response body
`internal/reasons/messages.go:11-22`, `internal/memory/probe.go:20-23`, `internal/features/authoidc/oidc.go:469-477`

**Confirmed:** 2026-11-30 (spec: docs/superpowers/specs/2026-11-30-agent-token-broker-design.md)

### Components are structs with their dependencies as fields (interfaces where a fake is needed), a `Now func() time.Time` whose nil means `time.Now`; tests run against real SQLite from `storetest`, a fake OpenID provider over `httptest`, and capture logs with `slog.SetDefault`
`internal/gateway/nebi/tokens.go:39-50`, `internal/gateway/nebi/tokens_test.go`, `internal/features/authoidc/op_test.go:75`, `internal/gateway/authn/authn_test.go:196`

**Confirmed:** 2026-11-30 (spec: docs/superpowers/specs/2026-11-30-agent-token-broker-design.md)

### Clean-up that repeats is a `RunJanitor(ctx, every)` loop over a `Sweep`, started with `go` in `servercmd`; every gateway replica runs it and its deletes are idempotent; a failed sweep is one `slog.Error`
`internal/auth/session/store.go:410-425`, `internal/auth/token/token.go:403-415`, `internal/cli/servercmd/gateway.go:207-209`, `internal/gateway/agenttoken/janitor.go:12-17`, `internal/gateway/agenttoken/janitor.go:75-107`

The agent token janitor, `agenttoken.Broker.RunJanitor(ctx, first, every)`, takes a first-sweep delay as well: it sweeps once `first` after start (`agenttoken.JanitorFirst`, 2 minutes, the time discovery is given to finish) and then every `every` (`agenttoken.JanitorEvery`, one hour), where the session and token janitors first sweep one interval after start; this is so rows that expired or waited while no gateway ran are not left for an hour after a restart, and a sweep at the moment of start would find the minter not ready. Its deletes are idempotent across replicas through `DeleteGen` and `DeleteRevoking`. It is started with `go` in `servercmd`, in every gateway replica with the switch on, from Slice 15 on; until then nothing starts it.

**Confirmed:** 2026-11-30 (spec: docs/superpowers/specs/2026-11-30-agent-token-broker-design.md); agent token janitor 2026-12-02

### `store.Open` picks what differs by engine once (the change notifier, the backup method, the migration locker), and nothing else branches on the engine; SQL that only one engine has is run on the transaction by hand, outside sqlc, as `pg_notify` is; every query sqlc generates runs on both engines
`internal/store/open.go:94-103`, `internal/store/notify_local.go:9-10`, `internal/store/notify_postgres.go:53`, `internal/store/sqlc.yaml:3-5`

**Confirmed:** 2026-11-30 (spec: docs/superpowers/specs/2026-11-30-agent-token-broker-design.md)

### Write transactions: SQLite takes the write lock when the transaction begins (`_txlock=immediate`), so its writes are serialised; Postgres runs at the driver's default isolation, READ COMMITTED (`BeginTx(ctx, nil)`); a write for one person (`mutatePerson`, every write of `store.OfflineTokens`) takes that person's advisory lock first, `pg_advisory_xact_lock` on Postgres as the transaction's first statement and nothing on SQLite, and no other store write takes one; every time a query compares with is passed in from Go (`now()`), so no query reads the database's clock, except two approved ones: `OfflineTokens.Lease` and `AuditExport.Lease` compare with it by hand through `nowMillisSQL`, because each lease is shared by every replica and replicas' clocks differ
`internal/store/open.go:151-160`, `:188`, `internal/store/write.go:51-103`, `internal/store/offline_tokens.go:290-307`, `internal/store/audit_export.go:41-59`

**Confirmed:** 2026-12-01 (spec: docs/superpowers/specs/2026-11-30-agent-token-broker-design.md)

### A database backup is one file: `javo-*.db` from `VACUUM INTO` with SQLite, `javo-*.dump` from the chart's `pg_dump --format=custom` with Postgres, and neither holds a row of the offline-token tables: SQLite's are emptied and vacuumed in the file under its `.partial` name before the rename (`stripOfflineTokens`), so the strip is part of writing the backup and never changes a finished one, and `pg_dump` leaves their data out (`--exclude-table-data`). Every copy to the bucket goes through `backup.DatabaseCopier.copy`, which streams the file as it is once a SQLite file has passed `store.CheckNoOfflineTokens`; code that opens a backup as a store works on a scratch copy beside it, a check that only reads (`checkSQLiteFile`, `CheckNoOfflineTokens`) opens the file itself read-only, and neither changes the backup
`internal/store/backup.go:31-59` (`Backup`, `vacuumInto`), `:138-169` (`ReadBackup`), `:221-270` (`stripOfflineTokens`), `:361-427` (`checkSQLiteFile`, `CheckNoOfflineTokens`), `internal/backup/dbcopy.go:108-162`, `deploy/helm/javo/templates/backup.yaml:84-93`

**Confirmed:** 2026-11-30 (spec: docs/superpowers/specs/2026-11-30-agent-token-broker-design.md); the strip and the read-only check 2026-12-02

### The agent-facing MCP server is go-sdk Streamable HTTP on the outer mux outside `/api/`, behind `http.NewCrossOriginProtection`; a failed tool call is an `isError` result with a `reasons` text, never a Go error or a 5xx; a tool answer is capped at 1 MiB
`internal/gateway/server.go:463`, `internal/gateway/mcp.go:348-363`, `internal/mcp/server.go:82-98`, `:360-390`

**Confirmed:** 2026-11-30 (spec: docs/superpowers/specs/2026-11-30-frames-integration-design.md)

### A binary built with the tag `local` leaves out go-sdk: the mount has a `_local.go` twin that panics with `buildinfo.LeftOut`, `refuseLeftOut` refuses the config before start, and `test/localbuild` fails if any local package imports go-sdk
`internal/gateway/mcp_local.go:16-23`, `internal/cli/servercmd/common.go:116-131`, `test/localbuild/localbuild_test.go:73`

**Confirmed:** 2026-11-30 (spec: docs/superpowers/specs/2026-11-30-frames-integration-design.md)

### The agent model proxy sends the provider a fixed, listed set of headers and never the caller's token or cookies; the only trace headers added are the W3C trace context (`traceparent`, `tracestate`), never `baggage`
`internal/ai/agentproxy/agentproxy.go:292-305`, `internal/ai/aisettings/aisettings.go:460-467`

In person mode the set is the same with the person's token as the bearer in place of the admin's key, plus the usage tag headers `x-llm-usage-surface`, `x-llm-usage-agent` and `x-llm-usage-instance` taken from the credential (built from the verified caller, never from the agent's own headers), each left out when empty.

**Confirmed:** 2026-12-04 (nebari-dev/llm-serving-pack#315; traces: nebari-dev/llm-serving-pack#148); person-mode set 2026-12-11 (spec: docs/superpowers/specs/2026-12-10-per-person-model-cost-design.md, T7)

### Telemetry is configured only by the standard `OTEL_*` variables and is off when no endpoint is set; incoming W3C trace context is read by `telemetry.Handler` whether or not anything is exported
`internal/telemetry/telemetry.go:60-66`, `:75-78`

**Confirmed:** 2026-12-04 (nebari-dev/llm-serving-pack#315; traces: nebari-dev/llm-serving-pack#148)

### A coding agent's credentials live in the helper sidecar; the agent gets only local helper addresses; the helper drops incoming credentials, adds its own, forwards to fixed destinations, and logs method and path only
`internal/agenthelper/agenthelper.go:1-11` (the package doc, which names the routes), `Handler` and `routeOf` (`/api/` and `/mcp` to the gateway with the app token, `/model` to the model's base URL with the model key), `internal/controller/workspace/agenthelper.go:33-86` (`addAgentHelper`, which also sets `JAVO_MCP_URL` on the agent when the helper holds the API token)

**Confirmed:** 2026-11-30 (spec: docs/superpowers/specs/2026-11-30-frames-integration-design.md)

### A platform integration that some templates opt into is a `Reconciler` field set by wiring from config, checked per template, carried in `Inputs` to a `Plan` step
`internal/controller/workspace/reconciler.go:105-108`, `:473-475`, `internal/cli/wiring/wiring.go:176-183`, `internal/controller/workspace/plan.go:115-117`

**Confirmed:** 2026-11-30 (spec: docs/superpowers/specs/2026-11-30-frames-integration-design.md)

### Start scripts in `pod/files/agents` rewrite the agent's Tapas-owned config on every start and keep the person's own entries; each script has a `.test.mjs` beside it
`pod/files/agents/pi-setup.mjs:12-21`, `:89-115`, `pod/files/agents/pi-start.sh`, `pod/files/agents/pi-start.test.mjs`, `pod/files/agents/claude-start.sh`, `pod/files/agents/claude-start.test.mjs`

**Confirmed:** 2026-11-30 (spec: docs/superpowers/specs/2026-11-30-frames-integration-design.md)

### Instructions reach an agent through the controller-written API guide (`AGENTS.md`), mounted read-only at `/opt/javo/AGENTS.md` and the template's `apiGuidePaths`; a newer guide replaces the Secret's copy and keeps the token
`internal/controller/workspace/apitoken.go:16-33`, `:63-75`, `:110-117`

**Confirmed:** 2026-11-30 (spec: docs/superpowers/specs/2026-11-30-frames-integration-design.md)

### A start check of an outside service is a `Probe` started with `go` beside start that logs `<feature>.ready` or `<feature>.unreachable` and never holds start
`internal/memory/probe.go:14-25`, `internal/cli/servercmd/gateway.go:223-224`

**Confirmed:** 2026-11-30 (spec: docs/superpowers/specs/2026-11-30-frames-integration-design.md)

### The gateway's internal host (`JAVO_API_URL`, where pods call it) serves `/api/` and `/mcp` only; every other path there goes to the app proxy when apps have their own host
`internal/gateway/server.go:298` (`Server.internalHost`), `:580-589` (`Server.forApps`). Pods reach `/mcp` there through the agent helper's `/mcp` route: a coding agent with its app's token, and a job's run with its job's `connectors` token (spec: docs/superpowers/specs/2026-12-04-job-connector-calls-design.md, Q25).

**Confirmed:** 2026-11-30 (spec: docs/superpowers/specs/2026-11-30-frames-integration-design.md)

### Executor-specific config sections are refused under other executors
`internal/config/executor.go` `misplaced()` rejects a section that belongs to one executor when another is configured, naming the key. A new Kubernetes-only setting is added there, with a test in `executor_test.go`.
**Confirmed:** 2026-12-02 (nebari-dev/tapas#25)

### `values.yaml` comments are the user-facing reference
The comments in `deploy/helm/javo/values.yaml` are rendered raw into the docs site (`site/src/content/docs/reference/helm-values.mdx`). A new value gets a comment written for the person who sets it.
**Confirmed:** 2026-12-02 (nebari-dev/tapas#25)

### Unit tests are table-driven with behaviour-named test functions
A function with several cases is tested with a table of named cases, and the test function's name says the behaviour it checks.
**Confirmed:** 2026-12-02 (nebari-dev/tapas#25)

### pixienv tests run the real install script against a stand-in machine
The tests in `internal/pixienv` run the script the install step runs, with stand-ins for pixi and the pod's folders, instead of checking its text.
**Confirmed:** 2026-12-02 (nebari-dev/tapas#25)

### Data a pod needs from the controller travels in its spec
Files and settings an init step needs go in the pod spec as environment variables, sized below `pixienv.MaxEncoded`, so no extra object or permission is needed in an app's namespace.
**Confirmed:** 2026-12-02 (nebari-dev/tapas#25)

### `internal/config` depends only on `model`, `podspec` and `backup/restic`
Wiring to other packages happens in `servercmd`, as `environmentOptions` does. Check with `go list -f '{{join .Imports "\n"}}' ./internal/config`.
**Confirmed:** 2026-12-02 (nebari-dev/tapas#25)

### Env vars the platform sets in pods use the reserved `JAVO_` prefix
Variables the platform sets use `model.ProductEnvPrefix`, and each one is reserved so a person's own variable cannot replace it (`model/secret.go`). New platform names use `TAPAS_` and are reserved one by one in `reservedEnv`, not as a prefix.
**Confirmed:** 2026-12-02 (nebari-dev/tapas#25)

### Label and annotation keys are `model.Group + "/x"` constants with a comment naming who reads them
Keys live in `internal/model/labels.go`, and the comment on each says which component reads it.
**Confirmed:** 2026-12-02 (nebari-dev/tapas#25)

### Errors wrap with `fmt.Errorf("what: %w", err)`
Errors a person sees come from the reasons catalog (`internal/reasons/catalog.go`), not from a wrapped Go error.
**Confirmed:** 2026-12-02 (nebari-dev/tapas#25)

### The broker is a pipeline of steps, one method per file; the first step that answers ends the call, and every call ends with an outcome for one audit row
`internal/connectors/broker/broker.go:1-7`, `:171-215`, `internal/connectors/broker/record.go:17-32`
A job's call runs `grantRun, identify, authorize, grantPin, token, resolve, count, checkPolicy, count, forward` (`broker.go:198-210`; `grant.go`, `count.go`), with the tool's name split first (`named`, `identify.go`) so the audit row of any refusal names the connector and tool (Q91): `grantRun` confirms the run and checks the void grant and the list first, so every later refusal, `identify`'s (a malformed or overlong name) and `authorize`'s included, is of a confirmed run, and `grantPin` checks the pinned connector and mode after it (Q81, Q91). It is never proposed, and `record` also writes its refusal row against the run (`record.go:104-141`). `Call` wraps the steps in one span through `Config.Trace` (`startSpan` and `spanEnd`, `broker.go:237-261`).
**Confirmed:** 2026-12-04 (spec: docs/superpowers/specs/2026-12-04-job-connector-calls-design.md)

### A catalog action that is not an app's is built by the gateway from a component, joined through `apps.Config.ExtraActions`, and its refusals become API problems in the gateway; a `local` build returns none
`internal/gateway/mcp.go:239-346`, `internal/gateway/mcp_local.go:34-40`, `internal/gateway/server.go:396-397`, `internal/gateway/apps/workspaces.go:999-1015`
Two today: `connectorActions` (connector-call, `refusalsAsProblems`) and `jobActions` (job-connectors, `jobRefusals`), whose per-person `ratelimit.Buckets` the gateway hands the action as `JobActionOptions.Throttle` (`jobPlanThrottle`), spent once the caller checks have passed, so the component never imports `gateway/ratelimit` and a refused caller never spends it (Q43, Q56, Q88). The wrappers share `problemOf` and `refusedStatus`; each embeds its action, so `PlanAudit` passes through.
**Confirmed:** 2026-12-04 (spec: docs/superpowers/specs/2026-12-04-job-connector-calls-design.md)

### A value only the store may set rides in the stored job JSON beside the spec a person writes (`MadeBy`, `Connectors`); the rule for the mark is in `internal/store/madeby.go` and nowhere else
`internal/store/jobs.go:60-74`, `internal/store/madeby.go:9-36`, `:52-94`, `internal/model/job.go:179-182`, `:190-192`
**Confirmed:** 2026-12-04 (spec: docs/superpowers/specs/2026-12-04-job-connector-calls-design.md)

### A run's outcome is derived by pure functions in `internal/jobs/status` from what the executor saw; the controller alone writes run rows and job status, the gateway never does
`internal/jobs/status/run.go:1-2`, `:59-95`, `internal/model/job.go:145-146`, `internal/controller/jobs/reconciler.go:738-753`
A job's refused connector calls are a second pure overlay, `status.WithRefusals` (`internal/jobs/status/run.go:97-127`), applied after `DeriveRun` to a finished run with the refusal rows of its last attempt (`workload.RunState.Attempt`), which the controller reads from the store; the gateway and the broker only write refusal rows, never the run.
**Confirmed:** 2026-12-04 (spec: docs/superpowers/specs/2026-12-04-job-connector-calls-design.md)

### Org rules are `deny` and `require_approval` partial sets with METADATA title and description, compiled strict against a closed input schema, with the built-ins that reach outside the gateway removed; anything that is not a well-formed answer denies
`internal/connectors/policy/opa/opa.go:7-22`, `:270-316`, `internal/connectors/policy/policy.go:145-163`
Job rule templates follow it in their own compiler: `deny` partial sets only (no `require_approval`), the same input schema, strict mode and removed built-ins, read only `input` and `data.params`, and `policy.EvaluateJob` fails closed the same way (`internal/connectors/policy/opa/jobrules.go:81-197`, `internal/connectors/policy/policy.go:224-247`).
**Confirmed:** 2026-12-04 (spec: docs/superpowers/specs/2026-12-04-job-connector-calls-design.md)

### A job's token is made by the controller, kept in a bundle of the job, and is live only while a `token.JobCheck` says the job still wants a token of that scope
`internal/controller/jobs/reconciler.go:1034-1090`, `internal/gateway/jobs/tokens.go:12-40`, `internal/gateway/authn/authn.go:407-419`
Scope `connectors` (a job's connector token) is wanted while the job exists, is not deleted and has an approved call list, whatever its template gives, and also while that list's grant is void, so a call gets the refusal that says why and not a bare 401 (`internal/gateway/jobs/tokens.go:28`). It gets 403 (`MsgTokenConnectorsOnly`) on every `/api/` route that needs a caller and works only on `/mcp`, for its own job, while connectors are on (`internal/gateway/mcp.go`, `connectorCaller`).
**Confirmed:** 2026-12-04 (spec: docs/superpowers/specs/2026-12-04-job-connector-calls-design.md)

### Who may call connector tools (D15): a personal token, a private coding agent app's token, or a job's `connectors` token; any other app's or job's token is refused
`internal/connectors/caller.go:74-83`, `docs/superpowers/plans/2026-11-26-connectors.md:86`
A job's `connectors` token is admitted only with `Caller.Job` naming the token's own job, and admission is not permission: the broker's `grantRun` and `grantPin` steps allow only the calls on the job's approved list, on the approved connector (`internal/connectors/broker/grant.go:47`, `:72`), and its `tools/list` is those tools alone, as is that of any `connectors` token, with or without `Caller.Job` (`internal/mcp/broker.go:108`).
**Confirmed:** 2026-12-04 (spec: docs/superpowers/specs/2026-12-04-job-connector-calls-design.md)

### A person's username, email and display name are for display only and never used in an authorization decision
`internal/model/person.go:22-23`. The one exception is the grant's copy of the owner's verified email, taken when a job's calls are approved: org rules see it as `input.who.email` on a job's call only (`internal/connectors/policy/policy.go:58-65`, Q47); an interactive call's input has no `who.email`.
**Confirmed:** 2026-12-04 (spec: docs/superpowers/specs/2026-12-04-job-connector-calls-design.md)

### Another application's API is called with the signed-in person's own broker token, through a small client that follows no redirect and never logs the bearer; a request that is not a browser session is `authn.ErrNoSession`
`internal/ai/packapi/packapi.go:1-3`, `:50-57`, `:253`, `internal/gateway/limit.go:118-137`
The client sets the bearer as an `Authorization` header only, builds its errors without the request's URL (`unwrapTransport`) and copies its `http.Client` with `CheckRedirect` answering `http.ErrUseLastResponse`, so a 3xx is the answer and the token goes only to the configured address. The token is the person's own, from the agent token broker with kind `session` (`authn.ModelRequest`, then `Broker.Token`), never that of a person a query or body names; `packLimits.Forward` answers `authn.ErrNoSession` for an API token, and `admin.forwardLimits` turns that into a 403 (`internal/gateway/admin/limits.go:202`). `authn.ApprovalRequest` refuses an API token the same way (see "`authn.AgentRequest`, `Authenticator.AgentRequestFromToken`, `authn.ApprovalRequest`, `authn.ModelRequest`, `authn.SignInModelRequest`, `authn.ErrNoAgent` and `authn.ErrNoSession`" in `contracts.md`).
**Confirmed:** 2026-12-17 (spec: docs/superpowers/specs/2026-12-16-nebari-audit-logging-design.md)

### A value built from a verified caller is kept only when it is at most 128 characters of `[A-Za-z0-9._:/-]`, else it is left empty
`internal/gateway/authn/agentaccess.go:97-121` (`maxTagLen`, `TagValue`, `tagValue`), `internal/gateway/modelcreds.go:62`
`ModelRequest` builds the model call's `ModelTags` this way (the agent and instance tags, for an app's or a job's token) from the token record, `AgentCaps`, what `JobModels` answered and constants, never from a header or body; a value that fails is left empty and the other tags are kept. `authn.TagValue` is the same rule for a value built outside `authn`, such as a platform feature's name. See "`authn.ModelRequest`, `authn.SignInModelRequest`, `authn.ModelTags`, `authn.ErrNoModelCaller`, `Authenticator.JobModels` and `authn.ViaModelJobToken`" in `contracts.md`.
**Confirmed:** 2026-12-17 (spec: docs/superpowers/specs/2026-12-16-nebari-audit-logging-design.md)

### A `javo` command opens the database through `dbflag.Opener`, with no platform config unless it takes `--config`, and its audited writes carry the actor `system:cli`
`internal/cli/dbflag/dbflag.go:20-22`, `:73-92`, `internal/cli/usercmd/remove.go:23`, `internal/model/actor.go:10-11`
`cli.New` passes its `dbflag.Opener` (nil: the one the group's own `--database-*` flags name, through `dbflag.OrRegister`, or `Flags.Open` in `dbcmd`) to each command group, which runs its work in `dbflag.With` or calls the opener itself, so a test passes an opener that returns a temporary database (`clitest.Opener`). The database flags are not the platform config: `javo user add`, `javo secrets` and `javo db` read no config file, and a command that needs the config registers `--config` itself (`wiring.ConfigFlag`, `wiring.ClusterFlag`: `javo backup`, `javo home`, `javo storage`, `javo user remove`). A write by such a command that is audited names `model.Actor{System: model.SystemCLI}`, declared once in each of `usercmd`, `homecmd`, `storagecmd`, `backupcmd` and `internal/auth/local`, so its row has the actor `system:cli`.
**Confirmed:** 2026-12-17 (spec: docs/superpowers/specs/2026-12-16-nebari-audit-logging-design.md)
