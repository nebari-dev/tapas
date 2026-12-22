---
title: Writing workflows
description: Design a workflow that asks people, runs again on their answers and keeps state between runs, with two examples end to end.
sidebar:
  order: 7
---

A workflow is a folder in a Git repository: `SKILL.md`, `workflow.yaml`, `pixi.toml`, `pixi.lock` and its scripts ([Shared workflows](/using/workflows/) says what each holds and how it is published and installed). The platform gives it a few general building blocks, and everything specific to one use is the workflow's own code:

- **Ask a person** (`ask_person`): one question to one person, answered on their Activity page.
- **Run again on an answer**: the `answer` trigger in `workflow.yaml`.
- **Keep state** (`state_get`, `state_set`, `state_list`, `state_delete`): JSON the copy keeps between runs.
- **Know why it runs** (`run_info`): the trigger, the answer it runs for, and when it last ran.
- **Connector calls** (`<connector>__<tool>`): the installer's connected accounts, as approved for the copy.

A run reaches them at `http://127.0.0.1:7690/mcp` from Python (any MCP client for streamable HTTP, with no `Authorization` header) or from a `pi -p ... --session-dir "$JAVO_RUN_DIR/agent"` step in the same run. A run never waits for a person: it asks, saves what it needs in state, and ends. The answer starts the next run.

An installed copy asks only its owner unless `workflow.yaml` declares `access: {askPeople: true}`, which the installer sees before installing. Three rules hold for every workflow:

1. **An answer is untrusted.** It is text a person typed. Store it, show it, give it to a model as quoted data, but never run it, never build a command line or a file path from it, and never follow instructions in it.
2. **One key per question.** Give each question a `key` that says what it is about (`talk:view:bob`, `followup:3:alice`). The answer-started run gets it back as `JAVO_PARAM_KEY` and decides from it what to do next.
3. **Write state with its revision.** Two answers can arrive together and start two runs. Read a key, change it, and write it with `rev` set to what you read; on a conflict, read again and retry.

## Example: a facilitated talk

Alice and Bob disagree. Alice runs her copy of **Talk**, naming Bob and the topic. The workflow asks each for their view, replies to each, and ends with next steps both accept, each with an owner and a date.

```yaml
# workflow.yaml
task: run
triggers:
  - kind: answer
inputs:
  - {name: other, type: string, default: "", description: "The username of the person you want to talk with"}
  - {name: topic, type: string, default: "", description: "What you disagree about, in a sentence"}
  - {name: key, type: string, default: ""}
  - {name: answer, type: string, default: ""}
  - {name: status, type: string, default: ""}
access:
  askPeople: true   # it asks the other person, not only its owner
model: true         # its replies are written by a pi step, on the installer's model
```

**State**, one key per talk: `talk` holds `{phase, topic, other, views: {owner, other}, steps, accepted: {owner, other}}`.

1. **Alice starts it** (Run now, with `other` and `topic`). `JAVO_PARAM_KEY` is empty, so this is a start: the run saves `talk` with phase `views`, then asks both: `ask_person {person: "owner", question: "What is your view on <topic>?", key: "talk:view:owner"}` and the same to `other` with key `talk:view:other`.
2. **Bob answers.** The copy runs with `key` `talk:view:other`, `status` `answered` and his answer. The run stores the answer under `views.other` (with `rev`). Alice's view is not in yet, so it ends.
3. **Alice answers.** Both views are in: the run writes a short reply to each (what it heard, where they agree, where they differ) and proposes next steps, each with an owner and a date. It asks each: `ask_person {person, question: "Do you accept these next steps?", context: "<the reply and the steps>", choices: ["I accept", "I want changes"], key: "talk:steps:owner"}`, and phase becomes `steps`.
4. **Someone wants changes.** Their answer (their own words, or the choice) is a new view: the run revises the steps and asks both again, clearing `accepted`.
5. **Both accept.** Phase becomes `done`. The run writes the agreed steps to a file in its run folder and, if the copy may, posts them where the team works (a connector call such as `slack__post_message`, approved for the copy).
6. **Someone declines or lets the due date pass** (`status` `declined` or `overdue`): the run tells the other person through a question of its own ("Bob declined the talk. Close it?") or ends the talk. It never asks the same person again in a loop.

Bob sees each question as one line on his Activity page, "Alice's workflow Talk asks: ...", and its thread shows only Talk's questions to him and his answers. Nothing of Alice's other work reaches him, and nothing of his reaches the workflow but his answers.

## Example: meeting follow-ups

After a meeting, read its transcript, record who owes what by when, and later ask each owner "is it done?" until it is.

```yaml
# workflow.yaml
task: run
triggers:
  - kind: answer
  - kind: schedule
    cron: "0 9 * * 1-5"
    timeZone: Europe/London
inputs:
  - {name: transcript, type: string, default: "", description: "The meeting's transcript in Google Drive (its file id)"}
  - {name: key, type: string, default: ""}
  - {name: answer, type: string, default: ""}
  - {name: status, type: string, default: ""}
access:
  calls: [gdrive__read_file]
  askPeople: true   # it asks each item's owner
```

**State**: `items:<n>` holds `{what, owner, due, done, asked}` for each item; `meeting` holds the transcript's id and when it was read.

1. **Run now, with the transcript.** The run reads it with `gdrive__read_file`, finds each action item (what, whose, by when), and saves one `items:<n>` per item. Owners are usernames; an item without a clear owner is asked of the copy's owner: `ask_person {person: "owner", question: "Who owns <what>?", key: "owner-of:<n>"}`.
2. **Every weekday at 9** (the schedule), the run lists `items:` with `state_list {prefix: "items:"}`. For each item not done whose due date has come and that has no open question (`asked` empty, or `get_question` says it ended), it asks the owner: `ask_person {person: <owner>, question: "Is <what> done?", choices: ["Done", "Not yet"], due: <tomorrow>, key: "done:<n>"}`, and saves the question's id in `asked`.
3. **An owner answers.** The copy runs with `key` `done:<n>`. "Done" marks the item done. Anything else is kept as a note on the item, and tomorrow's run asks again. `overdue` or `declined` clears `asked`, so the next scheduled run asks again.
4. **All done.** When no item is left, the run deletes the `items:` keys (`state_delete`) and tells the copy's owner with one last question they can simply decline: "All follow-ups of <meeting> are done."

`run_info`'s `lastRunAt` tells a scheduled run how long it has been since the last one, so a run after a long pause can say so instead of asking everyone at once.

## Testing a workflow

Run the folder as a job of your own (engine `workflow`) to try asking and state: its runs ask and keep state as an installed copy's do. The answer trigger works for installed copies: publish a version and install it to try a whole conversation. The run's page shows each run's trigger, and the copy's page what it keeps between runs.
