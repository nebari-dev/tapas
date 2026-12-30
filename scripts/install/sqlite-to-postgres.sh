#!/usr/bin/env bash
# Move an install from SQLite to the Postgres database the chart makes with
# CloudNativePG (database.postgres.cnpg). Three commands, in this order:
#
#   prepare    Make the database beside the running install. No outage.
#   rehearse   The dry run: copy the live data into it, check every table and
#              undo the copy. No outage. Prints how long the copy took.
#   move       The outage: stop Tapas, copy, start it on Postgres. When
#              anything fails before the copy is done, SQLite is started again.
#
# Set VALUES to the install's values file with its Postgres settings in it
# (database.engine: postgres, database.postgres.cnpg.enabled: true). Other
# settings, by environment: NAMESPACE (javo-system), RELEASE (javo), CONTEXT
# (kubectl's current one), CHART (this checkout's; use the version that runs),
# IMAGE (the one that runs; it must have `javo db copy`).
#
# move installs CHART with VALUES by helm. An install that Argo CD syncs from
# git sets ARGO_APP (and ARGO_NAMESPACE, argocd): turn its automatic sync off,
# merge the new values, then run move, which turns the sync on again instead
# (with ARGO_AUTOMATED, the app's spec.syncPolicy.automated as it was).
#
# No secret is read here: the job mounts the operator's Secret.
set -euo pipefail

cd "$(dirname "$0")/../.."
NAMESPACE=${NAMESPACE:-javo-system} RELEASE=${RELEASE:-javo} CHART=${CHART:-deploy/helm/javo}
ARGO_APP=${ARGO_APP:-} ARGO_AUTOMATED=${ARGO_AUTOMATED:-} ARGO_NAMESPACE=${ARGO_NAMESPACE:-argocd} WAIT=${WAIT:-10m}
KUBECTL=${KUBECTL:-kubectl} HELM=${HELM:-helm}

k() { "$KUBECTL" ${CONTEXT:+--context "$CONTEXT"} -n "$NAMESPACE" "$@"; }
argo() { "$KUBECTL" ${CONTEXT:+--context "$CONTEXT"} -n "$ARGO_NAMESPACE" "$@"; }
say() { printf '%s %s\n' "$(date -u +%H:%M:%SZ)" "$*"; }
die() { say "stopped: $*" >&2; exit 1; }

