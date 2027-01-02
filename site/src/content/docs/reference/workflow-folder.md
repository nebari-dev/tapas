---
title: Workflow folder
description: The files a shared workflow holds and the workflow.yaml format.
sidebar:
  order: 4
---

A shared workflow is a folder. Each published version is the whole folder, stored as a [Nebi](https://github.com/nebari-dev/nebi) bundle in an OCI registry, so `nebi import <reference>` restores the same files byte for byte. Any change to any file makes a new version.

## Files

| File | What it holds |
|---|---|
| `SKILL.md` | The instructions, in the [open skill format](https://agentskills.io/specification): front matter with `name` and `description`, then Markdown. |
| `workflow.yaml` | What runs, how it may be started, what a person fills in and which connector calls it needs (below). |
| `pixi.toml` | The pixi workspace, with the task `workflow.yaml` names under `[tasks]`. |
| `pixi.lock` | The locked environment. Every package a run needs comes from here, so a run fetches nothing else. |
| Anything else | Scripts, templates and assets the task uses, in any language pixi can install. |

`SKILL.md`'s `name` is the workflow's name: 1 to 64 lowercase letters, digits and single hyphens, not starting or ending with a hyphen. Its `description` is 1 to 1024 characters of visible text: no zero-width, bidirectional or other hidden characters, since it is shown to the people who install it. Each key once, spelt exactly. Other front matter fields of the format (`license`, `compatibility`, `metadata`, `allowed-tools`) are allowed.

Every file must be a regular file. A folder with a link in it, wherever the link points, is refused.

Which files go into the bundle follows Nebi: every file of the folder except `.git/`, `.pixi/` and what `.gitignore` leaves out, filtered by `include` and `exclude` under `[tool.nebi.bundle]` in `pixi.toml`.

## workflow.yaml

```yaml
task: report                  # a task under [tasks] in pixi.toml
triggers:
  - kind: schedule
    cron: "0 8 * * 1"         # a suggestion; whoever installs picks their own
    timeZone: Europe/Berlin
inputs:
  - name: repo
    type: string              # string, integer, number or boolean
    default: example/widgets
    description: The repository to report on
access:
  calls: [github__list_issues, slack__post_message]
  rules:
    - template: allow-channel
      params: {tool: slack__post_message, channel: reports}
```

| Field | Rules |
|---|---|
| `task` | Required. A task under `[tasks]` in `pixi.toml` (the default environment's), named with letters, digits and `_ . : -`, at most 64 characters. A run starts it with `pixi run <task>`. |
| `triggers` | At least one, each kind once: `schedule`, `answer` (an installed copy runs again when a question it asked is answered, declined or passes its due date) or `event` (an installed copy runs each time an [event](/using/workflows/#starting-on-an-event) is delivered to it). Other kinds are refused. A schedule's `cron` and `timeZone` are optional and given together; they are only the author's suggestion. The other kinds take neither. An `event` trigger's optional `inputs` name the declared inputs an event fills; no other kind takes them. |
| `inputs` | At most 32. Each has a `name` (a letter or `_`, then letters, digits and `_`), a `type` and an optional `default` of that type and `description` (at most 500 characters). A run gets them as a job's parameters. |
| `access.calls` | The connector calls the workflow needs, each `<connector>__<tool>`, once, at most 16. |
| `access.rules` | Job rules guarding those calls, at most 16: a built-in rule `template` and its `params`, whose `tool` names one of `access.calls`. |

A field the format does not have, a key given twice or a key in another case (`TASK`) is an error, so a misspelt key is never dropped silently. Input descriptions are visible text, as for `SKILL.md`.

`access` is a request, in the same shape a job-connectors plan proposes. Nothing in it is granted until the person who installs the workflow approves it for their own copy, and a newer version whose access differs in any way (a call or rule added, or a rule dropped, since every rule restricts calls) needs their approval again. A workflow never carries its author's secrets, variables, run outputs or connector approvals.
