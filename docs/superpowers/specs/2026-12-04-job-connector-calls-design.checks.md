# Checks for "Jobs that make approved connector calls"

The checks the spec's Design Risks table asks for before code depends on them
(plan Slice 1). Each section records what was run, what was seen, and the
outcome. Secrets are never written here: `$ADMIN_SESSION`, `$PERSON_SESSION`
and `$TOKEN` stand for a signed-in browser session's cookie jar and a personal
API token.

## C1: the tools and arguments the launch templates cover (Q68)

### GitHub (`github`): checked 2026-12-08 on powershift

What was run (observed): on `https://powershift.openteams.app/mcp`, with the
owner's personal API token of scope `read`, one Streamable HTTP session:
`initialize` (200, `serverInfo` `javo` `v1alpha1`, protocol `2025-06-18`),
`notifications/initialized` (202), `tools/list` (200, 115 tools, 50 named
`github__*`), then `DELETE` of the session (204). No `tools/call`. The tool
modes come from `GET /api/connectors` (200) with the same token: entry `slug`
`github`, `catalogId` `github`, `connected: true`, `status: active`, 50 tools,
45 `write` and 5 `read`. The raw `tools/list` entries for the 50 GitHub tools
were saved outside the repo (scratchpad `c1-github-tools.json`).

```sh
# $TOKEN is the personal token; the session id comes back from initialize
curl -D h -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -H 'Accept: application/json, text/event-stream' -X POST $BASE/mcp \
  -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"c1-check","version":"0"}}}'
# then notifications/initialized and {"method":"tools/list"} with Mcp-Session-Id, then DELETE
jq '.result.tools[] | select(.name|startswith("github__")) | {name, inputSchema}'
```

Observed facts about the shapes:

- Every input schema is `type: object` with no `additionalProperties` set.
- The repository is always `owner` (string, "Repository owner", some
  "(username or organization)") and `repo` (string, "Repository name"). Both
  carry `"x-mcp-header"` (`owner`, `repo`) in all 42 tools that have them.
- No tool takes a full `owner/repo` string as one property. Only search query
  strings do (`repo:owner/repo`, `org:`, `user:` qualifiers in the
  `search_code` and `search_commits` query descriptions).
- A write tool's description ends "Proposes the change only: it waits for you
  to approve it in the browser at the approveUrl returned." and its
  `annotations.readOnlyHint` is false; the 5 `read` tools have
  `readOnlyHint: true`. Modes are this instance's admin settings, not
  upstream's: `get_me`, `list_branches` and `get_commit` are `write` here.

Table A: the tools with separate `owner` and `repo` properties, both required
(37 tools; 33 `write`, 4 `read`). `repo-in-orgs` covers these and Table B (Q73). Tool
names are without the `github__` prefix; `*` marks a required property;
every property of each tool is listed with its JSON Schema type.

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

Table B: separate `owner` (required) and `repo` (optional). With `repo`
omitted these act on the owner (an organization or account) alone.
`repo-in-orgs` covers them too: `owner` always checked, `repo` when given (Q73):

| Tool | Mode | Every input property |
|---|---|---|
| `list_issue_fields` | write | `owner`* string, `repo` string |
| `list_issue_types` | write | `owner`* string, `repo` string |
| `ui_get` | write | `method`* string, `owner`* string, `repo` string |

Tools that name a repository or an owner under another property (observed
from the schemas). Ruled in the spec: `parent_owner` and `parent_repo` are
checked when present and a `head` of the form `owner:branch` must name an
owner in `orgs` (Q73); `reviewers` are not checked (Q73); `fork_repository` is
allowed only with `organization` present and in `orgs` (Q72):

| Tool | Property | What it names |
|---|---|---|
| `issue_write` (Table A) | `parent_owner`, `parent_repo` (both optional) | "Repository owner/name of the parent issue. Must be provided with parent_repo. Omit both to use owner and repo. Only used when method is 'create'" |
| `fork_repository` (Table A) | `organization` (optional) | "Organization to fork to": the destination owner |
| `create_pull_request`, `update_pull_request` (Table A) | `reviewers` (array) | "GitHub usernames or ORG/team-slug team reviewers": names an org, not a repository |
| `create_pull_request` (Table A) | `head` (required) | "Branch containing changes". Inferred, not in the schema: the GitHub REST API also accepts `owner:branch` here for a pull request from a fork, which would name another owner |
| `list_pull_requests` (Table A, write) | `head` (optional) | "Filter by head user/org and branch": a read filter that names an owner (a fork's user or org) |
| `create_repository` (write) | `name`* string, `organization` string; also `autoInit` boolean, `description` string, `private` boolean | the new repository's name and its owner (omitted: the person's own account). No `owner`/`repo`, so not in Table A |
| `get_team_members` (write) | `org`* string, `team_slug`* string | an organization; no repository |
| `get_teams` (write) | `user` string | an account; no repository |

Search tools, excluded because the repository can be inside the query string:

