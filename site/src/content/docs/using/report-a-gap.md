---
title: Report a gap
description: Tell the team about a bug, or ask for a feature, from inside Tapas.
sidebar:
  order: 12
---

When your administrator has turned it on, the sidebar has **Report a gap**. It opens a form with two kinds of report:

- **Bug**: what happened and what you expected (both required), and the steps that make it happen.
- **Feature request**: the problem you have (required), the solution you propose, and anything else that helps.

Add **Screenshots** if they help: up to five PNG or JPEG pictures, each under 8 MB. Each is uploaded as you pick it; remove one with its cross before you send.

Under **Chats**, tick conversations to attach whole. To attach one reply, open the conversation and press **Report a gap** under that reply: the form opens with it attached. At most three chats go with a report.

What you attach is copied into the report when you send it: the team reads that copy, and nothing else of your chats. The copy has what you and the assistant wrote and the names of the tools it used, never its reasoning. Tick **Also attach the commands the assistant ran and what they returned** to add what each tool was given and gave back; that can show file contents or answers from your connected accounts, so look before you tick it. Later messages, or deleting the conversation, do not change it. Files a message listed are named but cannot be opened from the report.

Give the report a one-line title and press **Send report**. The report's page shows what you sent; **Your reports** lists every report you sent, newest first.

When your administrator has named a GitHub repository, the form says which: what you write in the form (the title and the text) is filed there as an issue, with a link back to your report. Your screenshots, chats, name and email are not put in the issue. Once filed, the report links its issue.

The team that works on reports (your administrator's reviewers, and platform admins) can open your report, its screenshots and the chats you attached, with your name and email, so they can ask you about it. Nobody else can.

The form has its own address, `/report` on your Tapas, so a link to it can be shared or pinned anywhere. `/report?kind=bug` and `/report?kind=feature` open it on that kind.

You send a report yourself, in the browser: no API token, app or agent can send one for you. One person may send 20 reports in 24 hours.

## Following your report

Once your report is an issue, Tapas keeps an eye on it. When someone comments on the issue, closes or reopens it, or changes its labels, the report shows it under **Updates**, the sidebar's **Report a gap** shows how many updates you have not seen, and **Needs your attention** on the Apps page lists the report. Opening the report marks its updates seen. Only you get these; the team reading your report does not mark them. A comment the team edits on GitHub changes on your report too and shows as new again.

Your platform may delete reports some time after their issue is closed; your administrator can tell you how long. Reports are also deleted when your account is removed.
