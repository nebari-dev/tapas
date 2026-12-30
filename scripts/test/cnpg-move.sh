#!/usr/bin/env bash
# The move from SQLite to the chart's CloudNativePG database, on a real
# operator in a kind cluster of its own: install on SQLite, sign someone in,
# then scripts/install/sqlite-to-postgres.sh prepare, rehearse and move. The
# person and their session must still be there, the nightly backup must work,
# and an upgrade must fail no request.
#
# Usage: scripts/test/cnpg-move.sh <repository> <digest> <tag>
#   An image the cluster can pull, by digest and by tag: the upgrade goes from
#   one to the other. With the digest -, the cluster, CloudNativePG and the
#   database's image are set up first, then scripts/build/wait-image.sh waits
#   for <repository>:<tag> to be pushed and reads its digest: branch-image.yml
#   starts this at the same time as the build of the image it tests.
# Needs docker, kind, kubectl, helm, jq. Uses host port JAVO_HTTP_PORT (18080)
# and the one after it, and a kubeconfig of its own.
set -euo pipefail

repository=${1:?image repository} digest=${2:?image digest} tag=${3:?image tag}
cd "$(dirname "$0")/../.."

# Pins and what was checked: DEPENDENCIES.md, "CloudNativePG".
NODE=kindest/node:v1.36.4@sha256:099e049362a1526b2db71494e1947aae99bd16290d7c895f2b7ea312e3cbfaed
CNPG=1.30.3
CNPG_MANIFEST_SHA256=31b9ff24a7e69de6d2742ffc7f3bfb0363da0a98f5f1495bc625a2ee48177251
CNPG_IMAGE_DIGEST=sha256:9f17767e19b273220953f92a5554da7ed6b4aef8c99eae64340c3f8215136357

port=${JAVO_HTTP_PORT:-18080} cluster=javo-cnpg-move ns=javo-system
url=http://localhost:$port
tmp=$(mktemp -d)
export KUBECONFIG=$tmp/kubeconfig
umask 077

