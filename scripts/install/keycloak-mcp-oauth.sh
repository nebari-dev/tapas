#!/usr/bin/env bash
# Set up a Keycloak realm for OAuth sign-in on Tapas's MCP endpoint
# (mcp.oauth), so Claude on the web and Claude Desktop can connect as the
# person: two client scopes, workloads:read and workloads:write, each with
# an Audience mapper that puts the MCP endpoint's address in the access
# token's aud, and a public client (PKCE S256, consent asked) with both as
# default scopes, offline_access optional, a Group Membership mapper, and
# Claude's callback as its only redirect URI. What it creates is what
# deploy/dev/keycloak/realm-javo.json has for the dev realm.
#
# Usage:
#   KEYCLOAK_URL=https://auth.example.com REALM=tapas \
#     MCP_URL=https://tapas.example.com/mcp scripts/install/keycloak-mcp-oauth.sh
#   KEYCLOAK_URL          Keycloak's address, with its relative path if it has one
#                         (https://auth.example.com/auth) (required)
#   REALM                 the realm people sign in to Tapas with (required)
#   MCP_URL               the MCP endpoint, exactly mcp.oauth.audience:
#                         <mcp.publicURL>/mcp by default (required)
#   CLIENT_ID             the client to create (default tapas-mcp)
#   REDIRECT_URIS         space-separated (default https://claude.ai/api/mcp/auth_callback)
#   GROUPS_FULL_PATH      true or false, as the Group Membership mapper of Tapas's
#                         own client has it (default true)
#   KEYCLOAK_ADMIN_USER   an admin of the realm (default admin)
#   KEYCLOAK_ADMIN_REALM  the realm that admin is in (default master)
# The admin's password is read from KEYCLOAK_ADMIN_PASSWORD_FILE, else from
# the terminal without echo. It and the admin token are never printed.
# A scope or client that is already there is left as it is and reported, so
# a rerun changes nothing.
set -euo pipefail

: "${KEYCLOAK_URL:?KEYCLOAK_URL is required}" "${REALM:?REALM is required}" "${MCP_URL:?MCP_URL is required}"
client_id=${CLIENT_ID:-tapas-mcp}
redirects=${REDIRECT_URIS:-https://claude.ai/api/mcp/auth_callback}
full_path=${GROUPS_FULL_PATH:-true}
admin_user=${KEYCLOAK_ADMIN_USER:-admin}
admin_realm=${KEYCLOAK_ADMIN_REALM:-master}
kc=${KEYCLOAK_URL%/}
case "$full_path" in true | false) ;; *) echo "GROUPS_FULL_PATH must be true or false" >&2; exit 1 ;; esac
case "$MCP_URL" in https://* | http://*) ;; *) echo "MCP_URL must be an http or https address" >&2; exit 1 ;; esac
# The admin password goes to Keycloak: only over https, or plain http to this machine.
case "$kc" in
  https://* | http://localhost[:/]* | http://127.0.0.1[:/]* | http://*.localhost[:/]*) ;;
  *) echo "KEYCLOAK_URL must be https (plain http only to localhost)" >&2; exit 1 ;;
esac

if [ -n "${KEYCLOAK_ADMIN_PASSWORD_FILE:-}" ]; then
  pw_file=$KEYCLOAK_ADMIN_PASSWORD_FILE
else
  pw_file=$(mktemp)
  trap 'rm -f "$pw_file"' EXIT
  read -r -s -p "Password of $admin_user in realm $admin_realm: " pw </dev/tty
  echo >&2
  printf '%s' "$pw" >"$pw_file"
  unset pw
fi

# The token is kept in a variable and handed to curl on its standard input
# (a config line printed by the shell's own printf), never in a URL or on a
# command line another user could read with ps.
token=$(curl -fsS "$kc/realms/$admin_realm/protocol/openid-connect/token" \
  -d grant_type=password -d client_id=admin-cli --data-urlencode "username=$admin_user" \
  --data-urlencode "password@$pw_file" | python3 -I -c 'import json,sys; print(json.load(sys.stdin)["access_token"])')

