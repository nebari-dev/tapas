---
title: Connectors
description: Optional. Let people's agents use Slack, GitHub, Notion, HubSpot, Google, Greenhouse, Apollo.io and other MCP servers through Tapas, with their own accounts, without ever seeing a token.
sidebar:
  order: 10.6
---

A connector is an MCP server of another service, such as Slack or GitHub. Agents never call it themselves: they call Tapas's own MCP endpoint (`/mcp`), and Tapas checks the call, uses the person's connected account, and records it. Agents never see a password or a token.

## Turn connectors on

In the platform config (the chart's `config:` values):

```yaml
mcp:
  enabled: true
connectors:
  enabled: true
  policy:
    rulesDir: /etc/javo-policy
```

Every connector call is checked against your organisation's rules, the `.rego` files in `policy.rulesDir` (an absolute directory, required with connectors on; the Helm chart mounts the rules there and sets it for you). Without rules every call is denied. See [Connector policy](/admin/connector-policy/) for writing, testing and loading them.

Connectors need the gateway's sessions key to survive restarts (`--sessions-key-secret`, which the chart sets): the OAuth client secrets and people's tokens are encrypted with it. The gateway refuses to start with connectors on and a key made at start.

## Add a connector

**Admin, Connectors** lists the built-in catalogue (Slack, GitHub, Notion, HubSpot, Gmail, Google Calendar, Google Drive, Greenhouse, Apollo.io) and the connectors you added. For each:

1. Click **Set up**. The form is filled in from the catalogue; for an MCP server of your own, use **Add a custom MCP server**.
2. At the vendor, create an OAuth app and give it the **redirect address** the form shows. Each connector has its own address, `https://<tapas host>/settings/connections/callback/<short name>`; the vendor must have it exactly.
3. Paste the OAuth client id and secret. The secret is never shown again; leave the field empty to keep it, unless you change the client id, the address or the OAuth endpoints, or save it turned on after its sign-in server changed: then the form marks it required and you paste it again (a client Tapas registered itself is registered again instead). Emptying the client id removes the stored secret. When you save a client id and secret, Tapas first asks the vendor's token endpoint whether they belong together. If the vendor rejects them (`invalid_client`), the save is refused and nothing changes: copy both again from the same OAuth client at the vendor. If the vendor cannot be asked (a server whose sign-in endpoints are found at the first sign-in, no answer, or another answer), the connector is saved and the page says the check could not be done. Some servers (such as Notion's, Greenhouse's and Apollo.io's) register a client themselves: leave both empty. Such a client is registered once, at the first sign-in, under the short form of `branding.name` (the part before ` | `), which the vendor shows on its consent screen; changing `branding.name` later keeps the client and every connection made with it, and only a client registered after the change carries the new name. Greenhouse still needs a Greenhouse Site Admin to allow the redirect address first; the form says how.
4. Choose the **allowed groups**. `*` means every member; an empty list means nobody. Being a platform admin does not let you use a connector.
5. Mark each tool **read**, **write** or **off**. Reads run once the [connector policy](/admin/connector-policy/) allows them (its rules can also deny a read or hold it for approval); writes become a request the person approves in the browser, but for the few that reach nobody else and that [their own coding agent makes without asking](/using/chat/#what-pi-does-without-asking) (a [policy rule](/admin/connector-policy/) can have those approved too); off tools are not offered. A tool you have not marked, such as one the server added since you saved, is a read for an agent when the server says it only reads, and a write otherwise. A job only uses the modes you set. The approval card says "Can't be undone" only for a tool that does not say it only reads. **Refresh tools** reads the server's current list, signed in with your own account, or with the connector's [shared account](#a-shared-account) when you have none of your own.

Every person connects their own account in **Settings, Connected accounts**, and their agents act as them at the vendor. For a team that shares one account, or a service that only gives a key, you can also give the connector a [shared account](#a-shared-account).

If a person's sign-in is refused because the vendor rejects the client id and secret (`invalid_client`), or every connected account (two or more) has a token refresh refused for the client (`invalid_client` or `unauthorized_client`), the connector shows "OAuth client rejected by the vendor" in the list until you save another client id or secret (or a new address, which checks it again). Usually the client secret was rotated or deleted at the vendor, or the OAuth app was removed there. The mark is a warning for you only: sign-ins are not blocked, people still see **Connect**, and their rows are not changed by it. A client Tapas registered itself is never marked. The gateway logs each failed sign-in with the connector's id and the vendor's error code.

Changing a connector's address or OAuth client disconnects everyone (their tokens are revoked at the vendor), and a new address or client needs the secret again. If the server's sign-in service changes (its OAuth metadata names another authorization server, or another resource), Tapas stops new sign-ins until you save the connector again with it turned on, which disconnects everyone; turning it off leaves everyone connected.

When a token refresh is refused for the client, that person's row says **Needs reconnecting: the connector's settings changed since you connected**: they connected under settings the service no longer takes, and reconnecting fixes it once the client works at the vendor again.

## A shared account

A connector can have one shared account next to people's own: an account you connect once, or a key the service gave, that people in groups you choose use as themselves. Everyone in those groups sees what that account can see, so share it only with the groups that may.

In **Admin, Connectors**, click **Edit** on the connector. Under **Shared account**:

1. In **Groups that share it**, list the groups, separated by commas. Only members who may also use the connector (its allowed groups) can use it; `*` means everyone the connector is open to.
2. Either click **Connect shared account** and sign in at the service as the shared account, with the same sign-in people use, or paste a **Key** and click **Save shared account**. A key goes as a bearer token, or in the **Header** you name, such as `X-Api-Key`. Headers that carry sign-in, cookies, the host or the connection itself are refused. The key is stored encrypted and never shown again, and if the service repeats it anywhere in an answer, Tapas masks it before anyone sees the answer. A picture or file in an answer that holds the key is left out.

To replace the credential, connect again or paste a new key: calls go on with the new one. Changing only the groups needs no key. **Remove shared account** revokes a signed-in account at the service and deletes the credential; calls through it stop at once.

Group membership is checked on every call, so someone who leaves the group loses the shared account at their next call. Everything else is as for a person's own account: your organisation's rules, the tools' modes and approvals apply (a write through it is always approved first, since it reaches everyone who shares it), the audit log names the person who called and says the shared account was used, and a job uses the shared account only if its owner still may when it runs. Pages that show a person their own data, such as the calendar on Home, use only their own account. Only a platform admin, signed in in the browser, connects, changes or removes it, never with an API token.

Not yet done: groups managing their own shared account without an admin, and a spending limit per group.

## MCP servers inside the cluster

Connector addresses must be `https` and public. To use an MCP server running in the cluster, list its host name, with no scheme or port:

```yaml
connectors:
  enabled: true
  internalHosts: [mcp-greenhouse.tapas.svc]
```

A listed host may use plain `http`, and Tapas finds its sign-in service the same way as for a public one: from the server's OAuth metadata, which may name an authorization server on another listed host. Tapas sends such a server the person's token with each call; the server keeps nothing.

Not yet done: a NetworkPolicy so that in-cluster connectors accept traffic only from the gateway (it needs NetworkPolicy enforced on the cluster).

## Apps' own tools

An app can offer tools of its own, served over MCP at a path of the app. Turn it on with connectors:

```yaml
connectors:
  enabled: true
  apps:
    enabled: true
```

The app's owner then sets the path on the app page (an agent can propose it; the owner approves). The tools reach only people who may open the app by its sharing, checked on every call: its owner, the people it is shared with, everyone signed in for a public app. An admin's right to open any app gives no tools, and nobody signed out gets any. They are listed as `app-<10 letters and digits>__<tool>`, a name no connector can have.

A tool the app does not mark read only asks for approval, as a connector's write does. Your rules see each call and the audit log records it as a connector call; see [Connector policy](/admin/connector-policy/#what-the-rules-see). Jobs cannot use app tools yet.

Each call goes only to that app's own server, follows no redirect, and waits at most 30 seconds. A stopped app is answered at once. Calls are limited per person and per app. Tool lists are cut to 50 tools, with short names and descriptions and no titles, and answers to 256 KB of text.

Listing an app's tools tells the app nobody's name. On a call, the app learns who calls from the same `X-Tapas-` headers its pages get, and from a token in `Authorization: Bearer` that lasts 60 seconds, made for that app only and useless for the platform's API. Apps check it against the public key at `/api/app-identity/keys`; see [Apps](/using/apps/#tools-in-chat).

## Ask from Slack

Optional, off by default. A person sends a direct message to your Slack app and their agent answers in the message's thread. It runs as them, in their own chat: their groups from their last sign-in (never an admin's roles), their connectors, the connector policy and the approval queue, exactly as in the browser. A change the agent proposes shows as a card with **Approve** and **Deny**, which decide it as the person who presses them, by the browser's own checks. A change the card cannot show whole, such as a new app's files or a job's rules, can be denied there and is approved in the browser. The audit log records `decided_in: slack`. A question a workflow asks a person who connected Slack is sent to them the same way, its text, context and choices included, with the choices as buttons; only they can answer it, and the audit log records `answered_in: slack`.

A person can also mention the app in a channel it was invited to. An agent that has nothing of theirs answers first, in the thread: it has no files, connectors, apps, memory or earlier chats of theirs, only the thread and public GitHub repositories, so it has nothing private to give away. When the question takes their access, or that agent cannot answer, their own agent reads the thread and answers in their direct messages: that answer is made with their access, so it reaches the channel only when they press **Share in channel** under it and confirm. A chat app started before this version has no such agent until it is restarted; until then every mention is answered in private.

A message may carry files of any kind: a PDF, a document, a spreadsheet, a picture, a voice clip. Each is saved in the sender's home, in the conversation's uploads, exactly as a file attached in the browser's chat (the same size limit, `chat.uploadBytes`, and the home's quota), and their agent gets it by its path, with the text of a PDF, DOCX or XLSX beside it, and a picture shown to a model that takes images. For a voice or video clip, Slack's own transcript, when Slack made one, goes with it as text, marked as transcribed; the sender is shown what Slack heard. A mention in a thread also brings the files shared earlier in that thread, marked as others' context. Only files Slack says are shared in the direct message or channel the app was called in are fetched, and only from Slack's own file host (`https://files.slack.com`) with the bot token; a file that cannot be used (too large, not shared there, Slack refusing it) is named in one reply with why, and the rest of the message still goes. Files are fetched with the app's bot token, so Slack's own per-person file rules (download restrictions, data loss prevention) do not apply to them: a person's agent gets every file of a conversation they and the app are both in.

