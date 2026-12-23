---
title: Claude connectors
description: Optional. Let people add Tapas to Claude on the web and Claude Desktop as a custom connector, signing in with Keycloak.
sidebar:
  order: 8.6
---

People can add Tapas to Claude (claude.ai and Claude Desktop) as a custom connector. Claude signs the person in with your Keycloak and then works with Tapas as that person, through Tapas's MCP endpoint at `/mcp`: it reads what they can read and proposes changes they approve in the browser, as a coding agent with a personal token does. This is off until you turn it on. Personal API tokens keep working on `/mcp` either way.

## How Claude signs in

1. Claude calls `/mcp` and gets a 401 that points at Tapas's protected resource metadata (`/.well-known/oauth-protected-resource`). With this feature on, that metadata names your Keycloak realm (`auth.oidc.issuer`) as where to sign in.
2. Claude reads the realm's metadata and opens Keycloak's sign-in page with the client id the person entered (`tapas-mcp`), PKCE (S256) and the MCP endpoint's address as the `resource`. The person signs in and approves what Claude asks for on Keycloak's consent page.
3. Keycloak sends Claude an access token, and Claude calls `/mcp` with it.

Tapas accepts a token only when all of these hold: Keycloak's realm signed it (keys from the realm's JWKS, asymmetric signatures only, at most one key fetch a minute for an unknown key), it was issued by `auth.oidc.issuer`, its `aud` holds the MCP endpoint's address (`mcp.oauth.audience`), it has not expired (a minute of clock difference is allowed), and it is an access token for a client. A token Keycloak issued to any other client, Tapas's own sign-in included, has no such audience and is refused, so a token meant for something else can never be used on `/mcp`. The token works on `/mcp` only: sent to `/api`, it is refused.

The token's person is the same person as their browser sign-in: Tapas finds them by issuer and subject, and a person who never signed in to Tapas is created as a first sign-in would. Their groups come from the token's `groups` claim, as fresh as a sign-in's. A token without the claim uses the groups of their last browser sign-in, and stops working when that sign-in is older than `api.tokens.groupsMaxAge`. Admin roles never apply.

What Claude may do follows the token's scope:

| Scope | What Claude may do |
|---|---|
| `workloads:read` | Read, through the read tools. |
| `workloads:write` | Read, and propose changes. Each change is a plan the person approves in the browser; nothing is applied without them. |

A token with neither is refused. Every connector call Claude makes is in the [audit log](/admin/audit/) as the person, with via `token:oauth:<client id>` (for example `token:oauth:tapas-mcp`).

## Set up Keycloak

Claude reaches Tapas's `/mcp` and Keycloak's token endpoint from Anthropic's servers, so both must be reachable from the internet on port 443; the sign-in page opens in the person's browser.

Claude finds the realm's metadata from the issuer. Anthropic documents that it tries `/.well-known/oauth-authorization-server` (RFC 8414) first and then `/.well-known/openid-configuration`, but not where it puts the issuer's path. Keycloak served at the root of its host (the default since Keycloak 17) answers both the RFC 8414 address `/.well-known/oauth-authorization-server/realms/<realm>` and `/realms/<realm>/.well-known/openid-configuration`. Under a relative path such as `/auth`, Keycloak serves the RFC 8414 document at `/auth/.well-known/oauth-authorization-server/realms/<realm>`, not where RFC 8414 looks for an issuer of `/auth/realms/<realm>`; then only `/auth/realms/<realm>/.well-known/openid-configuration` is where a client looks, so prefer Keycloak at the root for this.

Claude connects with a client you create in the realm, which each person enters in the connector's settings. These steps match Keycloak 26 and need no preview features.

The script `scripts/install/keycloak-mcp-oauth.sh` makes the same changes through Keycloak's admin API:

```sh
KEYCLOAK_URL=https://auth.example.com REALM=tapas \
  MCP_URL=https://tapas.example.com/mcp scripts/install/keycloak-mcp-oauth.sh
```

It asks for the password of the realm admin (`KEYCLOAK_ADMIN_USER`, default `admin`, in `KEYCLOAK_ADMIN_REALM`, default `master`), never prints it, and leaves a scope or client that is already there as it is. To do it by hand in the admin console:

