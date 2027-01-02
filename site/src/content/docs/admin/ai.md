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

## Change it in Admin > Models

With AI on, platform admins set an OpenAI-compatible address, the model and the API key in **Admin > Models** (once **Admin > Models**, whose address still leads there), without a Helm upgrade. What is saved there is used in place of `ai.provider`, `ai.baseURL`, `ai.model` and the key from `ai.apiKeySecret`; with nothing saved, the Helm values apply as they are. **Use the platform config** removes what was saved. `ai.enabled`, `features`, `timeout` and the allowance stay in Helm.

### Chat models

Under the form, **Chat models** is the models people pick among in the chat, which the coding agents may use too. It needs an OpenAI-compatible provider with `ai.agent` on.

- The list starts from `ai.agent.model` (or `ai.model`), `ai.agent.models` and `ai.agent.imageModels`. **Save models** stores it in their place; the provider, address and key stay as they are. **Use the platform config's models** goes back to the Helm lists.
- **Add a model** offers the models the provider lists at its `/models`, read with the key in force and kept for five minutes. A provider that does not list them says so, and you type a model id instead.
- The radio button picks the default: coding agents start on it, and so do new conversations of everyone who set no default of their own in **Settings > Model**.
- Where the provider says which models take images, as OpenRouter does, the list shows **Sees images** or **Text only**. For a model it says nothing of, tick **Sees images** yourself: the chat sends a message's images only to a model marked so.
- The chat and the gateway use a change at once. An agent app gets it when it restarts. Each save and reset is on the audit log as `ai.models.update` or `ai.models.reset`.

