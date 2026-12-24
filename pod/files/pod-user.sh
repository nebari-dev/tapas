#!/bin/bash
# Runs a command as the pod's user, in the pod's environment. Templates with
# pod files start their command through it (internal/podfiles copies this
# folder to /opt/javo), and the job runner starts each step through it.
#
# The uid already has a name: the pod's /etc/passwd lists it (podfiles writes
# one with an entry for the pod's uid, named after JAVO_USER). Here USER and
# LOGNAME are set to that name and EMAIL (git's fallback when user.email is
# not configured) to name@host unless already set.
#
# An app or job that runs in a pixi environment (internal/pixienv) has its
# activation at /opt/javo-env/activate.sh: pixi's own shell hook for the
# installed environment, so its tools come first on PATH and its activation
# scripts (Julia's depot, certificates) run.
#
# An app with a command starts in the folder of the file it chose. When what
# it chose is a folder (JAVO_APP_FILE), the command runs in that folder: the
# platform cannot tell a folder from a file before the app starts.
#
# An app that runs as a process of a machine, without a container, is told
# where that machine has the two folders: JAVO_ENV_DIR and JAVO_FILES_DIR.
#
# The install's theme (JAVO_THEME) reaches the frameworks that read their
# look from the environment, which today is Streamlit: the brand kit has the
# settings of each theme in brand/themes/<theme>/env, one NAME=value a line
# (internal/brandkit writes it). Each is exported with its value as it is
# written, unless the app set that variable itself. An app with a Streamlit
# theme of its own, in .streamlit/config.toml where it starts or in the
# home, keeps it: the environment would win over that file.
set -e
if [ -r "${JAVO_ENV_DIR:-/opt/javo-env}/activate.sh" ]; then
  # shellcheck disable=SC1091
  . "${JAVO_ENV_DIR:-/opt/javo-env}/activate.sh"
fi
# Pods set no locale. tmux then shows every non-ASCII character as "_", and
# other programs fall back to plain ASCII: use C.UTF-8 when the system has
# it (glibc images ship it).
if [ -z "${LC_ALL:-}${LC_CTYPE:-}${LANG:-}" ] && [ -d /usr/lib/locale/C.utf8 ]; then
  LANG=C.UTF-8
  export LANG
fi
USER=$(id -un 2>/dev/null || echo user)
LOGNAME=$USER
EMAIL=${EMAIL:-$USER@$(cat /proc/sys/kernel/hostname 2>/dev/null || hostname)}
SHELL=${SHELL:-/bin/bash}
if [ -n "${JAVO_APP_FILE:-}" ] && [ -d "$JAVO_APP_FILE" ]; then
  cd "$JAVO_APP_FILE"
fi
brand_env=${JAVO_FILES_DIR:-/opt/javo}/brand/themes/${JAVO_THEME:-}/env
if [ -n "${JAVO_THEME:-}" ] && [ -r "$brand_env" ] &&
  ! grep -qs '^\[theme' .streamlit/config.toml "${HOME:-/home/user}/.streamlit/config.toml"; then
  while IFS='=' read -r brand_name brand_value; do
    if [ -n "$brand_name" ] && [ -z "${!brand_name+x}" ]; then
      export "$brand_name=$brand_value"
    fi
  done <"$brand_env"
fi
unset brand_env brand_name brand_value
# The platform's own tools (javo-api) come last.
PATH=$PATH:${JAVO_FILES_DIR:-/opt/javo}/bin
export USER LOGNAME EMAIL SHELL PATH
exec "$@"
