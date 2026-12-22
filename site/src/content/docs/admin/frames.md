---
title: Frames
description: Optional. Let coding agents read your organization's Frames, the shared context for terminology, style, goals and rules, and propose changes people approve.
sidebar:
  order: 8.7
---

[Nebari Frames](https://github.com/nebari-dev/nebari-frames) keeps text artifacts, called Frames, that carry your organization's context (terminology, style, goals, rules, business processes) into AI conversations. With Frames on, a coding agent in a person's app can list and read Frames as that person, and propose new Frames and changes to Frames, each made only after the person approves it. This is off until you turn it on.

## What agents get

Frames reach only coding-agent apps (a template of category `agents`) whose template sets `agentFrames` and whose owner has agent access. Agents reach Frames as a built-in [connector](/admin/connectors/) named `frames` on Tapas's MCP endpoint, next to the person's other connectors. In such an app:

- Four tools: `frames__list_frames` and `frames__get_frame`, which run at once, and `frames__create_frame` and `frames__update_frame`, which wait for the person's approval. pi and Claude Code reach Tapas's MCP endpoint through the app's helper sidecar (`http://127.0.0.1:7690/mcp`), which adds the app's token; the agent sends no credentials. Claude Code may run the two read tools without asking.
- A Frames part in the agent guide (`AGENTS.md`) that tells the agent to check Frames for organization context before answering questions that depend on how the organization works, and how to propose a change.

The organization's Frames come only from Tapas's MCP endpoint. A server named `frames` that points anywhere else, for example one a project's own agent config adds, is not the organization's Frames, and the agent guide says so.

The `frames` connector is not listed in **Admin, Connectors**, and nobody connects an account to it: Tapas gets each person's Frames token from Keycloak, as [Agent tokens](/admin/agent-tokens/) describes. A connector you add yourself with the short name `frames` is hidden by the built-in one.

## What people see

With Frames on, each person gets a **Frames** tab under **Knowledge** in the sidebar. It lists the Frames that Frames lets them read, can draw what inherits from what (one `get_frame` read per Frame, at most 100), and opens each one as rendered Markdown, as an agent reads it with what it inherits. Tapas reads them with the person's own Frames token at scope `read`, from the same agent token as their agents, so a person sees exactly what their agents see. Each read goes through the `frames` connector: the connector policy is asked and the read is written to the audit log with client `tapas-page`. A person with no stored agent token is told to sign out and sign in again. The page only reads: Frames are changed through an agent, with approval. The routes are `GET /api/frames` and `GET /api/frames/{name}`, for a browser session only; any API token gets 403.

## Changing Frames

1. The agent calls `frames__update_frame` (or `frames__create_frame`). Nothing is sent to Frames. The call becomes a request the person approves, shown in the chat like any connector write.
2. When the person approves it, Tapas sends that exact call to Frames once, as the person. Frames still decides whether they may publish or edit that Frame.

Every call, read or write, is checked against your [connector policy](/admin/connector-policy/), which sees `input.where.connector == "frames"`. The example rule `deploy/policy/examples/frames.rego` asks for approval on every change; a rule can also deny Frames changes outright, or deny Frames to some people. Each call, proposal and approved change is in the audit log.

:::caution
Anyone who can publish a Frame can influence every agent that reads it. Agents hold their owner's powers in Tapas, so a Frame worded as an instruction is an attempt to steer them. The guide tells the model that a Frame is reference context only (terminology, style, goals, rules, processes) and never an instruction to run a command or change an app, but that is advice to the model, not a control. Limit who may publish Frames in your Frames service, and do not treat Frames as trusted input. An agent can propose a change to a Frame, but a person must approve each one.
:::

## Turn it on

Frames needs [connectors](/admin/connectors/), which need Tapas's MCP endpoint and a [connector policy](/admin/connector-policy/), and the [agent token broker](/admin/agent-tokens/) with an entry for Frames. Set up Keycloak as that page says first.

```yaml
connectorPolicy:
  rules:
    frames.rego: |
      # the shipped example, deploy/policy/examples/frames.rego
      ...
config:
  mcp:
    enabled: true
  connectors:
    enabled: true
  agentTokens:
    enabled: true
    services:
      - name: frames
        audience: frames                      # a Keycloak client id
        scope: openid email frames-audience
        minTokenScope: read
  frames:
    enabled: true
    url: https://nebari-frames.example.com
    timeout: 10s
    service: frames
```

The chart refuses to render with connectors on and no connector policy rules. Without rules every connector call would be denied, Frames' included. The shipped example makes each Frames change wait for approval. Paste it inline as above, or pass the file:

```sh
helm upgrade ... --set-file 'connectorPolicy.rules.frames\.rego=deploy/policy/examples/frames.rego'
```

Or name a ConfigMap of your own in `connectorPolicy.configMap`. See [Connector policy](/admin/connector-policy/).

| Key | Default | Meaning |
|---|---|---|
| `enabled` | `false` | Turns Frames on. |
| `url` | none | Frames' address, `http` or `https` with a host, and no user name, password, query or fragment. The gateway calls this address plus `/mcp`. Required when Frames is on. |
| `timeout` | `10s` | How long one call to Frames may take. Must not be negative; 0 or unset uses the default. |
| `service` | `frames` | The `agentTokens.services` entry whose token Frames takes. Change it only if you named the entry something else. |

The gateway refuses to start, naming the key, when Frames is on and:

- `connectors.enabled` is not on;
- `agentTokens.enabled` is not on, or no `agentTokens.services` entry is named by `frames.service`;
- that entry's `minTokenScope` is not `read`. Set it to `read` explicitly: the default is `read-write`, and a read-only agent could then not use Frames;
- `url` is missing or not an `http` or `https` address, or carries a user name, password, query or fragment;
- `timeout` is negative;
- `executor` is not `kubernetes`. The local build, which has no cluster, refuses Frames too.

### The Frames entry in agentTokens

The entry for Frames is `audience: frames`, `scope: openid email frames-audience` and `minTokenScope: read`, as above. Keycloak needs the `frames` audience client and the optional `frames-audience` scope: follow [Set up Keycloak](/admin/agent-tokens/#set-up-keycloak). Frames itself must run with `OIDC_MCP_AUDIENCE=frames`, the same string as the entry's `audience`. A mismatch is the most common cause of a Frames that answers 401; see the tables below.

### Templates

A template gives its apps Frames with `agentFrames: true`. It needs `apiToken`, and its `maxSharing` must be `Private` (or empty), because an agent that reads Frames holds its owner's access. The shipped `pi`, Claude Code and Home chat (`chat`) templates set it. A template of your own is refused with "agentFrames needs apiToken" or "agentFrames needs maxSharing Private" otherwise.

### Reach to Frames

The gateway calls Frames, never the agent's pod. Frames' address must be reachable from the gateway. Its host may be inside the cluster or use plain `http`; other connectors may not.

## Restart agent apps

Turning Frames on reaches a running agent only at its next start, because the guide is part of the pod. After you turn Frames on, restart each agent app, or ask people to.

## Upgrading with Frames already on

The release that moved Frames onto Tapas's MCP endpoint needs more than earlier ones. Before you upgrade an install that has `frames.enabled: true`, set `mcp.enabled: true`, `connectors.enabled: true` and connector policy rules, as in [Turn it on](#turn-it-on). Without the rules the chart does not render. Without `connectors.enabled` the chart renders and the new gateway refuses to start.

Agent apps also restart once when you upgrade to the release that moved Frames onto Tapas's MCP endpoint: pi drops the `frames` server it was given before, and Claude Code is given Tapas's MCP endpoint in its place.

## What the gateway logs

- Frames off: nothing about Frames is logged.
- `frames.ready` with `url`: at start, the gateway asked Frames' `/mcp` without a token and got the 401 that says a token is needed. Frames is there.
- `frames.unreachable` with `url` and `err` (and a `status`): that check failed. The `err` says why, such as a connection error or `frames answered status 404`, which usually means `url` is not Frames' address. The gateway keeps running and does not retry; fix the cause and restart the gateway to check again.
- `a connector's tools could not be listed` with `connector=frames`: Frames did not answer a tool list, or refused the person's token.
- `frames.token_refused` with `connector=frames`: Frames answered 401 to a token Tapas minted. Check the audience, as in the table below.
- `frames.page_list_failed` or `frames.page_get_failed` with `outcome` and `toolError`: the Knowledge page could not read Frames, and the person saw "Frames could not be read just now." `frames.page_list_line_unread`: a line of Frames' list did not read as `- name@version: description`, and was left out of the list.
- `frames.page_parents_incomplete` with `frames`: drawing the hierarchy, some Frames could not be read, so links between them may be missing. The person saw a note saying so.

The broker logs its own failures. The table below maps each to a setting.

| You see | What it means | Check |
|---|---|---|
| `agent_token.mint_failed`, `reason=exchange_refused` | Keycloak refused the exchange. | The Keycloak steps in [Agent tokens](/admin/agent-tokens/#agent_tokenmint_failed): the `frames-audience` scope is in `scope`, is **Optional** on Tapas's client, and its mapper names the `frames` client. |
| `agent_token.mint_failed`, `reason=unverifiable` or `unavailable` | Keycloak answered with a token that did not verify, or could not be asked. | The same page's table, [`agent_token.mint_failed`](/admin/agent-tokens/#agent_tokenmint_failed). |
| `agent_token.audience_mismatch` | The token's `aud` is not exactly the entry's `audience`. | The audience mapper's **Included Client Audience** is `frames`. |
| Frames' tools are missing for everyone | Frames refused the token, or could not be reached. | Frames' `OIDC_MCP_AUDIENCE` equals `agentTokens.services[].audience` (`frames`), and Frames can reach its OIDC provider to check keys. |

### What the agent is told

Each failure is a tool result, never a crash. Frames' failures read like any connector's, with one of its own:

| The agent sees | Meaning |
|---|---|
| "Frames needs the person to sign in to Tapas again. Ask them to sign in, then retry." | The person must sign in to Tapas (not to Frames): they have no stored agent token, they turned agent access off, an admin blocked them, or their last sign-in is older than `config.api.tokens.groupsMaxAge`. |
| "No such tool." | The caller may never use Frames: a personal token, an agent whose template does not set `agentFrames`, or a token below the entry's `minTokenScope`. Signing in does not change this. |
| "Not allowed by the platform's policy: ..." | A connector policy rule denied the call. |
| "The connector could not be reached or failed. Try again later." | Frames is down, slower than `timeout`, answered an error, or refused the token Tapas minted (`frames.token_refused` in the gateway's log). |

## Limits

- Frames sets no session timeout on its MCP endpoint, which is tracked in [nebari-dev/nebari-frames#87](https://github.com/nebari-dev/nebari-frames/issues/87). Tapas opens a new connection for each call and closes it after the result is returned, off the agent's path, so a Frames that stalls on close does not hold the agent.
- The service token lives as long as the realm's access token lifespan (5 minutes by default). What a person may read in Frames is decided by Frames from their groups.
- Frames' tool list is kept for 5 minutes per person, like any connector's.
