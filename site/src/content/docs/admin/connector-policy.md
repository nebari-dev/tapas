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
| The person approves the plan | `apply` | Checked again, with `input.approval` set, before the write is forwarded. |

Each check has one of three outcomes:

- **allow**: the call goes ahead.
- **deny**: the call stops, and the agent is told why, with the description of every rule that denied it: "Not allowed by the platform's policy: ...". A deny wins over everything else.
- **require_approval**: the call is held for its owner's approval in the browser. A read is turned into a plan, like a write. A write becomes a plan anyway. At `apply` the plan has already been approved, so a rule that still asks for approval denies the call: write such rules so they stop asking once the plan is approved (see below).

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
    "kind": "agent",
    "name": "helper",
    "app": "helper-1",
    "token": "t-1"
  },
  "where": {
    "connector": "gmail",
    "tool": "send_email",
    "mode": "write"
  },
  "what": {
    "arguments": {"to": "bob@example.com", "subject": "Interview on Friday"}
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
| `agent.kind` | What made the call: `person` (the person's own personal token), `agent` (their coding agent app) or `job` (a scheduled job's run, see `job` below). Rules written before jobs could call connectors may read an empty `agent.name` as "the person": a job's call has an empty name too, so check `agent.kind` instead. |
| `agent.name` | The short name of the coding agent app that made the call; empty for a personal token. Its owner chooses it, so a rule that names a kind of agent by it can be sidestepped by renaming the app. |
| `agent.app` | The name of the app the token belongs to; empty for a personal token. Chosen by its owner too. |
| `agent.token` | The id of the token that made the call. |
| `where.connector`, `where.tool` | The connector's short name and the tool called. |
| `where.mode` | `read` or `write`, as the admin marked the tool. |
| `what.arguments` | The tool's arguments, a JSON object. |
| `findings` | What detectors spotted in the arguments. No detector exists yet, so it is always empty; rules may already match on it. |
| `approval` | Only at `apply`: the approved plan and who approved it. Absent in the other phases. |
| `job.id`, `job.name` | Only for a scheduled job's call: the job's id and short name. Absent otherwise. `agent.kind` is then `job` and `agent.token` the job's token. |
| `run.id`, `run.trigger` | Only for a job's call: the run making it, and `schedule` or `manual` for what started it. |
| `grant.connectors` | Only for a job's call: the tools the job's owner granted it, as `[{"connector": "github", "tools": ["search_issues"]}]`. |

A job's call is always a `read`: a job may be granted only tools the admin marked `read`, and nobody is there to approve a call when it runs. So a rule whose effect is `require_approval` denies a job's call. For example, this rule keeps jobs to their schedule:

```rego
package tapas.rules.jobs

# METADATA
# title: Jobs call connectors on their schedule only
# description: A job's connector calls are allowed only in its scheduled runs.
deny contains rego.metadata.rule() if {
	input.job.name != ""
	input.run.trigger != "schedule"
}
```

At `apply` the person approves in the browser, but `agent` is still the agent that proposed the plan, as recorded when it was proposed.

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

### Approval only until approved

A `require_approval` rule fires at every phase it matches, including `apply`, where it would deny the approved call. Add `not input.approval` so it asks only before approval:

```text
package tapas.rules.email

send := {"send_email", "send_message", "send_draft"}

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

### How a rule shows in Settings

Platform admins see every loaded rule under **Settings > Policies**: its title, description, connectors, effect ("Needs approval" or "Blocked") and file. A rule's page shows its checks as a flow, one step per line of the rule's body, then what the rule does, with the rule's Rego below.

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

**Try a call**, on a rule's page under its flow, asks the loaded rules about a call (a connector, a tool, its mode, the person's groups, and whether it is approved). The flow traces the call through the rule: each check that held lights up, the first that did not takes its "no" branch, and the checks after it fade. Below it are what all the loaded rules decide for the call and the rules that decided it, since another rule can block a call this one would hold. Turn on **As a scheduled job** to ask about a call a job's run would make: give the job's name, whether its schedule or a person started the run, and the tools its owner granted it (empty: the tried tool alone). The call is then a read with `job`, `run` and `grant` in the input and nothing to approve, so a rule that would hold it denies it, as it would when the job runs. Nothing is sent to the connector and nothing is recorded. The page also says when no rules have loaded, or when a newer version of the files did not load and the older rules still apply, with the error.

## Testing rules

Test the rules with the OPA CLI, pinned to the version Tapas embeds, **v1.22.4**, so both read the rules the same way. Put tests in files ending in `_test.rego` next to the rules: Tapas skips those files when it loads the rules.

```sh
opa check --strict path/to/rules/
opa test -v path/to/rules/
```

Tapas compiles rules in strict mode (an unused variable or import is an error), so run `opa check --strict` as well: `opa test` alone passes rules Tapas refuses. Tapas also checks every `input.` path a rule reads against the input document above, and refuses a rule that reads a field the input does not have, such as a misspelt `input.where.conector`. The check covers only paths a rule reads from `input` itself; it does not follow `input` passed as an argument to a function, so a helper in `tapas.lib` that reads `w.conector` from `input.where` loads, and its rule never matches. Cover helpers with `opa test`.

`deploy/policy/examples/` in the Tapas repository has example rules (Greenhouse for recruiting only, approval for email sends, approval for Frames changes) with their tests, a good start for your own.

With [Frames](/admin/frames/#changing-frames) on, every Frames call reaches the rules as a call to the built-in connector `frames` (`input.where.connector == "frames"`): reads with `list_frames` and `get_frame`, changes with `create_frame` and `update_frame`. It is not listed in **Settings, Connectors**, but rules see it like any other connector.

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
- `require_approval` at `apply` (see above).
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
