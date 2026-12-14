---
title: AI
description: Connect a model for Explain more, Describe it, Ask AI and the admin's cluster question. MCP for coding agents needs no model.
sidebar:
  order: 9
---

Model features are off by default: nothing connects to a model and no AI control shows. The rules-based diagnosis of failures, plans and [MCP](/using/ask-ai/#coding-agents-mcp) work either way.

## Turn it on

```yaml
config:
  ai:
    enabled: true
    provider: anthropic        # or openai, for any OpenAI-compatible server
    model: claude-opus-5-5
    baseURL: ""                # for openai: such as http://vllm.example.com:8000/v1
    timeout: 60s
    features: {explain: true, draft: true, palette: true, admin: true}
    dailyTokensPerUser: 200000 # model tokens per person per UTC day
    maxInputRunes: 24000       # the most evidence sent in one call
    admin: {includeOwners: false}

ai:
  apiKeySecret:
    name: javo-ai
    key: api-key
```

```sh
kubectl -n javo-system create secret generic javo-ai --from-file=api-key=./api-key
```

- `provider: openai` covers any OpenAI-compatible server: OpenAI, Azure OpenAI, vLLM, Ollama, llama.cpp. Set `baseURL`.
- The API key comes only from the Secret named in `ai.apiKeySecret`, never from the values, and only the gateway gets it.
- `features` turns each feature on or off: `explain` (Explain more on a failure), `draft` (Describe it on New app), `palette` (Ask AI in the search palette), `admin` (Ask about this cluster, for platform admins).
- `admin.includeOwners` names app owners in what the admin question sends to the model.
- The daily allowance counts every token a call really uses. Each attempt (a call and its one retry) first reserves the most it can cost (a token per byte sent, the provider's framing and the whole output allowance) and is not sent when that does not fit in what is left, so a call never takes the day past the allowance. What an attempt did not use is given back.
- When a platform admin explains another person's app, the fixes it proposes act on that person's app, and approving re-checks that the admin may still manage it. The admin does not see what was sent (only the owner does), and the owner's secrets go to the model as `[redacted]` without their names.

## Change it in Settings > AI

With AI on, platform admins set an OpenAI-compatible address, the model and the API key in **Settings > AI** (once **Settings > Models**, whose address still leads there), without a Helm upgrade. What is saved there is used in place of `ai.provider`, `ai.baseURL`, `ai.model` and the key from `ai.apiKeySecret`; with nothing saved, the Helm values apply as they are. **Use the platform config** removes what was saved. `ai.enabled`, `features`, `timeout` and the allowance stay in Helm.

### Chat models

Under the form, **Chat models** is the models people pick among in the chat, which the coding agents may use too. It needs an OpenAI-compatible provider with `ai.agent` on.

- The list starts from `ai.agent.model` (or `ai.model`), `ai.agent.models` and `ai.agent.imageModels`. **Save models** stores it in their place; the provider, address and key stay as they are. **Use the platform config's models** goes back to the Helm lists.
- **Add a model** offers the models the provider lists at its `/models`, read with the key in force and kept for five minutes. A provider that does not list them says so, and you type a model id instead.
- The radio button picks the default: new conversations and coding agents start on it.
- Where the provider says which models take images, as OpenRouter does, the list shows **Sees images** or **Text only**. For a model it says nothing of, tick **Sees images** yourself: the chat sends a message's images only to a model marked so.
- The chat and the gateway use a change at once. An agent app gets it when it restarts. Each save and reset is on the audit log as `ai.models.update` or `ai.models.reset`.

- **Provider** fills the address with a provider's OpenAI-compatible endpoint: Anthropic (Claude) `https://api.anthropic.com/v1/`, OpenAI `https://api.openai.com/v1`, OpenRouter `https://openrouter.ai/api/v1`, Google Gemini `https://generativelanguage.googleapis.com/v1beta/openai/`, Mistral `https://api.mistral.ai/v1`, Groq `https://api.groq.com/openai/v1`, Together AI `https://api.together.ai/v1`, DeepSeek `https://api.deepseek.com` or xAI `https://api.x.ai/v1`. **Custom** takes any address. **Model** lists popular models of the chosen provider (OpenRouter's carry the provider prefix, such as `anthropic/claude-sonnet-5.5`); **Custom** takes any model id. The lists live in `ui/src/features/settings/admin/aiProviders.ts`.
- Every address saved here is spoken to as an OpenAI-compatible server, also when Helm sets `provider: anthropic` (which keeps working from Helm). With such a config, the page starts at Anthropic's OpenAI-compatible address.
- A save applies to the next model call of every AI feature (Explain more, Describe it and its suggestions, Ask AI, the admin's question) and of the coding agents' endpoint, on every gateway replica, without a restart. The provider self-test runs again for the new settings. Agent apps already running keep the model mode they started with until they restart; their requests go to the new model at once.
- The key is write-only. It is stored in the database encrypted (Tink AEAD with the gateway's sessions key, from the Secret `javo-sessions-key`, bound to this use), never logged and never returned: the page shows only its last four characters. Leave the field empty to keep it while changing the rest; **Remove key** deletes it. A stored key stays with the server it was saved for: an address with another scheme, host or port is saved only with a key pasted for it, or after **Remove key**. A gateway without `--sessions-key-secret` makes a key at each start, so a saved key has to be saved again after a restart.
- The key from `ai.apiKeySecret` is sent only to the server set in Helm (same scheme, host and port; an empty `ai.baseURL` is the provider's own API, `api.anthropic.com` or `api.openai.com`). So with `provider: anthropic` in Helm, saving `https://api.anthropic.com/v1/` keeps using the Helm key. Saving another server without a key sends no key (fine for a server that needs none).
- The address must be `https` and may not name a link-local or cloud metadata address (such as 169.254.169.254 or metadata.google.internal); the gateway also refuses to connect to one, whatever a name resolves to. A plain `http` server inside the cluster stays a Helm setting. The model is at most 200 characters and the key at most 4096.
- Each save and reset is on the audit log (`GET /api/admin/audit`, actions `ai.settings.update` and `ai.settings.reset`) with who made it and which fields changed, never the key.
- Members see only the line in **Settings > Your agent**, which names the model their coding agents use now.

## The coding agent's model

With AI on and an OpenAI-compatible provider, coding-agent apps (the pi template, whose `agentModel` is set) get a model through the gateway, and the search bar offers **Build with pi** next to Ask AI.

```yaml
config:
  ai:
    enabled: true
    provider: openai
    baseURL: https://openrouter.ai/api/v1
    model: anthropic/claude-sonnet-5.5
    agent:
      enabled: true      # the default while AI is on
      model: ""          # empty: ai.model
      models: []         # more models an agent may ask for; any other is replaced by model
      imageModels: []    # of model and models, those that take images
      template: pi       # what Build with pi starts
      maxRequestBytes: 8388608
```

- The gateway serves `/api/ai/openai/v1/chat/completions` (streamed answers too) and `/api/ai/openai/v1/models`. Only the own API token of an app whose template sets `agentModel`, or of an app with [model access](#apps-that-call-the-model), may call it: not personal tokens, not other apps, not the browser. It forwards with the key from `ai.apiKeySecret`, which never enters a pod, on the agent model. Only the OpenAI chat completions fields an agent needs go to the provider (messages, model, stream, sampling, stop, tools, tool_choice, response_format, seed, user and the output limit); others, such as `n` or a provider's routing and plugin fields, are dropped. The output limit is at most 32000 tokens, and 32000 when the request names none. Taking the template away from the app's owner takes the endpoint and the deploy rights away from the app at once. `dailyTokensPerUser` does not apply to it: cap the spend at the provider (such as a credit limit on the OpenRouter key). Prompts and answers are never logged; each call logs the person, the model and the token counts.
- While the agent model is on, New app's **Describe it** box suggests whole descriptions as the person types (after a short pause, from three characters), like a search box. Each suggestion call goes to the agent model with the person's templates and the names at the top of their home folder (names only, at most 40, never file contents), asks for a short answer (at most 600 output tokens) and waits at most 10 seconds. Unlike the agent's own calls, it counts against `dailyTokensPerUser`. A model that fails or an allowance that is used up shows no suggestions. Characters a person cannot see (zero-width, bidirectional, tag and other format or control characters) are taken out of each suggestion and of the first prompt an agent gets. The typed text is never logged; each call logs one `ai.call` line with `feature=suggest`, the person and the token counts.
- List in `imageModels` the agent models that take images, such as `anthropic/claude-sonnet-5.5`. The chat then shows such a model up to 4 images of a message, of at most 5 MiB each; pi resizes each to at most 1568 pixels a side and 1 MiB. Other models, and a person's own model, get the files by path, and the composer says so. A conversation's images go to the model with every message, so they count toward `maxRequestBytes`: when a message's images would not fit, the chat says to start a new one. Pi's `read` tool also shows such a model an image file it opens. A model wrongly listed gets images it cannot read, and its provider's error shows in the reply. A change applies when an agent app restarts.
- `provider: anthropic` does not serve agents: requests pass through in the OpenAI format. Use an OpenAI-compatible endpoint (OpenRouter serves Anthropic models).
- Without an agent model, each person may store their own OpenAI-compatible address, model and key in **Settings > Your agent**. The key is sealed like a secret (`JAVO_AGENT_KEY`), shown again only by its last four characters, kept only while the address stays on the same server (another scheme, host or port needs the key again), and given only to that person's coding-agent apps, which are never shared (a template with `agentModel` needs `maxSharing: Private`). In a coding-agent app (a template of category `agents`) neither this key nor the app's API token is in the agent's container: a helper sidecar of the app (`javo agent-helper`) holds them, and the agent's model calls (to `http://127.0.0.1:7690/model`) and `javo-api` calls (on the socket `/run/javo-agent/api.sock`) go through it, which adds the key or the token and reaches only the model's address, and the Tapas API, its MCP endpoint included (`http://127.0.0.1:7690/mcp`, which Claude Code finds in `JAVO_MCP_URL`, set only while `mcp.enabled` is on), where the agent reaches its owner's connectors and, with Frames on, the organization's [Frames](/admin/frames/). On every start the pi template rewrites the `javo` provider in pi's `models.json` and drops any other provider's or stored credential's reference to `JAVO_AGENT_KEY`, so a planted file cannot send the key to another server; other providers the person added are kept. With neither, pi asks the person to sign in (`/login`). A change applies when the agent app restarts.
- A coding agent's app token (templates with `agentDeploy`) may create, change, restart and delete its owner's apps and jobs that hold no secret, API token, Nebi token or model key, and set such an app's card picture where [thumbnails](/admin/thumbnails/) are on. Secrets, API access, sharing and anything on an app or job that holds a secret are refused; the agent asks the person or proposes a plan.

The pi chat template (`chat`) gets the model the same way as the pi template, with the same helper sidecar. See [How chat reaches pi](/architecture/#how-chat-reaches-pi).

Home is a [chat with pi](/using/chat/) for everyone who may use the pi chat template, on by default. Home creates a person's chat app on their first message; the template is `hidden`, so it is not offered in New app or the template list. Limit who chats with the template's allowed users and groups, or turn chat off for everyone, which makes Home the Apps page. `GET /api/chat/status` then answers `enabled: false`, and every other `/api/chat` route answers 404:

```yaml
config:
  chat:
    enabled: false
```

A template of your own sets `hidden: true` the same way, to keep it out of New app while apps can still be created from it.

What chat needs from you:

- **A model.** Set the agent model (`ai.agent`), or leave it to each person's own key in **Settings > Your agent**. With neither, Home says pi needs a model and links there.
- **Room for one chat app per person.** Each person who chats gets one app of the chat template, counted against their app limits like any other; a second is refused. Pi runs a process per conversation that is in use, at most four at once in an app.
- **A choice about starting early.** Opening Home starts a person's stopped chat app in the background, so pi is ready before their first message and their conversations list without waiting. It starts only an app that exists: someone who never chatted gets no app until they focus or type in the composer, which creates it. Idle stop stops it again if they do not chat. On a large or tight cluster, turn it off and the app starts on the first message:

  ```yaml
  config:
    chat:
      startOnHome: false
  ```

- **A size for uploads.** People upload files from their computer in the composer, into `chat-uploads/` of their home folder. One file may be 25 MiB by default; set another limit in bytes. An upload must also fit in the person's home, and it may take `api.limits.uploadReadTimeout` to arrive:

  ```yaml
  config:
    chat:
      uploadBytes: 104857600 # 100 MiB
  ```

- **Idle stop as you like it.** The chat app stops when unused like other apps ([Stop when idle](/admin/idle-stop/)), after 4 hours by default (the chat template's `defaultIdleStopMinutes`). A reply that is streaming counts as use, so it is never stopped in the middle of one, and the next message starts it again. Conversations are pi's session files in the person's home folder, so they outlast a stop, and deleting the app.

## Apps that call the model

A regular app (a form, an approvals flow, a dashboard) can call the same endpoint with its own token, to run an AI step without a model server or a key of its own. Three switches must all be on:

```yaml
config:
  ai:
    agent:
      apps: true   # the platform switch; default false
```

- The template sets `modelAccess: true` (it needs `apiToken`). Leave it off on templates whose apps should never spend on the model.
- The app's owner turns **Model access** on for the app on its page, or with `PUT /api/workspaces/{name}/model-access`. Only the owner may turn it on, in the browser or with a personal token, never with an app's own token (not even a coding agent's the owner trusts); anyone who may manage the app, an admin included, may turn it off. While it is on, an app's own token (a trusted coding agent's too) cannot share the app with more people; the owner does that in the browser or with a personal token. The app's API access must be **Read and write**, because a model call is a `POST`.
- The app calls `$JAVO_URL/api/ai/openai/v1/chat/completions` (and `/models`) with `JAVO_TOKEN`, as any OpenAI client does with that base URL. It gets the same models, request size cap, output cap and audit line as a coding agent, and the key stays in the gateway.
- The calls are the owner's, whoever uses the app: a shared app's visitors spend as its owner. The app page says so. A public app (anyone with the link) gets no model access, also when it is made public after the switch was turned on. Until per-person spend limits arrive, all of it is spent on the key above: cap it at the provider. None of the owner's memories are added to an app's calls, and nothing is learned from them.
- Turning any switch off stops the app's next call; nothing restarts.

## Agents that act without asking

```yaml
config:
  agents:
    allowTrusted: true   # the default; false refuses it everywhere
```

On a coding agent's app page (an agent with read-write API access), its owner can turn on **Let it act without asking** for 1 to 24 hours (8 by default). Until then the agent's own token may do whatever the owner may do with a read-write token, directly: start, stop and delete apps, attach the owner's secrets, share apps. It never acts as an admin, even for an admin, and like every token it still cannot approve or reject plans, make API tokens or change this switch. Only the owner can turn it on, signed in in the browser; no API token can. It ends by itself and the agent asks again at once; the app does not restart.

The risk is the agent's: a web page, file or package that tricks it can then act as its owner. Set `allowTrusted: false` to refuse it, or switch it off in **Settings > AI** (platform admins): no one can turn it on and every agent acting without asking goes back to asking at once. Turning it on or off, its end, and every change the agent makes while it is on are on the audit log; those changes name the agent's app (`app:<app>`, via `trusted`) as the actor.

## MCP for coding agents

```yaml
config:
  mcp:
    enabled: true      # the default
    publicURL: https://javo.example.com   # for approve links; empty: https://<urls.uiHost>
```

Agents reach `/mcp` with a personal API token. They can read and propose changes; a person approves every change in the browser.
