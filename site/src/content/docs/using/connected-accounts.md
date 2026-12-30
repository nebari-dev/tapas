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

In a channel the app was invited to, mention it. A question that takes nothing private, such as how the platform works or what the thread says, is answered in the thread, for everyone there. That answer comes from an agent that has nothing of yours: it reads the thread and public GitHub repositories, and cannot open your files, connected accounts, apps, memory or earlier chats. Anything else goes to your own agent, which reads the thread too and answers in your direct messages, so only you see the answer; the thread is told that it did, and why (such as "needs connector access"). **Share in channel** under it, and under each later answer there, posts it in the thread, after asking you once more; files that came with it are not shared. Disconnecting Slack stops it.

Send files the same way: a PDF, a document, a spreadsheet, a picture or a voice clip. Each is saved in your home folder, under the conversation's uploads, as a file you attach in the chat, and your agent opens it there. A voice or video clip goes with Slack's transcript of it, when Slack made one, and you are shown what Slack heard. Mention the app in a thread where someone shared a file and ask about it: your agent gets the thread's files too. A file that cannot be used (too large, for one) is named in a reply with why.

## Apps that use your accounts

When your admin turned it on, an app someone else made can use your connected accounts while you use it. It asks first: its page links you to **Connected accounts**, which shows the app, who made it, and each thing it may do as you, such as "Read with list_issues in GitHub". Nothing happens until you click **Allow**.

When you click **Allow**, you agree to exactly this, and nothing more:

- The app may make the calls listed, and no others, with your own connection to each service, while you are signed in and using it. A call is checked each time: that you can still open the app, that you have not taken it back, and that the list is still the one you read. It never gets your password or the service's token.
- A call that only reads runs straight away.
- A call that changes something within the limits listed with it (such as "Only to repository docs") runs without asking you each time. Outside those limits it is refused. One with no limits listed waits for you to approve each change, as an agent's change does.
- Your organization's rules still apply and win: a call they refuse is refused, and one they hold waits for you.
- Every call is recorded with your name, the app and the tool.

The app can call only as the signed-in person using it, never for a visitor nobody signed in as or for its own background work. What it gets for you lasts two minutes and is renewed each time you open one of its pages while signed in (a link to it elsewhere counts); signing out ends it. When its owner changes what it may do, it asks you again. A change to how the app runs (its command, image or source) stops its calls until its owner approves them again, but a change to the code in its files may not: allow only apps whose owner you trust. **Apps that use your accounts**, lower on the page, lists each app you allowed: **Take back** stops it at once.

The app shows you a short note with a link when it cannot call: you have not connected the service, you have not agreed yet, or the call is not on its list.
