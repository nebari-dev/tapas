#!/bin/sh
# The channel template's command: chat-start.sh for pi that works for a Slack
# channel, whose pod holds nothing of a person's. It loads chat-channel.mjs,
# which says what it is and gives it the tool that hands a question over to
# the person's own agent, and of the chat's own extensions chat-tell.mjs, to
# send files, and chat-doing.mjs, to say what it is doing. There are no
# connectors, no buttons and no prompt templates in a channel.
set -e
files="${JAVO_FILES_DIR:-/opt/javo}"
node "$files/agents/pi-setup.mjs"
exec "${JAVO_ENV_DIR:-/opt/javo-env}/javo" chat-bridge --pi-extension="$files/agents/chat-channel.mjs" --pi-extension="$files/agents/chat-tell.mjs" --pi-extension="$files/agents/chat-doing.mjs" "$@"
