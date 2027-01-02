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
5. Mark each tool **read**, **write** or **off**. Reads run once the [connector policy](/admin/connector-policy/) allows them (its rules can also deny a read or hold it for approval); writes become a request the person approves in the browser, but for the few that reach nobody else and that [their own coding agent makes without asking](/using/chat/#what-pi-does-without-asking) (a [policy rule](/admin/connector-policy/) can have those approved too); off tools are not offered. A tool you have not marked, such as one the server added since you saved, is a read for an agent when the server says it only reads, and a write otherwise. A job only uses the modes you set. The approval card says "Can't be undone" only for a tool that does not say it only reads. **Refresh tools** reads the server's current list, signed in with your own account, or with a confirmed [shared account](#shared-accounts) when you have none of your own.

Every person connects their own account in **Settings, Connected accounts**, and their agents act as them at the vendor. For a team that shares one account, or a service that only gives a key, you can also give the connector [shared accounts](#shared-accounts).

If a person's sign-in is refused because the vendor rejects the client id and secret (`invalid_client`), or every connected account (two or more) has a token refresh refused for the client (`invalid_client` or `unauthorized_client`), the connector shows "OAuth client rejected by the vendor" in the list until you save another client id or secret (or a new address, which checks it again). Usually the client secret was rotated or deleted at the vendor, or the OAuth app was removed there. The mark is a warning for you only: sign-ins are not blocked, people still see **Connect**, and their rows are not changed by it. A client Tapas registered itself is never marked. The gateway logs each failed sign-in with the connector's id and the vendor's error code.

Changing a connector's address or OAuth client disconnects everyone (their tokens are revoked at the vendor, except where [that would end other connections](#ending-the-access-at-the-service)), and a new address or client needs the secret again. If the server's sign-in service changes (its OAuth metadata names another authorization server, or another resource), Tapas stops new sign-ins until you save the connector again with it turned on, which disconnects everyone; turning it off leaves everyone connected.

When a token refresh is refused for the client, that person's row says **Needs reconnecting: the connector's settings changed since you connected**: they connected under settings the service no longer takes, and reconnecting fixes it once the client works at the vendor again.

## Shared accounts

A connector can have shared accounts next to people's own: accounts you connect once, such as a team mailbox, that people in groups you choose may use. Everyone in those groups sees what the account can see, so share it only with the groups that may.

When you update to the first version with shared accounts, add shared Google accounts only once the update is through and no gateway of the earlier version runs any more. That version ends everything Google gave for an account when someone disconnects, so it could stop a shared one too.

In **Admin, Connectors**, click **Edit** on the connector, then **Add shared account**:

1. In **What people see it as**, give it a name, such as `Sales mailbox`.
2. In **Groups that may use it**, list the groups, separated by commas. Only members who may also use the connector (its allowed groups) can use it; `*` means everyone the connector is open to.
3. Click **Sign in to the account** and sign in at the service as the shared account, or paste a **Key** the service gave and click **Add key**. A key goes as a bearer token, or in the **Header** you name, such as `X-Api-Key`. Headers that carry sign-in, cookies, the host or the connection itself are refused. The key is stored encrypted and never shown again, and if the service repeats it anywhere in an answer, Tapas masks it before anyone sees the answer. A picture or file in an answer that holds the key is left out.
4. Look at which account it is, and click **Confirm**. Nobody can use it before that. Your browser may be signed in to another account at the service than you think, so read it. Google and Slack say which account signed in, and so does any service that answers with an ID token. For the others, and for every key, the page says **The service did not say which account this is**: check at the service before you confirm.

People then choose it in **Settings, Connected accounts**. Until they do, their agents use their own account or none.

To replace the credential, click **Connect again** and sign in to the same account, or click **New key** and paste a new key of the same account. What people chose and approved stays on it. A key does not say whose it is, so after a new key nobody can use the account until you look at it and click **Confirm** again. A sign-in to another account is refused, and so is one where the service does not say which account it is: add that as a new shared account, which people choose, and approve calls for, anew. Changing the groups needs no credential. **Remove** deletes the credential and [ends the access at the service](#ending-the-access-at-the-service); calls through it stop at once.

Tapas checks the groups on every call, but it knows them as of when it last read them from your identity provider, which can be up to `api.tokens.groupsMaxAge` ago. Someone you take out of a group there can use the account until then. To stop it at once, take the group off the shared account.

Everything else is as for a person's own account: your organisation's rules ([which can tell the accounts apart](/admin/connector-policy/#what-the-rules-see)), the tools' modes and approvals apply. A write through a shared account is always approved first, since it reaches everyone who shares it, and the approval names the account and holds for that account alone. The audit log names the person who called and the shared account's id. A job uses a shared account only if its owner still may when it runs. Pages that show a person their own data, such as the calendar on Home, use only their own account. Only a platform admin, signed in in the browser, adds, confirms, changes or removes one, never with an API token.

Not yet done: groups managing their own shared accounts without an admin, and a spending limit per group.

## Ending the access at the service

When a connection is removed, Tapas deletes its tokens and asks the service to revoke them. Most services end that one sign-in. Google ends [everything the project got for that account](https://developers.google.com/identity/protocols/oauth2/web-server#tokenrevoke): the person's Gmail, Calendar and Drive connections and a shared account they signed in to, all at once. So where a service works like that, Tapas asks it only when no other connection can be of the same account. Otherwise it deletes its own tokens alone and says so, with a link to the page where the account's owner can end the access for all of them.

Google says which account signed in only since Tapas asks for it. A connection made before counts as possibly the same account until it is connected again. A sign-in that Tapas refuses to keep is never revoked, since that could end a connection that works. The audit log has how it went for each connection: `revoked`, `revoke_kept` (left, for another connection), `revoke_failed`, `revoke_unsupported` or `revoke_skipped`.

## MCP servers inside the cluster

Connector addresses must be `https` and public. To use an MCP server running in the cluster, list its host name, with no scheme or port:

```yaml
connectors:
  enabled: true
  internalHosts: [mcp-greenhouse.tapas.svc]
```

A listed host may use plain `http`, and Tapas finds its sign-in service the same way as for a public one: from the server's OAuth metadata, which may name an authorization server on another listed host. Tapas sends such a server the person's token with each call; the server keeps nothing.

Not yet done: a NetworkPolicy so that in-cluster connectors accept traffic only from the gateway (it needs NetworkPolicy enforced on the cluster).

## Ask from Slack

Optional, off by default. A person sends a direct message to your Slack app and their agent answers in the message's thread. It runs as them, in their own chat: their groups from their last sign-in (never an admin's roles), their connectors, the connector policy and the approval queue, exactly as in the browser. A change the agent proposes shows as a card with **Approve** and **Deny**, which decide it as the person who presses them, by the browser's own checks. A [job that uses connectors](/using/jobs/#jobs-that-use-connectors) is approved there too: its card shows when it runs, what it runs, and the calls it will make without asking again. A change the card cannot show whole, such as a new app's files or a job with a very long script, can be denied there and is approved in the browser. The audit log records `decided_in: slack`. A question a workflow asks a person who connected Slack is sent to them the same way, its text, context and choices included, with the choices as buttons; only they can answer it, and the audit log records `answered_in: slack`.

A person can also mention the app in a channel it was invited to. An agent that has nothing of theirs answers first, in the thread: it has no files, connectors, apps, memory or earlier chats of theirs, only the thread and public GitHub repositories with their issues and pull requests, so it has nothing private to give away. GitHub allows 60 requests an hour from one address without a sign-in, and fewer searches: everyone whose chat app reaches the internet from the same address shares them, and the answer says so when they are used up. Its conversation, which holds the thread, is deleted from the person's home once the message is dealt with, at the latest 2 days later while their chat app runs; those of earlier versions stay among the person's conversations until they delete them. Restart the chat apps after the update for this to be complete. When the question needs work (code to run, an app to make or change), an agent in a pod of its own for that person and channel does it and answers in the thread: the pod has two empty volumes of its own (5 GiB each) instead of the person's home, no secrets, connectors or memory, a token that reaches only the apps made for that channel, and no way to other pods. It stops after 4 hours without use, and is removed with its volumes after 30 days without a question, once no app made there is left; the volumes are in no backup. It needs Kubernetes and a network plugin that enforces NetworkPolicy; without them, or where a person's only model is their own key, no computer is started and the thread says that it cannot answer. One volume holds what is private to that agent, the channel's conversations above all, and no app has it. The other holds the folders of the apps made there, and each app has its own folder of it. A link that the agent makes there can lead an app at worst to the rest of that volume: the other apps of the same person and channel, and the copies that shared ones start from. It can keep a shared app from starting, but not change what others see. To share such an app its owner first looks at a copy of its folder, of at most 512 MiB and 20,000 files; the environment of a `pixi.lock` is not in the copy, and pixi installs it on the node again at every start of a shared app, which needs the package channel or your mirror. Only the owner in the browser can share it, no agent or token can. Once the owner shares the app, it runs from the copy they looked at, the channel's agent cannot change it, and what it writes is gone when it restarts. What people type into an app made there can be shown in the channel later. If you go back to a version before this one, read [Upgrades](/admin/upgrades/) first and delete the pods with the label `javo.nebari.dev/channel`. When the question takes their access or a change with their account, or the message has files, their own agent reads the thread and answers in their direct messages. Nothing else leaves the thread: when something fails, the thread says so and what to do, and when the person is not connected, signed in or allowed, they alone are told. An answer there is made with their access, so it reaches the channel only when they press **Share in thread** or **Share in channel** under it: one press posts it, once, as they were shown it. A message they ask their agent to post in the channel is shown to them first, with **Post** and **Cancel**: whole, as it is written, so that no link's address is hidden. It is posted, with its files, only in the channel they mentioned the app in, and never notifies a group. The [audit log](/admin/audit/) records each press and cancel (`slack_post.post`, `slack_post.cancel`). A chat app started before this version has no such agent until it is restarted; until then the thread says that a mention could not be answered.

Once a person has mentioned the app in a channel's thread, their later replies in that thread need no mention, until 30 days after their last one there. This takes the events `message.channels` and `message.groups`; an app set up before this version works as before until you add them (below; no new scope). Slack then sends every message of the channels the app is in, and all but those replies are dropped at once: not stored, not logged, not shown to a model. The agent that answers in the open can also leave a reply that is not for the app, such as thanks: then nothing is posted. Where such a reply cannot be answered, nothing is said, as nobody asked the app. Who mentions the app is told why, and only they see it: for example that their chat app is from before the last update, or that their agent has only a model they signed in to themselves, which is never used in a channel. The thread says only that the app cannot answer them there. A reply that mentions someone else is for them and is dropped too, and other people in the thread mention the app themselves. A person who may no longer ask is told so in the same way, when they mention the app.

A message that an app posted with a person's token does not count as theirs: it starts nothing. One with a file that an app put into Slack, such as one from a drive, may be either: it starts nothing, and the sender is told to send the words again without that file (a reply without a mention is left alone). A message may carry files of any kind: a PDF, a document, a spreadsheet, a picture, a voice clip. Each is saved in the sender's home, in the conversation's uploads, exactly as a file attached in the browser's chat (the same size limit, `chat.uploadBytes`, and the home's quota), and their agent gets it by its path, with the text of a PDF, DOCX or XLSX beside it, and a picture shown to a model that takes images. For a voice or video clip, Slack's own transcript, when Slack made one, goes with it as text, marked as transcribed; the sender is shown what Slack heard. A mention in a thread also brings the files shared earlier in that thread, marked as others' context. The agent is told who wrote each message by their Slack user id, and which are the asker's own, since anyone can change their name. A person who asks gets only what was in the thread when they wrote their message, however late it is answered, as they may have been removed from the channel since: not what was written later, nor what Slack says was changed later. Slack does not say so of every change. A message that an app posted and changed later, such as a status it keeps up to date, carries no mark of it, so the agent reads what it says now, even if that was written after the person asked; and not every change to a file is marked. A mention in a thread that is reached over an hour after it was written is not answered, and the person is told there to mention the app again; a reply without a mention is then left alone. Only files Slack says are shared in the direct message or channel the app was called in are fetched, and only from Slack's own file host (`https://files.slack.com`) with the bot token; a file that cannot be used (too large, not shared there, Slack refusing it) is named in one reply with why, and the rest of the message still goes. A file that may work another time (too large until you raise `chat.uploadBytes`, no room in the home, Slack not answering, a missing scope) is tried again with each later message of that conversation, with the same checks: for 7 days. That holds for files sent in direct messages; one shared in a channel is not tried later, and a new mention in that thread gets it. One that takes too long is given up after 5 minutes and then left alone, for 10 minutes at first and longer each time, so that other messages are answered at once. Only its Slack id is kept, not its name. Files are fetched with the app's bot token, so Slack's own per-person file rules (download restrictions, data loss prevention) do not apply to them: a person's agent gets every file of a conversation they and the app are both in.

No message is lost: Slack is answered at once and the message is kept in the database until its answer is posted, so a message a gateway was working on when it stopped is taken up by a gateway within about three minutes. Its question goes to the agent at most once: one that reached the agent before the stop is answered with a note that it may be answered only in part, and one that fails three times with a request to send it again.

Who sent a message is only ever the person whose Slack connection was made with that Slack account: the workspace and user ids Slack's token endpoint gave Tapas when they connected, never an email, a name or the message itself. Anyone else gets a link to **Connected accounts** and nothing more. Only a Slack connector whose people sign in at Slack's own token endpoint (`https://slack.com/...`, as the catalogue's does) counts. Disconnecting ends it. Up to three threads of one person are answered at the same time; more, and later messages of one thread, wait their turn. A person who connected Slack before this was turned on connects again once.

1. Add the Slack connector (above) and have people connect.
2. In the same Slack app (api.slack.com, your app), open **App Manifest**, paste the manifest below with your host in place of `tapas.example.org`, save, and **Install to Workspace** again. It holds every scope the app uses, so a later Tapas release does not need another install:
   - `app_mentions:read`: a mention in a channel; `im:history`: a direct message, and its thread.
   - `channels:history`, `groups:history`, `mpim:history`: the thread a mention is in (public channel, private channel, group direct message), and, for the first two, replies in it that do not mention the app.
   - `chat:write`: the replies, notes and cards; `im:write`: opening a direct message to answer a mention.
   - `files:read`: a file sent or shared (what it is, where it is shared, Slack's transcript, its bytes).
   - `files:write`: posting a file the agent made in the thread, or in the channel once its person pressed Post or Share. Without it, the answer only links to the file.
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
         - message.channels
         - message.groups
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

After a long outage, Slack may have switched the app's events off, and then no message arrives though everything here runs: it does so when more than 95% of its deliveries fail within an hour, for apps that get 1,000 or more events an hour, and emails the app's creator and owner. To turn them on again, open [api.slack.com/apps](https://api.slack.com/apps), select the app, open **Event Subscriptions** and follow the prompts. When Slack holds events back because there are too many, the gateway logs `slack.rate_limited`, once a minute at most.

## Apps that call connectors as the person using them

Off by default. When on, a person's coding agent can propose the connector calls their app may make, the owner approves the list in the browser, and each signed-in person who opens the app agrees before its first call as them, with their own connection ([what they agree to](/using/connected-accounts/#apps-that-use-your-accounts)).

```yaml
connectors:
  appCalls:
    enabled: true
```

It needs a host for each app (`urls.mode: subdomain`): while apps share an address with the UI or with each other (one host, or paths on `urls.appsHost`), every call is refused, because another page on that address could agree for the person or call as them. Only an app whose code only its owner writes can have calls (no editors, kept code or previews). A change to what the app runs, a new copy of a Slack channel app's files, a new owner, or a change of a listed tool's mode or a connector's address ends the owner's approval until they approve again.

Your organisation's rules see each such call with `input.app` (`id`, `name`, `owner`, `plan`) and `input.who` the person using the app. A deny refuses it; `require_approval` makes the person approve it. Nobody signed in, a public visitor, or the app's own background work cannot call. Each call is recorded as `connector.call` with the person, the app (`app`, `appName`, `appOwner`, `appPlan`) and the tool; agreeing and taking back are recorded as `app.call_consent.agree` and `app.call_consent.withdraw`. Turning this off stops every call at once but keeps what people agreed to, so turning it on again lets those apps call again; each person can take theirs back in the meantime.

## What is recorded

Every call through a connector, every proposed write, every approved one and every one made without asking (`at_once` in its detail) adds a row to the audit log with the person, the agent, the connector, the tool and the outcome, and the id of the shared account it went through, if any. Adding, confirming, changing and removing a shared account, and each person's choice of account, are recorded too. Never the values sent, the answer, a key or a token.
