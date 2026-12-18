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

Open the app's **Collaborators** tab (shown for apps that run from a repository) and pick people as on the Sharing tab. The tab says why when the app cannot have collaborators. **Collaborators may merge** asks before it turns on, and says what that hands them.

With the API, send the whole list to `PUT /api/workspaces/<app>/collaborators`, in the browser session or with a personal token:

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

## Change the app from your chat

A collaborator, or the owner, changes the app on a branch of its repository, never in place:

1. Ask your chat to change the app. Your coding agent clones the repository with **your own** Git access (your SSH key), works on a branch named after you, and pushes it. Your GitHub account needs write access to the repository; the owner gives it on GitHub.
2. The agent proposes the change (`POST /api/workspaces/<app>/changes?owner=<owner>` with the branch and a title). Tapas opens the pull request into the branch the app runs from, using the app's own repository token, which nobody else ever sees.
3. The pull request gets a [preview](/using/previews/) that runs **as you**: with your user, counted in your preview limit, with no secrets, no API access and none of the owner's files. It opens for you, the owner and the other collaborators, never for people the app is only shared with. More commits pushed to the branch update it.

`GET /api/workspaces/<app>/changes?owner=<owner>` lists every change with who proposed it, its state (Requested, Open, Failed, Merging, Merged, Conflict), its pull request and its preview. Two people work on two branches at once; their changes never overwrite each other.

The app's repository token needs to open pull requests (for a fine-grained GitHub token: **Pull requests: Read and write**, besides **Contents: Read**).

## Merge a change

Merging a change updates the live app: Tapas merges the pull request into the branch the app runs from (a merge commit, so each commit keeps its author) and restarts the app, which clones the merged code.

- **You (the owner)**, or a platform admin, merge any change. Turn on **Collaborators may merge** to let every collaborator merge too.
- Press **Merge** on the change in the Collaborators tab, or call `POST /api/workspaces/<app>/changes/<id>/merge` with `{"head":"<headSha>"}`: the commit you looked at. Tapas merges at that commit only. If someone pushed since, the merge is refused with "The change has new commits since you looked at it", so nobody merges code they have not seen.
- If the branches conflict, GitHub refuses the merge and the change shows **Conflict** with GitHub's words. Nothing is forced or overwritten: update the branch (merge or rebase it on the app's branch, then push) and merge again.
- Only a person merges, in the browser or with a personal token; no app's own token can, not even a coding agent you trust.
- A collaborator's right to merge is checked again when the merge is made: taking them away, or turning **Collaborators may merge** off, stops a merge they asked for.

A pull request closed or merged on GitHub itself shows as **Closed**. Merging there does not restart the live app; use **Redeploy** on the app page.

## Who changed what

Every change records who proposed it, who asked to merge it and who merged it, with its pull request and merge commit (`GET /api/workspaces/<app>/changes`). The audit log has the same: `app.change.request` (by the author), `app.change.merge_request` (by whoever asked) and `app.change.merged` (by Tapas, naming the author and the merger).

## What collaborators never get

- **Your home folder and shared folders.** While an app has collaborators it runs without them, as a preview does: it gets an empty folder at the home path, so code a collaborator wrote never sees your files. Adding the first collaborator restarts the app.
- **Your secrets, connected accounts and settings.** The app keeps its own identity and its own secrets; collaborators cannot see, change or bind secrets, change sharing, change settings, start, stop, restart or delete the app.
- **API access.** An app with collaborators cannot call the Tapas API as you.

Merged code runs as the app, with its secrets. That is why merging needs you by default: turning on **Collaborators may merge** lets them deploy code that can reach the app's secrets without your review.

## Apps you collaborate on

An app someone added you to shows on **Apps** among the apps shared with you, saying "You collaborate on it" (`via: collaborator` in `GET /api/shared`). You open it as people it is shared with do, and its **Changes** button lists every change with its pull request, its preview and, when you may merge, a **Merge** button.