# api METHOD PATH [JSON]: the admin REST API; prints the HTTP status.
api() {
  local args=(-sS -o /dev/null -w '%{http_code}' -X "$1" -K -)
  if [ $# -ge 3 ]; then args+=(-H 'Content-Type: application/json' --data-binary "$3"); fi
  printf 'header = "Authorization: Bearer %s"\n' "$token" | curl "${args[@]}" "$kc/admin/realms/$REALM$2"
}

# scope_body and client_body print the JSON documents. Values come in
# through the environment and are encoded by json.dumps, never spliced into
# JSON text by the shell.
scope_body() {
  SCOPE=$1 TEXT=$2 MCP=$MCP_URL python3 -I -c '
import json, os
print(json.dumps({
    "name": os.environ["SCOPE"], "protocol": "openid-connect",
    "description": "Tapas MCP endpoint. Puts its address in the access token aud.",
    "attributes": {"include.in.token.scope": "true", "display.on.consent.screen": "true",
                   "consent.screen.text": os.environ["TEXT"]},
    "protocolMappers": [{"name": "mcp-audience", "protocol": "openid-connect", "protocolMapper": "oidc-audience-mapper",
        "config": {"included.custom.audience": os.environ["MCP"], "id.token.claim": "false",
                   "access.token.claim": "true", "introspection.token.claim": "true", "lightweight.claim": "false"}}],
}))'
}

client_body() {
  CID=$client_id REDIRECTS=$redirects FULL=$full_path python3 -I -c '
import json, os
print(json.dumps({
    "clientId": os.environ["CID"], "name": "Tapas MCP", "enabled": True, "publicClient": True, "consentRequired": True,
    "description": "MCP clients (Claude) sign a person in with it for the Tapas MCP endpoint.",
    "standardFlowEnabled": True, "implicitFlowEnabled": False, "directAccessGrantsEnabled": False,
    "serviceAccountsEnabled": False, "frontchannelLogout": False, "fullScopeAllowed": False,
    "redirectUris": os.environ["REDIRECTS"].split(), "webOrigins": [],
    "attributes": {"pkce.code.challenge.method": "S256"},
    "defaultClientScopes": ["basic", "profile", "email", "workloads:read", "workloads:write"],
    "optionalClientScopes": ["offline_access"],
    "protocolMappers": [{"name": "groups", "protocol": "openid-connect", "protocolMapper": "oidc-group-membership-mapper",
        "config": {"full.path": os.environ["FULL"], "claim.name": "groups", "id.token.claim": "false",
                   "access.token.claim": "true", "userinfo.token.claim": "false"}}],
}))'
}

for scope in workloads:read workloads:write; do
  case "$scope" in
    workloads:read) text="Read your apps and jobs" ;;
    workloads:write) text="Propose changes to your apps and jobs, which you approve in Tapas" ;;
  esac
  case "$(api POST /client-scopes "$(scope_body "$scope" "$text")")" in
    201) echo "created client scope $scope (audience $MCP_URL)" ;;
    409) echo "client scope $scope is already there: left as it is; check its Audience mapper names $MCP_URL" ;;
    *) echo "creating client scope $scope failed" >&2; exit 1 ;;
  esac
done

body=$(client_body)
case "$(api POST /clients "$body")" in
  201) echo "created client $client_id (public, PKCE S256, consent; redirect URIs: $redirects)" ;;
  409) echo "client $client_id is already there: left as it is" ;;
  *) echo "creating client $client_id failed" >&2; exit 1 ;;
esac
echo "Set in Tapas: config.mcp.oauth.enabled=true (audience $MCP_URL). People choose Your own OAuth client in Claude's connector dialog and enter $client_id."
