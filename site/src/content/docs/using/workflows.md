---
title: Shared workflows
description: Publish a workflow folder for colleagues, who install their own copy that runs as them.
sidebar:
  order: 6
---

A workflow is a folder you publish so colleagues can run their own copy of it. Each copy runs as the person who installed it: their account, their secrets, their connected accounts and their model allowance, never yours. Your admin turns sharing on (`workflows.enabled`); it is off by default.

## What a workflow folder holds

| File | What it is |
|---|---|
| `SKILL.md` | What the workflow does, for people and agents: front matter with `name` (lowercase letters, digits and dashes) and `description`, then the instructions. |
| `workflow.yaml` | What runs (a task of `pixi.toml`), which triggers it supports, the inputs a person fills in, and the connector calls it needs. |
| `pixi.toml`, `pixi.lock` | The task and everything it needs, in any language pixi installs (Python, R, Node, Go and more). |
| anything else | Scripts, templates and data the task uses. |

### workflow.yaml

Its [JSON Schema](https://github.com/nebari-dev/tapas/blob/main/docs/schemas/workflow.schema.json) describes every field, and `GET /api/workflows/schema` serves the same file for editors and agents. A misspelt or unknown key is refused.

```yaml
task: report                  # required: the pixi task a run starts (pixi run --frozen report)
triggers:                     # required: at least one, each kind once
  - kind: schedule            # schedule, answer or event: each person picks their own schedule, or none
    cron: "0 7 * * 1-5"       # optional suggestion, given with timeZone
    timeZone: Europe/London
inputs:                       # optional, at most 32: what a person fills in on install
  - name: region              # letters, digits and _; the run gets it as an environment variable
    type: string              # string, integer, number or boolean
    default: eu               # optional; without one the person must give a value
    description: Sales region # optional, at most 500 characters
access:                       # optional: the connector calls a run makes, as a request
  calls: [github__list_issues]            # <connector>__<tool>, at most 16
  rules:                                   # job rules that guard them, at most 16
    - template: repo-in-orgs
      params: {tool: github__list_issues, orgs: [example]}
```

| Field | What it is |
|---|---|
| `task` | The pixi task of `pixi.toml`'s `[tasks]` (default environment) a run starts. |
| `triggers[].kind` | `schedule`: the copy runs on a schedule its owner picks, or only when they ask. `answer`: the copy runs again each time a question it asked is answered, declined or passes its due date (see [Workflows that work with people](#workflows-that-work-with-people)). `event`: the copy runs each time an event is delivered to it (see [Starting on an event](#starting-on-an-event)). |
| `triggers[].inputs` | `event` only: the declared inputs an event fills, each from its field of the same name. The installer does not fill them, and any other field is ignored. With the answer trigger as well, not `key`, `answer` or `status`. |
| `triggers[].cron`, `triggers[].timeZone` | A suggested schedule, shown on install; never imposed. Only on a `schedule`. |
| `inputs[].name`, `type`, `default`, `description` | A value the installer fills in, checked against its type, given to every run. |
| `access.calls` | The connector calls a run needs. Each installer approves them for their own copy. |
| `access.rules` | Built-in job rules on those calls, shown to the installer in the platform's words, never the author's. |

`workflow.yaml` is optional for a folder you [import](#import-from-a-repository-or-a-registry).

## Publish

Publish from a job (its **Publish** action, or `POST /api/jobs/{name}/publish`): Tapas publishes the folder that holds the job's file. For a command job (`python samples/chat/pr-summary/run.py`, say), it is the folder of the script the command runs: the first word after `python`, `python3`, `bash`, `sh`, `Rscript`, `julia`, `node`, `uv run`, `pixi run` and the like, or the first word, that is a file of your home. The dialog says how many files go out in one line, and Publish works at once. To publish another folder, send `{"folder": "..."}` (and `?folder=` to the preview); when Tapas finds no script, or refuses the folder, the dialog offers **Choose a folder**. A notebook (papermill), marimo or Quarto job publishes its file's folder the same way, its task running the file as the job does (output in the run's folder). A command job's folder needs no workflow files of its own: the ones it lacks are written from the job into the version, never into your home. `workflow.yaml` runs the job's command as the pixi task `run` (the script named from the folder), suggests the job's schedule and asks for the connector calls approved for it; `pixi.toml` and `pixi.lock` are the job's pixi environment (the one picked for it, or its template's) with that task; `SKILL.md` takes the job's name and says what it does: the first sentence of the folder's `README.md`, else of the script's docstring or opening comment, else what it runs (`Runs run.py.`). The dialog shows each of them, with its text, before you publish. Tapas looks through them for the values of your own secrets (as it does before sending a log to a model): one found refuses the publish, naming the file and the secret, never the value; give the job that secret as a variable and read it there instead of writing it in the command. Words that look like credentials (`password=`, `token=`, `key=`, `AKIA...`, `sk-...`, `ghp_...`) are listed by file and line as a warning and do not stop the publish. A folder with its own `pixi.toml` and `pixi.lock` keeps its environment: when no task of it runs the job's command, the published copy's `pixi.toml` gets one added (`run`, or `run-job` when that name is taken); your own `pixi.toml` is not changed. A `pixi.toml` without a `pixi.lock` is replaced in the published copy by the job's environment. Or name a folder of your home with `POST /api/workflows/publish` and `{"folder": "flows/sales"}`. Only you, signed in in the browser, can publish; no API token can, not even your own.

Every file of the folder goes to the workflows registry as a [Nebi](https://github.com/nebari-dev/nebi) bundle, except `.git` and what the folder's `.gitignore` leaves out. Notebooks go without their outputs. Symbolic links are left out, never followed. Your job's variables, secrets and connector approvals are never part of it.

Tapas refuses to publish a folder that holds a file which usually holds credentials, such as `.env`, a private key (`id_rsa`, `*.pem`, `*.key`) or `.netrc`, and says which one. Move it out of the folder, or list it in `.gitignore`, then publish again.

Each publish is a new version that never changes. Publishing the same files again is refused. Say what changed with `{"changes": "..."}`; colleagues see it before they move to the new version.

To see first what would go out, ask for a preview (`GET /api/jobs/{name}/publish-preview`, or `POST /api/workflows/publish-preview` with `{"folder": ...}`): every file with its digest, the tag the version would get, and the paths left out. Publish with the preview's `plan` (`{"plan": "..."}`) to send exactly those files; if the folder changed since, nothing is sent and you review it again.

In the browser, a job's **Publish** action, or **Publish a folder** on **Shared workflows** for a folder no job runs from, reads the folder first. The dialog says how many files go out (open the line to see each one with its size, who can read them, and the paths left out) and **What it does**, the `description` in `SKILL.md`: what colleagues see in **Shared workflows**. It never asks for it; for a first version, **Edit** rewords it (`{"description": "..."}` through the API). From version 2 on it also takes **What changed**, if you want to say. A folder Tapas refuses (one with a file that looks like credentials, say) shows why next to **Publish**, which stays off. Confirm, and the page says which version it became. If the folder changed after the dialog listed its files, publishing is refused: open the dialog again. Changing the folder's path means reading it again before **Publish** works.

A job a coding agent made, or whose code one last changed, needs your word before it is published: its button reads **Publish, I checked what it runs**. Publishing then also records that you checked the job, as saving it yourself would: the agent's limits come off the job (it runs with your full reach from then on) and the audit log shows `job.review` by you. Through the API, send the preview's `jobVersion` as `{"reviewed": N}` with its `plan`; without them the publish is refused, and so is a job changed since the preview. The job's limits come off only once the version is published: a publish that is refused or fails leaves them on. Only you, in the browser, can do this: no API token can, an agent's included. The backup job, and a job that runs no file in a folder, cannot be published.

## Import from a repository or a registry

A workflow made outside Tapas, in a Git repository on any host or as a bundle in any OCI registry, can be added to **Shared workflows** without copying it into your home. On **Shared workflows**, **Import** asks where it is:

- **Git repository**: its `https://` address, a branch, tag or full commit SHA (empty for the default branch), and the folder holding the workflow (empty for the repository's root).
- **Registry**: the bundle's reference pinned by its digest, `registry.example.com/flows/report@sha256:...`. A reference by tag is refused: a tag can move to other files after you review it.

**Review** reads it and shows, before anything is added: the commit (or digest) it is pinned to, every file with its text, the task a run starts and the connector calls it asks for. **Import** takes exactly that commit and those files, even if the branch moves meanwhile, and opens the install page of the version it became. Nothing runs on import.

A folder needs `SKILL.md`, `pixi.toml` and `pixi.lock`; `workflow.yaml` is optional. Without it, the task is `metadata.task` in `SKILL.md`'s front matter, else `pixi.toml`'s only task; with several tasks and neither, the review lists them and you pick one. The version then carries a `workflow.yaml` that runs that task, on demand or on each person's own schedule, with no inputs and no connector calls.

What is refused on publish is refused on import: a file that usually holds credentials, unsafe file names, links (a symbolic link or submodule in the folder), and more than 2000 files, 50 MiB in one file or 128 MiB in all. Only the folder is fetched, at that one commit, where the Git host allows it (GitHub and GitLab do); other hosts send the commit's whole tree, which counts against the same limits.

A public repository needs no sign-in. A private one on github.com is read with your own GitHub connection (**Settings**, **Connections**), used for that one import and never stored; connect GitHub first. Repositories on other hosts must be public. Through the API: `POST /api/workflows/import-preview` and `POST /api/workflows/import` with `{"git": {"url": "...", "ref": "...", "path": "..."}}` or `{"oci": {"ref": "...@sha256:..."}}`, the preview's `plan`, and the preview's `source.revision` as the `ref`; only you, signed in in the browser, can import.

The imported files go to the workflows registry as a Nebi bundle, as a publish does, so installing never depends on the repository or registry being up. The workflow is yours, listed with where it came from. Importing the same folder of the same repository at a new commit (**Import newer** on **Shared workflows**) is its next version: copies installed from it show that a newer version is out, and their owners read what changed before moving, as for any new version. The same commit again, or the same files, is refused. A workflow you published from your home cannot take versions from a repository, nor the other way round: give one of them another `name` in `SKILL.md`.

A coding agent can propose an import from a URL; you approve it on its card, which links to the same review. A commit named by its SHA on GitHub may belong to a fork of the repository: name a branch or tag to take only what the repository itself holds.

## Read a workflow before you install it

`GET /api/workflows` lists the published workflows; `GET /api/workflows/{id}` adds their versions. `GET /api/workflows/{id}/versions/{version}` shows one version as the registry holds it, pinned by its digest: `SKILL.md`, what `workflow.yaml` runs (its task, triggers, inputs and the connector calls it needs) and every file, small text files with their text. Read them: the copy you install is code that runs as you.

In the browser: **Workflows**, **Shared workflows**, then **Review and install** on one. The page shows every file (open each to read it) and the digest the version is pinned to; a file Tapas cannot show (not text, or too large) is named in a warning, and **Install** works only once you tick that you install it unread. It shows the connector calls the workflow needs with the rules Tapas enforces on them, and a **Connect** button for each account of yours it needs that is not connected. The page stays on the version you opened, even if a newer one is published while you read. Hidden characters in what the publisher wrote (names, descriptions, file names and text) show as `\u` escapes.

## Install your own copy

`POST /api/workflows/{id}/install`, in the browser (no API token can). Optional: `version` (the newest by default), `displayName`, `template`, `schedule` (`{"cron": "0 7 * * 1-5", "timeZone": "Europe/London"}`; the publisher's schedule is only a suggestion, and without one the copy runs when you ask) and `inputs` (`{"region": "eu"}`).

In the browser, the review page takes the inputs (each with the publisher's default; one with no default must be filled in, one with an empty default (`default: ""`) may stay empty, and the `key`, `answer` and `status` inputs of a workflow with the answer trigger are not asked for: its runs get them from the answer) and your schedule: the publisher's is shown as a suggestion, and turning **On a schedule** off runs the copy only when you ask. **Install version N** installs the version you read and opens your copy's page.

Tapas pulls the version by its digest, checks every file against it, and writes the files to your home under `Workflows/<name>/v<version>/` (or `v<version>-<digits>` when that folder is taken), never into a folder already there. Your copy is a job of yours that runs the workflow's pixi task in that folder: your account, your secrets, your connected accounts and your model allowance, never the publisher's. It starts with no variables, no secrets and no connector calls, and its schedule starts paused: resume it when you are ready. Its code can read and change your home folder as any job of yours can. What it runs, and its variables and secrets, change only in the browser: no API token can change them, and a copy never gets an API token.

A template whose runs get an API token is refused for a copy: someone else's code would act as you through all of Tapas.

Each run of your copy has its own page, as any job's run does ([Runs, logs and outputs](/using/jobs/#runs-logs-and-outputs)): **Run now** opens it, and it shows the pixi task it ran (`pixi run --frozen <task>`), how long installing the workflow's packages and each other step took, every connector call it made and why it was let through or refused, and its output. Only you see your copy's runs, and a platform admin as for any job; the publisher never does.

## Move to another version

A new version never reaches your copy by itself. Read what changed first (`GET /api/workflows/{id}/versions/{new}/changes?from={yours}`: files added, removed and changed, access added or dropped, new inputs), then move: `PUT /api/jobs/{name}/workflow-version` with `{"version": N}`, newer or older. The version's files go to their own folder; your copy keeps its name, schedule, size, plain variables and input values, and a new input gets its default. Its secrets and approved connector calls are removed, so you give the new code its credentials again.

In the browser, your copy's page has an **Installed workflow** card: the version it runs, and whether a newer one is out. Pick any version, newer or older, and the card shows what changes first: each file added, removed or changed (the new and changed ones readable as they are in that version), the connector calls it adds, and the value each new input starts with. **Move to version N** appears once all of that has loaded.

## Withdraw

The publisher (or a platform admin) withdraws a workflow with `DELETE /api/workflows/{id}`. Nobody can read or install it afterwards; copies already installed stay their owners' jobs, with their files. The versions stay in the registry: anyone who can read the registry can still pull them, so a version that held something it should not have needs the registry admin to delete it.

In the browser, it is **Withdraw** on **Shared workflows**. A copy's **Installed workflow** card then says its publisher withdrew it, and the copy keeps running its version.

## Workflows that work with people

A workflow can ask a person a question, run again when they answer, and keep what it needs between runs. These are building blocks, not features for one use: a facilitated talk between two people, meeting follow-ups, asking someone to report a gap are each a workflow folder someone writes. [Writing workflows](/using/writing-workflows/) walks through two of them end to end.

**Asking a person.** A run of a workflow job asks one person on the platform, by username, or its owner (`owner`), a question in plain words, with choices to pick from, a due date and a short context if it wants. The person sees it on their **Activity** page under **Waiting on you** as one line, "Alice's workflow Talk asks: ...", answers in their own words or picks a choice, or declines. The line opens the question's thread: every question that copy asked them, with their answers, and nothing else of the owner's. Where your admin turned on [asking from Slack](/using/connected-accounts/#ask-from-slack), someone who connected Slack also gets the question there, as a direct message from the app with the choices as buttons, or a field to write in; the first answer counts, wherever it was given. Someone Slack does not reach gets it by email instead, at the address their identity provider verified, where your admin set up email for notifications; an address nobody verified is never used. A question with a due date also gets one reminder, the same way: a day before the due date, or halfway there when it was asked less than two days ahead, and none when it is due within the hour or once it was answered. Each message is normally sent once (after a failure at the wrong moment it can come again) and says who asks, with a link to answer it. In Slack, in your own direct messages, it carries the question's words as plain text; an email does not, as what a workflow asks you is private. Several that wait go in one email, and **Settings > Notifications** switches the emails off. No message answers or decides anything for the person. Only the person asked reads and answers it, signed in to the browser or with their own connected Slack account; no API token can, their own included. The run learns the answer and the person's display name (`personName`, to address them by; their username when they have none), and nothing else about them: no email, nothing of theirs. `run_info` names the copy's owner the same way (`owner: {username, displayName}`); a run cannot look anyone else up. An installed copy asks only its owner unless its version declares `access: {askPeople: true}` in `workflow.yaml`: the review page says so under **Who it asks** before you install, and moving to a version that starts asking others says so too. Every question, answer, decline and passed due date is in the audit log (`job.question.ask`, `job.question.answer`, `job.question.decline`, `job.question.overdue`). A copy asks at most 20 questions at once, then one every 30 seconds, and has at most 50 waiting (10 on one person); a person has at most 100 waiting from all workflows. A workflow job a coding agent made asks nobody until you review it. Deleting the copy withdraws its open questions.

**Telling a person.** When nothing needs an answer ("The talk has ended. Both accepted the next steps."), a run tells the person instead (`tell_person`): one line, with a link inside the platform if it wants (such as the copy's files). It shows among their recent activity on the **Activity** page, from "Alice's workflow Talk", with no buttons and nothing to answer, and never under **Waiting on you**. The same people may be told as asked, it counts against the same rate limit, and each one is audited (`job.notice.tell`). Only the person reads them, in the browser.

**Running again on an answer.** A run does not wait. List the `answer` trigger in `workflow.yaml`, and your installed copy runs again each time a question it asked is answered, declined or passes its due date:

```yaml
task: run
triggers:
  - kind: answer
  - kind: schedule
inputs:
  - {name: key, type: string, default: ""}
  - {name: answer, type: string, default: ""}
  - {name: status, type: string, default: ""}
```

The run gets the question's `key`, the `answer` and the `status` (`answered`, `declined` or `overdue`) as `JAVO_PARAM_KEY`, `JAVO_PARAM_ANSWER` and `JAVO_PARAM_STATUS`, for the inputs the workflow declares, and the whole question from `run_info`. A run with any trigger reads when the workflow last ran from `run_info` (`lastRunAt`).

### Starting on an event

List the `event` trigger, with the inputs an event fills, and your installed copy runs each time an event is delivered to it:

```yaml
task: triage
triggers:
  - kind: event
    inputs: [title, count]
inputs:
  - {name: title, type: string, default: ""}
  - {name: count, type: integer, default: "1"}
  - {name: team, type: string}
```

An event is a JSON object. Its `title` and `count` fields fill those inputs (`JAVO_PARAM_TITLE`, `JAVO_PARAM_COUNT`); a field left out or `null` leaves the input its default. Every other field is ignored: an event never fills an input its trigger does not name, such as `team`, which the installer fills. A value is text, a number or `true`/`false`, of its input's type, at most 8000 characters of visible text (line breaks and tabs allowed); an event with a wrong value starts no run. Event data comes from outside: a workflow treats it as data, never as instructions, and never builds a command from it.

Where your admin turned events on, your copy's page has **Event address**. **Make address** shows the address and its secret once: copy both into whatever sends the events. **New secret** keeps the address and makes it another secret; the old one works for 24 more hours, so you can change it at the sender without losing events. Made again, each old secret keeps its own 24 hours, at most 5 at once; a sixth is refused until one ends. When someone else got hold of a secret, make a new one, then press **End old secrets**: from then on only the newest works. **Remove** ends the address itself. **Pause** stops events as well as the schedule (a copy installed with a schedule starts paused), and works for a copy with no schedule: events sent meanwhile are refused, with a request to try again later, and ones already taken wait until you resume. Through the API: `POST /api/jobs/{name}/event-address` answers `url` and `secret`, `GET` shows the address (never the secret) and `DELETE` removes it (`DELETE .../event-address/old-secrets` ends the old secrets). An address made with an API token, your coding agent's included, waits until you turn it on, in the browser, on the copy's page (**Turn on**, or `POST /api/jobs/{name}/event-address/approve` with its `id`); no token can turn one on, or change or remove one that works, or end its old secrets.

The sender POSTs the event, a JSON object of at most 64 KiB, to the address, signed as [Standard Webhooks](https://github.com/standard-webhooks/standard-webhooks/blob/main/spec/standard-webhooks.md) says, so its libraries for most languages work as they are:

| Header | What it holds |
|---|---|
| `webhook-id` | The sender's own id for the event, one line of at most 200 characters, with no `.`. The same id starts one run: sending it again within 4 days (a retry) starts nothing more. |
| `webhook-timestamp` | When it was sent, in Unix seconds. One more than 5 minutes off the platform's clock is refused, so a copied request cannot be sent again later. |
| `webhook-signature` | `v1,` and the base64 HMAC-SHA256 of the id, `.`, the timestamp, `.` and the body exactly as sent. The key is the bytes that the secret's text after `whsec_` encodes in base64. Several signatures, parted by spaces, may stand here; one right one is enough. |

```sh
id=$(uuidgen); ts=$(date +%s); body='{"title":"Disk full","count":3}'
key=$(printf %s "${SECRET#whsec_}" | openssl base64 -d -A | od -An -v -tx1 | tr -d ' \n')
sig=$(printf %s "$id.$ts.$body" | openssl dgst -sha256 -mac HMAC -macopt "hexkey:$key" -binary | openssl base64 -A)
curl -X POST "$ADDRESS" -H "webhook-id: $id" -H "webhook-timestamp: $ts" -H "webhook-signature: v1,$sig" -d "$body"
```

GitHub, Stripe and Slack each sign their own way, so they cannot send to the address directly. Put a small relay between: it checks the service's own signature, then sends the event on, signed as above, with the service's id for the event as `webhook-id`.

| Answer | What it means |
|---|---|
| 202 | The event was taken: it starts a run, at once or when there is room, or it was taken before. |
| 404 | Something is wrong with the address or the signature. The answer is the same either way: nothing says whether an address exists. |
| 413, 422 | The body is over 64 KiB, or the id, body or a value is not taken. Sending it again does not help. |
| 429 | Too many events: as many as your admin allows in an hour (60 unless they changed it), 100 already waiting to start, or too many requests at once. Try again after `Retry-After` seconds. |
| 503 | The copy is paused, or the platform cannot answer right now. Try again after `Retry-After` seconds. |

An event refused with 429 or 503 is not recorded, so the same event sent again later starts its run. When more events come than runs may go at once, the rest wait and start in the order they came. An event starts only the version of the workflow that took it: when you move your copy to another version, the ones still waiting end as cancelled, and the run list says why.

The run's page shows the event that started it: where it came from, its id and its time.


**Keeping state.** Each installed copy has a small key-value store of JSON values (at most 256 keys, 64 KiB a value, 1 MiB in all), with a revision per key so two runs at once do not lose a write. Its owner reads it, read-only, on the workflow's page under **What it keeps between runs**, in the browser only: it may hold other people's answers, which no token (and so no agent) reads. It goes when the copy is deleted.

**Using a model.** A workflow whose runs call a model (a `pi -p` step, or its own calls) says so with `model: true` at the top of `workflow.yaml`. The review page says so under **Model** before you install, and moving to a version that starts using one says so too. Your copy's runs then get your model the way an agent app gets it: the helper holds the key and the gateway's model endpoint, and the run's container gets `JAVO_AGENT_MODE`, `JAVO_AGENT_MODEL` (and `JAVO_AGENT_MODELS`, the others it may pick) and `JAVO_AGENT_BASE_URL=http://127.0.0.1:7690/model`, never the key. Calls go out as you: on the admin's model in shared mode, on your own models and AI spending limits when AI runs as each person. A run's calls never read or add to your memories, since its prompts may hold other people's answers. With no model to give, `JAVO_AGENT_MODE` is `login` and nothing else is set. A copy that does not declare it, and any other job, gets no model.

A run reaches all of this through its helper at `http://127.0.0.1:7690/mcp`, from a script or a `pi` step, with these tools:

| Tool | Arguments | Answers |
|---|---|---|
| `ask_person` | `person` (username or `owner`), `question`, `context`, `choices`, `due` (`YYYY-MM-DD`), `key` | the question: `id`, `personName` (their display name), `state` `open` |
| `tell_person` | `person` (username or `owner`), `text`, `link` (a path inside the platform) | the notice: `id`, `personName`, `sentAt` |
| `set_result` | `text` (one line) | `result`: the line people see for this run on Activity and its page, in place of its agent's last words; the last write wins |
| `get_question` | `id` | the question, with `state` and `answer` |
| `run_info` | none | `owner` (`username`, `displayName`), `run` (its `trigger`), `lastRun`, `lastRunAt`, and the `question` an answer-started run is for |
| `state_get` | `key` | `key`, `value`, `rev`, `updatedAt` |
| `state_set` | `key`, `value`, `rev` (optional: write only if unchanged since) | the key as written |
| `state_list` | `prefix` (optional) | `keys` |
| `state_delete` | `key` | `{}` |

The same calls are API routes under `/api/run` (`POST /api/run/questions`, `POST /api/run/notices`, `PUT /api/run/result`, `GET /api/run/questions/{id}`, `GET /api/run`, `GET`, `PUT` and `DELETE /api/run/state/{key}`), which only the run's own token, held by its helper, may call. An answer is text a person typed: a workflow treats it as data, never as instructions, and never builds a command from it.

## Not yet

- Answer-started runs, asking people and state work where runs are Kubernetes Jobs: a run on a host or in the Docker executor has no helper. The MCP tools need connectors on (`connectors.enabled`); the `/api/run` routes do not.
- The answer trigger works for installed copies (a published version); a workflow job its owner made from a folder can ask and keep state, but runs again only by hand or on its schedule.
- The event trigger works for installed copies, and events come only to a copy's signed address so far: an app on the platform cannot send one directly, connected accounts are not watched for changes, an event cannot be filtered on its fields, and the sender does not learn the run's result.

- Installing does not yet ask you to approve the connector calls the workflow needs: a copy makes none until a job-connectors plan for it is approved.
- Copies run with the same reach as any job of yours: their code can read and change your whole home folder, other jobs' files and `~/.ssh` included. They are not yet confined to their own folder as jobs a coding agent made are.
- A workflow installs its packages without the package mirror's login, if your admin set one up.
- Imports read private repositories on github.com only, and registries anonymously. Files kept with Git LFS import as their pointer files.

## What you reviewed is what runs

Install and move take the `digest` of the version you read; another version's is refused. Publish takes the preview's `tag` (or its `plan`); a folder changed since is refused and nothing is sent. An input the workflow gives no default must be filled, on install and on a move to a version that adds it. The rules a workflow asks for are shown in Tapas's own words for each rule, with example calls, never in the publisher's.