# copy runs `javo db copy` as a job, with the install's own image and user, on
# the node that has the SQLite volume; $1 is --dry-run or nothing.
copy() {
  local image pull user mode=${1:-} state end
  image=${IMAGE:-$(k get deploy javo -o jsonpath='{.spec.template.spec.containers[0].image}')}
  pull=$(k get deploy javo -o jsonpath='{.spec.template.spec.imagePullSecrets}')
  user=$(k get deploy javo -o jsonpath='{.spec.template.spec.containers[0].securityContext}' | grep . || echo '{}')
  k delete job javo-db-copy --ignore-not-found --wait >/dev/null
  k create -f - >/dev/null <<YAML
apiVersion: batch/v1
kind: Job
metadata: {name: javo-db-copy}
spec:
  backoffLimit: 0
  template:
    metadata: {labels: {app: javo-db-copy}}
    spec:
      restartPolicy: Never
      automountServiceAccountToken: false
      imagePullSecrets: ${pull:-[]}
      securityContext: $(k get deploy javo -o jsonpath='{.spec.template.spec.securityContext}')
      nodeSelector: $(k get deploy javo -o jsonpath='{.spec.template.spec.nodeSelector}' | grep . || echo '{}')
      tolerations: $(k get deploy javo -o jsonpath='{.spec.template.spec.tolerations}' | grep . || echo '[]')
$([ -z "$mode" ] || cat <<AFFINITY
      affinity:
        podAffinity:
          requiredDuringSchedulingIgnoredDuringExecution:
            - topologyKey: kubernetes.io/hostname
              labelSelector: {matchLabels: $(k get deploy javo -o jsonpath='{.spec.selector.matchLabels}')}
AFFINITY
)
      containers:
        - name: copy
          image: "$image"
          args: [db, copy, $DB_PATH, --database-engine=postgres, --database-dsn-file=/etc/javo-db/dsn${mode:+, $mode}]
          securityContext: $user
          volumeMounts:
            - {name: data, mountPath: $(dirname "$DB_PATH")}
            - {name: dsn, mountPath: /etc/javo-db, readOnly: true}
            - {name: tmp, mountPath: /tmp}
      volumes:
        - {name: data, persistentVolumeClaim: {claimName: javo-data}}
        - {name: dsn, secret: {secretName: javo-db-app, items: [{key: uri, path: dsn}]}}
        - {name: tmp, emptyDir: {}}
YAML
  end=$((SECONDS + ${WAIT%m} * 60))
  while :; do
    state=$(k get job javo-db-copy -o jsonpath='{.status.succeeded}/{.status.failed}')
    case $state in
      1/*) k logs job/javo-db-copy; return 0 ;;
      /?*) k logs job/javo-db-copy >&2 || true; return 1 ;;
    esac
    if ((SECONDS >= end)); then
      k describe pod -l app=javo-db-copy | tail -20 >&2
      return 1
    fi
    sleep 2
  done
}

running_on_sqlite() {
  DB_PATH=$(k get deploy javo -o jsonpath='{range .spec.template.spec.containers[0].args[*]}{@}{"\n"}{end}' |
    sed -n 's/^--database-path=//p')
  [ -n "$DB_PATH" ] || die "deployment javo in $NAMESPACE does not run on SQLite"
}

# start_sqlite undoes the outage when move fails before the copy is done.
start_sqlite() {
  say "the copy is not done: starting Tapas on SQLite again"
  k delete job javo-db-copy --ignore-not-found --wait >/dev/null || true
  k scale deploy/javo --replicas=1
  k rollout status deploy/javo --timeout="$WAIT"
}

case ${1:-} in
prepare)
  [ -f "${VALUES:-}" ] || die "set VALUES to the values file with the Postgres settings"
  running_on_sqlite
  "$HELM" template "$RELEASE" "$CHART" -n "$NAMESPACE" -f "$VALUES" \
    --api-versions admissionregistration.k8s.io/v1/ValidatingAdmissionPolicy \
    -s templates/database.yaml | k apply -f -
  k annotate cluster.postgresql.cnpg.io javo-db --overwrite \
    meta.helm.sh/release-name="$RELEASE" meta.helm.sh/release-namespace="$NAMESPACE" >/dev/null
  k label cluster.postgresql.cnpg.io javo-db --overwrite app.kubernetes.io/managed-by=Helm >/dev/null
  k wait cluster.postgresql.cnpg.io/javo-db --for=condition=Ready --timeout="$WAIT"
  ;;
rehearse)
  running_on_sqlite
  copy --dry-run || die "the dry run failed; nothing was changed"
  k get job javo-db-copy -o jsonpath='started {.status.startTime}, done {.status.completionTime}{"\n"}'
  k delete job javo-db-copy --wait >/dev/null
  ;;
move)
  running_on_sqlite
  k wait cluster.postgresql.cnpg.io/javo-db --for=condition=Ready --timeout=10s >/dev/null || die "run prepare first"
  if [ -n "$ARGO_APP" ]; then
    [ -n "$ARGO_AUTOMATED" ] || die "set ARGO_AUTOMATED to the app's spec.syncPolicy.automated, as JSON"
    [ -z "$(argo get application.argoproj.io "$ARGO_APP" -o jsonpath='{.spec.syncPolicy.automated}')" ] ||
      die "turn off the automatic sync of $ARGO_APP and merge the new values first: it would start SQLite again"
  else
    [ -f "${VALUES:-}" ] || die "set VALUES to the values file with the Postgres settings"
  fi
  began=$SECONDS
  trap start_sqlite EXIT
  say "outage starts: stopping Tapas"
  k scale deploy/javo --replicas=0
  # Selected by the deployment's own labels: the copy must be the only one.
  k wait pod -l "$(k get deploy javo -o go-template='{{range $k, $v := .spec.selector.matchLabels}}{{$k}}={{$v}},{{end}}' | sed 's/,$//')" \
    --for=delete --timeout="$WAIT"
  say "copying"
  copy
  trap 'say "the data is in Postgres, but Tapas did not start on it: fix that, or go back with kubectl scale deploy/javo --replicas=1" >&2' EXIT
  say "copied; starting Tapas on Postgres. From here on SQLite has the older data"
  if [ -n "$ARGO_APP" ]; then
    argo patch application.argoproj.io "$ARGO_APP" --type merge -p "{\"spec\":{\"syncPolicy\":{\"automated\":$ARGO_AUTOMATED}}}"
  else
    "$HELM" upgrade "$RELEASE" "$CHART" -n "$NAMESPACE" -f "$VALUES" ${CONTEXT:+--kube-context "$CONTEXT"} >/dev/null
  fi
  until k get deploy javo-gateway javo-controller >/dev/null 2>&1; do
    ((SECONDS - began < ${WAIT%m} * 60)) || die "the Postgres deployments did not appear"
    sleep 2
  done
  k rollout status deploy/javo-gateway --timeout="$WAIT"
  trap - EXIT
  say "outage over after $((SECONDS - began)) s"
  k rollout status deploy/javo-controller --timeout="$WAIT"
  k delete job javo-db-copy --wait >/dev/null
  say "keep the claim javo-data until you trust the new database"
  ;;
*)
  sed -n '2,25p' "$0" | sed 's/^# \{0,1\}//'
  exit 2
  ;;
esac
