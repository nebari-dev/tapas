#!/usr/bin/env bash
# Move an install from SQLite to the Postgres database the chart makes with
# CloudNativePG (database.postgres.cnpg). Run these in this order:
#
#   prepare    Back up the database, then make the new one beside the running
#              install. No outage.
#   rehearse   The dry run: copy the backup, then the live data, into the new
#              database, check every table and undo it. No outage. Refuses
#              without a backup of prepare's. Prints how long the copy took.
#   move       The outage: stop Tapas, back up, copy, start it on Postgres.
#              When anything fails before the copy is done, SQLite is started
#              again.
#
#   restore <file>   Go back to a backup, on SQLite. Each backup prints this.
#
# A backup goes to the claim javo-backups, by a name the retention of nightly
# backups leaves alone, and counts only once all of it was read back.
#
# Set VALUES to the install's values file with its Postgres settings in it
# (database.engine: postgres, database.postgres.cnpg.enabled: true). Other
# settings, by environment: NAMESPACE (javo-system), RELEASE (javo), CONTEXT
# (kubectl's current one), CHART (this checkout's; use the version that runs),
# JAVO_IMAGE (the one that runs; it must have `javo db copy`).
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
JOB=javo-db-move BACKUPS=/var/lib/javo-backups NOTE=javo.nebari.dev/before-postgres BUCKET=
INTO=(--database-engine=postgres --database-dsn-file=/etc/javo-db/dsn)

k() { "$KUBECTL" ${CONTEXT:+--context "$CONTEXT"} -n "$NAMESPACE" "$@"; }
argo() { "$KUBECTL" ${CONTEXT:+--context "$CONTEXT"} -n "$ARGO_NAMESPACE" "$@"; }
say() { printf '%s %s\n' "$(date -u +%H:%M:%SZ)" "$*"; }
die() { say "stopped: $*" >&2; exit 1; }