1. **Client scopes, Create client scope, `workloads:read`.** Type **None**, protocol OpenID Connect, **Include in token scope** on, **Display on consent screen** on, consent text "Read your apps and jobs". Under Mappers, **Configure a new mapper**, **Audience**: **Included Custom Audience** the MCP endpoint's address exactly as `mcp.oauth.audience` (`https://tapas.example.com/mcp`), **Add to access token** on, **Add to ID token** off.
2. **Client scopes, Create client scope, `workloads:write`.** The same, with consent text "Propose changes to your apps and jobs, which you approve in Tapas", and the same Audience mapper.
3. **Clients, Create client, `tapas-mcp`.** Client authentication off (a public client), only **Standard flow** on. Valid redirect URI `https://claude.ai/api/mcp/auth_callback`, no web origins. Under **Advanced**, **Proof Key for Code Exchange Code Challenge Method** `S256`. Under **Settings, Login settings**, **Consent required** on, so the person sees what Claude asks for.
4. **`tapas-mcp`, Client scopes.** Add `workloads:read` and `workloads:write` as **Default**, keep `basic`, `profile` and `email` as Default and `offline_access` as Optional, and remove the rest. Under **Dedicated scope**, turn **Full scope allowed** off.
5. **`tapas-mcp`, Dedicated scope, Mappers, By configuration, Group Membership.** Name `groups`, token claim name `groups`, **Full group path** as on Tapas's own client (on by default; see [Sign-in and roles](/admin/sign-in/#keycloak)), add to access token on.

The two scopes are on this client only, so no other client's tokens get the MCP audience. Both are default scopes: whatever Claude asks for, the token carries both, so Claude can propose changes; a person still approves each one. To keep Claude read-only, add `workloads:write` as Optional instead (Claude asks for the scope the 401 names, `workloads:read`).

Claude asks for `offline_access` too, so it can refresh the token; its sessions then follow the realm's offline session limits (**Realm settings, Sessions**). Keep the access token lifespan short: it is how long a token works after a person's access ends.

:::note
Keycloak can also register clients for Claude by itself, by Dynamic Client Registration or by Client ID Metadata Documents, so people do not enter a client id. Tapas does not set these up: anonymous registration lets anyone on the internet create clients in your realm, and Keycloak's Client ID Metadata Document support is a preview feature in Keycloak 26.
:::

## Turn it on

```yaml
config:
  mcp:
    enabled: true
    oauth:
      enabled: true
```

| Key | Default | What it does |
|---|---|---|
| `mcp.oauth.enabled` | `false` | The switch. |
| `mcp.oauth.audience` | `<mcp.publicURL>/mcp` | The value a token's `aud` must hold. It must be exactly the Included Custom Audience of the two scopes, and the address people enter in Claude. |

The config is refused at load when the switch is on and `mcp.enabled` is false, `auth.oidc` is not set (the tokens come from the realm people sign in to Tapas with), or the audience is not an absolute `http` or `https` address without a query or fragment.

Then tell people the MCP address (`https://tapas.example.com/mcp`) and the client id (`tapas-mcp`); [Connect Claude](/using/connect-claude/) is the page for them.

To check it, call `/mcp` without a token and read the metadata it points at:

```sh
curl -si -X POST https://tapas.example.com/mcp | grep -i www-authenticate
curl -s https://tapas.example.com/.well-known/oauth-protected-resource
```

The metadata must list your realm under `authorization_servers`.

Keep **Consent required** on. The client id is public and Claude's redirect URI is the same for every Claude account, so the consent page is where a person sees that Claude asks for access before it gets any. A person who is sent someone else's sign-in link sees it too.

## Ending access

Claude's access is not a Tapas API token: it is not listed under a person's tokens, revoking their tokens does not end it, and `api.tokens.maxLifetime` does not apply. Keycloak holds it, as the person's consent to `tapas-mcp` (admin console, **Users**, the person, **Consents**) and, with `offline_access`, an offline session that lasts as long as the realm's offline session limits allow. An access token already issued keeps working on `/mcp` until it expires, so keep the realm's access token lifespan short.

## Turn it off

Set `mcp.oauth.enabled` to `false`. The metadata stops naming the realm and `/mcp` refuses access tokens at once; personal tokens keep working. To stop Claude getting new tokens too, disable the `tapas-mcp` client in Keycloak.
