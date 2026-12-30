#!/bin/sh
# The chat template's command: point pi at the app's model (pi-setup.mjs), as
# pi-start.sh does for the terminal, then serve chat with pi (javo
# chat-bridge, internal/chatbridge) with the arguments given. The javo binary
# is the one the environment's install step copied beside the activation
# (internal/pixienv). The bridge starts pi from PATH, where pod-user.sh put
# the environment's, with chat-results.mjs, which keeps a pending approval or
# a policy denial in the saved conversation, and chat-connectors.mjs, which
# keeps pi off the connectors the person turned off for the chat, and
# chat-skills.mjs, which keeps it off the skills they turned off, and
# chat-commands.mjs, which keeps the slash commands typed in the chat in the
# saved conversation, and chat-style.mjs, which tells pi to answer with the
# result and not narrate its steps, and chat-ask.mjs, which gives pi a tool
# to ask the person with buttons, menus or a form, and chat-tell.mjs, which
# gives it a tool to send files, and chat-doing.mjs, which has it say with
# every step what it is doing. chat-public.mjs is the only
# one of a pi that answers in a Slack channel, with no access of the person's. chat-prompts holds the chat's own prompt templates
# (/frames and /frame). JAVO_MCP_HOLD has pi-setup ask
# Tapas to keep a write that needs approval open until the person decides in
# the chat, so pi does not go on without the answer.
set -e
files="${JAVO_FILES_DIR:-/opt/javo}"
JAVO_MCP_HOLD=approval node "$files/agents/pi-setup.mjs"
exec "${JAVO_ENV_DIR:-/opt/javo-env}/javo" chat-bridge --pi-extension="$files/agents/chat-results.mjs" --pi-extension="$files/agents/chat-connectors.mjs" --pi-extension="$files/agents/chat-skills.mjs" --pi-extension="$files/agents/chat-commands.mjs" --pi-extension="$files/agents/chat-style.mjs" --pi-extension="$files/agents/chat-ask.mjs" --pi-extension="$files/agents/chat-tell.mjs" --pi-extension="$files/agents/chat-doing.mjs" --pi-public-extension="$files/agents/chat-public.mjs" --pi-prompt-template="$files/agents/chat-prompts" "$@"
