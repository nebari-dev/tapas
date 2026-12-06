#!/bin/sh
# The claude-code template's terminal command, run by tmux in the agent's
# window: start Claude Code, reopening the folder's most recent conversation
# (claude --continue; with none it exits 1 with "No conversation found to
# continue" and a new one starts), then leave a shell when it quits.
#
# With JAVO_MCP_URL (the credential helper's address of Tapas's MCP
# endpoint, set where the helper holds the app's token) Claude Code is also
# given a "tapas" MCP server at that address (--mcp-config, a JSON string):
# its owner's connectors and the organization's Frames, the tools named
# mcp__tapas__<connector>__<tool>. It may run Frames' two read tools without
# a prompt (--allowedTools); a write still waits for the person to approve
# it in the browser. The person's own MCP servers stay: no
# --strict-mcp-config. The config holds no credential; the helper adds it.
# Without the variable no flag is added.
set -u
set --
if [ -n "${JAVO_MCP_URL:-}" ]; then
  # node writes the JSON, so a URL is escaped as a JSON string.
  cfg=$(node -e 'process.stdout.write(JSON.stringify({ mcpServers: { tapas: { type: "http", url: process.argv[1] } } }))' "$JAVO_MCP_URL") || cfg=
  if [ -n "$cfg" ]; then
    set -- --mcp-config "$cfg" --allowedTools mcp__tapas__frames__list_frames,mcp__tapas__frames__get_frame
  fi
fi
claude "$@" --continue || claude "$@"
exec bash
