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
5. Mark each tool **read**, **write** or **off**. Reads run once the [connector policy](/admin/connector-policy/) allows them (its rules can also deny a read or hold it for approval); writes become a request the person approves in the browser; off tools are not offered. A tool you have not marked, such as one the server added since you saved, is a read for an agent when the server says it only reads, and a write otherwise. A job only uses the modes you set. The approval card says "Can't be undone" only for a tool that does not say it only reads. **Refresh tools** reads the server's current list, signed in with your own account, so connect yours first.

Every person connects their own account in **Settings, Connected accounts**, and their agents act as them at the vendor. There is no account an admin connects for everyone.

If a person's sign-in is refused because the vendor rejects the client id and secret (`invalid_client`), or every connected account (two or more) has a token refresh refused for the client (`invalid_client` or `unauthorized_client`), the connector shows "OAuth client rejected by the vendor" in the list until you save another client id or secret (or a new address, which checks it again). Usually the client secret was rotated or deleted at the vendor, or the OAuth app was removed there. The mark is a warning for you only: sign-ins are not blocked, people still see **Connect**, and their rows are not changed by it. A client Tapas registered itself is never marked. The gateway logs each failed sign-in with the connector's id and the vendor's error code.

Changing a connector's address or OAuth client disconnects everyone (their tokens are revoked at the vendor), and a new address or client needs the secret again. If the server's sign-in service changes (its OAuth metadata names another authorization server, or another resource), Tapas stops new sign-ins until you save the connector again with it turned on, which disconnects everyone; turning it off leaves everyone connected.

When a token refresh is refused for the client, that person's row says **Needs reconnecting: the connector's settings changed since you connected**: they connected under settings the service no longer takes, and reconnecting fixes it once the client works at the vendor again.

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

Optional, off by default. A person sends a direct message to your Slack app and their agent answers in the message's thread. It runs as them, in their own chat: their groups from their last sign-in (never an admin's roles), their connectors, the connector policy and the approval queue, exactly as in the browser. A change the agent proposes shows as a card with **Approve** and **Deny**, which decide it as the person who presses them, by the browser's own checks. A change the card cannot show whole, such as a new app's files or a job's rules, can be denied there and is approved in the browser. The audit log records `decided_in: slack`.

A person can also mention the app in a channel it was invited to. Their agent reads the thread they asked in, and answers in their direct messages: the answer is made with their access, so it is never posted in the channel, where only they see a note.

Who sent a message is only ever the person whose Slack connection was made with that Slack account: the workspace and user ids Slack's token endpoint gave Tapas when they connected, never an email, a name or the message itself. Anyone else gets a link to **Connected accounts** and nothing more. Only a Slack connector whose people sign in at Slack's own token endpoint (`https://slack.com/...`, as the catalogue's does) counts. Disconnecting ends it. Up to three threads of one person are answered at the same time; more, and later messages of one thread, wait their turn. A person who connected Slack before this was turned on connects again once.

1. Add the Slack connector (above) and have people connect.
2. In the same Slack app (api.slack.com, your app):
   - **OAuth & Permissions**: add the **bot token scopes** `chat:write`, `im:history` and `im:write`, and for mentions in channels `app_mentions:read`, `channels:history`, `groups:history` (private channels) and `users:read` (names in a thread), then **Install to Workspace** again. Copy the **Bot User OAuth Token** (`xoxb-`).
   - **Basic Information**: copy the **Signing Secret**.
   - **App Home**: turn on the **Messages tab** and tick **Allow users to send Slash commands and messages from the messages tab**.
   - **Event Subscriptions**: turn it on, set the **Request URL** to `https://<tapas host>/slack/events` (Slack checks it; the check passes once Slack is on and the Secret below exists), and under **Subscribe to bot events** add `message.im`, and `app_mention` for channels.
   - **Interactivity & Shortcuts**: turn it on and set the **Request URL** to `https://<tapas host>/slack/interactions`, for the buttons.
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

Every call through a connector, every proposed write and every approved one adds a row to the audit log with the person, the agent, the connector, the tool and the outcome. Never the values sent, the answer or a token.
