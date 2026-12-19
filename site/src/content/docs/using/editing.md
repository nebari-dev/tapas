---
title: Editing together
description: Let other people change an app with you, each in drafts of their own, without handing them your files, secrets or settings.
sidebar:
  order: 4
---

Share an app as **Can edit** to let someone change it with you. Someone who can edit is more than someone who can open the app, and less than its owner.

| | Opens the app | Changes it | Publishes a change | Changes sharing, secrets, settings, deletes it |
|---|---|---|---|---|
| Can open | Yes | No | No | No |
| Can edit | Yes | Yes, in drafts of their own | Only when you allow it | No |
| You (the owner) | Yes | Yes | Yes | Yes |
| A platform admin | As for any app | No | No | Takes editors away; the rest as for any app |

Your admin turns editing together on for the platform (`source.collaboration.enabled`, see [Helm values](/reference/helm-values/)).

## Let someone edit

Send the whole list of people who can edit to `PUT /api/workspaces/<app>/editors`, in the browser session or with a personal token:

```sh
curl -X PUT "$JAVO_URL/api/workspaces/report/editors" \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"users":["bob"],"editorsCanPublish":false}'
```

`users` are Tapas names, as the sharing picker finds them. Only you add people or let editors publish; a platform admin may take people away. No app's own token can change this list, not even a coding agent you trust. People who can edit see each other by name, not by email.

An app can be shared for editing when:

- Tapas keeps its files (so everyone's changes are kept as drafts and versions);
- its template may be shared with people you add, and is not a code editor, terminal or coding agent (whoever opens those runs anything as you);
- it does not use the [Tapas API](/using/api/) as you, AI models as you, or your Nebi sign-in: other people's changes would otherwise act or spend as you;
- every app is served at an address of its own (subdomains, see [App addresses](/admin/app-addresses/)). Where apps share an address, an app others can edit opens for nobody, you included: its page could act as whoever opens it.

## What editors never get

- **Your home folder and shared folders.** While others can edit an app, it runs without them: it gets an empty folder at the home path, so nothing an editor wrote ever sees your files. Letting the first person edit restarts the app.
- **Your secrets, connected accounts and settings.** The app keeps its own identity, settings and secrets; editors cannot see, change or add secrets, change sharing or settings, start, stop, restart or delete the app.
- **Acting as you.** An app others can edit never calls the Tapas API, AI models or Nebi as you.

A published change runs as the app, with its secrets. That is why publishing needs you by default: turning on **Editors can publish** lets their changes reach those secrets without you looking at them first.

## Apps you can edit

An app someone lets you edit shows on **Apps** among the apps shared with you (`via: editor` in `GET /api/shared`). You open it as people it is shared with do.
