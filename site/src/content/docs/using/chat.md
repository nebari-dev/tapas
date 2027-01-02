---
title: Chat
description: Home is a chat with pi, the coding agent. Ask it to build or explain something, watch the reply stream in, and stop it any time.
sidebar:
  order: 1
---

Home is a chat with pi, the same coding agent as the pi coding agent app, with the same model. The app calls it the chat and never names pi, so people who do not know pi are not left wondering what it is. Type what you want built or explained and press Enter. Shift+Enter starts a new line.

- The first message opens the conversation at its own address (`/chat/<id>`), so reloading the page or going back keeps it.
- The reply streams in: pi's text, and under **Working…** each tool call it makes as a row you can open to see what it sent and what came back. All of its reasoning is one **Thought** row; open it to read. Pi is asked to say nothing between steps and to answer with the result in a few sentences. When a reply made or changed an app, the app is last, under the answer, as a card with its status and an **Open** button; an app that is not running has **View app** instead, which goes to its page.
- A call to a connector names the service and the action, with the service's logo, and says whether it reads or writes.
- A change pi asks to make through Tapas or a connector waits for you, unless it is one [pi makes without asking](#what-pi-does-without-asking): the chat shows the same card as **Activity**, and you approve or decline it there. When you decide on the card, the chat tells pi what you decided, and pi goes on. A decision made on the Activity page or in another tab shows on the card too, but pi isn't told: send a message to go on. If pi stops waiting before you decide (you stop its reply, for example), the request is withdrawn and can't be approved; ask pi again.
- With two or more routine requests waiting (connector calls not marked as impossible to undo), **Approve N routine requests** at the top of **Activity** lists them with what each one sends and, once you confirm, approves each one in turn; a request that arrives while the list is open is not added to it. A message or email approved this way is sent as shown and cannot be called back. Anything else, such as giving an app a secret or a call that cannot be undone, is still decided on its own card.
- A call the platform's policy blocked says so, with the policy's reason, apart from calls that failed. Asking again gets the same answer: change the request, or ask an admin about the policy.
- While a reply streams the box is locked, and its button stops pi. Stop ends the reply where it is.
- **New chat** in the header goes back to an empty Home. The header also shows the open conversation's title, the start of its first message.
- **Conversations** in the header lists your past conversations, the most recent first. Pick one to reopen it where you left off.
- Reloading the page while a reply streams, or losing the connection, does not lose the reply: pi goes on, and the chat shows what pi wrote so far and follows the rest.
- **Build with Pi**, beside the empty box, takes what you typed and starts a pi coding agent app instead, so you can watch pi work in a terminal. It is also in New app and the search palette.

## What pi does without asking

Tapas decides this from what the change is and whom it affects, never from what pi says about it. The same list holds for every coding agent app of yours (the chat, pi, Claude Code).

| Just happens, and pi tells you | Asks you first |
|---|---|
| Create an app | Delete an app |
| Put a change to an app of yours live, when the app holds no secret and no access to Tapas as you | The same for an app that does, and an editor's draft |
| Start, restart or resize an app | Stop an app other people can open |
| Stop an app only you can open | Give an app one of your secrets, or take one away |
| Add or move an event on your main calendar with only you in it | Add, move or cancel a meeting with other people in it; cancel any event |
| Save a new draft of an email or a Slack message | Send either |
| | Anything else through a connector, such as a change on GitHub or sharing a Drive file |

- Anything not on the left asks, and so does anything Tapas cannot tell. Before an event is moved, Tapas looks up who is in it; when it cannot, or someone else organizes it, it asks.
- Sharing an app and giving it access to Tapas as you are not things pi can ask for: you do them on the app's page.
- An admin's [connector policy](/admin/connector-policy/) still wins: a call it denies is not made, and one it wants approved asks.
- When a connector itself wants your confirmation, you are asked.
- What was done this way shows on **Activity** as done, and in the audit log.
- An agent on your computer, a job, or an app that is not a coding agent asks for every change, as before.

## A video of how something works

Ask in plain words, here or in Slack: "show me how approvals work in a video". It works for a feature, an app of yours, a workflow or an idea. Pi finds out how the thing works, writes a short film of drawn screens with a spoken line for each step, looks at the pictures, and gives you an MP4 (1920x1080, about 30 seconds, 60 at most). In Slack it is posted under the answer; ask to show it to the channel, and you get the post on a card and press Post.

- The film is made in a job of yours, not in the chat, and the job is deleted when it is done. The first video takes longer.
- It looks plain. Attach a logo, or name a colour or a dark look, and pi uses it.
- The voice speaks English. In another language, pi makes the film without a voice.
- The film's page stays in your home folder, in `videos/<name>` of the folder pi works in, so you can ask for changes.

## Skills

A skill is a folder with a `SKILL.md`, instructions pi reads when a request fits them. Everyone has the platform's, such as `demo-video`, and the ones your admin added. Your own go in `~/.pi/agent/skills/<name>/SKILL.md` (for Claude Code, `~/.claude/skills`); one with the name of a shared skill takes its place for you. The chat, pi and Claude Code read them. When pi answers in the open in a Slack channel, it has none.

## Commands

Type `/` at the start of a message to see the commands you can run. The list narrows as you type. Use Up and Down to choose, Enter or Tab to pick, and Escape to close it.

- `/new` starts a new chat. `/clear` does the same.
- `/compact [instructions]` summarizes the conversation so far, so pi has room to go on. Add instructions to say what the summary should keep, such as `/compact keep the API design`.
- `/name <title>` renames the conversation. The sidebar and the header show the new title.
- `/model <model>` picks the model that answers in this chat from your next message, where your admin allows more than one. Your other chats keep theirs. New chats start on your default, which you set in **Settings > Model**. After `/model` and a space, the list shows the models.
- `/remember <what>` saves something to your memory, as a message that starts with `remember:` does, where memory is on.
- `/frames` lists the Frames you may read, and `/frame <name>` reads one into the conversation, so pi keeps it in mind. Both are there only where Frames is on. To create or change a Frame, ask pi in plain words: the change waits for your approval.

The list also has pi's own commands in your chat app: prompt templates you saved in `~/.pi/agent/prompts`, skills, and commands of pi extensions. A command that has no reply, such as `/compact` or `/name`, shows a short note of what it did. A reopened conversation shows each command as you typed it.

A command that waits for an answer typed in pi's terminal, such as `/mcp login`, shows what it said and then one sentence saying it cannot be answered in the chat: run it in a pi app from Apps instead. Pi's terminal-only commands, such as `/login`, `/settings`, `/fork`, `/resume` and `/export`, are not in the chat; typed anyway, the chat says they work only in pi's own terminal. A chat app started before Tapas was updated lists only the chat's own commands, and passes `/compact` and `/name` to pi as plain text: stop and start it in Apps to update it.

## Apps and jobs in the chat

The chat is already connected to Tapas, as you: ask it about your apps and jobs in plain words. It reaches them through Tapas's MCP server, named `tapas` in pi, with nothing to sign in to. Do not add this site's own `/mcp` address as another server or run `/mcp login` for it: that sign-in cannot work from the chat, and the chat removes such a server when it starts.

How pi finds the app tools is your admin's choice (`ai.agent.appTools`). To pick your own, add a server of your own on the chat's helper, in a terminal of a pi app or by asking the chat to run it:

```sh
pi mcp add apps --url http://127.0.0.1:7690/mcp --exposure direct   # or deferred, codemode
pi mcp remove apps                                                  # back to your admin's choice
```

Your server is kept when the chat app restarts. Restart the chat app (Apps) for a change to apply.

## Use your apps from the chat

Ask the chat to do something in a web app of yours, such as "upload this to the videos app". It sends the app the requests the app's page would send, and the app sees you, as when you open it yourself. It needs no approval, and no password or key of yours.

- **Only apps you own.** An app someone shared with you stays yours to open in the browser.
- **Not** terminals, notebooks, code editors, coding agents or previews of pull requests.
- **A shell or editor you run on a general template** (Custom, Container image or a backend) is not recognised as one: the chat can use it over plain HTTP, and so run what that app runs. Do not keep such an app running if the chat should not have it, or lower the chat's API access as below.
- The app must be running. An app that works only over a live connection, such as a Streamlit form, cannot be used this way.
- Each request is recorded before the app gets it, and again when it ended. The [Audit log](/admin/audit/) page shows your admins which app was used, when, and whether it answered. The path in the app and its answer's status are kept only in Tapas's database.
- An agent that asks far too often, or keeps too many requests open, is told to wait.

This is the chat's alone: your other apps, jobs and API tokens cannot do it. To take it away from the chat, lower the chat app's API access.

The chat acts on what it reads, so a file or page with hidden instructions could try to have it use one of your apps. Keep that in mind for an app whose own page deletes or sends things.

## Files

Add files to a message with **+** beside the message box: **Upload from your computer**, or **Choose from your home folder**. You can also drop files on the box, or paste them into it. A message takes up to 10 files.

- An upload is saved in your home folder, in `chat-uploads/<conversation id>/`, as soon as you add it. Each file shows how far it is; one that fails says why, with a button to try again. **Send** waits until every file is in.
- Pi gets each file by its path in your home folder, listed after your message, and opens it with its own tools when it needs it. A large file does not fill the prompt: pi reads what it needs.
- A file keeps its name, without anything before its last slash and without leading dots. A name already taken in the conversation's folder gets a number (`report-1.pdf`). Nothing is replaced, and an upload is never executable.
- One file may be up to 25 MiB, unless your admin set another limit, and must fit in your home folder's space. Either one says so when a file is too large.
- A sent message shows its files under its text, also after a reload. Each opens in a new tab.
- Deleting a conversation deletes its uploads. Files you chose from your home folder stay where they are.

### Images

When the model that answers takes images, it sees a message's PNG, JPEG, GIF and WebP files as pictures, so you can ask about a screenshot or a diagram. Your admin says which models take images.

- The model sees up to 4 images of a message, each of at most 5 MiB. Pi makes each one smaller, to at most 1568 pixels a side, before the model gets it. Pi still gets every image by its path too.
- The box says which images the model will not see, and why: the model takes text only, an image is larger than 5 MiB, or the message has more than 4. Those go by path only, like any other file.
- The model gets a conversation's images again with each message. When a conversation has no room for more, sending says so: start a new chat for them.
- A sent message shows its images as small pictures, also after a reload. Each opens in a new tab.
- A model that takes text only, or your own model from **Settings > Model**, gets images by path. Pi can still describe what is in a file with its tools.

### Documents

When you upload a PDF, Word (DOCX) or Excel (XLSX) file, your chat app reads its text and saves it as Markdown beside the file, as `<name>.md`. The message names both files, so pi reads the text without writing code to open the document, and can still open the original.

- A Word document keeps its headings, list items and tables. Each sheet of a workbook becomes a table under its name; numbers are as stored, so a date is a number.
- The file says **Reading its text** once it is sent, until the text is saved. Reading one document takes at most a minute.
- At most 4 MiB of text is saved. The box says so when a document has more, and the saved text ends with a note.
- When the text cannot be read, the box says why: the file may be scanned, protected by a password, or damaged. The file is still uploaded, and the chat can still open it as a file. Text in pictures, such as a scanned page, is not read.
- Only uploads are read this way, not files you choose from your home folder. Documents of up to 100 MiB are read.

Pi reads a file the way it reads any file in your home folder, and it runs its tool calls without asking. A file can hold instructions pi may follow, so add only files you trust, as you would put in your home folder. A change that deletes something, reaches someone else or uses your secrets still waits for your approval; the changes [pi makes without asking](#what-pi-does-without-asking) do not, so such a file could have pi make one of those.

Everything Home used to show is on the **Apps** page: what needs your attention, the running count, storage notices and your apps on **Yours**, and the samples to start from on **Discover**. A search looks in both. The Apps item in the sidebar counts what needs you. Jobs are on the **Workflows** page.

## Your chat app

Chat runs in an app of your own, **Chat**, which Home creates. A chat app created as **pi chat** before it was renamed shows as **Chat** too. Opening Home starts your chat app in the background when it is stopped, so pi is ready sooner and your conversations list without waiting; an admin can turn that off. Home never creates the app unasked: until you have one, it shows **Set up your chat** with a **Create chat app** button. Focusing or typing in the message box also creates it, or starts it when it is stopped. Your first message waits for it, showing its start steps, and is sent once it runs. That takes a minute the first time.

The chat app shows in Apps like any other app, with no **Open**: it has no page of its own, and its address refuses everyone. It is never shared, and you have one: creating a second is refused, since chat would not know which to use. To start over, delete it in Apps: your conversations stay, in your home folder, and a new chat app finds them.

It stops when unused like your other apps. A reply that is streaming counts as use, however long it takes and whether or not a page shows it, so the app never stops in the middle of one. When it has stopped, the next message starts it again and is sent once it runs, and **Conversations** offers to start it. Each conversation is a pi session in `~/.pi/agent/chat-sessions`, apart from the terminal's, and pi works in the starter project's folder. Pi runs its tool calls without asking, as it does in the terminal.

## When something goes wrong

Each failure says what happened, with a button to act on it:

- **Too many conversations are replying at once**, or **your chat app did not answer**: **Try again** sends the message again.
- **The model refused**, a **rate limit**, or **the chat stopped before the reply was finished**: pi's own words, and **Try again**.
- **A reply is still streaming**, from another tab: **Follow the reply** shows it.
- **The connection dropped**: **Reconnect** shows what pi saved, and follows the reply if it is still streaming.
- **Your chat app did not start**: **Try again** starts it again, and **Open your chat app** shows its start steps and logs.

A reply can also end with no answer: the model ran out of room for its answer, ended its turn having only thought, or was about to use a tool but never sent the call. The reply then ends with a note that says so. Send your message again; if the chat is long, type `/compact` first so the model has room. When the tool call never came, send "go on" instead and it picks up where it stopped. The note stays when you reopen the conversation.

## When Home is not a chat

- Pi needs a model. With none from your admin and no key of your own, Home says so and links to **Settings > Model**, where you can store an OpenAI-compatible address, model and key.
- When your admin turned chat off, or you may not use the chat template, Home is the Apps page.

## From the API

The chat is in the [API](/using/api/) under `/api/chat`, as you and only you. An app's own token cannot use it. The API does not create the chat app: it answers 404 when you have none and 409 when it is stopped.

```sh
id=$(uuidgen | tr A-Z a-z)
curl -N -H "Authorization: Bearer $JAVO_TOKEN" -H 'Content-Type: application/json' \
  -d '{"text":"What is in this folder?"}' https://javo.example.com/api/chat/conversations/$id/messages
curl -H "Authorization: Bearer $JAVO_TOKEN" https://javo.example.com/api/chat/conversations/$id
```

To send a file, upload it first with `PUT /api/chat/conversations/$id/uploads?name=<file name>` (the file as the body, with its size in `Content-Length`), then name the path it answers in the message's `files`:

```sh
path=$(curl -s -X PUT -H "Authorization: Bearer $JAVO_TOKEN" -H 'Content-Type: application/octet-stream' \
  --data-binary @sales.csv "https://javo.example.com/api/chat/conversations/$id/uploads?name=sales.csv" | jq -r .path)
curl -N -H "Authorization: Bearer $JAVO_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"text\":\"Chart this by month\",\"files\":[\"$path\"]}" https://javo.example.com/api/chat/conversations/$id/messages
```

For a PDF, DOCX or XLSX, the upload's answer also has `text`, where its text was saved: name that path in `files` too. When the text was not read, `textError` says why. `files` may also name any file of your home folder by its path there, up to 20. To show some of them to a model that takes images (`imageModels` in `GET /api/ai/agent`), name them in `images` too: `{"text":"What is wrong here?","files":["chat-uploads/<id>/shot.png"],"images":["chat-uploads/<id>/shot.png"]}`. The reply streams as the AI SDK's UI message stream. `POST .../stop` stops a reply, `GET /api/chat/conversations` lists your conversations, and `GET /api/chat/status` says whether you may chat and what state your chat app is in. `GET /api/chat/commands` lists pi's commands in your chat app; send one as a message's text, such as `{"text":"/compact"}`.

A reply goes on when the request that sent it ends. While it streams, the conversation's `replying` is true and its messages end with the one it answers; `GET .../stream` follows the reply from its start, and answers 204 when nothing is streaming. Errors carry a `reason` (`ChatNotRunning`, `ChatNoApp`, `ChatBusy`, `ChatTooMany` and so on) besides their title.