# job runs javo as a job, with the install's own image and user and both of its
# volumes; $1 is "beside" while Tapas runs (the volumes are then on its node) or
# "alone", the rest are the arguments. Its log is printed. A cluster that does
# not answer is asked again until WAIT is over: the job goes on without it.
job() {
  local where=$1 image pull user args state end log error
  shift
  image=${JAVO_IMAGE:-$(of_javo '{.spec.template.spec.containers[0].image}')}
  pull=$(of_javo '{.spec.template.spec.imagePullSecrets}' | grep . || echo '[]')
  user=$(of_javo '{.spec.template.spec.containers[0].securityContext}' | grep . || echo '{}')
  args=$(printf ', "%s"' "$@")
  k delete job "$JOB" --ignore-not-found --wait >/dev/null
  k create -f - >/dev/null <<YAML || return 1
apiVersion: batch/v1
kind: Job
metadata: {name: $JOB}
spec:
  backoffLimit: 0
  template:
    metadata: {labels: {app: $JOB}}
    spec:
      restartPolicy: Never
      automountServiceAccountToken: false
      imagePullSecrets: $pull
      securityContext: $(of_javo '{.spec.template.spec.securityContext}')
      nodeSelector: $(of_javo '{.spec.template.spec.nodeSelector}' | grep . || echo '{}')
      tolerations: $(of_javo '{.spec.template.spec.tolerations}' | grep . || echo '[]')
$([ "$where" = alone ] || cat <<AFFINITY
      affinity:
        podAffinity:
          requiredDuringSchedulingIgnoredDuringExecution:
            - topologyKey: kubernetes.io/hostname
              labelSelector: {matchLabels: $(of_javo '{.spec.selector.matchLabels}')}
AFFINITY
)
      containers:
        - name: javo
          image: "$image"
          args: [${args#, }]
          securityContext: $user
          volumeMounts:
            - {name: data, mountPath: $(dirname "$DB_PATH")}
            - {name: backups, mountPath: $BACKUPS}
            - {name: dsn, mountPath: /etc/javo-db, readOnly: true}
            - {name: tmp, mountPath: /tmp}
      volumes:
        - {name: data, persistentVolumeClaim: {claimName: javo-data}}
        - {name: backups, persistentVolumeClaim: {claimName: javo-backups}}
        # Not there yet when the first backup is taken.
        - {name: dsn, secret: {secretName: javo-db-app, optional: true, items: [{key: uri, path: dsn}]}}
        - {name: tmp, emptyDir: {}}
YAML
  end=$((SECONDS + ${WAIT%m} * 60))
  error=$(mktemp)
  while :; do
    state=$(k get job "$JOB" -o jsonpath='{.status.succeeded}/{.status.failed}' 2>"$error") || state=
    case $state in
      1/*) if log=$(k logs "job/$JOB" 2>"$error"); then rm -f "$error"; printf '%s\n' "$log"; return 0; fi ;;
      /?*) rm -f "$error"; k logs "job/$JOB" >&2 || true; return 1 ;;
    esac
    if ((SECONDS >= end)); then
      cat "$error" >&2
      rm -f "$error"
      k describe pod -l "app=$JOB" | tail -20 >&2 || true
      return 1
    fi
    sleep 0.5
  done
}

of_javo() { k get deploy javo -o jsonpath="$1"; }

# backup takes a copy of the SQLite database and reads it back (a file by its
# name is one that was), notes it on the claim for rehearse, and says how to
# restore it; $1 is as for job.
backup() {
  local file said
  file=before-postgres-$(date -u +%Y%m%dT%H%M%SZ).db
  said=$(job "$1" db backup "--database-path=$DB_PATH" "$BACKUPS/$file") || return 1
  echo "$said"
  [[ $said == *"all read back"* ]] || { say "the image does not read its backups back: use a release that has javo db copy" >&2; return 1; }
  k annotate pvc javo-backups --overwrite "$NOTE=$file" >/dev/null || return 1
  say "backup $file is on the claim javo-backups, and is never deleted by itself. To go back to it:"
  echo "    NAMESPACE=$NAMESPACE${CONTEXT:+ CONTEXT=$CONTEXT} $0 restore $file"
  if [ -n "$BUCKET" ]; then
    say "the bucket $BUCKET has the scheduled backups, not this one. To copy it there, while Tapas runs on SQLite:"
    echo "    kubectl${CONTEXT:+ --context $CONTEXT} -n $NAMESPACE exec deploy/javo -- /javo backup db copy $BACKUPS/$file"
  else
    say "WARNING: no backup bucket is set (backupTarget), so there is no copy off this cluster. Losing the cluster loses the backup too: copy it off first"
  fi
}

# has_claim refuses an install without the claim backups go to.
has_claim() {
  k get pvc javo-backups >/dev/null 2>&1 ||
    die "no claim javo-backups in $NAMESPACE, so there is nowhere for a backup: set database.backup.schedule (the chart then makes the claim), then run this again"
  BUCKET=$(k get configmap javo-config -o jsonpath='{.data.config\.yaml}' | awk '
    /^ *s3:$/ {in_s3 = 1; next}
    in_s3 && $1 == "bucket:" {b = $2}
    in_s3 && $1 == "prefix:" {p = $2}
    END {if (b) print "s3://" b (p ? "/" p : "") "/database"}')
}

running_on_sqlite() {
  DB_PATH=$(of_javo '{range .spec.template.spec.containers[0].args[*]}{@}{"\n"}{end}' 2>/dev/null |
    sed -n 's/^--database-path=//p' || true)
  [ -n "$DB_PATH" ] || die "deployment javo in $NAMESPACE does not run on SQLite. After the move, install the old values again first: the claim javo-data still has the database"
}

# stop_javo stops Tapas, and has start_sqlite start it again when what
# follows fails.
stop_javo() {
  trap start_sqlite EXIT
  say "outage starts: stopping Tapas"
  k scale deploy/javo --replicas=0
  # shellcheck disable=SC2016
  # Selected by the deployment's own labels: nothing else may have the file open.
  k wait pod -l "$(k get deploy javo -o go-template='{{range $k, $v := .spec.selector.matchLabels}}{{$k}}={{$v}},{{end}}' | sed 's/,$//')" \
    --for=delete --timeout="$WAIT"
}

start_sqlite() {
  say "starting Tapas on SQLite again"
  k delete job "$JOB" --ignore-not-found --wait >/dev/null || true
  k scale deploy/javo --replicas=1
  k rollout status deploy/javo --timeout="$WAIT"
}

case ${1:-} in
prepare)
  [ -f "${VALUES:-}" ] || die "set VALUES to the values file with the Postgres settings"
  running_on_sqlite
  has_claim
  say "backing up first"
  backup beside || die "there is no backup, so nothing was made"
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
  has_claim
  file=$(k get pvc javo-backups -o go-template="{{with .metadata.annotations}}{{index . \"$NOTE\"}}{{end}}" | grep -v '^<no value>$' || true)
  [ -n "$file" ] || die "no verified backup is noted on the claim javo-backups: run prepare first"
  say "the backup $file:"
  job beside db copy "$BACKUPS/$file" "${INTO[@]}" --dry-run || die "the backup could not be copied: run prepare again for a new one. Nothing was changed"
  say "the live database:"
  job beside db copy "$DB_PATH" "${INTO[@]}" --dry-run || die "the dry run failed; nothing was changed"
  k get job "$JOB" -o jsonpath='started {.status.startTime}, done {.status.completionTime}{"\n"}'
  k delete job "$JOB" --wait >/dev/null
  ;;
move)
  running_on_sqlite
  has_claim
  k wait cluster.postgresql.cnpg.io/javo-db --for=condition=Ready --timeout=10s >/dev/null || die "run prepare first"
  if [ -n "$ARGO_APP" ]; then
    [ -n "$ARGO_AUTOMATED" ] || die "set ARGO_AUTOMATED to the app's spec.syncPolicy.automated, as JSON"
    [ -z "$(argo get application.argoproj.io "$ARGO_APP" -o jsonpath='{.spec.syncPolicy.automated}')" ] ||
      die "turn off the automatic sync of $ARGO_APP and merge the new values first: it would start SQLite again"
  else
    [ -f "${VALUES:-}" ] || die "set VALUES to the values file with the Postgres settings"
  fi
  began=$SECONDS
  stop_javo
  say "backing up what is about to be copied"
  backup alone
  say "copying"
  job alone db copy "$DB_PATH" "${INTO[@]}"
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
  k delete job "$JOB" --wait >/dev/null
  say "keep the claim javo-data until you trust the new database"
  ;;
restore)
  file=${2:-}
  [[ $file == *.db && $file != */* ]] || die "name the backup file on the claim javo-backups"
  running_on_sqlite
  has_claim
  stop_javo
  job alone db restore "--database-path=$DB_PATH" "$BACKUPS/$file"
  k delete job "$JOB" --wait >/dev/null
  trap - EXIT
  k scale deploy/javo --replicas=1
  k rollout status deploy/javo --timeout="$WAIT"
  say "restored. What was written after the backup is gone from Tapas; it is still in javo.db.before-restore on the claim javo-data"
  say "now: 1. an admin releases the apps under Admin, Backups, Restored apps: all of them wait"
  say "     2. people sign in again before their agents get access: backups hold no agent tokens"
  say "     3. an admin blocks again, under Admin, Agents, whoever was blocked since the backup"
  ;;
*)
  sed -n '2,30p' "$0" | sed 's/^# \{0,1\}//'
  exit 2
  ;;
esac
