---
title: Connector policy
description: Your organisation's own rules, written in Rego, that every connector call is checked against before it reaches the vendor.
sidebar:
  order: 10.7
---

Every call an agent makes through a [connector](/admin/connectors/) is checked against your organisation's rules before Tapas forwards it. The rules are [Rego](https://www.openpolicyagent.org/docs/policy-language) files, evaluated by Open Policy Agent (OPA) inside the gateway. With connectors on, the gateway needs rules: with none loaded, every connector call is denied.

Rules can only take access away. Tapas's own access check (the connector is on, the person is in one of its allowed groups, the tool is not off) runs first, and a call it refuses never reaches the rules. So an `allow` means "no rule objects", not "this person may".

OPA is enforcement; Frames are context and never carry a rule that must hold.

## When a call is checked

| When | Phase | What happens next |
|---|---|---|
| An agent calls a **read** tool | `read` | Checked before the call is forwarded to the vendor. |
| An agent calls a **write** tool | `propose` | Checked when the write is made into a plan the person approves in the browser. |
| A person's own coding agent calls a write tool that [needs no asking](/using/chat/#what-pi-does-without-asking) | `propose`, then `apply` | Both are checked before the call is forwarded, with no `input.approval`: nobody approved it. It is made only when both allow it; otherwise it becomes a plan, as any write. |
| The person approves the plan | `apply` | Checked again, with `input.approval` set, before the write is forwarded. |
| A [job](/using/jobs/) calls a tool its owner approved for it | `read` for a read tool, `apply` for a write tool | Checked before the call is forwarded, with `input.grant`, `input.job` and `input.run` set and no `input.approval`. Nobody approves the single call: the owner approved the job's list of calls once. |

For a job, a tool's mode keeps its meaning: a read tool is checked as a read, and a write tool as a write about to be forwarded (`apply`), so a rule keyed on a phase fires for a job's call as it does for a person's. What tells a job's call apart is `input.grant` and `input.job`, not the phase.

Each check has one of three outcomes:

