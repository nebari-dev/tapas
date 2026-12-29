---
title: Agent tokens
description: Let coding agents act for a person in other services, such as Frames, and set up Keycloak for it.
sidebar:
  order: 8.5
---

A coding agent that runs in a person's app can ask Tapas for a short-lived token for another service, such as Frames, that acts as that person. Tapas gets the token from Keycloak, so the other service sees the person, with their groups, and never sees Tapas's own token. This is off until you turn it on.

:::note
Nothing uses the switch until Frames is in a Tapas release. Turn it on before then and Tapas collects tokens that no service can ask for.
:::

## How it works

1. With the switch on, each sign-in through Keycloak is followed, without a screen, by a second request to Keycloak for an **offline token** for that person. Tapas seals it with the [sessions key](/admin/secrets-and-keys/#sessions) and stores it. The person is signed in either way: if the second request fails, they have a session and no agent access.
2. When an agent asks for a service, the gateway refreshes the stored offline token and asks Keycloak to **exchange** the result for a token whose audience is that service. The service token lives as long as the realm's access token lifespan (5 minutes by default) and the offline token never leaves the gateway.
3. The gateway only does this for an agent that is allowed to act for its owner, in a private app: a browser session, a personal API token and a job's token are refused.

The service token carries the person's groups, admin groups included, exactly as Keycloak gives them. Tapas's own rule is that an app's token acts as a member; a service that grants by group gives an agent its owner's powers there. Review each service you list against that. Agents read Frames directly, and a change to a Frame is sent only after the person approves it (see [Changing Frames](/admin/frames/#changing-frames)).

## Turn it on

Set up Keycloak first (next section), then add the section to the Helm values:

```yaml
config:
  agentTokens:
    enabled: true
    services:
      - name: frames
        audience: frames                      # a Keycloak client id
        scope: openid email frames-audience   # see the Keycloak steps
        minTokenScope: read
```

| Key | Default | What it does |
|---|---|---|
| `enabled` | `false` | The switch. |
| `services[].name` | required | What an agent asks for. Names must be different. |
| `services[].audience` | required | The Keycloak client id of the service. The service token's `aud` must be exactly this. |
| `services[].scope` | `openid email` | The scope the exchange asks for. Each service needs its audience scope here, as step 5 below says. |
| `services[].minTokenScope` | `read-write` | The lowest scope of the agent's own Tapas token that gets this service. One of `read`, `propose`, `read-write`. |

At or above `minTokenScope`, every scope gets the same service token. The service's route decides what a scope may do. Frames' entry sets `read` so that read-only agents can read Frames. A service left at the default answers read-only agents "not allowed".

The config is refused at load, with the key named, when `enabled` is true and:

- `auth.oidc` or its client secret is missing (the exchange authenticates with the client secret);
- `services` is empty;
- a service has no `name` or `audience`, repeats a name, or has a `minTokenScope` that is not `read`, `propose` or `read-write`.

The gateway also checks at start, and refuses to start with the switch on when:

- there is no sessions key that outlives the process (the chart makes the key for you; see [Secrets and keys](/admin/secrets-and-keys/#sessions));
- `auth.oidc` is absent;
- the file named by `auth.oidc.clientSecretFile` is not named, does not exist, cannot be read or is empty (the message names the setting, never the path or the content);
- no sign-in provider can mint agent tokens, which means `auth.oidc` is not configured.

### Upgrade rule

Turn the switch on only once every gateway replica runs this release. A replica without it takes the second request's answer for a normal sign-in and would make a browser session whose refresh token is an offline token. Upgrade first and check every replica is on the new version, then turn the switch on in a second `helm upgrade`.

## Set up Keycloak

These steps match Keycloak 26. Tapas's client is the one in [Sign-in and roles](/admin/sign-in/#keycloak), here called `javo`. The service is Frames, with the audience client `frames`.

1. **Realm settings, Sessions.** Set **Offline Session Idle** to 7 days, so a token that a later sign-in replaced ends within the window that already limits agents. Turn on **Offline Session Max limited** and set **Offline Session Max** (30 days, for example). The max is how long someone can go without signing in to a browser. Without it they never have to, as long as Tapas asks about them at least once in the idle time; then disable people in Keycloak when they leave, as closing their account at an identity provider behind Keycloak does not end a stored token. Tapas cannot check either setting for you.
2. **Tapas's client, `javo`, Capability config.** Turn on **Standard token exchange**. Keep **Client authentication** on.
3. **`javo`, Client scopes.** Check that `offline_access` is listed as **Optional**, not **Default**. If it is Default, every sign-in is refused; see [Sign-in and roles](/admin/sign-in/#upgrading-take-offline_access-out-of-sign-in).
4. **Clients, Create client, `frames`.** Client ID `frames`, **Client authentication** on, and every flow off (Standard flow, Direct access grants, Implicit, Service accounts, device grant). This client is only an audience name. Frames' `OIDC_MCP_AUDIENCE` is set to the same `frames`.
5. **Client scopes, Create client scope, `frames-audience`.** Type **Optional**. Under Mappers, **Configure a new mapper**, **Audience**: set **Included Client Audience** to `frames`, add to access token on, add to ID token off. Then open `javo`, Client scopes, **Add client scope**, pick `frames-audience` and add it as **Optional**. Tapas's own sign-in tokens never carry the audience, because the scope is optional.
6. **Set the service's `scope`** to `openid email frames-audience`, as in the values above. Without `frames-audience` in the scope, Keycloak refuses the exchange with "Requested audience not available". The audience client alone is not enough.
7. **Groups.** Tapas reads groups from the **Group Membership** mapper on Tapas's client (step 4 of the Keycloak section in Sign-in and roles). They arrive as full paths, such as `/org/data-science`. The service sees them as they arrive, so its grants must use the full path too.

Keep the realm's access token lifespan short. It is how long a service token works after the person's access is ended.

**Tapas's own sign-in must not list `offline_access`.** It is asked for only in the second request. A config that lists it in `auth.oidc.scopes` does not load, and a realm that makes it a default scope of the client refuses every sign-in.

The Nebari operator's Keycloak client for `tapas-pack` does not set any of this up yet. That is a follow-up, [nebari-dev/tapas#37](https://github.com/nebari-dev/tapas/issues/37); until it is done, make these changes in the realm by hand.

### If you import the realm as JSON

A realm file that sets up the steps above has gaps that Keycloak does not report. The dev realm in `deploy/dev/keycloak/realm-javo.json` handles each one.

- Defining `clientScopes` in an imported realm **replaces** Keycloak's built-in scopes (`profile`, `email`, `roles`, `web-origins`, `acr`, `basic`). List them again, and list the default scopes of Tapas's client by name.
- An imported `offline_access` scope needs a role scope mapping to the `offline_access` realm role. Without it the second request fails with "Offline tokens not allowed for the user or client".
- Imported users get no realm roles. Give them `default-roles-<realm>`, or they cannot hold an offline token.
- A scope name Keycloak does not know makes the authorization request fail. Do not list a `groups` scope in `auth.oidc.scopes` unless your realm has one.

## When a person's agents stop

### The person turns it off

**Settings, Acting for you** tells the person that, when they sign in, the app may act for them and their coding agents can use their access in other services, since a date, and that signing out does not turn it off. This is the consent wording; it shows only while the switch is on. A person with no stored token sees "Agents cannot act for you yet. Sign out and in again to turn it on." A person an admin blocked sees "An admin turned off agent access for you. Ask them if you need it back." **Turn off for this session** ends agent access now. It lasts until their next sign-in, and a sign-in that collects the token turns it on again.

Keycloak ends the whole browser session that token came from when one token is revoked, and Tapas's own session with it. So the button also signs the person out, and a sign-in with automatic collection (the sign-in page can sign people in without a click) turns agent access on again, unless an admin blocked them. A revocation still waiting for Keycloak is sent after the person signs in again, and the new token is not affected by it.

Signing out of Tapas does not turn agent access off: the sign-out page says so while the switch is on.

### An admin turns it off for a person

Under **Admin, Agents**, look up the person and press **Revoke agent access**. Their agents stop at once and Tapas asks Keycloak to end their stored token, which ends their Keycloak session and so signs them out. If Keycloak cannot be asked, the token is only dropped from agent use and sent again every hour until Keycloak answers. The block stays until an admin presses **Allow agent access again** on the same form. It outlasts a sign-in, `javo user remove`, and the switch going off and on. A blocked person's sign-in makes no second request, so nothing is created at Keycloak.

To stop someone's agents while they are away, do one of these in Keycloak:

- disable the user, or
- end their offline sessions for Tapas's client (the client's **Sessions** tab, or the user's **Consents** tab: revoke the consent).

The next time an agent asks for a token for them, Keycloak answers `invalid_grant` and Tapas deletes the stored token. Both of these are for an incident: an admin's block in Admin is the lasting one, since a Keycloak user enabled again can sign in and get a new token.

### A person is removed

`javo user remove` revokes their agent access when the switch is on. The gateway ends their token at Keycloak on its next hourly clean-up. With the switch off it does so at the next start. The block an admin set before stays.

### Tokens that expire

A stored token is ended at Keycloak and deleted `config.api.tokens.groupsMaxAge` (7 days by default) after Keycloak last accepted it. Every hour the gateway asks Keycloak about each person with a stored token, so agents, API tokens and Slack go on, with the groups the person has now, without the person opening Tapas in a browser. When Keycloak answers that the person is disabled, all of it stops within the hour. The Offline Session Max from step 1 is a limit of its own: when it ends the stored token, the person has `groupsMaxAge` left to sign in again.

Each gateway replica runs a clean-up two minutes after it starts and then every hour. It also sends again every revocation that Keycloak could not take.

## Logs to watch

### `agent_token.mint_failed`

One error line for each time Keycloak could not give a service token. It has the `service` and a `reason`. The agent is told to try again later; the stored token is kept. This is the table to use:

| `reason` | What happened | Check in Keycloak |
|---|---|---|
| `exchange_refused` | The token exchange answered a non-success status. | Standard token exchange is on for Tapas's client. The service's `scope` names its audience scope (`frames-audience`), that scope is **Optional** on Tapas's client, and its mapper names the audience client. The audience client exists. The log line does not carry Keycloak's answer; for the detail, look at Keycloak's own server log or its realm events. |
| `unverifiable` | Keycloak answered, but the token did not verify against the realm's keys, named another subject, or was not issued at all. | The realm issues JWT access tokens signed with a published key. Another issuer or an opaque token format does not work. |
| `unavailable` | Keycloak could not be asked, or the refresh failed for a reason other than a revoked token. | Keycloak is reachable from the gateway. Tapas's client secret has not changed. Discovery works. |

A line `agent_token.audience_mismatch` is separate: the token verified but its `aud` is not exactly the service's `audience`. Check the audience mapper's **Included Client Audience**.

### Other lines

- `agent_token.collect_failed` with a `reason` (`idp_refused`, `exchange_failed`, `id_token_refused`, `no_offline_scope`, `person_unknown`, `store_failed`): the second request at sign-in failed. The person is signed in and has no agent access. `no_offline_scope` means Keycloak's answer did not list `offline_access`: check that it is an optional scope of Tapas's client (step 3).
- `agent_token.revoke_waits`, with an `err` naming the HTTP status: Keycloak refused a revocation. The token stays stored, agents already stop, and it is sent again every hour. A realm that refuses all of them keeps every row: look at the status. 401 is usually a changed client secret.
- `agent_token.revoke_not_sent`: the realm has no revocation endpoint. The token is deleted in Tapas and lives on at Keycloak until the realm's offline limits end it. End the person's offline sessions in the console if you need it gone sooner.

### Tokens Tapas does not revoke

In two cases Keycloak issued an offline token that Tapas drops without revoking it. It then ends at the realm's offline session idle time (7 days, if you set it as above):

- A sign-in is refused because the token response listed `offline_access`. See [Sign-in and roles](/admin/sign-in/#upgrading-take-offline_access-out-of-sign-in).
- A collected token could not be stored: the ID token was refused, the person is unknown, or the store failed. Revoking it would end the person's Keycloak session, and with it their sign-in.

A lost answer to a refresh can cost a person a sign-in: if Keycloak rotated a token and the answer never arrived, Tapas still holds the spent token. In a realm that ends a refresh token used twice, the next refresh fails and the person signs in again. Tapas asks nothing of the realm's "Revoke Refresh Token" setting.

## Turn it off

Turning the switch off, or removing the section, ends every stored token the next time a gateway starts. A gateway with the switch off sends each stored token to Keycloak to revoke and deletes it. People then sign in again to get agent access back. Blocks are kept.

This cannot be undone, so it is also what a config rollback, a values file that lost the section or one replica started with an older config does. During a rollout, a replica that still runs with the switch on can store a new token after the clean-up has read the table. That token is kept for the next start with the switch off.

The clean-up logs one line, `agent_token.purged`, with `rows`, `revoked`, `not_revoked` and `kept`, when it read at least one row; with an empty table it logs nothing. Read it after the restart:

- `kept` above 0: Keycloak could not be asked, or a replica stored a token during the clean-up. Those tokens are still live at Keycloak. Start a gateway again with the switch still off.
- `not_revoked` above 0: the realm has no revocation endpoint. Those tokens were deleted in Tapas and are live at Keycloak until the realm's offline limits end them; end the offline sessions for Tapas's client in the console.

If the clean-up cannot read a table or delete a row, it logs a warning, `agent_token.purge_failed`, with `reason` `list_failed` or `delete_failed`. The rows it did not finish stay for the next start with the switch off.

## Backups

No database backup Tapas makes holds a stored token. See [Backups and restore](/admin/backups/#stored-agent-tokens-and-backups). After a restore, everyone signs in again to turn agent access on, and blocks set since the backup was taken have to be set again.
