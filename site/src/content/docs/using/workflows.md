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

## Publish

Publish from a job (its **Publish** action, or `POST /api/jobs/{name}/publish`): Tapas publishes the folder that holds the job's file. Or name a folder of your home with `POST /api/workflows/publish` and `{"folder": "flows/sales"}`. Only you, signed in in the browser, can publish; no API token can, not even your own.

Every file of the folder goes to the workflows registry as a [Nebi](https://github.com/nebari-dev/nebi) bundle, except `.git` and what the folder's `.gitignore` leaves out. Notebooks go without their outputs. Symbolic links are left out, never followed. Your job's variables, secrets and connector approvals are never part of it.

Tapas refuses to publish a folder that holds a file which usually holds credentials, such as `.env`, a private key (`id_rsa`, `*.pem`, `*.key`) or `.netrc`, and says which one. Move it out of the folder, or list it in `.gitignore`, then publish again.

Each publish is a new version that never changes. Publishing the same files again is refused. Say what changed with `{"changes": "..."}`; colleagues see it before they move to the new version.

To see first what would go out, ask for a preview (`GET /api/jobs/{name}/publish-preview`, or `POST /api/workflows/publish-preview` with `{"folder": ...}`): every file with its digest, the tag the version would get, and the paths left out. Publish with the preview's `plan` (`{"plan": "..."}`) to send exactly those files; if the folder changed since, nothing is sent and you review it again.

## Read a workflow before you install it

`GET /api/workflows` lists the published workflows; `GET /api/workflows/{id}` adds their versions. `GET /api/workflows/{id}/versions/{version}` shows one version as the registry holds it, pinned by its digest: `SKILL.md`, what `workflow.yaml` runs (its task, triggers, inputs and the connector calls it needs) and every file, small text files with their text. Read them: the copy you install is code that runs as you.

## Install your own copy

`POST /api/workflows/{id}/install`, in the browser (no API token can). Optional: `version` (the newest by default), `displayName`, `template`, `schedule` (`{"cron": "0 7 * * 1-5", "timeZone": "Europe/London"}`; the publisher's schedule is only a suggestion, and without one the copy runs when you ask) and `inputs` (`{"region": "eu"}`).

Tapas pulls the version by its digest, checks every file against it, and writes the files to your home under `Workflows/<name>/v<version>/` (or `v<version>-<digits>` when that folder is taken), never into a folder already there. Your copy is a job of yours that runs the workflow's pixi task in that folder: your account, your secrets, your connected accounts and your model allowance, never the publisher's. It starts with no variables, no secrets and no connector calls, and its schedule starts paused: resume it when you are ready. Its code can read and change your home folder as any job of yours can. What it runs, and its variables and secrets, change only in the browser: no API token can change them, and a copy never gets an API token.

A template whose runs get an API token is refused for a copy: someone else's code would act as you through all of Tapas.

## Move to another version

A new version never reaches your copy by itself. Read what changed first (`GET /api/workflows/{id}/versions/{new}/changes?from={yours}`: files added, removed and changed, access added or dropped, new inputs), then move: `PUT /api/jobs/{name}/workflow-version` with `{"version": N}`, newer or older. The version's files go to their own folder; your copy keeps its name, schedule, size, plain variables and input values, and a new input gets its default. Its secrets and approved connector calls are removed, so you give the new code its credentials again.

## Withdraw

The publisher (or a platform admin) withdraws a workflow with `DELETE /api/workflows/{id}`. Nobody can read or install it afterwards; copies already installed stay their owners' jobs, with their files. The versions stay in the registry: anyone who can read the registry can still pull them, so a version that held something it should not have needs the registry admin to delete it.

## Not yet

- Installing does not yet ask you to approve the connector calls the workflow needs: a copy makes none until a job-connectors plan for it is approved.
- Copies run with the same reach as any job of yours: their code can read and change your whole home folder, other jobs' files and `~/.ssh` included. They are not yet confined to their own folder as jobs a coding agent made are.
- A workflow installs its packages without the package mirror's login, if your admin set one up.
