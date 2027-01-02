---
title: Idle stop
description: Stop apps that nobody uses, and the limits people pick within.
sidebar:
  order: 5
---

An app with an idle timeout stops after that many minutes with no requests and no open connections through the gateway. An open terminal tab holds a connection, so it counts as use.

JupyterLab is the exception: its tab holds websockets open whether anyone uses it or not, so while one is open the gateway asks the Jupyter server instead. Use is what Jupyter counts (its `/api/status` last activity: API requests, kernel output, terminal input), and a kernel running code counts as use for as long as it runs. A visible JupyterLab tab polls the server every few seconds, which Jupyter counts as use; a hidden one (another tab in front, a minimized window) stops polling. Kernels and terminals idle for 15 minutes are shut down by the server itself, open tab or not; a kernel running code never is. The app's files and settings are kept; it shows **Stopped when idle** and starts again from its card. Job runs are not affected.

A shared app that stopped when idle also starts when a signed-in person who may open it loads its address in a browser (a navigation the browser marks as one, not a prefetch, a link preview or a script). Browsers mark navigations only over https and on localhost: on an install served over plain http the person gets a page with a **Start** button instead. Each gateway allows 3 such starts of one app, then one every 10 minutes, and 5 by one person, then one every 5 minutes; a start that is refused does not count. The owner's running-apps limit applies as to their own start. The audit log records each as `app.start_on_open`, with the person who opened the app. Anonymous visitors to a public app do not start it, and an app a person stopped stays stopped.

```yaml
config:
  idleStop:
    defaultMinutes: 60    # what a new app gets when its creator picks nothing; 0 is Off
    minMinutes: 10        # the shortest timeout people may pick
    maxMinutes: 10080     # the longest (7 days)
    allowOff: true        # whether people may pick Off; platform admins always may
```

The Helm chart and the Docker Compose install give new apps an hour, which frees unused apps' CPU and memory. The default applies when an app is created: an app keeps the timeout it was created with, so an upgrade never changes a running dashboard's timeout. Set `defaultMinutes: 0` so new apps never stop on their own. With `allowOff: false`, `defaultMinutes` must be between `minMinutes` and `maxMinutes`.

A template can set its own default with `defaultIdleStopMinutes` (0 is Off), which replaces `defaultMinutes` for apps made from it. The built-in Terminal template sets 10 minutes, so a terminal nobody has open stops soon after its tab closes. The built-in chat template sets 4 hours, since people come back to chat on and off and a stopped chat app starts cold. A built-in template's default outside `minMinutes` and `maxMinutes` is moved to the nearest bound, and Off with `allowOff: false` gives `defaultMinutes`; a template saved through the API is refused instead. People still pick another time or Off when they create the app, or later on its page.
