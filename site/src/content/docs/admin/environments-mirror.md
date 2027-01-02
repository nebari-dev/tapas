---
title: Package mirror
description: Optional. Install pixi environments through a mirror inside the cluster, and tell whether installs really use it.
sidebar:
  order: 10.7
---

By default, a pod that installs a pixi environment downloads its packages from conda.anaconda.org (see [Environments](/using/environments/)). With a package mirror in the cluster, the install goes there instead, and falls back to conda-forge when the mirror cannot answer. [nebari-dev/oci-mirror-pack](https://github.com/nebari-dev/oci-mirror-pack) is the chart that runs such a mirror; this page covers the Tapas side.

Off (the default), nothing changes.

## Settings

```yaml
config:
  environments:
    mirror:
      url: oci://mirror-nebari-oci-mirror.oci-mirror.svc/channel-mirrors/conda-forge
      trustBundle:
        configMap: nebari-trust-bundle   # the default
        key: ca-certificates.crt         # the default

networkPolicy:
  egress:
    allowNamespaces: [oci-mirror]        # the mirror's namespace
```

- `url` is the mirror's conda-forge address and starts with `oci://` or `https://`. Empty means no mirror. The controller refuses to start on any other scheme, on an address with no host, and on an address with a user name, password, query string (`?`) or fragment (`#`). The address is not a secret: every app can read it in pixi's config, so it must hold no token. A token in the path (such as conda's `/t/<token>/`) cannot be detected, so keep it out yourself.
- `trustBundle` names the ConfigMap and key that hold the CA certificates that vouch for the mirror. Both default as shown, and only when `url` is set; setting `trustBundle` without `url` is refused. The bundle replaces the pod's default CA list (pixi and OpenSSL programs take `SSL_CERT_FILE` as the whole set of trusted roots), so it must also hold the public CAs. Nebari's `nebari-trust-bundle` does, and if you use Nebari's trust-manager it already puts that bundle in every namespace.
- The mirror's namespace must be in `networkPolicy.egress.allowNamespaces`, or pods cannot reach it.
- The mirror's own network policy admits only the namespaces listed by name in the mirror chart's `callers` value. List every namespace Tapas runs apps and jobs in. With `config.namespaces.mode` set to `per-user` or `per-team`, that means each namespace Tapas creates. Until a namespace is listed, its pods fall back to conda-forge after connection timeouts.
- `authSecret` (optional) names a Secret with the mirror's credentials, for a mirror that needs a login. See [Mirrors that need a login](#mirrors-that-need-a-login).
- The mirror is for Kubernetes only. With `executor: docker` or `executor: process`, setting `mirror` is refused and the message names the key.

Pods that install a pixi environment (apps and jobs) use the mirror, in the install step and in the app, so a terminal, a coding agent or `pixi add` inside the app uses it too (without the mirror's credentials, see below). An app that brings its own image has nothing to install and gets no mirror settings.

Tapas gives pixi a config that lists the mirror first and `https://conda.anaconda.org/conda-forge` second. It sits in pixi's system config layer (`/etc/pixi`), the lowest priority, so a person's own `~/.pixi/config.toml` still wins. The trust bundle is mounted read-only at `/etc/nebari/trust`, and `SSL_CERT_FILE` points at it unless the person has already set `SSL_CERT_FILE`.

## What the mirror does not hold

The mirror is for conda-forge packages. Some environments fetch more in their first install, from the internet, each file checked against a hash Tapas ships. The one of **Drawing and video** jobs (template `jobs-render`, which the chat's videos use) needs `files.pythonhosted.org`, `registry.npmjs.org`, `storage.googleapis.com` (Chromium) and `huggingface.co` with the hosts it sends downloads to (the voice). In a cluster without internet access its install fails, and so does a video: turn both off with `workspaceTemplates.jobs-render.enabled: false` and `config.ai.agent.skills.demo-video: ""`. Once it is installed in a home folder, a job needs no network.

## Mirrors that need a login

Put the credentials in a Secret in the release namespace (where Tapas itself runs), under the key `auth.json`, in the format of pixi's auth file: a JSON object keyed by the mirror's host. See pixi's [authentication docs](https://pixi.sh/latest/deployment/authentication/) for every kind of credential it takes.

```json
{
  "mirror.example.com": { "BearerToken": "<token>" }
}
```

```sh
kubectl -n <release namespace> create secret generic mirror-auth --from-file=auth.json
```

```yaml
config:
  environments:
    mirror:
      url: https://mirror.example.com/conda-forge
      authSecret: mirror-auth
```

- The controller copies the Secret into every namespace it runs apps and jobs in, and keeps the copies up to date. It may read only that Secret, by name, in the release namespace.
- Only the install step, `env-install`, mounts the credentials, and only its `pixi install` is pointed at them (as `RATTLER_AUTH_FILE`). The app container never mounts them, so a person's code, terminal, coding agent or `pixi add` in the app does not get them. A `pixi add` in the app that needs the mirror then gets no login.
- The install step is not a safe place for a secret against the app's owner. It installs the environment the owner chose (their repository's `pixi.lock` or a picked environment) and reads their own pixi config in their home. A lockfile that builds a PyPI package from source runs that package's build code in the install step, and that code can read the credentials and copy them into the home. Treat the credential as readable by everyone who can start an app or job: use a read-only credential scoped to the mirror, never one that grants more.
- A [shared workflow](/using/workflows/) runs a colleague's `pixi.lock`, so its install step never gets the credentials: a workflow installs only from what the mirror serves without a login, or from the public channels it falls back to.
- A pod waits until the Secret is in its namespace before it starts.
- pixi looks the credentials up by the mirror's host. Whether it sends them to an `oci://` mirror depends on the pixi version in `environments.pixiImage`; check with the steps under [Are installs using the mirror?](#are-installs-using-the-mirror).

Changing the mirror does not restart running apps. They use the new one at their next start.

## What happens when

- **The mirror is down or answers with a server error.** pixi retries, then uses conda-forge. The install succeeds, more slowly, and the install step's log has a warning for each retry.
- **A package is missing upstream.** When the package does not exist in the mirror's source at all, the mirror answers 500 and pixi falls back to conda-forge, so the install succeeds.
- **A build is late in the mirror.** The package exists but a new version has not been copied yet: the mirror answers 404, which pixi treats as final, and the install fails. pixi does not fall back on a 404. This mostly affects a lockfile solved against conda.anaconda.org directly. The mirror's README, "What happens when", has the details.
- **The trust bundle ConfigMap is missing in the namespace.** Pods still start and `SSL_CERT_FILE` stays unset. pixi then cannot verify the mirror's certificate and should fall back to conda-forge, so the install works but does not use the mirror. Treat this as the likely behaviour, not a promise, and check it as described below.

## Are installs using the mirror?

A fallback to conda-forge is not an error, so it is easy to miss. Two checks tell you.

1. **The install step's log.** Find the pod of an app that just started (`-l javo.nebari.dev/app` lists app pods; use `-l javo.nebari.dev/job` for job pods, and `-o wide` shows the pod IP, which check 2 needs), then read the log of its install step, `env-install`:

   ```sh
   kubectl -n <namespace> get pods -l javo.nebari.dev/app -o wide
   kubectl -n <namespace> logs <pod> -c env-install
   ```

   pixi's retry warning names the mirror's URL. A warning for each retry means pixi could not use the mirror and went to conda-forge. No such warning means the mirror answered. Where your cluster ships logs (for example Loki), the same lines are there after the pod is gone: look for the install step's container, `env-install`.

2. **The mirror's own request log.** Start an app whose environment is not installed yet (a new app, or any start with `location: node`). Take the app pod's IP from `get pods -o wide`, then search the mirror's log for it. The mirror logs each request as a JSON line with the client's address and the path:

   ```sh
   kubectl -n <mirror namespace> logs <mirror pod> | grep '"http.request.remoteaddr":"<pod IP>'
   ```

   Requests for blobs under `/v2/channel-mirrors/conda-forge/` mean the mirror was used. The address can be the node's when your cluster's network rewrites source addresses, so finding no match is not proof on its own. The warning in check 1 is the main signal.

To see what a pod was told, read `TAPAS_PIXI_MIRROR` in the environment of its install step, `env-install` (the app container does not carry it). It holds the configured mirror URL, and is not set when no mirror is configured, so it separates "no mirror" from "a mirror that is configured but not used":

```sh
kubectl -n <namespace> get pod <pod> -o yaml | grep -A1 TAPAS_PIXI_MIRROR
```

Showing fallbacks without reading logs is tracked in [nebari-dev/tapas#49](https://github.com/nebari-dev/tapas/issues/49).
