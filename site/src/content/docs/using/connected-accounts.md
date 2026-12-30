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

When your admin turned it on, connect Slack here, then send a direct message to your organization's Slack app. Your agent answers in the message's thread, as you, in your own chat (the reply links to it). When it needs you to choose something, such as a time for a call, it asks with buttons or a short form; times show in your own time zone, with what they are for the others. Its note in the thread comes at once and says what is going on: a file being saved, your agent starting, your message being read, then each step it takes. Go on in the thread to go on in the same conversation; start another message to ask something else at the same time. A change it proposes, a [scheduled job](/using/jobs/#jobs-that-use-connectors) included, shows with **Approve** and **Deny**, or with a link when it is too big to show whole there.

When a [workflow](/using/workflows/) asks you something, the app sends you the question with its choices as buttons, or a field to write in. One press answers it and the workflow goes on. It also waits on your **Activity** page, and the message says so once it was answered there or its due date passed.

In a channel the app was invited to, mention it. A question that takes nothing private, such as how the platform works or what the thread says, is answered in the thread, for everyone there. That answer comes from an agent that has nothing of yours: it reads the thread and public GitHub repositories, and cannot open your files, connected accounts, apps, memory or earlier chats. When the question needs work, such as code to run or an app to make, a computer that is only for you and that channel does it, and the answer is in the thread too. It starts empty, keeps its files between questions, and holds nothing of yours; the first time takes longer. An app made there opens only for you until you share it, and is changed by asking in the same channel. Type nothing private into it: what you, or anyone you share it with, enter there is kept where the channel's agent reads, and can be shown in the channel later. If you change it yourself, or your own agent uses it, something private could be in it: the channel's next question then starts an empty computer, which no longer finds that app, and you ask your own agent to change it. Anything else, public or not, that these cannot do or find goes to your own agent, which reads the thread too and answers in your direct messages, so only you see the answer; the thread is told that it did, and why ("uses your own access", which becomes what the answer took, such as "needs Google Calendar and file access", once it is there; no file names or search words). **Share in thread** and **Share in channel** under it, and under each later answer there, post it with one press, in the thread or in the channel as a new message. The line above the buttons says who can read it and which files go with it. When Slack may hide some of the answer, such as the address behind a link, the whole text is there too, as it is posted. Of an answer too long for Slack, only the part you see goes. The buttons then become a link to the post; if Slack does not take it, you are told why and the buttons are back. Disconnecting Slack stops it. In a thread where you have mentioned the app, you need not mention it again: it reads what you write there as if you had, until 30 days after your last message to it. It leaves alone what is not for it, such as thanks or a word to a colleague; to be sure, mention the colleague: such a message is never read. In a thread begun before your admin turned this on, mention it once more.

You can also ask for a post: mention the app in a channel and write "find the launch video and share it here with the team". Your agent prepares the message, and you get it in your direct messages to check: the whole text as it is written, with the address of every link in view (Slack formats it once it is posted), its files, which you are sent too so that you can open them, and whether it goes in the channel as a new message or in the thread. **Post** posts it and links to it, **Cancel** does not, and nothing is posted before you press. The post says that you shared it. If a file changed after you were shown it, nothing is posted, and you are told; ask for it again. When Slack does not take it, for example because the app is not in the channel, you are told why and can press again. Files can be up to 50 MiB each; ask for a link to a larger one. You must still be in the channel as you press: Slack shows you, and no one else, the line "Posting here, as you asked." there. A post goes only to the channel you mentioned the app in: to post in another, mention it there.

Send files the same way: a PDF, a document, a spreadsheet, a picture or a voice clip. Each is saved in your home folder, under the conversation's uploads, as a file you attach in the chat, and your agent opens it there. A voice or video clip goes with Slack's transcript of it, when Slack made one, and you are shown what Slack heard. Mention the app in a thread where someone shared a file and ask about it: your agent gets the thread's files too. A file that cannot be used (too large, for one) is named in a reply with why. When that may change, it is tried again each time you write in the same thread, for a week (a file somebody shared in a channel: for a day), so you need not send it again.
