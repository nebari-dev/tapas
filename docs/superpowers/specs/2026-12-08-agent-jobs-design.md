# Scheduled agent runs: model access and headless agent runs in jobs

**Date:** 2026-12-08
**Issue:** nebari-dev/tapas#133. Builds on #132 (`2026-12-08-job-connector-grants-design.md`), whose helper sidecar, job token, run header and grant it reuses.

## Intent

A person asks their coding agent for "every Monday at 8am, read my GitHub and email me my focus areas for the week". The agent makes a job whose run is a headless pi run with that prompt. It proposes one plan that covers:
- the prompt,
- the working folder,
- the skills,
- the per-run caps,
- the use of the platform model, and
- the connector tools the run may call.

The person approves the plan once. Every Monday the run asks the platform model through the gateway and calls only the granted tools. Its transcript, connector calls and token use show in the run history.

## Answers to the issue's open questions

**Model access for jobs: platform model only.** A job's model calls go to the gateway's agent model endpoint (`/api/ai/openai/v1`). They go through the helper sidecar of #132 and carry the job's helper token and the run header. So the gateway counts the spend and enforces the caps, and the key never enters the pod.
- The owner's own key is out of scope for jobs. A job cannot be held to a cap that the gateway does not see.
- A job may use the model only while it has an approved agent block (below), and only while the admin has an agent model configured.
- Otherwise the run fails with reason `AgentModelUnavailable`.

**Headless agent runs: a new engine, `agent`, on a new job template, `jobs-agent`.**
- The template runs the `agents` pixi environment, which has pi.
- The run sets pi up with `pi-setup.mjs`, as the pi app does, and points it at the helper's `/model` and `/mcp`.
- It then runs pi once, non-interactively, with the saved prompt, in the saved folder.
- The job's spec gains `agent: {prompt, folder, skills, maxTokens}`:
  - `prompt`: up to 8000 characters.
  - `folder`: relative to the home folder; empty means the home folder.
  - `skills`: up to 16 paths of skill files, relative to the home folder, handed to pi.
  - `maxTokens`: the run's token cap.

**How they are fixed and approved.** The agent block counts as a credential the job holds, like a secret or a connector grant (#132 G2). Only these can set it:
- the owner, in the create body or with `PUT /api/jobs/{name}/agent`, or
- an approved plan `set-job-agent`.

The plan carries the agent block and, optionally, the connector grant. So one approval covers the prompt, folder, skill paths, caps, model use and connector tools. It pins the job's version as `grant-job-connectors` does: a job changed after the plan was asked is refused at apply.

Once the job holds the block, a coding agent can no longer change the job; it must ask its person. *Limitation, stated plainly:* the approval pins the prompt and the paths, not the contents of the files in the home folder. A script job has the same limit today. Whoever can write the home can change a skill file.

**Cost and limits.**
- *Token cap per run.* The gateway counts each run's tokens, input and output, in `job_run_model_usage`.
- Before forwarding a request, it estimates the request's input (one token per three bytes of every field it sends, and a fixed 1000 tokens for each image mention), lowers the request's `max_tokens` to what is left after that, and holds the estimate plus that output of the cap in one conditional update. A request that does not fit is refused. Requests sent at once therefore share the cap.
- When the request ends it is charged what the provider reported. An exchange that did not go to its end (the caller hung up before or during the answer) or came without usage is charged the larger of what was reported and everything it held, never nothing.
- The default cap is 200,000 tokens; the most is 2,000,000.
- A refused request is an OpenAI-shaped error, so pi stops and the run fails with reason `AgentTokenCapReached`.
- *Time cap.* This is the run's timeout. For an agent job without one it defaults to 30 minutes.
- *Spend in run history.* Each run shows requests, input tokens and output tokens. Money is not shown, because the gateway has no prices.

**Varying behaviour.** The agent can do different things on each run, but only through:
- the platform model, and
- the tools its grant names (#132).

Its token reaches no Tapas API route, cannot propose plans, and is refused every Tapas MCP tool. Org connector policy applies to every call, with `input.job`, `input.run` and `input.grant` set.

**Observability.** The runner saves two files in the run folder, and both show as the run's outputs:
- `transcript.jsonl`: pi's JSON event stream.
- `summary.md`: the agent's final answer.

The run history also shows the connector calls (#132) and the model usage above. The run log has pi's stderr.

## Not in this change

- The owner's own model key for jobs.
- Approving a call in the middle of a run.
- Prices and money caps.
- Pinning the contents of skill files.
