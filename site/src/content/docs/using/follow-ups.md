---
title: Meeting follow-ups
description: Work a meeting left someone to do, with an owner and a due date, and a nudge in Approvals once it is overdue.
sidebar:
  order: 9
---

A follow-up is a piece of work a meeting left someone to do, such as "open the PR for the parser" or "write the design doc". Each one has a title, an owner (a name or an address, not necessarily someone on Tapas), a due date and the meeting it came from. Your list is yours alone. Your administrator turns follow-ups on for the install (`followUps.enabled`); until then they are not there.

## Your list

**Approvals** lists your open follow-ups under the requests waiting for you: each with its owner, its due date (marked **Overdue** once it has passed), the meeting it came from and what added it. **Done** marks one done and the bin removes it.

## Adding follow-ups

Ask pi in the chat to keep track of the work a meeting left, and it adds each piece to your list. Any agent with API access can add to your list the same way, and each item records which app, job or token added it. No app or job can read your list back, mark an item done or remove one, not even an agent you trust: an app may be shared, and the people it is shared with would otherwise see your meetings.

Messages and emails about a meeting are not follow-ups. When pi drafts one, it sends it through the connector, so it waits in **Approvals** like any other change until you approve it. With two or more routine requests waiting (connector calls not marked as impossible to undo, and follow-up questions), **Approve N routine requests** at the top of Approvals lists them with what each one sends and, once you confirm, approves each one in turn; a request that arrives while the list is open is not added to it. A message or email approved this way is sent as shown and cannot be called back. Anything else, such as giving an app a secret or a call that cannot be undone, is still decided on its own card.

## When one is overdue

The day after an open follow-up was due, it comes back in **Approvals** as a question from **Meeting follow-ups**: is it done? **Mark done** closes it. **Decline** keeps it open, and you are asked again three days later. You are asked about one follow-up at a time: the next overdue one comes up to three days after you answer. The question says which app or token added the item, when it was not you. Marking the item done or removing it some other way takes its question out of Approvals.

Due dates are days in UTC. Items marked done are removed from the list after 30 days.

## From the API

`GET /api/follow-ups` lists your items, open ones first, soonest due first. `POST /api/follow-ups` adds one: `{"title": "...", "owner": "bob", "due": "2026-12-18", "meeting": "Weekly sync"}`. `POST /api/follow-ups/{id}/done` marks one done and `DELETE /api/follow-ups/{id}` removes it. You hold at most 200 open items.