No message is lost: Slack is answered at once and the message is kept in the database until its answer is posted, so a message a gateway was working on when it stopped is taken up by a gateway within about three minutes. Its question goes to the agent at most once: one that reached the agent before the stop is answered with a note that it may be answered only in part, and one that fails three times with a request to send it again.

Who sent a message is only ever the person whose Slack connection was made with that Slack account: the workspace and user ids Slack's token endpoint gave Tapas when they connected, never an email, a name or the message itself. Anyone else gets a link to **Connected accounts** and nothing more. Only a Slack connector whose people sign in at Slack's own token endpoint (`https://slack.com/...`, as the catalogue's does) counts. Disconnecting ends it. Up to three threads of one person are answered at the same time; more, and later messages of one thread, wait their turn. A person who connected Slack before this was turned on connects again once.

1. Add the Slack connector (above) and have people connect.
2. In the same Slack app (api.slack.com, your app), open **App Manifest**, paste the manifest below with your host in place of `tapas.example.org`, save, and **Install to Workspace** again. It holds every scope the app uses, so a later Tapas release does not need another install:
   - `app_mentions:read`: a mention in a channel; `im:history`: a direct message, and its thread.
   - `channels:history`, `groups:history`, `mpim:history`: the thread a mention is in (public channel, private channel, group direct message).
   - `chat:write`: the replies, notes and cards; `im:write`: opening a direct message to answer a mention.
   - `files:read`: a file sent or shared (what it is, where it is shared, Slack's transcript, its bytes).
   - `files:write`: posting a file the agent made in the thread. Without it, the answer only links to the file.
   - `users:read`: the names of the people in a thread.

   The user scopes are the Slack connector's, for its tools.

   ```yaml
   display_information:
     name: Tapas
   features:
     app_home:
       messages_tab_enabled: true
       messages_tab_read_only_enabled: false
     bot_user:
       display_name: Tapas
       always_online: true
   oauth_config:
     redirect_urls:
       - https://tapas.example.org/settings/connections/callback/slack
     scopes:
       user:
         - search:read.public
         - channels:read
         - channels:history
         - users:read
         - chat:write
       bot:
         - app_mentions:read
         - channels:history
         - chat:write
         - files:read
         - files:write
         - groups:history
         - im:history
         - im:write
         - mpim:history
         - users:read
   settings:
     event_subscriptions:
       request_url: https://tapas.example.org/slack/events
       bot_events:
         - app_mention
         - message.im
     interactivity:
       is_enabled: true
       request_url: https://tapas.example.org/slack/interactions
     org_deploy_enabled: false
     socket_mode_enabled: false
     token_rotation_enabled: false
   ```

   Slack checks the events address when you save; the check passes once Slack is on and the Secret below exists, so you may save again then. Then copy the **Bot User OAuth Token** (`xoxb-`, **OAuth & Permissions**) and the **Signing Secret** (**Basic Information**).
3. Turn it on, naming the Secret that will hold both secrets. The Secret need not exist yet, so this can go in your GitOps repository first:

```yaml
gateway:
  slackSecret: tapas-slack
config:
  slack:
    enabled: true
    teamID: T0123ABCD # your workspace's id
    connector: slack  # the Slack connector's short name
```

4. Create the Secret in the release namespace, now or later:

```sh
kubectl -n <namespace> create secret generic tapas-slack \
  --from-file=signing-secret=./signing-secret --from-file=bot-token=./bot-token
```

No restart is needed: Kubernetes adds the files to the running gateway within a minute or two, and Tapas reads them within 10 seconds after that. Until then the gateway runs as usual and `/slack/events` answers Slack with 503, which Slack retries. Each attempt (at most one every 10 seconds) logs a warning `slack.secrets_missing` naming the file it waits for, for example `waiting for the Slack app's Secret: slack.signingSecretFile /etc/javo-slack/signing-secret cannot be read`, never what a file holds. To see whether it still waits:

```sh
kubectl -n <namespace> logs deploy/javo-gateway | grep slack.secrets_missing   # deploy/javo with SQLite
```

Every request to `/slack/events` and `/slack/interactions` must carry Slack's signature made with the signing secret within the last five minutes, or it is refused before it is read. Each event is taken once, also when Slack retries it. Off, both addresses answer 404.

## What is recorded

Every call through a connector, every proposed write, every approved one and every one made without asking (`at_once` in its detail) adds a row to the audit log with the person, the agent, the connector, the tool and the outcome, and whether it went through the shared account. Connecting, changing and removing a shared account, and each person's choice of account, are recorded too. Never the values sent, the answer, a key or a token.