- **allow**: the call goes ahead.
- **deny**: the call stops, and the agent is told why, with the description of every rule that denied it: "Not allowed by the platform's policy: ...". A deny wins over everything else.
- **require_approval**: the call is held for its owner's approval in the browser. A read is turned into a plan, like a write. A write becomes a plan anyway, and one that would need no asking then asks. At `apply` the plan has already been approved, so a rule that still asks for approval denies the call: write such rules so they stop asking once the plan is approved (see below). A job's call has nobody there to approve it, so a rule that asks for approval refuses a job's call at any phase (see [A job's calls](#a-jobs-calls)).

## What the rules see

Each check gives the rules one input document, the same shape at every phase. Who the person is comes from their verified Tapas token, never from what the agent sent.

```json
{
  "checkpoint": "tool_call",
  "phase": "apply",
  "who": {
    "person": "alice@example.com",
    "groups": ["recruiting"]
  },
  "agent": {
    "name": "helper",
    "app": "helper-1",
    "token": "t-1"
  },
  "where": {
    "connector": "gmail",
    "tool": "send_message",
    "mode": "write"
  },
  "what": {
    "arguments": {"to": ["bob@example.com"], "subject": "Interview on Friday"}
  },
  "findings": [],
  "approval": {
    "plan": "p-1",
    "by": "alice@example.com"
  }
}
```

| Field | What it is |
|---|---|
| `checkpoint` | Always `tool_call` for now. |
| `phase` | `read`, `propose` or `apply` (see above). |
| `who.person`, `who.groups` | The person the agent acts for, and their groups. |
| `agent.name` | The short name of the coding agent app that made the call; empty for a personal token. Its owner chooses it, so a rule that names a kind of agent by it can be sidestepped by renaming the app. |
| `agent.app` | The name of the app the token belongs to; empty for a personal token. Chosen by its owner too. |
| `agent.token` | The id of the token that made the call. |
| `where.connector`, `where.tool` | The connector's short name and the tool called. |
| `where.mode` | `read` or `write`, as the admin marked the tool. |
| `connection` | Only for a call through a [shared account](/admin/connectors/#shared-accounts): its `id`, the `name` an admin gave it, and the `account` it is as the service named it (empty when it did not say). Absent when the call uses the person's own account. Match on `id`, which another account never gets. |
| `what.arguments` | The tool's arguments, a JSON object. |
| `findings` | What detectors spotted in the arguments. No detector exists yet, so it is always empty; rules may already match on it. |
| `approval` | Only at `apply`: the approved plan and who approved it. Absent in the other phases, and at `apply` for a call made without asking. |

At `apply` the person approves in the browser, but `agent` is still the agent that proposed the plan, as recorded when it was proposed.

A job's call has four more fields, and never `approval`. A person's call has none of them, so its input is exactly as above:

```json
{
  "checkpoint": "tool_call",
  "phase": "apply",
  "who": {
    "person": "u-7f3a",
    "email": "alice@example.com",
    "groups": ["recruiting"]
  },
  "agent": {"name": "helper", "app": "helper-1", "token": "t-9"},
  "where": {"connector": "gmail", "tool": "send_message", "mode": "write"},
  "what": {"arguments": {"to": ["alice@example.com"], "subject": "Nightly digest"}},
  "findings": [],
  "grant": {"plan": "p-7", "by": "u-7f3a"},
  "job": {"name": "nightly-digest", "id": "j-3"},
  "run": {"id": "r-41", "trigger": "schedule", "calls": 0}
}
```

| Field | What it is |
|---|---|
| `who.email` | Only for a job's call: the owner's verified email as it was when they approved the job's calls, not their current one. If it changes, the approval no longer holds. `who.person` is still the owner's principal id. A person's call has no `who.email`. |
| `grant` | Only for a job's call: the approved plan the call runs under (`plan`) and who approved it (`by`, the job's owner). |
| `job` | Only for a job's call: the job's `name` and `id`. |
| `run` | Only for a job's call: the run's `id`, what started it (`trigger`: `schedule` or `manual`), and `calls`, how many calls of this tool the run has had forwarded so far, over all its attempts. |

For a job's call `agent` is the coding agent that proposed the job's calls, as recorded then (both names empty when the owner proposed them with a personal token), and `agent.token` is the job's own connector token.

## Writing rules

The contract:

- Rules live in packages `tapas.rules.<name>`, such as `tapas.rules.email`. `tapas.admin.<name>` is kept for rules edited in Tapas later. Shared helpers go in `tapas.lib` or a package below it, such as `tapas.lib.groups`; they cannot hold `deny` or `require_approval`. Any other package is refused.
- A rule is a partial set named `deny` or `require_approval`: `deny contains ... if { ... }`.
- Each such rule carries a `METADATA` comment with a `title` and a `description`. The description is the sentence the person sees when the rule fires, and the title goes into the audit log.
- Each element of the set is an object with a non-empty `title` and `description`. Use `rego.metadata.rule()`, which is the rule's own METADATA.

A worked example: only the recruiting group may use the Greenhouse connector.

```text
package tapas.rules.greenhouse

# METADATA
# title: Only recruiting uses Greenhouse
# description: Greenhouse holds candidates' personal data, so only people in the recruiting group may use it through an agent.
deny contains rego.metadata.rule() if {
	input.where.connector == "greenhouse"
	not "recruiting" in input.who.groups
}
```

When `bob@example.com`, who is in `sales`, asks his agent to list candidates, the call stops with "Not allowed by the platform's policy: Greenhouse holds candidates' personal data, so only people in the recruiting group may use it through an agent." People in `recruiting` are not affected, and nor are other connectors.

A rule can hold for shared accounts alone. This one stops everyone outside support from sending mail as a shared account:

```text
package tapas.rules.mailboxes

# METADATA
# title: Shared mailboxes are for support
# description: Only support sends mail as a shared account.
deny contains rego.metadata.rule() if {
	input.where.connector == "gmail"
	input.where.tool == "send_message"
	input.connection
	not "support" in input.who.groups
}
```

### Approval only until approved

A `require_approval` rule fires at every phase it matches, including `apply`, where it would deny the approved call. Add `not input.approval` so it asks only before approval:

```text
package tapas.rules.email

send := {"send_message", "reply", "forward"}

# METADATA
# title: Email sends need approval
# description: An email leaves the company in the person's name, so they approve each send in the browser first.
require_approval contains rego.metadata.rule() if {
	input.where.connector == "gmail"
	input.where.tool in send
	not input.approval
}
```

Tapas applies a plan only for the person it was proposed for, after they approve it in the browser, so `input.approval.by` is always `input.who.person`.

### A job's calls

A job's call carries `input.grant` and never `input.approval`, so a rule of the shape above (`not input.approval`) asks for approval on a job's write, and a job's call that asks for approval is refused: nobody is there to approve it. Rules written before jobs could make calls therefore relax nothing. To let a job make such a call under its owner's one approval, add a condition on `input.grant` to the rule.

The shipped `email.rego` does it for mail: it stops asking for approval when the call is a job's, and a second rule lets a job's mail through only when every recipient is the job's owner and the call names every recipient itself:

```text
package tapas.rules.email

send := {"send_message", "reply", "forward"}

addressed := {"send_message", "reply", "forward", "create_draft", "update_draft"}

# METADATA
# title: Email sends need approval
# description: An email leaves the company in the person's name, so they approve each send in the browser first.
require_approval contains rego.metadata.rule() if {
	input.where.connector == "gmail"
	input.where.tool in send
	not input.approval
	not input.grant
}

# METADATA
# title: A job's mail goes only to its owner
# description: A job sends mail with nobody there to approve it, so it may address mail only to its owner, must name every recipient in the call, and may pass only the arguments the tool is known to take.
deny contains rego.metadata.rule() if {
	input.where.connector == "gmail"
	input.where.tool in addressed
	input.grant
	not to_owner_only
}
```

`to_owner_only` (in the file) holds when `input.who.email` is set, every argument of the call is one the tool takes (the file lists each tool's arguments, as the Gmail connector gives them), each of `to`, `cc` and `bcc` is absent or a list whose every address is the owner's (a recipient field that is not a list is refused), and none of these holds: `send_message` with a `draftId` (it sends the draft to the draft's recipients), `reply` or `forward` with an empty or absent `to`, `reply` with an empty or absent `cc`, or `reply` with `replyAll` set to anything but `false` (`replyAll` must be absent or `false`). In those cases the mail would go to recipients the call does not name, such as the thread's. A job's recipients must be bare addresses, compared with the owner's without regard to case: `Alice@Example.com` matches `alice@example.com`, but `Alice <alice@example.com>` is refused. An argument the tool does not take, such as `replyTo`, `To` or `draft_id`, is refused, so a recipient cannot slip past the rule under a name it does not read. It also covers `create_draft` and `update_draft`, whose recipients a later send would use. A person's calls are not affected by either change.

The shipped `frames.rego` keeps its rule strict: it has no condition on `input.grant`, so it asks for approval on a job's change to a Frame, and the job's call is refused. No job changes Frames. The file carries, commented out, the variant that adds `not input.grant`: with it, a job's `create_frame` or `update_frame` goes ahead under its owner's one approval of the job's calls, for any Frame, with any content, on every run, without anyone seeing each change. Enable it only if that is what you want.

A rule can also single out jobs: `input.job` (any job) or `input.job.name == "nightly-digest"` (one job) holds only for a job's call, and `input.run.calls >= 20` limits how often a run may call a tool.

### How a rule shows in Admin

Platform admins see every loaded rule under **Admin > Policies**: its title, description, connectors, effect ("Needs approval" or "Blocked") and file. A rule's page shows its checks as a flow, one step per line of the rule's body, then what the rule does, with the rule's Rego below.

Tapas puts the usual checks in words: the connector, tool, tool mode, person or agent compared to a value; the connector or tool in a set (a set written in the rule or a constant of the package, such as `send` above); the person in a group or not; and whether the call is approved. Any other line shows as its Rego. To word a rule's checks yourself, list them under `custom.when` in its METADATA; they take the place of the steps Tapas reads off the body:

```rego
# METADATA
# title: Large Drive uploads need approval
# description: Big files leave the company, so a person approves each one.
# custom:
#   when:
#     - The connector is Google Drive
#     - The file is over 10 MB
require_approval contains rego.metadata.rule() if {
	input.where.connector == "drive"
	input.what.arguments.size > 10000000
}
```

**Try a call**, on a rule's page under its flow, asks the loaded rules about a person's call (a connector, a tool, its mode, the person's groups, and whether it is approved). It cannot try a job's call: the tried call has no `grant`, `job`, `run` or `who.email`, so a rule that needs them does not fire there. Cover such rules with `opa test`, as the shipped `email_test.rego` does. The flow traces the call through the rule: each check that held lights up, the first that did not takes its "no" branch, and the checks after it fade. Below it are what all the loaded rules decide for the call and the rules that decided it, since another rule can block a call this one would hold. Nothing is sent to the connector and nothing is recorded. The page also says when no rules have loaded, or when a newer version of the files did not load and the older rules still apply, with the error.

## Testing rules

Test the rules with the OPA CLI, pinned to the version Tapas embeds, **v1.22.4**, so both read the rules the same way. Put tests in files ending in `_test.rego` next to the rules: Tapas skips those files when it loads the rules.

```sh
opa check --strict path/to/rules/
opa test -v path/to/rules/
```

Tapas compiles rules in strict mode (an unused variable or import is an error), so run `opa check --strict` as well: `opa test` alone passes rules Tapas refuses. Tapas also checks every `input.` path a rule reads against the input document above, and refuses a rule that reads a field the input does not have, such as a misspelt `input.where.conector`. The check covers only paths a rule reads from `input` itself; it does not follow `input` passed as an argument to a function, so a helper in `tapas.lib` that reads `w.conector` from `input.where` loads, and its rule never matches. Cover helpers with `opa test`.

`deploy/policy/examples/` in the Tapas repository has example rules (Greenhouse for recruiting only, approval for email sends with a job's mail to its owner only, approval for Frames changes with a job's changes refused) with their tests, a good start for your own.

With [Frames](/admin/frames/#changing-frames) on, every Frames call reaches the rules as a call to the built-in connector `frames` (`input.where.connector == "frames"`): reads with `list_frames` and `get_frame`, changes with `create_frame` and `update_frame`. It is not listed in **Admin, Connectors**, but rules see it like any other connector.

## Loading the rules

Tapas reads the `.rego` files at the top of `connectors.policy.rulesDir`, an absolute directory; subdirectories, files starting with a dot and `_test.rego` files are skipped. With the Helm chart, give the rules in one of two ways (exactly one, or the chart refuses to render):

**Inline**, in your values. The chart puts them in the ConfigMap `javo-connector-policy`:

```yaml
config:
  connectors:
    enabled: true
connectorPolicy:
  rules:
    greenhouse.rego: |
      package tapas.rules.greenhouse
      ...
```

or from files: `--set-file 'connectorPolicy.rules.greenhouse\.rego=greenhouse.rego'`.

**From a ConfigMap you manage**, such as one ArgoCD syncs from a GitOps repository of rules, in the release's namespace:

```yaml
config:
  connectors:
    enabled: true
connectorPolicy:
  configMap: tapas-connector-rules
```

Either way the gateway mounts the ConfigMap at `connectors.policy.rulesDir`, which the chart sets to `/etc/javo-policy` unless you set it yourself.

Changing the rules needs no restart. Kubernetes updates the mounted files about a minute after the ConfigMap changes, and the gateway reads the directory every 10 seconds and loads what changed. A change that does not load (a syntax error, a rule breaking the contract) is logged with the reason, and the last rules that loaded stay in force. Each loaded rule set has a revision, a short hash of its files' names and contents, which the log names when rules load and each decision records.

## Fail closed

Every one of these denies the call:

- No rules have loaded since the gateway started: the directory is missing, unreadable or has no `.rego` files, or the first rules do not load.
- The policy check fails for any reason. The gateway logs why, with the connector, the tool and the rules' revision (never the arguments).
- Evaluating the rules fails, or takes more than 2 seconds.
- A `deny` or `require_approval` element has no title or description, or the rules give an answer of any other shape.
- `require_approval` at `apply` (see above), and `require_approval` on a job's call at any phase.
- The record of which agent proposed a plan is missing or cannot be read when it is applied (a plan proposed before an upgrade that added it, for example).

Rules are refused when they load (and the last good ones stay) when:

- a file does not parse;
- a package is outside `tapas.rules.<name>`, `tapas.admin.<name>` and `tapas.lib`;
- a `deny` or `require_approval` rule has no METADATA title and description, is not a partial set (`contains`), is a `default` rule, sits in `tapas.lib`, or is nested in another name (`x.deny`), where it would never be read;
- a rule in `tapas.rules.<name>` or `tapas.admin.<name>` has a name computed when it runs (`y[k]`), which could make a `deny` that is never read;
- no file has a `deny` or `require_approval` rule at all: rules that can decide nothing are taken for rules that did not load;
- a rule reads an `input.` field the input document does not have;
- a rule is not valid in strict mode;
- a rule uses a built-in that reaches outside the gateway: `http.send`, `net.lookup_ip_addr`, `opa.runtime`, `json.match_schema` or `json.verify_schema` (the network, local files through a schema's `$ref`, and the gateway's environment).

A set of files that failed to load is logged once; it is not loaded again until the files change.

## Where decisions are recorded

Each connector call's row in the audit log carries the decision, next to the tool, the outcome and the agent:

| Field | What it is |
|---|---|
| `policy` | `allow`, `deny` or `require_approval`; empty when the policy was not asked. |
| `policyRules` | The titles of the rules that decided it. |
| `policyRevision` | The revision of the rules that decided it. |

A denied call's outcome is `denied_policy`. The arguments are never recorded.
