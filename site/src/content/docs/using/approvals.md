---
title: Approvals from apps
description: Let an app ask people to approve something, in steps, and learn the outcome.
sidebar:
  order: 9
---

An app can ask people to decide on something, such as a purchase or a hire, and continue once they have. Example: Alice asks the purchases app for a £1,200 laptop; Bob, her manager, approves; then anyone in the finance group approves; then the app writes the order. Tapas stores the request and the decisions. The app runs every other step. Approving changes nothing in Tapas itself.

Your administrator turns this on (`config.appApprovals.enabled`). Off, the API answers 404 and Approvals shows only agents' requests. It needs apps on a host of their own when shared apps may open on one host (`sharing.allowOneHost`): an app on the UI's host could otherwise decide in the browser of whoever opens it.

## Deciding

A request waiting for you shows under **Waiting on you** on the **Activity** page (counted on **Activity** in the sidebar) and in Home's **New updates**. Each card shows the app that asks, who asked ("as the app says": the app tells Tapas this), the details, the steps with who decided what, and when it expires. Add a comment if you like, then **Approve** or **Turn down**. A turn-down ends the request. You decide only in the browser: neither the app nor any API token can decide for you. You cannot decide a request the app says you asked for, and you decide at most one step of a request: if Bob approved as manager and is also in finance, someone else in finance decides the next step. Each card names whose app asks ("Dave's app").

## Asking, from an app

Give the app API access **Read and write**. It gets `JAVO_API_URL` and `JAVO_TOKEN` in its environment. Only an app's own token may ask; a person's token and a coding agent's token may not.

```sh
curl -X POST -H "Authorization: Bearer $JAVO_TOKEN" -H "Content-Type: application/json" \
  "$JAVO_API_URL/api/approval-requests" -d '{
    "title": "Laptop for Alice, £1,200",
    "details": "A 14 inch laptop, within the team budget.",
    "requestedBy": "alice-1a2b3c4d",
    "steps": [
      {"approvers": [{"person": "bob-5e6f7a8b"}]},
      {"approvers": [{"group": "finance"}]}
    ],
    "expiresInSeconds": 604800,
    "callbackPath": "/approvals/callback"
  }'
```

- **Steps** run in order; any one approver of a step decides it. Name a person by their Tapas id (the `X-Tapas-Id` header your app gets for each person using it) or a group from your identity provider (as in `X-Tapas-Groups`). Up to 5 steps of up to 10 approvers.
- **Details** are plain text, up to 8000 characters; they are shown as written, never as HTML.
- **Expiry**: from 60 seconds to 30 days; 7 days when not given. An expired request cannot be decided.
- **requestedBy** is optional: who asked, as your app knows them.
- An app may have up to 200 requests waiting, and all of one person's apps together 1000.
- Title, details and comments may not hold control characters other than line breaks and tabs, nor characters that change text direction.

The answer, and `GET /api/approval-requests/{id}`, give the request: `state` is `pending`, `approved`, `declined`, `expired` or `cancelled`, and each step has its `decision` (`approve` or `decline`, who, when and their comment). `POST /api/approval-requests/{id}/cancel` withdraws a pending request. Only the app that asked, and the people it names, can read a request.

### Learning the outcome

Poll `GET /api/approval-requests/{id}`, or name a `callbackPath`: after every change (a step decided, the outcome, expiry), Tapas posts `{"id": "...", "state": "...", "step": 1}` to that path on your app. The callback is a nudge, not proof: anyone who can open your app could send the same body. Read the request with your token before you act on it. A callback your app does not answer with 2xx is tried again for a while, then dropped; polling still works.

### Sample app

[`docs/examples/approvals/purchases.py`](https://github.com/nebari-dev/tapas/blob/main/docs/examples/approvals/purchases.py) runs the purchase flow above with only the Python standard library. Create a **Custom command** app with API access **Read and write**, the command `python3 purchases.py`, and the environment variable `MANAGER_ID` set to the manager's Tapas id (and `FINANCE_GROUP` when your finance group has another name). The steps where a model would summarise the request and write the order are marked in the code.

## Audit

Every request and every decision, cancel and expiry is in the audit log (`approval.create`, `approval.approve`, `approval.decline`, `approval.cancel`, `approval.expire`), with who and when. The details and comments are not.
