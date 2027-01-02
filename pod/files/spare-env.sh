#!/bin/sh
# A large environment that is seldom used (a template with spareEnvironment:
# internal/pixienv) stays in the home only while there is room: when less
# than a tenth of the home's volume is free once a run ends, the environment
# and its packages in pixi's cache go, and the next run installs them again.
#
#   spare-env.sh run COMMAND ARGS...  runs a job's command, then tidies
#   spare-env.sh tidy DIR             tidies the environment installed in DIR
#
# It runs outside an agent's lock (agent-lock.sh is part of COMMAND), since
# the lock keeps the environments read-only. Runs that use the environment at
# the same time each hold its lock file, so only the last one removes it.
set -u

# full DIR: less than a tenth of the volume DIR is on is free.
full() {
  df -Pk "$1" | awk -v least="${TAPAS_HOME_LEAST_FREE:-10}" 'NR == 2 { exit !($4 * 100 < $2 * least) }'
}

# tidy DIR: DIR is <home>/.javo/envs/<hash>, beside <home>/.javo/pixi-cache.
tidy() {
  PATH=/usr/bin:/bin
  case $1 in
  */.javo/envs/?*) ;;
  *) return 0 ;; # on the node (environments.location), which clears itself
  esac
  [ -d "$1" ] && full "$1" || return 0
  (
    flock -n -x 8 || exit 0
    rm -f "$1/.ready"
    sed -n -e 's#^ *- conda: .*/\([^/]*\)\.conda$#\1#p' -e 's#^ *- conda: .*/\([^/]*\)\.tar\.bz2$#\1#p' "$1/pixi.lock" | sort -u | while read -r package; do
      rm -rf "${1%/envs/*}/pixi-cache/pkgs/$package"
    done
    rm -rf "$1"
  ) 8>>"$1.lock"
}

case ${1:-} in
tidy) tidy "$2" ;;
run)
  shift
  dir=$(sed -n 's#^\. \(.*\)/activate\.sh$#\1#p' "${JAVO_ENV_DIR:-/opt/javo-env}/activate.sh")
  exec 9>>"$dir.lock"
  flock -s 9
  "$@" 9>&- &
  child=$!
  trap 'kill -TERM "$child" 2>/dev/null' TERM INT
  while :; do
    wait "$child"
    status=$?
    kill -0 "$child" 2>/dev/null || break # else a signal ended the wait
  done
  exec 9>&-
  tidy "$dir" >/dev/null 2>&1
  exit "$status"
  ;;
*)
  echo "usage: spare-env.sh run COMMAND ARGS... | tidy DIR" >&2
  exit 2
  ;;
esac