step() { printf '\n==> %s (%s s)\n' "$*" "$SECONDS"; }
k() { kubectl -n "$ns" "$@"; }
finish() {
  local rc=$?
  touch "$tmp/stop"
  if [ "$rc" -ne 0 ]; then
    {
      echo "--- failed: the cluster's state ---"
      kubectl get pods -A -o wide
      k get events --sort-by=.lastTimestamp | tail -40
      k describe cluster.postgresql.cnpg.io javo-db | tail -40
      k logs -l app.kubernetes.io/name=javo --all-containers --prefix --tail=40
      kubectl -n cnpg-system logs deploy/cnpg-controller-manager --tail=40
    } >&2 || true
  fi
  kind delete cluster --name "$cluster" >/dev/null 2>&1 || true
  rm -f "$tmp"/*
  rmdir "$tmp"
  exit "$rc"
}

# sign_in keeps alice's session in the file $1.
sign_in() {
  jq -n --rawfile p "$tmp/alice" '{username: "alice", password: ($p | rtrimstr("\n"))}' |
    curl -fsS -o /dev/null -c "$1" -H 'Content-Type: application/json' -H 'X-Javo-Request: 1' --data @- "$url/api/auth/local/login"
}
# who prints the id of the person whose session is in the file $1.
who() { curl -fsS -b "$1" "$url/api/me" | jq -er .id; }

step "kind cluster"
sed -e "s/JAVO_HTTP_PORT/$port/" -e "s/JAVO_KEYCLOAK_PORT/$((port + 1))/" deploy/dev/kind.yaml >"$tmp/kind.yaml"
trap finish EXIT
kind create cluster --name "$cluster" --image "$NODE" --config "$tmp/kind.yaml"

# The chart's database image, pulled into the node while the rest is set up
# (prepare would otherwise wait for it).
pg_image=$(awk '$1 == "image:" && $2 ~ /^ghcr\.io\/cloudnative-pg\/postgresql:/ { print $2; exit }' deploy/helm/javo/values.yaml)
[ -n "$pg_image" ] || { echo "no ghcr.io/cloudnative-pg/postgresql image in deploy/helm/javo/values.yaml" >&2; exit 1; }
docker exec "$cluster-control-plane" crictl pull "$pg_image" >"$tmp/pg-pull.log" 2>&1 &
pg_pull=$!

step "CloudNativePG $CNPG"
curl -fsSLo "$tmp/cnpg.yaml" "https://github.com/cloudnative-pg/cloudnative-pg/releases/download/v$CNPG/cnpg-$CNPG.yaml"
echo "$CNPG_MANIFEST_SHA256  $tmp/cnpg.yaml" | sha256sum -c -
sed "s|\(ghcr.io/cloudnative-pg/cloudnative-pg:$CNPG\)\$|\1@$CNPG_IMAGE_DIGEST|" "$tmp/cnpg.yaml" |
  kubectl apply --server-side -f - >/dev/null

if [ "$digest" = - ]; then
  step "wait for $repository:$tag"
  digest=$(scripts/build/wait-image.sh "$repository" "$tag")
fi
# Tapas's image too, while the node is still getting ready to run pods.
docker exec "$cluster-control-plane" crictl pull "$repository@$digest" >"$tmp/javo-pull.log" 2>&1 &
javo_pull=$!

step "Tapas on SQLite"
{
  cat deploy/compose/values.yaml
  echo "image: {repository: $repository, digest: \"$digest\"}"
  echo "publicHost: localhost:$port"
} >"$tmp/sqlite.yaml"
{
  cat "$tmp/sqlite.yaml"
  # One instance: the runner is one node.
  echo "database: {engine: postgres, postgres: {cnpg: {enabled: true, instances: 1, storage: {size: 1Gi}}}}"
} >"$tmp/postgres.yaml"
scripts/install/install-chart.sh deploy/helm/javo "$ns" -f "$tmp/sqlite.yaml" --wait --timeout 3m
scripts/install/wait-healthz.sh "$url/healthz" "$ns"
scripts/install/ensure-local-user.sh "$ns" alice "$tmp/alice"
sign_in "$tmp/before"
alice=$(who "$tmp/before")
kubectl -n cnpg-system rollout status deploy/cnpg-controller-manager --timeout=2m

wait "$javo_pull" || { cat "$tmp/javo-pull.log" >&2; exit 1; }
wait "$pg_pull" || { cat "$tmp/pg-pull.log" >&2; exit 1; }

export VALUES=$tmp/postgres.yaml WAIT=3m
for command in prepare rehearse move; do
  step "$command"
  scripts/install/sqlite-to-postgres.sh "$command"
done

step "the same person, session and password on Postgres"
[ -z "$(k get deploy javo --ignore-not-found -o name)" ] || { echo "the SQLite deployment is still there" >&2; exit 1; }
[ "$(who "$tmp/before")" = "$alice" ] || { echo "the session is of someone else" >&2; exit 1; }
sign_in "$tmp/after"
[ "$(who "$tmp/after")" = "$alice" ] || { echo "alice is someone else" >&2; exit 1; }

step "the nightly backup"
k create job nightly --from=cronjob/javo-db-backup
k wait job/nightly --for=condition=Complete --timeout=2m

step "an upgrade, with /healthz asked all along"
old=$(k get pod -l app.kubernetes.io/component=gateway -o name)
(
  n=0
  until [ -e "$tmp/stop" ]; do
    curl -fsS -m 5 -o /dev/null "$url/healthz" 2>>"$tmp/failed" || true
    n=$((n + 1))
    sleep 0.05
  done
  echo "$n" >"$tmp/asked"
) &
poll=$!
helm upgrade javo deploy/helm/javo -n "$ns" -f "$VALUES" --set image.digest= --set "image.tag=$tag" >/dev/null
k rollout status deploy/javo-gateway --timeout=2m
# The old pod goes on for a few seconds: ask until it is gone.
k wait "$old" --for=delete --timeout=1m
touch "$tmp/stop"
wait "$poll"
if [ -s "$tmp/failed" ]; then
  echo "of $(cat "$tmp/asked") requests, $(wc -l <"$tmp/failed") failed:" >&2
  sort "$tmp/failed" | uniq -c >&2
  exit 1
fi
[ "$(who "$tmp/before")" = "$alice" ]
step "done: $(cat "$tmp/asked") requests, none failed"
