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
  - kind: schedule            # the only kind so far: each person picks their own schedule, or none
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
| `triggers[].kind` | `schedule`: the copy runs on a schedule its owner picks, or only when they ask. |
| `triggers[].cron`, `triggers[].timeZone` | A suggested schedule, shown on install; never imposed. |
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

In the browser, the review page takes the inputs (each with the publisher's default; one with no default must be filled in) and your schedule: the publisher's is shown as a suggestion, and turning **On a schedule** off runs the copy only when you ask. **Install version N** installs the version you read and opens your copy's page.

Tapas pulls the version by its digest, checks every file against it, and writes the files to your home under `Workflows/<name>/v<version>/` (or `v<version>-<digits>` when that folder is taken), never into a folder already there. Your copy is a job of yours that runs the workflow's pixi task in that folder: your account, your secrets, your connected accounts and your model allowance, never the publisher's. It starts with no variables, no secrets and no connector calls, and its schedule starts paused: resume it when you are ready. Its code can read and change your home folder as any job of yours can. What it runs, and its variables and secrets, change only in the browser: no API token can change them, and a copy never gets an API token.

A template whose runs get an API token is refused for a copy: someone else's code would act as you through all of Tapas.

Each run of your copy has its own page, as any job's run does ([Runs, logs and outputs](/using/jobs/#runs-logs-and-outputs)): **Run now** opens it, and it shows the pixi task it ran (`pixi run --frozen <task>`), how long installing the workflow's packages and each other step took, every connector call it made and why it was let through or refused, and its output. Only you see your copy's runs, and a platform admin as for any job; the publisher never does.

## Move to another version

A new version never reaches your copy by itself. Read what changed first (`GET /api/workflows/{id}/versions/{new}/changes?from={yours}`: files added, removed and changed, access added or dropped, new inputs), then move: `PUT /api/jobs/{name}/workflow-version` with `{"version": N}`, newer or older. The version's files go to their own folder; your copy keeps its name, schedule, size, plain variables and input values, and a new input gets its default. Its secrets and approved connector calls are removed, so you give the new code its credentials again.

In the browser, your copy's page has an **Installed workflow** card: the version it runs, and whether a newer one is out. Pick any version, newer or older, and the card shows what changes first: each file added, removed or changed (the new and changed ones readable as they are in that version), the connector calls it adds, and the value each new input starts with. **Move to version N** appears once all of that has loaded.

## Withdraw

The publisher (or a platform admin) withdraws a workflow with `DELETE /api/workflows/{id}`. Nobody can read or install it afterwards; copies already installed stay their owners' jobs, with their files. The versions stay in the registry: anyone who can read the registry can still pull them, so a version that held something it should not have needs the registry admin to delete it.

In the browser, it is **Withdraw** on **Shared workflows**. A copy's **Installed workflow** card then says its publisher withdrew it, and the copy keeps running its version.

## Not yet

- Installing does not yet ask you to approve the connector calls the workflow needs: a copy makes none until a job-connectors plan for it is approved.
- Copies run with the same reach as any job of yours: their code can read and change your whole home folder, other jobs' files and `~/.ssh` included. They are not yet confined to their own folder as jobs a coding agent made are.
- A workflow installs its packages without the package mirror's login, if your admin set one up.
- Imports read private repositories on github.com only, and registries anonymously. Files kept with Git LFS import as their pointer files.

## What you reviewed is what runs

Install and move take the `digest` of the version you read; another version's is refused. Publish takes the preview's `tag` (or its `plan`); a folder changed since is refused and nothing is sent. An input the workflow gives no default must be filled, on install and on a move to a version that adds it. The rules a workflow asks for are shown in Tapas's own words for each rule, with example calls, never in the publisher's.
