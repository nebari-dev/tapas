---
title: Web analytics
description: Count page views of the Tapas UI with the Nebari analytics pack or another Umami server.
sidebar:
  order: 11.6
---

Tapas can tell an [Umami](https://umami.is/) server which of its pages people open. The [Nebari analytics pack](https://github.com/nebari-dev/analytics-pack) installs one. It is off by default.

```yaml
config:
  analytics:
    url: https://analytics.example.com # https, no path
    websiteID: e818221e-c910-52c4-8164-7aa8e911e55d
```

Set both or neither. With the analytics pack, add Tapas to `umami.websites`; the pack writes the id to the ConfigMap `analytics-pack-websites`.

## What is sent

One request for each page opened, the sign-in page too, straight from the browser to `<url>/api/send`:

- the page as a pattern, such as `/apps/:name` or `/chat/:id`, never the name or id in it;
- Tapas's host name, the browser's language and the screen size.

Names of apps, people and chats, page titles, query strings and who is signed in are not sent. No cookie is set.

As with any web request, the server also sees the browser's IP address and user agent. Umami makes a visitor id from them, which changes every month unless the server is set otherwise, and keeps the browser, the operating system, the kind of device and the approximate location. It does not keep the IP address. People who share an address and a browser version can count as one visitor.

Only the Tapas UI is counted. What people do inside an app is not, unless the app reports it itself.

## Security

Tapas sends the page views itself and never loads Umami's `script.js`, which would run with the access of whoever is signed in. The UI's Content-Security-Policy gains `connect-src` for that one host and still refuses its scripts. If the server is down or a browser extension blocks it, Tapas works as usual and the page is not counted.
