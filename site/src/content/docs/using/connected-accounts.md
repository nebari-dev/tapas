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
- **Not working: the service rejected this connector's settings. An admin must fix them.**: the service refuses the connector itself, so nobody can use or connect it. Reconnecting does not help; ask your admin. The row clears by itself once it works again.
- **Not working right now: the service did not answer**, with when Tapas last tried: the service was down or unreachable. It usually passes on its own.

Click **Check** on a connected row to have Tapas try your connection with the service now and update the row. You can check each connection once every 30 seconds.

When an agent's call fails for one of these reasons, the agent is told the same thing, so a chat says why instead of showing a generic error.

**Disconnect** asks the service to forget the sign-in and deletes it in Tapas.
