---
title: Connected accounts
description: Connect your accounts at other services so your agents can use them as you, and see whether each connection works.
sidebar:
  order: 10
---

When your admin has added connectors (such as Slack, GitHub or Google Drive), **Settings, Connected accounts** lists the ones you may use. Click **Connect** to sign in at the service; your agents then use its tools as you, through Tapas. Agents never see your password or token.

## What each row says

Each row says what the service last answered when Tapas used or refreshed your connection, not only that you once connected:

- **Connected since** a date: the last use or refresh worked.
- **Needs reconnecting: the service no longer accepts it**: the service refused your sign-in (you revoked it there, or it expired). Click **Reconnect**.
- **Needs reconnecting: the connector's settings changed since you connected**: you connected under the connector's old settings, and the service no longer takes that connection. Click **Reconnect**.
- **Not working right now: the service did not answer**, with when Tapas last tried: the service was down or unreachable. It usually passes on its own.

Click **Check** on a connected row to have Tapas try your connection with the service now and update the row. You can check each connection once every 30 seconds.

When an agent's call fails for one of these reasons, the agent is told the same thing, so a chat says why instead of showing a generic error.

**Disconnect** asks the service to forget the sign-in and deletes it in Tapas.

## Ask from Slack

When your admin turned it on, connect Slack here, then send a direct message to your organization's Slack app. Your agent answers in the message's thread, as you, in your own chat (the reply links to it). When it needs you to choose something, such as a time for a call, it asks with buttons or a short form; times show in your own time zone, with what they are for the others. While it works, its note in the thread says what it is doing and for how long. Go on in the thread to go on in the same conversation; start another message to ask something else at the same time. A change it proposes shows with **Approve** and **Deny**, or with a link when it is too big to show whole there.

When a [workflow](/using/workflows/) asks you something, the app sends you the question with its choices as buttons, or a field to write in. One press answers it and the workflow goes on. It also waits on your **Activity** page, and the message says so once it was answered there or its due date passed.

In a channel the app was invited to, mention it. Your agent works on it in the thread, for everyone there: it says what it is doing, makes, changes or starts your apps, takes the files sent with your message, and answers. A change it proposes shows there with **Approve** and **Deny**; only you can press them. The moment the work needs something private (a connected account, your other files, what a job does or found, your memory or earlier chats, an app you made yourself or one that holds a secret), the same answer goes on in your direct messages, where only you see it, and the thread is told what was needed, such as "Replying in DM: needs Google Calendar (list events)". The platform decides that by what your agent asks for, not your agent. An app that an agent made for you is first held to its own folder when your agent changes it there: it restarts once, and from then on reads no other file of your home. The answer says so, and **Let it open your home folder** on the app's page ends it, as does changing yourself what it runs. After that, work on it always goes to your direct messages. An app you made yourself is never held, and is worked on in your direct messages. A log of an app that was not held to its folder goes there too. Keep in mind that what is in the folder of such an app counts as shareable. Once your agent used something private in any chat, a channel thread it answered in before goes on in your direct messages too: mention the app in a new message to have it answer in the channel again. An answer too long for the channel ends with a link to all of it, which only you can open. **Share in channel** under it, and under each later answer there, posts it in the thread, after asking you once more; files that came with it are not shared. Disconnecting Slack stops it.

Send files the same way: a PDF, a document, a spreadsheet, a picture or a voice clip. Each is saved in your home folder, under the conversation's uploads, as a file you attach in the chat, and your agent opens it there. A voice or video clip goes with Slack's transcript of it, when Slack made one, and you are shown what Slack heard. Mention the app in a thread where someone shared a file and ask about it: your agent gets the thread's files too. A file that cannot be used (too large, for one) is named in a reply with why.
