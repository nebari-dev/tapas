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
