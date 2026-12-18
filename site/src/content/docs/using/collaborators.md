---
title: Collaborators
description: Let other people change an app's code on branches of its repository, without handing them your files, secrets or settings.
sidebar:
  order: 4
---

An app that runs from a **GitHub** repository can have **collaborators**: people besides you who change its code. A collaborator is more than someone you [share](/using/sharing/) the app with and less than its owner.

| | Opens the app | Changes its code | Merges a change | Changes sharing, secrets, settings, deletes it |
|---|---|---|---|---|
| Someone it is shared with | Yes | No | No | No |
| Collaborator | Yes | Yes, on a branch | Only when you allow it | No |
| You (the owner), or a platform admin | Yes | Yes | Yes | Yes |

Your admin turns collaborators on for the platform (`source.collaboration.enabled`, see [Helm values](/reference/helm-values/)).

## Add collaborators

Add or remove collaborators with `PUT /api/workspaces/<app>/collaborators` and the whole list, in the browser session or with a personal token:

```sh
curl -X PUT "$JAVO_URL/api/workspaces/site/collaborators" \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"users":["bob"],"collaboratorsMayMerge":false}'
```

`users` are Tapas names, as the sharing picker finds them. Only you add people or let them merge; a platform admin may take people away. No app's own token can change this list, not even a coding agent you trust to act without asking.

An app can have collaborators when:

- it runs from a repository on github.com;
- its template may be shared with people you add, and is not a code editor, terminal or coding agent (whoever opens those runs code as you);
- its [API access](/using/api/) is **None** and model access is off: collaborators' code would otherwise act or spend as you;
- apps are served on a host of their own (see [App addresses](/admin/app-addresses/)).

## What collaborators never get

- **Your home folder and shared folders.** While an app has collaborators it runs without them, as a preview does: it gets an empty folder at the home path, so code a collaborator wrote never sees your files. Adding the first collaborator restarts the app.
- **Your secrets, connected accounts and settings.** The app keeps its own identity and its own secrets; collaborators cannot see, change or bind secrets, change sharing, change settings, start, stop, restart or delete the app.
- **API access.** An app with collaborators cannot call the Tapas API as you.

Merged code runs as the app, with its secrets. That is why merging needs you by default: turning on **Collaborators may merge** lets them deploy code that can reach the app's secrets without your review.

## Apps you collaborate on

An app someone added you to shows on **Apps** among the apps shared with you (`via: collaborator` in `GET /api/shared`). You open it as people it is shared with do.
