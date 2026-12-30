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

## Keep the app's files in Tapas

Before anyone can edit an app, Tapas must keep its files. On the app's **Sharing** tab, under **Who can edit**, press **Keep the files in Tapas** (or call `POST /api/workspaces/<app>/editing`; you only):

- The folder that holds the app's file is copied from your home folder into a place Tapas keeps for the app, as its **first version**. Keep the app's files in a folder of their own first; an app whose file sits at the top of your home folder cannot move.
- Hidden files and folders (names starting with `.`, such as `.env` or `.streamlit/secrets.toml`) are left behind: they often hold keys, and editors would see them. Give the app its keys as [secrets](/using/secrets/) instead.
- From then on the app runs without your home folder and shared folders, and never uses the Tapas API, AI models or Nebi as you, even when nobody else edits it: what Tapas keeps may hold changes other people made. An app that uses those cannot move until you turn them off.
- From then on the app runs from what Tapas keeps, and restarts once. Its folder in your home stays where it was, but the app no longer reads it.
- A folder of at most 5000 files, 100 MB in all and 10 MB a file can move. Keep data elsewhere.
- What Tapas keeps is backed up with the rest of Tapas, to the same backup bucket.
- An app that runs from a Git repository outside Tapas cannot move: its code is changed where it lives.

## Let someone edit

On the app's **Sharing** tab, under **Who can edit**, pick people as you pick who can open it; each shows **Can edit**. **Editors can publish** asks before it turns on, and says what that hands them.

With the API, send the whole list of people who can edit to `PUT /api/workspaces/<app>/editors`, in the browser session or with a personal token:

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

## Change the app from your chat

Everyone who can edit, you included, changes the app in **drafts**, never the live app itself:

1. Ask your chat for a change, for example "add a priority column to the report". Your agent copies the app's code, makes the change in a draft of your own and saves it to Tapas as you.
2. The draft gets its own **preview link**, for example "Report draft 3". The preview runs your draft as you, with none of the owner's secrets or files. It opens for you, the owner and the app's other editors only, never for people the app is just shared with.
3. Ask for more changes and the same draft and its preview follow them. The live app does not change until the draft is published.

Two people can work on two drafts at the same time; neither draft changes the other.

Coding agents in Tapas (the chat, pi, Claude Code) do this with `javo-draft`, which runs Git through the agent's own credential helper as you: `javo-draft list` finds the apps you can change, `open` starts or brings back a draft, `save "what it does"` saves it and prints its preview link, `update` brings it up to date with the live app, `keep draft|live FILE` settles a file both changed, as you chose, and `publish` puts a draft of your own app live (see below). A draft's title is its latest change of its own: bringing it up to date does not rename it.

People with their own Git tools can do the same with Git: the address is `/api/code/<owner>/<app>.git` on Tapas, signing in with a personal API token as the password. Drafts are branches named `drafts/<your name>/<draft>`. Nobody can push to the live version or to someone else's drafts; you, the owner, may remove anyone's draft. A push refuses a file over 10 MB, links and submodules. Platform admins do not read the code of an app they do not edit.

## Publish a draft

**Publish** puts a draft live: the live app becomes the draft's version and restarts on it. Drafts are on the app's **Drafts** tab, each with its preview link and **Publish**.

- **You (the owner)** publish any draft. Turn on **Editors can publish** to let every editor publish theirs and each other's.
- Without that, an editor's **Publish** goes to your **Activity** page as one request, for example "Publish Bob's draft: Add a priority column", listing the files it changes. Approving it publishes the draft as you. Asking twice adds no second line.
- A draft by someone who no longer edits the app cannot be published.
- What is published is what the publisher saw: if the draft changed since, the publish is refused and they look again.
- If the draft and the live app both changed the same file since the draft began, the publish is refused and nothing is overwritten. The draft shows which files. Its author sees **Bring it up to date**, which opens their chat with the request filled in; the chat asks them, in plain words, which version to keep. Anyone else asks the author.
- A person publishes, in the browser or with a personal token. Your own coding agent in Tapas can put your own draft of your own app live when you ask it to change the app: at once, or, when the app holds a secret or has access to Tapas as you, once you approve it. No other app's token can, and an agent never publishes to someone else's app.

## History and Restore

The app's history reads like a document's: each version, who made it live, whose draft it was, and when (the app's **History** tab, or `GET /api/workspaces/<app>/versions`). **Restore this version** brings an earlier version's files back as a new version on top, and restarts the app; nothing of the history goes. You restore, or an editor you let publish.

The app's **Overview** shows the live version on its Source card: its title, who made it live and when, with a link to the history. There is nothing to redeploy: publishing and restoring restart the app.

## What editors never get

- **Your home folder and shared folders.** While others can edit an app, it runs without them: it gets an empty folder at the home path, so nothing an editor wrote ever sees your files. Letting the first person edit restarts the app.
- **Your secrets, connected accounts and settings.** The app keeps its own identity, settings and secrets; editors cannot see, change or add secrets, change sharing or settings, start, stop, restart or delete the app.
- **Acting as you.** An app others can edit never calls the Tapas API, AI models or Nebi as you.

A published change runs as the app, with its secrets. That is why publishing needs you by default: turning on **Editors can publish** lets their changes reach those secrets without you looking at them first.

## Apps you can edit

An app someone lets you edit shows on **Apps** among the apps shared with you, saying **You can edit it** (`via: editor` in `GET /api/shared`). You open it as people it is shared with do, and its **Drafts** button shows its drafts and its history.
