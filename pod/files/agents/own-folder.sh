#!/bin/sh
# own-folder.sh HOME FOLDER [--rw PATH]... -- COMMAND ARGS...: runs an app's
# command held with Landlock (javo-sandbox, beside this folder in bin/) to
# FOLDER, the app's own folder under HOME: it reads and changes that, each
# PATH, /tmp, /dev and /scratch, reads and runs the system, the pod files and
# the installed environments, and opens no other file of the home. An app a
# coding agent worked on where others read the answer starts so
# (internal/controller/workspace/confined.go). Unlike agent-lock.sh it grants
# none of the agents' own state, which holds the person's chats. A link under
# HOME leads nowhere: javo-sandbox refuses one in a granted path, and what a
# link in FOLDER points to is not granted.
set -eu
if [ $# -lt 4 ]; then
  echo "usage: own-folder.sh HOME FOLDER [--rw PATH]... -- COMMAND ARGS..." >&2
  exit 125
fi
home=$1
folder=$2
shift 2
# Each grant goes in front of what is left of the command line, so no path is
# ever split or quoted again.
for p in /tmp /dev /scratch; do
  [ ! -e "$p" ] || set -- --rw "$p" "$@"
done
for p in /usr /bin /sbin /lib /lib32 /lib64 /libx32 /etc /opt/javo /opt/javo-env /proc /sys "$home/.javo/envs" /opt/envs; do
  [ ! -e "$p" ] || set -- --ro "$p" "$@"
done
exec "${0%/*}/../bin/javo-sandbox" --no-links-under "$home" --rw "$folder" "$@"