- **Provider** fills the address with a provider's OpenAI-compatible endpoint: Anthropic (Claude) `https://api.anthropic.com/v1/`, OpenAI `https://api.openai.com/v1`, OpenRouter `https://openrouter.ai/api/v1`, Google Gemini `https://generativelanguage.googleapis.com/v1beta/openai/`, Mistral `https://api.mistral.ai/v1`, Groq `https://api.groq.com/openai/v1`, Together AI `https://api.together.ai/v1`, DeepSeek `https://api.deepseek.com` or xAI `https://api.x.ai/v1`. **Custom** takes any address. **Model** lists popular models of the chosen provider (OpenRouter's carry the provider prefix, such as `anthropic/claude-sonnet-5.5`); **Custom** takes any model id. The lists live in `ui/src/features/settings/admin/aiProviders.ts`.
- Every address saved here is spoken to as an OpenAI-compatible server, also when Helm sets `provider: anthropic` (which keeps working from Helm). With such a config, the page starts at Anthropic's OpenAI-compatible address.
- A save applies to the next model call of every AI feature (Explain more, Describe it and its suggestions, Ask AI, the admin's question) and of the coding agents' endpoint, on every gateway replica, without a restart. The provider self-test runs again for the new settings. Agent apps already running keep the model mode they started with until they restart; their requests go to the new model at once.
- The key is write-only. It is stored in the database encrypted (Tink AEAD with the gateway's sessions key, from the Secret `javo-sessions-key`, bound to this use), never logged and never returned: the page shows only its last four characters. Leave the field empty to keep it while changing the rest; **Remove key** deletes it. A stored key stays with the server it was saved for: an address with another scheme, host or port is saved only with a key pasted for it, or after **Remove key**. A gateway without `--sessions-key-secret` makes a key at each start, so a saved key has to be saved again after a restart.
- The key from `ai.apiKeySecret` is sent only to the server set in Helm (same scheme, host and port; an empty `ai.baseURL` is the provider's own API, `api.anthropic.com` or `api.openai.com`). So with `provider: anthropic` in Helm, saving `https://api.anthropic.com/v1/` keeps using the Helm key. Saving another server without a key sends no key (fine for a server that needs none).
- The address must be `https` and may not name a link-local or cloud metadata address (such as 169.254.169.254 or metadata.google.internal); the gateway also refuses to connect to one, whatever a name resolves to. A plain `http` server inside the cluster stays a Helm setting. The model is at most 200 characters and the key at most 4096.
- Each save and reset is on the audit log (`GET /api/admin/audit`, actions `ai.settings.update` and `ai.settings.reset`) with who made it and which fields changed, never the key.
- Members see only **Settings > Model**: a line naming the model you set or, where you allow more than one, the **Default model** their new chats start on, which names yours as the platform default.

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
      appTools: deferred # hidden, deferred or direct: see below
      skills: {}         # skills for everyone, see below
      template: pi       # what Build with pi starts
      maxRequestBytes: 8388608
      limits: {}         # token limits per model, see below
```

- The gateway serves `/api/ai/openai/v1/chat/completions` (streamed answers too) and `/api/ai/openai/v1/models`. Only the own API token of an app whose template sets `agentModel`, or of an app with [model access](#apps-that-call-the-model), may call it: not personal tokens, not other apps, not the browser. It forwards with the key from `ai.apiKeySecret`, which never enters a pod, on the agent model. Only the OpenAI chat completions fields an agent needs go to the provider (messages, model, stream, sampling, stop, tools, tool_choice, response_format, seed, user and the output limit); others, such as `n` or a provider's routing and plugin fields, are dropped. The output limit is at most 32000 tokens, and 32000 when the request names none. `/models` also gives each model's context window and longest answer (`context_length`, `top_provider.max_completion_tokens`) when the provider's own list says them, as OpenRouter's does, and a llama.cpp server's own window (`meta.n_ctx`, the size it refuses a longer request at); the pi template reads them when the app starts, so pi sizes its answers and compacts a long conversation by the model's real window. Taking the template away from the app's owner takes the endpoint and the deploy rights away from the app at once. `dailyTokensPerUser` does not apply to it: cap the spend at the provider (such as a credit limit on the OpenRouter key). Prompts and answers are never logged; each call logs the person, the model and the token counts.
- While the agent model is on, New app's **Describe it** box suggests whole descriptions as the person types (after a short pause, from three characters), like a search box. Each suggestion call goes to the agent model with the person's templates and the names at the top of their home folder (names only, at most 40, never file contents), asks for a short answer (at most 600 output tokens) and waits at most 10 seconds. Unlike the agent's own calls, it counts against `dailyTokensPerUser`. A model that fails or an allowance that is used up shows no suggestions. Characters a person cannot see (zero-width, bidirectional, tag and other format or control characters) are taken out of each suggestion and of the first prompt an agent gets. The typed text is never logged; each call logs one `ai.call` line with `feature=suggest`, the person and the token counts.
- List in `imageModels` the agent models that take images, such as `anthropic/claude-sonnet-5.5`. The chat then shows such a model up to 4 images of a message, of at most 5 MiB each; pi resizes each to at most 1568 pixels a side and 1 MiB. Other models, and a person's own model, get the files by path, and the composer says so. A conversation's images go to the model with every message, so they count toward `maxRequestBytes`: when a message's images would not fit, the chat says to start a new one. Pi's `read` tool also shows such a model an image file it opens. A model wrongly listed gets images it cannot read, and its provider's error shows in the reply. A change applies when an agent app restarts.
- `appTools` is how the chat and pi reach Tapas's own read tools of the person's apps and jobs on Tapas's MCP server, already connected in every coding-agent app as the server `tapas` with the person's access: list apps, an app, its diagnosis, its events and logs, shared apps, list jobs, a job. `deferred` (the default) names them in a line of pi's system prompt and finds them with pi's `tool_search` when needed, about 25 tokens on every request. The tools of connected accounts are always found this way, whatever is set here. `direct` declares the eight tools on every request, about 800 tokens more, so the agent calls them at once. `hidden` leaves them out: the agent reads the same with `javo-api` in its shell. Writes are never among them: a change is always a plan the person approves. A person may set their own way (see [Chat](/using/chat/#apps-and-jobs-in-the-chat)). A change applies when an agent app restarts.
- `skills` gives everyone's coding agents (the chat, pi, Claude Code) skills beside the ones Tapas ships (`demo-video`), without a new image: the text of a `SKILL.md` by the skill's name. It must start with front matter that has the same `name` and a `description`, and all of them together hold at most 48 KiB; anything else is refused when Tapas starts. The name of a shipped skill replaces its instructions and keeps its other files, and an empty text turns it off. A person's own skill of the same name wins. The text is in the pod's definition, so put no secret in it. A chat gets a change once nobody has used it for about ten minutes, other agent apps when they restart. Skills made of several files, and `javo local` and `executor: process`, are not covered.

  ```yaml
  agent:
    skills:
      house-style: |
        ---
        name: house-style
        description: How we write. Use for any text other people read.
        ---
        Write short sentences.
      demo-video: ""   # turns the shipped skill off
  ```

- Where the provider's model list does not say a model's window, or says the wrong one (a gateway that lists no limits, or a llama.cpp router, which lists the window the model was trained with), set it in `ai.agent.limits`:

  ```yaml
  agent:
    limits:
      local/qwen3: {contextWindow: 65536, maxOutput: 8192}
  ```

  Both fields are optional, from 1 to 10000000 tokens, and `maxOutput` is at most `contextWindow`. A value set here is used in place of the provider's. A model whose window neither says is given a window of a million tokens, the last resort: pi then does not compact a long conversation on its own, only after the provider refuses a request as too long, and when that recovery fails the person sees the provider's error. So set the window of every agent model your provider does not list.
- `provider: anthropic` does not serve agents: requests pass through in the OpenAI format. Use an OpenAI-compatible endpoint (OpenRouter serves Anthropic models).
- pi asks an Anthropic model (an id that starts with `anthropic/`, as OpenRouter names them) to cache its prompt: it marks the system prompt, the last tool and the last message with `cache_control`, without which Anthropic caches nothing. Other models, such as Kimi, cache on their own and get no marks. The gateway passes the marks on unchanged; a model gateway of your own between Tapas and the provider must pass them on too, or Anthropic models never read from the cache.
- Without an agent model, each person may store their own OpenAI-compatible address, model and key in **Settings > Model**. The key is sealed like a secret (`JAVO_AGENT_KEY`), shown again only by its last four characters, kept only while the address stays on the same server (another scheme, host or port needs the key again), and given only to that person's coding-agent apps, which are never shared (a template with `agentModel` needs `maxSharing: Private`). In a coding-agent app (a template of category `agents`) neither this key nor the app's API token is in the agent's container: a helper sidecar of the app (`javo agent-helper`) holds them, and the agent's model calls (to `http://127.0.0.1:7690/model`) and `javo-api` calls (on the socket `/run/javo-agent/api.sock`) go through it, which adds the key or the token and reaches only the model's address, and the Tapas API, its MCP endpoint included (`http://127.0.0.1:7690/mcp`, which Claude Code finds in `JAVO_MCP_URL`, set only while `mcp.enabled` is on), where the agent reaches its owner's connectors and, with Frames on, the organization's [Frames](/admin/frames/). On every start the pi template rewrites the `javo` provider in pi's `models.json` and drops any other provider's or stored credential's reference to `JAVO_AGENT_KEY`, so a planted file cannot send the key to another server; other providers the person added are kept. With neither, pi asks the person to sign in (`/login`). A change applies when the agent app restarts.
- A coding agent's app token (templates with `agentDeploy`) may create, change and restart its owner's apps and jobs, delete jobs, and stop an app only its owner can open, when they hold no secret, API token, Nebi token or model key, and set such an app's card picture where [thumbnails](/admin/thumbnails/) are on. Secrets, API access, sharing and anything on an app or job that holds a secret are refused; the agent asks the person or proposes a plan. Deleting an app, and stopping one others can open, wait for the person as a plan; [some plans are made at once](/using/chat/#what-pi-does-without-asking).

The chat template (`chat`) gets the model the same way as the pi template, with the same helper sidecar. See [How chat reaches pi](/architecture/#how-chat-reaches-pi).

Home is a [chat with pi](/using/chat/) for everyone who may use the chat template, on by default. Home creates a person's chat app on their first message; the template is `hidden`, so it is not offered in New app or the template list. Limit who chats with the template's allowed users and groups, or turn chat off for everyone, which makes Home the Apps page. `GET /api/chat/status` then answers `enabled: false`, and every other `/api/chat` route answers 404:

```yaml
config:
  chat:
    enabled: false
```

A template of your own sets `hidden: true` the same way, to keep it out of New app while apps can still be created from it.

What chat needs from you:

- **A model.** Set the agent model (`ai.agent`), or leave it to each person's own key in **Settings > Model**. With neither, Home says pi needs a model and links there.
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

## Per-person model access

By default every AI call uses the one key in `ai.apiKeySecret`, so the provider bill is one number. Person mode (`ai.identity: person`) gives each person their own access through the [llm-serving pack](https://github.com/nebari-dev/llm-serving-pack): every model call goes out with a token for that person, the pack tags it with who, what and where, and the pack can enforce a monthly spend limit per person. Shared mode stays the default and behaves as before.

What changes for people:

- **Models.** Each person sees and uses only the models the pack's key manager lists for them (`GET /api/models`, from their Keycloak groups). The list replaces `ai.agent.models`. Chat and coding agents offer those models, and a request for any other model is refused with 403.
- **Spend.** The pack counts every call a person makes, from every surface (chat, apps, jobs, platform features), against their monthly limit. A person over their limit gets a clear message and the call is not made. Once a person reaches their limit, chat shows their spend, the limit and when it resets; nothing shows a person their spend before that. A person an admin blocked, or a provider outage, shows its reason in chat.
- **Sign-in.** A person with no usable stored sign-in, or whose AI access an admin turned off, gets "Your AI access is off. Sign in again to turn it back on." or a message saying an admin turned it off.
- **Agent access covers all AI.** In person mode the agent access switch (the person's own, in **Settings > Acting for you**, and the admin's switch for a person in **Admin > Agents** under **AI access**) means no AI acts under that person's identity: no Frames, no agents, no chat and no platform features such as Explain more or Ask AI. In shared mode it governs the broker's tokens only, so Frames calls and agents acting for the person stop, and chat and the platform features keep using the shared key.

What person mode turns off:

- `ai.dailyTokensPerUser` is ignored. The pack's spend limit replaces it.
- The admin's key and people's own keys (**Settings > Model**) are never sent. In **Admin > Models** an admin can change only the model; the address stays `ai.baseURL` and no key can be saved.
- `ai.agent.models` is ignored in favour of each person's list.
- There is no provider self-test at start: there is no key to test and no person to call as.

### What you need first

Do not turn person mode on until these are in place. Each is in the pack or in Keycloak, not in Tapas:

- The llm-serving pack with its key manager and an OpenAI-compatible endpoint that accepts person tokens. `ai.baseURL` is that endpoint's internal address (the gateway's `llm-internal.<domain>` listener).
- A Keycloak audience for the model endpoint, set up as in [Agent tokens](/admin/agent-tokens/#set-up-keycloak): a client for the audience, an optional audience scope on Tapas's client, and a service in `agentTokens.services` whose `scope` includes it. The key manager must accept the same audience, because Tapas uses this one service for both the model endpoint and the key manager.
- `agentTokens.enabled: true` and every Tapas user in a model group in the pack, so each has at least one model.
- `keyManager.keycloak.pinClientAudience: true` in the pack, which needs the pack's frontend on. Without it the key manager accepts any valid token in the realm, `/api/keys` included, so a person's token could mint permanent API keys.
- For limits and for splitting spend by surface and agent: `usage.enabled: true` with an OpenMeter, and `openmeter.meters.tagDimensions: true`. `tagDimensions` is one way: turning it back off leaves OpenMeter's API unable to start until each meter's old grouping is restored by hand. Read the pack's "Meters on upgrade" section in its Usage docs before the upgrade.
- Tapas's own Keycloak client in the pack's `auth.trustedClients`, with the model audience, so the pack believes the usage tags Tapas sets.
- The pack's access log carrying the five usage fields (`auth_client`, `auth_audience`, `usage_surface`, `usage_agent`, `usage_instance`), so spend can be split by surface and agent (this also needs `usage.enabled` and `tagDimensions`, above).

### Configure it

```yaml
config:
  agentTokens:
    enabled: true
    services:
      - name: llm
        audience: llm                          # the model audience client id
        scope: openid email llm-audience
        minTokenScope: read-write
  ai:
    enabled: true
    provider: openai                           # required in person mode
    baseURL: https://llm-internal.example.com/v1   # placeholder: the pack's internal endpoint
    model: claude-sonnet-5-5                   # platform AI features, see below
    agent:
      imageModels: [anthropic/claude-opus-5.5]   # placeholder: the models in the pack that take images
    identity: person
    person:
      service: llm                             # the agentTokens.services entry above
      keyManagerURL: http://nebari-llm-serving-key-manager.nebari-llm-serving-system.svc:8080   # placeholder: <fullname>-key-manager in the pack's namespace, port 8080
      hiddenModels: []                         # exact ids never offered, such as an embeddings model
```

The config does not load, naming the key, when `ai.provider` is not `openai`, `ai.baseURL` is empty, `agentTokens.enabled` is false, no `agentTokens.services` entry is named by `ai.person.service`, or `ai.person.keyManagerURL` is not an http or https address with a host, or carries a user name, password, query or fragment.

- `ai.person.hiddenModels` lists exact model ids (no case folding) that are never offered in chat or to agents and never picked as a default, even when the pack lists them for the person. A request that names one is refused with 403.
- The platform's AI features (Explain more, Describe it, Ask AI and the admin's question) use the coding agents' model (`ai.agent.model`, else `ai.model`), or `ai.model` when `ai.agent.enabled` is false. If that model is not in the person's list, their first listed model is used. Coding agents and chat follow `ai.agent.enabled`: with it false, agent status and agent pods are in `login` mode (no model).
- A person with no allowed model (an empty list, or every id hidden) is in `login` mode too.
- The key manager does not say which models take images, so list them in `ai.agent.imageModels`, such as `anthropic/claude-opus-5.5`. Those of a person's models on that list see a message's images in chat, as in shared mode; with the list empty no model sees images. A chat app gets a change when it restarts.
- The pack's model list for a person is read from the key manager and kept for a short time. On a person's first sign-in, a chat pod that is already starting may miss their list. Pods that were running when you switched person mode on keep their old settings. Restart those apps after the first sign-in or after the switch.

### Limits

Limits live in the pack, not in Tapas. Tapas shows them and, for admins, edits them through the pack's limits API with the admin's own token, so the pack decides who may.

- Turn limits on in the pack with `limits.enabled: true`. Off (the default), no limit is enforced and Tapas shows no limit.
- A limit is a dollar amount per calendar month (UTC). A person's limit is their own entry, else the highest limit among their groups, else the default, else no limit. A limit of 0 allows nothing.
- When a call is refused for being over the limit, the person gets a message saying so. Chat also shows their spend, limit and reset date.
- Admins manage limits under **Admin > Limits**, shown only in person mode and only when they are in the pack's limits admin group (`llm-usage-admins` by default, `limits.adminGroups` in the pack). Otherwise the pack's refusal is shown. Only a browser session can change limits: no API token can.
- A 404 from the pack on the limits routes reads as "limits off". That is also what you see when `ai.person.keyManagerURL` has a wrong path, so check it when limits do not appear after you turned them on.
- A 401 from the pack on the admin limits routes shows as a 503 and a logged warning, `ai.limits_unavailable`, carrying the status. With `keyManager.keycloak.pinClientAudience: true` set, the usual cause is Tapas's client missing from the pack's `auth.trustedClients`; without the pin the key manager does not check the audience, so a 401 means something else.

### Roll it out in this order

1. Upgrade the pack with limits still off: turn on `usage.enabled`, `openmeter.meters.tagDimensions` and `keyManager.keycloak.pinClientAudience`, and add the five usage fields to its access log.
2. In Keycloak, add the model audience client and scope, and add Tapas's client with that audience to the pack's `auth.trustedClients`.
3. Check every Tapas user is in a model group in the pack.
4. Turn on person mode in Tapas. Restart chat and agent apps that were running, and again after each person's first sign-in if their chat missed the model list.
5. Count the pack's live API keys that have no creator subject (keys minted before the pack recorded one):

   ```bash
   kubectl get configmap -A -l llm.nebari.dev/model-name -o json | jq '[.items[]
     | select(.metadata.name | endswith("-api-key-metadata")) | (.data // {}) | to_entries[] | .value | fromjson
     | select(.revokedAt == null and (.creatorSubject // "") == "") | .creator]'
   ```

   The pack matches such a key's spend to its creator by username. If the creator has never signed in to the key manager or Tapas, it matches no one, and no person's limit applies to the key. If the list is not empty, ask each creator listed to mint a new key and revoke the old one.
6. Turn on `limits.enabled: true` in the pack, never before step 4. With no entries stored, nobody has a limit yet.
7. Give each service subject (such as mem0's client) its own entry, then set the default and group limits, in the **Limits** section or through the pack's limits API. Spend from earlier in the month counts as soon as a limit applies.

Never turn limits on while Tapas is still on the shared key. Every call then belongs to the key's owner, whose limit would cut everyone off.

### Memory

With [memory](/admin/memory/) on, mem0 calls its model with its own service token, not the person's. That spend is billed to mem0's subject and does not count against the person's limit; give mem0 its own entry in step 7 above. Carrying the person's identity through mem0 is a follow-up.

## Apps that call the model

A regular app (a form, an approvals flow, a dashboard) can call the same endpoint with its own token, to run an AI step without a model server or a key of its own. Three switches must all be on:

```yaml
config:
  ai:
    agent:
      apps: true   # the platform switch; default false
```

- The template sets `modelAccess: true`. Every shipped web app and dashboard template whose app runs a server program of its own sets it; a site built and served as files, notebooks and editors, coding agents and jobs do not. It neither gives apps API access nor needs any, so it works with every `maxApiAccess`. Leave it off on templates whose apps should never spend on the model; a deployment that wants none of it leaves `apps` off.
- The app's owner turns **Model access** on for the app on its page, or with `PUT /api/workspaces/{name}/model-access`. Only the owner may turn it on, in the browser or with a personal token, never with an app's own token (not even a coding agent's the owner trusts); anyone who may manage the app, an admin included, may turn it off. While it is on, an app's own token (a trusted coding agent's too) cannot share the app with more people; the owner does that in the browser or with a personal token. The app needs no API access: with **None** it gets a token that can call the model and nothing else, and restarts once to get it or lose it. An app that has API access calls the model with the token it has.
- The app calls `$JAVO_URL/api/ai/openai/v1/chat/completions` (and `/models`) with `JAVO_TOKEN`, as any OpenAI client does with that base URL. It gets the same models, request size cap, output cap and audit line as a coding agent, and the key stays in the gateway. The `ai.call` line names the owner (`user`) and the app (`app`, its namespace and object name).
- One app may make 30 calls at once and then one every 2 seconds, whoever uses it; more are answered `429` with `Retry-After`. The platform sees the app, not its visitors, so the limit is for all of them together. It is there so that a loop or a crowd cannot empty the owner's budget. Each gateway replica counts on its own.
- The calls are the owner's, whoever uses the app: a shared app's visitors spend as its owner. The app page says so. A public app (anyone with the link) gets no model access, also when it is made public after the switch was turned on. In shared mode all of it is spent on the key above, so cap it at the provider. In [person mode](#per-person-model-access) each call goes out with the owner's own token, tagged surface `app` and the app as instance, from the owner's model list, and counts against the owner's spend limit. None of the owner's memories are added to an app's calls, and nothing is learned from them.
- Turning any switch off stops the app's next call. Only an app without API access restarts, when its own switch changes.
- After an upgrade, apps that already had model access keep their Read and write API access, their token and their running program. A switch that was already on counts as the owner's approval: an app whose model calls were refused because its API access was not Read and write [can make them after the upgrade](/admin/upgrades/#defaults-that-changed). To narrow one to the model alone, its owner sets its API access to **None** on its page.

## Agents that act without asking

```yaml
config:
  agents:
    allowTrusted: true   # the default; false refuses it everywhere
```

On a coding agent's app page (an agent with read-write API access), its owner can turn on **Let it act without asking** for 1 to 24 hours (8 by default). Until then the agent's own token may do whatever the owner may do with a read-write token, directly: start, stop and delete apps, attach the owner's secrets, share apps. It never acts as an admin, even for an admin, and like every token it still cannot approve or reject plans, make API tokens or change this switch. Only the owner can turn it on, signed in in the browser; no API token can. It ends by itself and the agent asks again at once; the app does not restart.

The risk is the agent's: a web page, file or package that tricks it can then act as its owner. Set `allowTrusted: false` to refuse it, or switch it off in **Admin > Agents** (platform admins): no one can turn it on and every agent acting without asking goes back to asking at once. Turning it on or off, its end, and every change the agent makes while it is on are on the audit log; those changes name the agent's app (`app:<app>`, via `trusted`) as the actor.

## MCP for coding agents

```yaml
config:
  mcp:
    enabled: true      # the default
    publicURL: https://javo.example.com   # for approve links; empty: https://<urls.uiHost>
```

Agents reach `/mcp` with a personal API token. They can read and propose changes; a person approves every change made with such a token in the browser.