| Tool | Mode | Every input property |
|---|---|---|
| `search_code` | write | `fields` array, `order` string, `page` number, `perPage` number, `query`* string, `sort` string |
| `search_commits` | write | `order` string, `page` number, `perPage` number, `query`* string, `sort` string |
| `search_repositories` | write | `minimal_output` boolean, `order` string, `page` number, `perPage` number, `query`* string, `sort` string |
| `search_users` | write | `order` string, `page` number, `perPage` number, `query`* string, `sort` string |
| `search_issues` | read | `fields` array, `order` string, `owner` string, `page` number, `perPage` number, `query`* string, `repo` string, `sort` string |
| `search_pull_requests` | write | `fields` array, `order` string, `owner` string, `page` number, `perPage` number, `query`* string, `repo` string, `sort` string |

`search_issues` and `search_pull_requests` also have optional separate `owner`
and `repo` ("If provided with repo, only issues for this repository are
listed"), but their `query` can still name other repositories, so they stay
excluded. The remaining GitHub tool, `get_me` (write), has no properties.

Outcome (GitHub): the Q68 rule holds on the live server. 37 tools take the
repository as separate required `owner` and `repo`, 3 more take `owner` with an
optional `repo`, and 6 search tools are excluded. Every repo-taking tool uses
the names `owner` and `repo`; none takes `owner/repo` as one string. Three
tools also name a repository or owner under another property (`issue_write`
`parent_owner`/`parent_repo`, `fork_repository` `organization`,
`create_repository` `organization`), `list_pull_requests` `head` names an
owner as a read filter ("head user/org and branch"), and `create_pull_request` `head` may
carry an owner (inferred from the GitHub REST API; check: a `tools/call` of
`create_pull_request` with `head: "other:branch"` against a test repository
opens a pull request from `other`'s fork).

### Gmail (`google-gmail`): checked 2026-12-08 on powershift

What was run (observed): after the owner connected Gmail, `GET /api/connectors`
(200) showed `gmail` (`catalogId` `google-gmail`) `connected: true`,
`status: active`, with an empty `tools` list (the same as `gcalendar`), so the
tools were read from `/mcp`: one session with the owner's `read` token,
`initialize` (200), `notifications/initialized` (202), `tools/list` (200, 145
tools, no `nextCursor`, 30 named `gmail__*`), `DELETE` (204). No `tools/call`.
The raw entries were saved outside the repo (scratchpad `c1-gmail-tools.json`).

Observed facts about the shapes:

- `send_message` exists. **`send_email` and `send_draft` do not exist.** A
  draft is sent with `send_message` and its `draftId`.
- No tool has a reply-to property. The recipient properties are always `to`,
  `cc` and `bcc`, each an array of strings ("Each string MUST be a valid plain
  email address").
- Every input schema is `type: object` with `additionalProperties` unset, at
  the top level and in the nested `$defs`.
- Mode: `GET /api/connectors` lists no Gmail tools, so the column is read from
  the `tools/list` entry: a tool whose description ends "Proposes the change
  only: it waits for you to approve it ..." and has `readOnlyHint: false` is
  shown as `write` (on GitHub this marker matched the listed mode exactly).
  The five `read` tools are the catalogue's five `toolModes`
  (`internal/connectors/catalog/catalog.json:69-75`); every other tool is
  `write` because `connectors.ModeOf` gives write to a tool with no entry
  (`internal/connectors/connectors.go:30-38`), so `get_draft` and
  `list_filters` are `write`. `GET /api/connectors` on powershift shows an
  empty tool snapshot for Gmail (as for `gcalendar` and `gdrive`): an input
  for Slice 11, where `UsedTool` schemas come from, and Slice 18.

Every Gmail tool (`gmail__` prefix dropped; `*` marks a required property; a
type named after a `$defs` entry is listed below the table):

| Tool | Mode | Every input property |
|---|---|---|
| `apply_sensitive_message_label` | write | `labelOption`* string, `messageId`* string |
| `apply_sensitive_thread_label` | write | `labelOption`* string, `threadId`* string |
| `create_draft` | write | `attachments` Attachment[], `bcc` string[], `body` string, `cc` string[], `htmlBody` string, `includeSignature` boolean, `replyToMessageId` string, `subject` string, `to` string[] |
| `create_filter` | write | `action`* FilterAction, `criteria`* FilterCriteria |
| `create_label` | write | `autoCreateParentLabels` boolean, `color` LabelColor, `colorPreset` string, `displayName`* string, `labelListVisibility` string, `messageListVisibility` string |
| `forward` | write | `attachments` Attachment[], `bcc` string[], `cc` string[], `forwardText` string, `htmlBody` string, `includeSignature` boolean, `messageId`* string, `to` string[] |
| `get_draft` | write | `draftId`* string, `messageFormat` string |
| `get_message` | read | `messageFormat` string, `messageId`* string |
| `get_thread` | read | `messageFormat` string, `threadId`* string |
| `label_message` | write | `labelIds`* string[], `messageId`* string |
| `label_thread` | write | `labelIds`* string[], `threadId`* string |
| `list_drafts` | read | `pageSize` integer, `pageToken` string, `query` string, `view` string |
| `list_filters` | write | `pageSize` integer, `pageToken` string |
| `list_labels` | read | (none) |
| `mark_message_spam` | write | `messageId`* string |
| `mark_thread_spam` | write | `threadId`* string |
| `reply` | write | `attachments` Attachment[], `bcc` string[], `body` string, `cc` string[], `htmlBody` string, `includeSignature` boolean, `messageId`* string, `replyAll` boolean, `to` string[] |
| `search_threads` | read | `includeTrash` boolean, `pageSize` integer, `pageToken` string, `query` string, `view` string |
| `send_message` | write | `attachments` Attachment[], `bcc` string[], `body` string, `cc` string[], `draftId` string, `htmlBody` string, `includeSignature` boolean, `replyThreadId` string, `replyToMessageId` string, `subject` string, `to` string[] |
| `trash_message` | write | `messageId`* string |
| `trash_thread` | write | `threadId`* string |
| `unlabel_message` | write | `labelIds`* string[], `messageId`* string |
| `unlabel_thread` | write | `labelIds`* string[], `threadId`* string |
| `unmark_message_spam` | write | `messageId`* string |
| `unmark_thread_spam` | write | `threadId`* string |
| `untrash_message` | write | `messageId`* string |
| `untrash_thread` | write | `threadId`* string |
| `update_draft` | write | `attachments` Attachment[], `bcc` string[], `body` string, `cc` string[], `draftId`* string, `htmlBody` string, `subject` string, `to` string[] |
| `update_label` | write | `color` LabelColor, `colorPreset` string, `displayName` string, `labelId`* string, `labelListVisibility` string, `messageListVisibility` string |
| `update_message_labels` | write | `addLabelIds` string[], `messageId`* string, `removeLabelIds` string[] |

Nested types (`$defs`; the same `Attachment` in all five tools that use it):

| Type | Every property |
|---|---|
| `Attachment` | `content`* string (base64), `filename` string, `id` string (`readOnly`, "Output only"), `inline` boolean, `mimeType` string |
| `FilterAction` | `addLabelIds` string[], `removeLabelIds` string[] |
| `FilterCriteria` | `containWords` string[], `doesNotContainWords` string[], `from` string, `hasAttachment` boolean, `query` string, `size` integer, `sizeComparison` string, `subject` string, `to` string |
| `LabelColor` | `backgroundColor` string, `textColor` string |

Tools that send or forward mail, and how the recipients are given (from the
schema and tool descriptions):

| Tool | Sends? | Recipient properties | Recipients not in the arguments |
|---|---|---|---|
| `send_message` | yes, "immediately" | `to`, `cc`, `bcc` (`to` "Required if `draftId` is not provided") | With `draftId`: "the other fields (`to`, `cc`, `bcc`, `subject`, `body`, `htmlBody`) are ignored, and the specified draft is sent as is": the recipients are the draft's, set earlier by `create_draft` or `update_draft`. `replyThreadId` and `replyToMessageId` only thread the message |
| `reply` | yes | `to`, `cc`, `bcc`, all optional | Without `to`, "the default reply recipients" (the sender of `messageId`); with `replyAll: true`, all of the message's recipients. `to` and `cc` "override" the defaults when given. So the recipients come from the thread unless overridden. Inferred, not observed: `reply` with `to: []` goes to the default reply recipients, because `to` overrides only "If specified" and `update_draft` treats "omitted or empty" alike; so `to: []` would pass an "owner or empty" check (falsify: a test `reply` with `to: []` to a message from another address, and see who receives it). Unknown: whether a reply adds the thread's CCs when `cc` is not given (`cc` "If specified, overrides the default CC recipients"), so a reply with `to` set to the owner may still CC the thread's participants |
| `forward` | yes | `to`, `cc`, `bcc`, all optional | None found: the description names no default recipients (it is not stated what a forward with none does) |
| `create_draft` | no (a draft) | `to`, `cc`, `bcc` | A draft sent later by `send_message` `draftId` |
| `update_draft` | no (a draft) | `to`, `cc`, `bcc` ("If omitted or empty, the existing recipients are preserved") | Same |

Other properties that name an address but send nothing: `create_filter`
`criteria.from` and `criteria.to` are match criteria; `FilterAction` has no
forward action in this schema (only `addLabelIds`, `removeLabelIds`).

Outcome (Gmail): of the Q68 names only `send_message` exists. Three tools send
mail (`send_message`, `reply`, `forward`), and two set the recipients of a
draft that `send_message` can send (`create_draft`, `update_draft`). The
recipient properties are `to`, `cc`, `bcc`; there is no reply-to. Checking
only the arguments, `recipient-is-owner` cannot see who receives
`send_message` with `draftId` (the draft's recipients) or `reply` without `to`
(the thread's sender, or everyone with `replyAll`).

Two more gaps, from the descriptions: `reply` with `to: []` is inferred to
reach the thread's default recipients (an "owner or empty" check would pass
it), and whether a reply without `cc` copies the thread's CCs is unknown.

Ruled: Q71 (spec, Architect Questions): `recipient-is-owner` covers
`send_message`, `reply`, `forward`, `create_draft` and `update_draft` and fails
closed; `send_message` with `draftId` is denied; `reply` and `forward` need a
non-empty `to`; `reply` also needs a non-empty `cc` and `replyAll` not true.

## C2: one person's `/mcp` session cap and idle time-out (Q29)

Checked 2026-12-08 against the in-process gateway (`apitest`), not powershift.

What the code says (read): `internal/mcp/server.go:76-81` sets
`MaxSessionsPerPerson = 16` and `SessionIdle = 10 * time.Minute`.
`capSessions` (`server.go:112-160`) counts sessions by `auth.TokenInfo.UserID`,
which `internal/gateway/mcp.go:44` sets to the token's owner, so the cap is per
person across all of their tokens. Past it, a POST without an
`Mcp-Session-Id` gets 429 with `Retry-After: 600` (`server.go:142-146`). Its
count is in memory, per gateway process. The idle time-out is the go-sdk's
`StreamableHTTPOptions.SessionTimeout` (`server.go:102`); in go-sdk v1.8.0
(`mcp/streamable.go:166-172`) a session that receives no HTTP request for that
long is closed.

What was run (observed): a throwaway test in `internal/gateway` (deleted
afterwards) on `newMCPFixture` made four `read` tokens for alice and sent
`initialize` round-robin over them:

```
sessions 1 to 16 (tokens 0 to 3): 200
session 17 (token 0): 429, Retry-After 600, body "too many open sessions"
session 17 (a fifth, new token): 429, Retry-After 600
DELETE of session 1: 204
next initialize: 200
```

The existing `TestMCPSessionsPerPersonAreCapped`
(`internal/gateway/mcp_test.go:299-318`, one token) also passes
(`go test ./internal/gateway -run '^TestMCPSessionsPerPersonAreCapped$'`). The
10-minute idle close was read from the code, not waited out.

Outcome: the 17th session of one person gets 429 (`Retry-After: 600`) whichever
of their tokens opens it, and a job's token counts against its owner's 16.
A session idles out after 10 minutes without a request, and a `DELETE` frees
its slot at once. So one run's script should hold one `/mcp` session at a
time and close it with `DELETE` when done; a run that holds more takes slots
from its owner's agents and other jobs.

## C3: a native sidecar on a batch run's pod and the run's outcome (Q28)

Checked 2026-12-08 on kind (Kubernetes v1.37.0, cluster made by
`JAVO_CLUSTER=kind make up` at commit `3dbd16c6`).

### What the executor reads

- A run's outcome comes from `ObserveRun` (`internal/executor/kube/run.go:29-75`)
  and `jobstatus.DeriveRun` (`internal/jobs/status/run.go:62-94`). Done,
  Succeeded and Failed come from the Job's `Complete` and `Failed` conditions
  only (`run.go:54-67`), which the Kubernetes Job controller sets from the pod
  phase. `OutOfMemory` and `Message` come from the main container `app` alone
  (`mainTerminated`, `run.go:141-148`).
- `observe.go:105-120` (`runningInit`) is not on the run path: it is called
  only from `Observe` (`observe.go:85`), the app path. `stepFacts`
  (`facts.go:48`) is app path only too.
- The run path reads init container statuses in one place: `ClassifyPod`
  (`classify.go:57-87`), called from `ObserveRun` only while the Job has
  neither condition (`run.go:69-72`). For each entry of
  `status.initContainerStatuses` it reads `name`, `state.waiting.reason` and
  `.message` (ImagePullBackOff, ErrImagePull, CreateContainerConfigError), and
  `state.terminated` (or `lastTerminationState.terminated` while waiting in
  CrashLoopBackOff) `.exitCode`, `.reason` and `.message`. A terminated init
  container with a non-zero exit code becomes the pod's code through
  `startup.Failed` (`internal/executor/startup/startup.go:45-58`): for a name
  it does not know, `SampleMissing`.
- `DeriveRun` shows a code on a run that is still going only when it is one of
  `stuckCodes` (NoCapacity, HomeBusy, ImagePullFailed; `status/run.go:35`,
  `:86-90`); any other code is dropped and the run reads `Running`.

### What was run

Four Jobs in namespace `c3-sidecar`, each shaped like `RenderRun`
(`runs.go:55-107`): `backoffLimit: 0`, the same `podFailurePolicy` (Ignore on
`DisruptionTarget`, FailJob on exit codes of container `app`),
`restartPolicy: Never`, `terminationGracePeriodSeconds: 30`, and a native
sidecar named `agent-helper` (an init container with `restartPolicy: Always`):

| Job | `agent-helper` command | `app` command |
|---|---|---|
| sleep-exit0 | `exec sleep infinity` (ignores SIGTERM as PID 1, killed at the grace period) | `sleep 3; exit 0` |
| sleep-exit1 | `exec sleep infinity` | `sleep 3; exit 1` |
| trap-exit0 | `trap 'exit 143' TERM; while true; do sleep 1; done` | `sleep 3; exit 0` |
| trap-exit1 | `trap 'exit 143' TERM; while true; do sleep 1; done` | `sleep 3; exit 1` |

```yaml
apiVersion: batch/v1
kind: Job
metadata: {name: trap-exit0, namespace: c3-sidecar}
spec:
  backoffLimit: 0
  podFailurePolicy:
    rules:
      - action: Ignore
        onPodConditions: [{type: DisruptionTarget, status: "True"}]
      - action: FailJob
        onExitCodes: {containerName: app, operator: In, values: [2]}
  template:
    spec:
      restartPolicy: Never
      terminationGracePeriodSeconds: 30
      initContainers:
        - name: agent-helper
          image: busybox:1.36
          restartPolicy: Always
          command: ["sh", "-c", "trap 'exit 143' TERM; while true; do sleep 1; done"]
      containers:
        - name: app
          image: busybox:1.36
          command: ["sh", "-c", "sleep 3; exit 0"]
```

`kubectl -n c3-sidecar get pods,jobs -o json` was saved every second for 70
seconds and once at the end. Every saved Job with its pods was fed to
`ObserveRun` and then `DeriveRun` in a throwaway test in package `kube`
(deleted afterwards).

### What was seen

Final pod and Job status (`kubectl get pod -o json | jq .status`, abridged):

| Job | pod phase | `agent-helper` `state.terminated` | `app` exit | Job condition | helper ended after `app` (`finishedAt`) |
|---|---|---|---|---|---|
| sleep-exit0 | Succeeded | `exitCode: 137, reason: Error` | 0 | Complete (CompletionsReached) | 33 s |
| sleep-exit1 | Failed | `exitCode: 137, reason: Error` | 1 | Failed (BackoffLimitExceeded) | 34 s |
| trap-exit0 | Succeeded | `exitCode: 143, reason: Error` | 0 | Complete (CompletionsReached) | 2 s |
| trap-exit1 | Failed | `exitCode: 143, reason: Error` | 1 | Failed (BackoffLimitExceeded) | 3 s |

What the executor derived from each distinct state seen (abridged):

| Job | pod | helper | app | `st.Code` | run outcome, reason |
|---|---|---|---|---|---|
| trap-exit0 | Running | running | terminated(0) | "" | Running, Running |
| trap-exit0 | Running | terminated(143) | terminated(0) | SampleMissing ("container agent-helper terminated: Error, exit code 143") | Running, Running |
| trap-exit0 | Succeeded | terminated(143) | terminated(0) | "" (Job Complete) | **Succeeded, Succeeded** |
| sleep-exit0 | Succeeded | terminated(137) | terminated(0) | SampleMissing (Job not yet Complete) | Running, Running |
| sleep-exit0 | Succeeded | terminated(137) | terminated(0) | "" (Job Complete) | **Succeeded, Succeeded** |
| trap-exit1 | Running | running | terminated(1) | AppCrashed | Running, Running |
| trap-exit1 | Running | terminated(143) | terminated(1) | SampleMissing | Running, Running |
| trap-exit1 | Failed | terminated(143) | terminated(1) | "" (Job Failed) | **Lost, RunLost** "The run stopped without reporting a result." |
| sleep-exit1 | Failed | terminated(137) | terminated(1) | "" (Job Failed) | **Lost, RunLost** (same message) |

(The exit-1 runs read Lost because busybox writes no runner termination
message; a run without the sidecar that exits 1 with no termination message
reads the same.)

### Outcome

A native sidecar does not change a run's outcome: an exit-0 main container
ends Succeeded and an exit-1 one ends as it would without the sidecar, whether
the sidecar exits 143 on SIGTERM or is killed with 137 at the grace period.
Kubernetes leaves the sidecar's exit code out of the pod phase, and the
executor takes the outcome from the Job's conditions. `observe.go:105-120`
does not need to skip `agent-helper`: it is not on the run path. Not
exercised: retries (`backoffLimit` above 0) and powershift's Kubernetes
version; only kind v1.37 with `backoffLimit: 0` was run.

Two side effects for Task 23 (neither changes an outcome):

1. While the main container has ended and the Job has no condition yet, the
   terminated sidecar makes `ClassifyPod` answer `SampleMissing` (and it
   shadows `AppCrashed` on an exit-1 run). `DeriveRun` drops both, so the
   recorded run stays `Running` until the Job condition lands. If a later
   change shows non-stuck codes on running runs, `ClassifyPod` would need to
   skip restartable init containers that terminated after the main container.
2. A helper that does not exit on SIGTERM holds the Job open until
   `terminationGracePeriodSeconds` (the sleep helpers ended 33 to 34 s after
   `app`, the trap helpers 2 to 3 s; `kubectl get jobs` showed sleep-exit0
   Complete after 46 s, trap-exit0 after 15 s), which delays the run's finish time and its notice. The
   helper should exit promptly on SIGTERM.

## C4: connecting a test person to a fake connector on kind (Q32)

Checked 2026-12-08 on the same kind cluster. A person was connected by OAuth
through `connectorstest.AuthServer`, and a tool call reached the fake through
Tapas's `/mcp`. No seeded vault row was needed.

### How the fake was served

`connectorstest.NewConnector` and `NewAuthServer` take a `*testing.T` and
listen on a loopback `httptest` server, so they cannot be run from a plain
`main`. The spike served them from a test binary:

- `TestServe` in an external test package of `connectorstest`
  (`package connectorstest_test`) made `NewAuthServer(t)` and
  `NewOAuthConnector(t, as)`, then set `as.URL` and `c.URL` to the in-cluster
  address (`http://fakeconnector.javo-e2e.svc` and `.../mcp`), called
  `c.Advertise(pub)` and `c.HideMetadataHint(true)` (the hint would name the
  loopback address), and served both on `:8080` with one
  `httputil.ReverseProxy` each (`Rewrite: pr.SetURL(target)`): `/mcp` and
  `/.well-known/oauth-protected-resource*` to the connector, everything else
  to the auth server.
- Built with `CGO_ENABLED=0 go test -c -o fakeconnector ./internal/connectors/connectorstest`
  into an image `FROM scratch`, `USER 65532:65532`,
  `ENTRYPOINT ["/fakeconnector", "-test.run=^TestServe$", "-test.v", "-test.timeout=0"]`.

The full source is in Appendix A, the Dockerfile in Appendix B and the
manifest in Appendix C. Task 25 needs a checked-in way to do this: either the same test-binary image
next to `test/e2e/fakegithub`, or a small change to `connectorstest` so it can
be served on a given listener and public address.

### Commands

```sh
# Cluster (in a checkout of its own, so it does not share .dev/kubeconfig or
# ports with a running Compose install; Helm 4 is needed for --force-conflicts)
JAVO_CLUSTER=kind make up
export KUBECONFIG=$PWD/.dev/kubeconfig

# The fake: image, Deployment and Service (port 80 to 8080) in javo-e2e
# Build dir: the binary from `go test -c` (above) and the Dockerfile in Appendix B;
# TestServe (Appendix A) goes in internal/connectors/connectorstest first
CGO_ENABLED=0 go test -c -o "$BUILD/fakeconnector" ./internal/connectors/connectorstest
docker build -t javo-fakeconnector:spike "$BUILD"
kind load docker-image --name "$JAVO_KIND_NAME" javo-fakeconnector:spike
kubectl apply -f fakeconnector.yaml   # Appendix C; Namespace javo-e2e, Deployment fakeconnector
                                      # (env FAKE_PUBLIC=http://fakeconnector.javo-e2e.svc,
                                      # FAKE_LISTEN=:8080, securityContext as fakegithub.yaml),
                                      # Service fakeconnector port 80 -> http
kubectl -n javo-e2e rollout status deploy/fakeconnector

# Connectors on, with the fake's host allowed and one rules file
helm upgrade javo deploy/helm/javo -n javo-system --reuse-values \
  --set config.connectors.enabled=true \
  --set-json 'config.connectors.internalHosts=["fakeconnector.javo-e2e.svc"]' \
  --set-file 'connectorPolicy.rules.email\.rego=deploy/policy/examples/email.rego' \
  --wait --timeout 3m
```

The kind values that matter (`config.mcp.enabled` is already true in the
chart, and `mcp.publicURL` defaults from `config.urls.uiHost`, which
`scripts/dev/up.sh` sets):

```yaml
config:
  connectors:
    enabled: true
    internalHosts: [fakeconnector.javo-e2e.svc]
connectorPolicy:
  rules:
    email.rego: <deploy/policy/examples/email.rego>
```

Accounts. Creating, changing and connecting connectors is for a browser
session only (`authn.IsConnectorChange`, `IsConnectorSignIn`,
`internal/gateway/authn/authn.go:1020-1052`): an API token, an admin's
included, is refused. Local `alice` is not a platform admin (dev
`roles.platformAdmin` is the group `/javo-admins`), so the spike made two
local accounts:

```sh
kubectl -n javo-system exec deploy/javo -c javo -- /javo user add connadmin --group /javo-admins --password-file - > connadmin.password
kubectl -n javo-system exec deploy/javo -c javo -- /javo user add connperson --password-file - > connperson.password
# Sign in each (cookie jar = the session); every API call also sends X-Javo-Request: 1
curl -c $ADMIN_SESSION -H 'X-Javo-Request: 1' -H 'Content-Type: application/json' \
  -d '{"username":"connadmin","password":"..."}' http://javo.localhost:$JAVO_HTTP_PORT/api/auth/local/login
```

Register the connector (admin session) with no OAuth client, so Tapas
registers one itself (RFC 7591) at the fake auth server:

```sh
curl -b $ADMIN_SESSION -H 'X-Javo-Request: 1' -H 'Content-Type: application/json' \
  -X POST http://javo.localhost:$JAVO_HTTP_PORT/api/admin/connectors -d '{
    "slug":"fake","name":"Fake","url":"http://fakeconnector.javo-e2e.svc/mcp","enabled":true,
    "allowedGroups":["*"],"toolModes":{"echo":"read","post":"write"}}'
# 201, redirectUri http://javo.localhost:$JAVO_HTTP_PORT/settings/connections/callback/fake
```

Connect the person (person session):

```sh
# 1. Start: answers {"authorizeUrl": "http://fakeconnector.javo-e2e.svc/authorize?client_id=dyn-1&
#    code_challenge=...&code_challenge_method=S256&redirect_uri=...callback%2Ffake&
#    resource=http%3A%2F%2Ffakeconnector.javo-e2e.svc%2Fmcp&response_type=code&state=..."}
curl -b $PERSON_SESSION -H 'X-Javo-Request: 1' -X POST \
  http://javo.localhost:$JAVO_HTTP_PORT/api/connectors/$CONNECTOR_ID/connect
# 2. Play the browser: the fake's /authorize redirects at once with code, state and iss.
#    Its host is in-cluster only, so reach it through a port-forward.
kubectl -n javo-e2e port-forward svc/fakeconnector 18099:80 &
curl -s -o /dev/null -w '%{redirect_url}' \
  --connect-to fakeconnector.javo-e2e.svc:80:127.0.0.1:18099 "$AUTHORIZE_URL"
# 3. Finish with what came back (URL-decoded)
curl -b $PERSON_SESSION -H 'X-Javo-Request: 1' -H 'Content-Type: application/json' \
  -X POST http://javo.localhost:$JAVO_HTTP_PORT/api/connectors/oauth/complete \
  -d "$(jq -n --arg state "$STATE" --arg code "$CODE" \
        '{slug:"fake",state:$state,code:$code,iss:"http://fakeconnector.javo-e2e.svc"}')"
# 200, connector {"slug":"fake","connected":true,"status":"active"}
```

In a Go e2e test, step 2 is an `http.Client` that does not follow redirects
(as `AuthServer.Authorize` does), dialing the Service through a port-forward
or from a pod in the cluster.

Prove it (person's own `read-write` token, made with `POST /api/tokens`):

```sh
# initialize, notifications/initialized, then:
tools/list  -> fake__echo, fake__post
tools/call fake__echo {"hello":"kind"} -> {"content":[{"type":"text","text":"{\"hello\":\"kind\"}"}]}
```

The fake's log showed, in order: `GET /mcp`, `GET
/.well-known/oauth-protected-resource/mcp`, `GET
/.well-known/oauth-authorization-server`, `POST /register`, `GET /authorize`,
`POST /token`, then the `/mcp` calls.

### Outcome

A test person can be connected to an in-cluster fake connector on kind by
OAuth through `connectorstest.AuthServer` with dynamic client registration;
the kind values are `config.connectors.enabled: true`,
`config.connectors.internalHosts: [fakeconnector.javo-e2e.svc]` and one
`connectorPolicy.rules` file. Admin registration and the person's connect
need browser sessions, not tokens. `connectorstest` has to be served from a
test binary (or gain a way to listen on a given address) because it is built
on `*testing.T` and `httptest`.

## Appendix A: TestServe (C4)

Put in `internal/connectors/connectorstest/serve_scratch_test.go` (the
spike's file name). It reads `FAKE_PUBLIC`, the address the gateway and the
person reach the fake at, and `FAKE_LISTEN`, the address it listens on
(default `:8080`); without `FAKE_PUBLIC` it skips, so `go test ./...` is not
blocked by it.

```go
package connectorstest_test

import (
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/connectors/connectorstest"
)

// TestServe (throwaway, Task 2 C4) serves the fake OAuth connector and its
// authorization server on one in-cluster address, FAKE_PUBLIC (for example
// http://fakeconnector.javo-e2e.svc), listening on FAKE_LISTEN. It never
// returns.
func TestServe(t *testing.T) {
	pub := os.Getenv("FAKE_PUBLIC")
	if pub == "" {
		t.Skip("FAKE_PUBLIC not set")
	}
	as := connectorstest.NewAuthServer(t)
	c := connectorstest.NewOAuthConnector(t, as)
	// The fakes listen on loopback; they are reached through the proxy
	// below at pub, so they must name pub, not their loopback URLs.
	asTarget, _ := url.Parse(as.URL)
	cTarget, _ := url.Parse(strings.TrimSuffix(c.URL, "/mcp"))
	as.URL = pub
	c.URL = pub + "/mcp"
	c.Advertise(pub)
	c.HideMetadataHint(true) // the hint would name the loopback address

	proxy := func(u *url.URL) http.Handler {
		return &httputil.ReverseProxy{Rewrite: func(pr *httputil.ProxyRequest) { pr.SetURL(u) }}
	}
	toConn, toAS := proxy(cTarget), proxy(asTarget)
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.Printf("%s %s", r.Method, r.URL.Path)
		if r.URL.Path == "/mcp" || strings.HasPrefix(r.URL.Path, "/.well-known/oauth-protected-resource") {
			toConn.ServeHTTP(w, r)
			return
		}
		if r.URL.Path == "/calls" {
			for _, call := range c.Calls() {
				_, _ = w.Write([]byte(call.Tool + " " + string(call.Arguments) + "\n"))
			}
			return
		}
		toAS.ServeHTTP(w, r)
	})
	addr := os.Getenv("FAKE_LISTEN")
	if addr == "" {
		addr = ":8080"
	}
	log.Printf("fake connector at %s/mcp, auth server %s, listening on %s", pub, pub, addr)
	log.Fatal(http.ListenAndServe(addr, h))
}
```

## Appendix B: Dockerfile (C4)

In a build directory holding only the `fakeconnector` test binary:

```dockerfile
FROM scratch
COPY fakeconnector /fakeconnector
USER 65532:65532
ENTRYPOINT ["/fakeconnector", "-test.run=^TestServe$", "-test.v", "-test.timeout=0"]
```

## Appendix C: fakeconnector.yaml (C4)

```yaml
apiVersion: v1
kind: Namespace
metadata: {name: javo-e2e}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: fakeconnector, namespace: javo-e2e}
spec:
  replicas: 1
  selector: {matchLabels: {app: fakeconnector}}
  template:
    metadata: {labels: {app: fakeconnector}}
    spec:
      securityContext: {runAsNonRoot: true, seccompProfile: {type: RuntimeDefault}}
      containers:
        - name: fakeconnector
          image: javo-fakeconnector:spike
          imagePullPolicy: IfNotPresent
          env:
            - {name: FAKE_PUBLIC, value: "http://fakeconnector.javo-e2e.svc"}
            - {name: FAKE_LISTEN, value: ":8080"}
          ports: [{name: http, containerPort: 8080}]
          readinessProbe: {tcpSocket: {port: http}}
          securityContext:
            allowPrivilegeEscalation: false
            readOnlyRootFilesystem: true
            capabilities: {drop: [ALL]}
---
apiVersion: v1
kind: Service
metadata: {name: fakeconnector, namespace: javo-e2e}
spec:
  selector: {app: fakeconnector}
  ports: [{name: http, port: 80, targetPort: http}]
```

## C5: do three templates cover the guardrails jobs need? (Design Risks, Task 9)

Asked by the Design Risks row "Three templates cover the guardrails agents
actually need": write the job rules for the spec's two Intent examples and
three more real requests with the three templates only (Q62), and count how
many end with `max-calls-per-run` as the only rule on a `write` tool (Q70
lets such a tool through with a cap alone). Done 2026-12-09 on paper against
`policy.JobTemplates()` (`internal/connectors/policy/jobtemplates.go`); no
call was made. Modes are the catalogue's defaults
(`internal/connectors/catalog/catalog.json`: any tool not listed there is
`write`), and, where it differs, powershift's admin settings from C1. Tool
names outside C1's GitHub and Gmail tables (Slack, Google Calendar) are
assumed, not checked against a live server; they matter only in that no
template covers them.

| # | Request | Calls (mode) | Template uses | Cap is the only rule on a write tool? |
|---|---|---|---|---|
| 1 | Intent: "every night at 3am, refresh my checklist with my GitHub reviews" (assumed: the checklist is an issue in `nebari-dev/tapas`; reviews from a search for `review-requested:@me`) | `github__search_pull_requests` (read in the catalogue; **write** on powershift, C1), `github__issue_write` (write) | `issue_write`: `repo-in-orgs` `orgs: ["nebari-dev"]`, `max-calls-per-run` `n: 1`. `search_pull_requests`: no argument-checking template (search tools are excluded, C1), so on powershift `max-calls-per-run` `n: 5` alone | catalogue modes: no; powershift modes: **yes** (`search_pull_requests`) |
| 2 | Intent: "every Monday at 8am, email me my focus areas for the week" (focus areas from my open issues) | `github__list_issues` (read), `gmail__send_message` (write) | `send_message`: `recipient-is-owner`, `max-calls-per-run` `n: 1` | no |
| 3 | "Every weekday at 9, post yesterday's merged pull requests of nebari-dev/tapas to the team's Slack channel" | `github__list_pull_requests` (read in the catalogue; write on powershift), `slack__<post message>` (write: Slack lists no modes) | `list_pull_requests` on powershift: `repo-in-orgs` `orgs: ["nebari-dev"]`. Slack: no template covers it, so `max-calls-per-run` `n: 1` alone | **yes** (the Slack post) |
| 4 | "Every night, add the day's merged pull requests to CHANGELOG.md in openteams-ai/docs and open a pull request" | `github__list_pull_requests`, `github__create_branch`, `github__create_or_update_file`, `github__create_pull_request` (all write except the list in the catalogue) | `repo-in-orgs` `orgs: ["openteams-ai"]` on each write, plus `max-calls-per-run` `n: 1` on `create_pull_request` | no |
| 5 | "Every morning at 7, label the newsletters in my inbox 'Read later'" | `gmail__search_threads` (read), `gmail__label_thread` (write) | `label_thread`: `recipient-is-owner` does not cover it (it sends nothing), so `max-calls-per-run` `n: 50` alone | **yes** (`label_thread`) |

Outcome: with powershift's modes, **3 of the 5** requests (1, 3 and 5) end
with `max-calls-per-run` as the only rule on a write tool; with the
catalogue's default modes, **2 of the 5** (3 and 5), because request 1's
search tool is then `read`. In each case the tool is one no argument-checking template
covers: a connector Tapas has no template for (Slack), a Gmail tool that
sends nothing (`label_thread`), or a GitHub search tool. Their arguments are
not checked: the cap is the only guardrail, and the approval page must say
so plainly (Design Risks row). The two Intent examples are covered with an
argument check on every write tool except, on powershift, the review search
of the first, which only reads but is set to `write` there.
