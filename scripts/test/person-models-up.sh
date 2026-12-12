#!/usr/bin/env bash
# One kind cluster with the llm-serving pack's kind-dev profile and Tapas in
# person mode, both trusting the pack's dev Keycloak (realm nebari), for
# TestPersonModels (test/e2e/person_models_test.go; make e2e-person-models).
#
# Usage: scripts/test/person-models-up.sh [shared]
#   shared            on a cluster this script already made, re-install Tapas
#                     in its default shared-key mode (no ai or agentTokens
#                     settings; values in .dev/person-models-shared.values.yaml)
#                     for the shared-mode tests (journey 10, see
#                     test/e2e/person_models_test.go); run the script with no
#                     argument to return to person mode
#   PACK_DIR          a checkout of the llm-serving pack (default ../llm-serving-pack)
#   PM_CLUSTER        the kind cluster (default tapas-pm)
#   PM_GATEWAY_HTTP_PORT, PM_GATEWAY_HTTPS_PORT
#                     host ports of the pack's gateway NodePorts 30080/30443
#                     (default 48180, 48543)
#   PM_UI_PORT        host port of Tapas's gateway, NodePort 30082 (default 8770)
#   PM_KEYCLOAK_PORT  host port of the pack's Keycloak, NodePort 30081 (default 8771)
#
# What it does, in order:
#   1. creates the kind cluster with the four host ports, its kubeconfig in
#      .dev/person-models.kubeconfig (the user's ~/.kube/config is not touched)
#   2. the pack's `make setup` and `make integration-up WITH_LIMITS=1` (the
#      kind-dev profile: Keycloak, operator, key manager out of dev mode, the
#      mock provider, the access log, OpenMeter, the limit checker)
#   3. the pack's Keycloak, through kcadm, for Tapas (see keycloak_setup):
#      Tapas's client tapas (standard token exchange, the groups mapper, the
#      optional scopes offline_access and llm-audience), the audience client
#      llm-models, groups and the people the test signs in as
#   4. the pack, for Tapas's client: auth.trustedClients gets
#      {clientId: tapas, audience: llm-models} on the usage collector (helm
#      template of the chart, as integration-up renders it) and on the key
#      manager (LLM_TRUSTED_CLIENTS), and the key manager pins azp to the
#      pack's SPA (LLM_KEYCLOAK_SPA_CLIENT_ID), as the person-mode docs ask
#      (keyManager.keycloak.pinClientAudience); a PassthroughModel
#      mock-team-a (model mock/team-a, group team-a) on the same mock provider
#   5. Tapas: the javo image, deploy/dev/values.yaml plus person mode
#      (ai.identity person against https://llm-internal.local/v1, the key
#      manager, agentTokens service llm), then the gateway Deployment is
#      given the pack gateway's CA (SSL_CERT_FILE) and llm-internal.local as
#      a host alias of the gateway's Service; then it waits for the
#      NetworkPolicy probe and makes the local user alice
#      (.dev/alice.password) the shared-mode tests sign in as
#
# People (passwords in .dev/pm-<name>.password, 0600, never printed):
#   alice  llm-users, team-a          person A: sees mock/team-a
#   bob    llm-users, team-b          person B: does not
#   carol  llm-users, tapas-admins    a Tapas admin outside llm-usage-admins
#   dana   llm-users, tapas-admins, llm-usage-admins
#
# Rerun after a change: the pack's integration-up rebuilds what changed, and
# every step after it is idempotent. Delete with:
#   kind delete cluster --name "$PM_CLUSTER"
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$root"
pack="$(cd "${PACK_DIR:-$root/../llm-serving-pack}" && pwd)"
cluster="${PM_CLUSTER:-tapas-pm}"
gw_http="${PM_GATEWAY_HTTP_PORT:-48180}"
gw_https="${PM_GATEWAY_HTTPS_PORT:-48543}"
ui_port="${PM_UI_PORT:-8770}"
kc_port="${PM_KEYCLOAK_PORT:-8771}"
ctx="kind-$cluster"
mkdir -p .dev
chmod 700 .dev
export KUBECONFIG="$root/.dev/person-models.kubeconfig"
kc() { kubectl --context "$ctx" "$@"; }
step() { printf '\n==> %s (%s s)\n' "$*" "$SECONDS"; }

if [ "${1:-}" = shared ]; then
  kind get clusters 2>/dev/null | grep -qx "$cluster" || { echo "no kind cluster $cluster: run $0 first" >&2; exit 1; }
  cat >.dev/person-models-shared.values.yaml <<EOF
# Written by scripts/test/person-models-up.sh shared: deploy/dev/values.yaml
# plus this cluster's host and sign-in settings. No ai and no agentTokens
# settings, so AI is off and, once on, in its default (shared) mode.
publicHost: javo.localhost:$ui_port
gateway:
  service: {type: NodePort, nodePort: 30082}
  oidcClientSecret: javo-oidc
config:
  urls: {uiHost: "javo.localhost:$ui_port", appsHost: "apps.localhost:$ui_port"}
  auth:
    oidc:
      issuer: http://keycloak.keycloak.svc.cluster.local:8080/realms/nebari
      clientID: tapas
  roles:
    platformAdmin: {groups: [/tapas-admins]}
EOF
  step "Tapas: helm upgrade (shared-key mode)"
  helm --kube-context "$ctx" upgrade javo deploy/helm/javo -n javo-system \
    -f deploy/dev/values.yaml -f .dev/person-models-shared.values.yaml --wait --timeout 5m >/dev/null
  kc -n javo-system rollout status deploy/javo --timeout=300s >/dev/null
  echo "Tapas in shared-key mode at http://javo.localhost:$ui_port; local user alice (.dev/alice.password)"
  exit 0
fi

# The settings the e2e test reads (test/e2e/person_models_test.go).
cat >.dev/person-models.env <<EOF
PM_CLUSTER=$cluster
PM_UI_PORT=$ui_port
PM_KEYCLOAK_PORT=$kc_port
PM_GATEWAY_HTTPS_PORT=$gw_https
EOF

# --- 1. the cluster -----------------------------------------------------------
step "kind cluster $cluster"
if ! kind get clusters 2>/dev/null | grep -qx "$cluster"; then
  cat >.dev/person-models.kind.yaml <<EOF
kind: Cluster
apiVersion: kind.x-k8s.io/v1alpha4
nodes:
  - role: control-plane
    extraPortMappings:
      # The pack's gateway (dev/manifests/gateway-nodeport.yaml).
      - {containerPort: 30080, hostPort: $gw_http, listenAddress: 127.0.0.1, protocol: TCP}
      - {containerPort: 30443, hostPort: $gw_https, listenAddress: 127.0.0.1, protocol: TCP}
      # The pack's Keycloak (Service keycloak-nodeport below).
      - {containerPort: 30081, hostPort: $kc_port, listenAddress: 127.0.0.1, protocol: TCP}
      # Tapas's gateway (gateway.service.nodePort).
      - {containerPort: 30082, hostPort: $ui_port, listenAddress: 127.0.0.1, protocol: TCP}
EOF
  kind create cluster --name "$cluster" --config .dev/person-models.kind.yaml --kubeconfig "$KUBECONFIG"
else
  kind export kubeconfig --name "$cluster" --kubeconfig "$KUBECONFIG"
fi
chmod 600 "$KUBECONFIG"

# --- 2. the pack's kind-dev profile -------------------------------------------
pack_make() {
  make -C "$pack/dev" --no-print-directory "$@" CLUSTER_NAME="$cluster" \
    GATEWAY_HOST_HTTP_PORT="$gw_http" GATEWAY_HOST_HTTPS_PORT="$gw_https"
}
if ! kc get deploy -n envoy-gateway-system envoy-gateway >/dev/null 2>&1; then
  step "pack: make setup (cert-manager, Gateway API, Envoy Gateway and AI Gateway, CNPG)"
  pack_make setup
fi
step "pack: make integration-up WITH_LIMITS=1"
pack_make integration-up WITH_LIMITS=1

# --- 3. the pack's Keycloak, for Tapas ------------------------------------------
ui_url="http://javo.localhost:$ui_port"
issuer_host=keycloak.keycloak.svc.cluster.local:8080
issuer="http://$issuer_host/realms/nebari"

# secret_file <path>: 32 random bytes (base64url) unless present, mode 0600.
secret_file() {
  [ -s "$1" ] || (umask 077; openssl rand -base64 32 | tr '+/' '-_' | tr -d '=\n' >"$1")
  chmod 600 "$1"
}
for f in pm-carol.password pm-dana.password pm-oidc-client.secret; do secret_file ".dev/$f"; done
# alice and bob are the pack's demo users (dev/demo-users.sh), with its passwords.
for u in alice bob; do
  (umask 077; kc -n keycloak get secret demo-users -o jsonpath="{.data.$u}" | base64 -d >".dev/pm-$u.password")
done

step "Keycloak: a NodePort for the host (30081), so the test reaches the issuer"
kc apply -f - >/dev/null <<'EOF'
apiVersion: v1
kind: Service
metadata:
  name: keycloak-nodeport
  namespace: keycloak
spec:
  type: NodePort
  selector: {app: keycloak}
  ports:
    - {name: http, port: 8080, targetPort: 8080, nodePort: 30081}
EOF

step "Keycloak: Tapas's client, the model audience and the people"
admin_pw="$(kc -n keycloak get deploy keycloak -o jsonpath='{.spec.template.spec.containers[0].env[?(@.name=="KC_BOOTSTRAP_ADMIN_PASSWORD")].value}')"
# Secrets go to the pod over stdin, so they are never on a host command line
# or in this script's output. Inside the Keycloak pod they are kcadm
# arguments (the admin password, the client secret, carol's and dana's
# passwords), visible to that pod's process list while kcadm runs.
{
  printf '%s\n' "$admin_pw" "$(cat .dev/pm-oidc-client.secret)" "$(cat .dev/pm-carol.password)" "$(cat .dev/pm-dana.password)"
} | kc -n keycloak exec -i deploy/keycloak -- env UI_URL="$ui_url" bash -c '
set -euo pipefail
read -r ADMIN_PW; read -r CLIENT_SECRET; read -r CAROL_PW; read -r DANA_PW
KC=/opt/keycloak/bin/kcadm.sh
R="-r nebari"
$KC config credentials --server http://localhost:8080 --realm master --user admin --password "$ADMIN_PW" >/dev/null
# id_of <path> <query...>: the id of the first object the query returns.
id_of() { local p="$1"; shift; $KC get "$p" $R "$@" --fields id --format csv --noquotes | head -n 1; }

# The audience client: only an audience name; nothing signs in to it.
if [ -z "$(id_of clients -q clientId=llm-models)" ]; then
  $KC create clients $R -s clientId=llm-models -s enabled=true -s publicClient=false \
    -s standardFlowEnabled=false -s implicitFlowEnabled=false -s directAccessGrantsEnabled=false \
    -s serviceAccountsEnabled=false >/dev/null
fi

# The optional scope whose audience mapper puts llm-models in a token.
scope_id="$($KC get client-scopes $R --fields id,name --format csv --noquotes | sed -n "s/^\([^,]*\),llm-audience$/\1/p")"
if [ -z "$scope_id" ]; then
  scope_id="$($KC create client-scopes $R -i -s name=llm-audience -s protocol=openid-connect \
    -s "attributes.\"include.in.token.scope\"=false" -s "attributes.\"display.on.consent.screen\"=false")"
  $KC create "client-scopes/$scope_id/protocol-mappers/models" $R -s name=llm-audience -s protocol=openid-connect \
    -s protocolMapper=oidc-audience-mapper -s "config.\"included.client.audience\"=llm-models" \
    -s "config.\"access.token.claim\"=true" -s "config.\"id.token.claim\"=false" \
    -s "config.\"introspection.token.claim\"=true" >/dev/null
fi
offline_id="$($KC get client-scopes $R --fields id,name --format csv --noquotes | sed -n "s/^\([^,]*\),offline_access$/\1/p")"

# Tapas: a confidential client with standard token exchange, as
# site/src/content/docs/admin/agent-tokens.md sets up javo.
client_id="$(id_of clients -q clientId=tapas)"
client_fields=(-s enabled=true -s publicClient=false -s clientAuthenticatorType=client-secret -s "secret=$CLIENT_SECRET"
  -s standardFlowEnabled=true -s implicitFlowEnabled=false -s directAccessGrantsEnabled=false -s serviceAccountsEnabled=false
  -s "redirectUris=[\"$UI_URL/auth/oidc/callback\"]" -s "webOrigins=[\"$UI_URL\"]"
  -s "attributes.\"pkce.code.challenge.method\"=S256" -s "attributes.\"post.logout.redirect.uris\"=$UI_URL/*"
  -s "attributes.\"standard.token.exchange.enabled\"=true")
if [ -z "$client_id" ]; then
  client_id="$($KC create clients $R -i -s clientId=tapas "${client_fields[@]}")"
  # Full group paths, as the pack SPA client sends them (/llm-users).
  $KC create "clients/$client_id/protocol-mappers/models" $R -s name=groups -s protocol=openid-connect \
    -s protocolMapper=oidc-group-membership-mapper -s "config.\"claim.name\"=groups" -s "config.\"full.path\"=true" \
    -s "config.\"id.token.claim\"=true" -s "config.\"access.token.claim\"=true" -s "config.\"userinfo.token.claim\"=true" >/dev/null
else
  $KC update "clients/$client_id" $R "${client_fields[@]}" >/dev/null
fi
# offline_access and llm-audience optional, never default: a sign-in must
# not carry either (agent-tokens.md, steps 3 and 5).
for s in "$offline_id" "$scope_id"; do
  $KC delete "clients/$client_id/default-client-scopes/$s" $R >/dev/null 2>&1 || true
  $KC update "clients/$client_id/optional-client-scopes/$s" $R >/dev/null
done

for g in llm-users team-a team-b tapas-admins llm-usage-admins; do
  [ -n "$($KC get groups $R -q search=$g -q exact=true --fields name 2>/dev/null | grep "\"$g\"")" ] || $KC create groups $R -s name=$g >/dev/null
done
# person <name> <password or ""> <group...>: the user, in exactly these groups.
person() {
  local name="$1" pw="$2"; shift 2
  if [ -z "$(id_of users -q username=$name -q exact=true)" ]; then
    $KC create users $R -s username=$name -s enabled=true -s email=$name@example.com -s emailVerified=true \
      -s firstName=$name -s lastName=pm >/dev/null
  fi
  [ -z "$pw" ] || $KC set-password $R --username $name --new-password "$pw" >/dev/null
  local uid gid
  uid="$(id_of users -q username=$name -q exact=true)"
  for g in llm-users team-a team-b tapas-admins llm-usage-admins; do
    gid="$($KC get groups $R -q search=$g -q exact=true --fields id,name --format csv --noquotes | sed -n "s/^\([^,]*\),$g$/\1/p")"
    if printf "%s\n" "$@" | grep -qx "$g"; then
      $KC update "users/$uid/groups/$gid" $R -s realm=nebari -s userId=$uid -s groupId=$gid -n >/dev/null
    else
      $KC delete "users/$uid/groups/$gid" $R >/dev/null 2>&1 || true
    fi
  done
}
# alice and bob keep the demo passwords (keycloak/demo-users).
person alice "" llm-users team-a
person bob "" llm-users team-b
person carol "$CAROL_PW" llm-users tapas-admins
person dana "$DANA_PW" llm-users tapas-admins llm-usage-admins
'
unset admin_pw

# --- 4. the pack, for Tapas's client --------------------------------------------
pack_ns=llm-operator-system
trusted='[{"clientId":"nebari-frontend-spa","audience":"account"},{"clientId":"tapas","audience":"llm-models"}]'

step "pack: the usage collector with Tapas's client in auth.trustedClients"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
# As integration-up.sh renders it (step 5), with one more trusted client.
helm template dev "$pack/charts/nebari-llm-serving" -n "$pack_ns" -s templates/usage-collector.yaml \
  --set fullnameOverride=llm-operator --set global.namespace="$pack_ns" --set platform.baseDomain=local \
  --set auth.oidc.issuerURL=unused --set keyManager.nebariApp.enabled=false --set frontend.enabled=false \
  --set usage.enabled=true --set usage.openmeter.url=http://usage-openmeter-api.usage-openmeter.svc \
  --set-json "auth.trustedClients=$trusted" \
  --set usage.collector.networkPolicy.enabled=false >"$work/collector.yaml"
cat >"$work/kustomization.yaml" <<EOF
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
resources: [collector.yaml]
patches: [{path: $pack/dev/manifests/usage-collector-dev-patch.yaml}]
EOF
kubectl kustomize --load-restrictor=LoadRestrictionsNone "$work" | kc apply -f - >/dev/null
kc -n "$pack_ns" rollout status deploy/llm-operator-usage-collector --timeout=300s >/dev/null

# Before the key manager's env below: the key manager lists models from a
# cache it fills at start and every 30 s (key-manager/cmd/main.go:122-135),
# and the restart that env change causes makes it list mock/team-a at once.
step "pack: a model only team-a may use (mock/team-a on the mock provider)"
kc apply -f - >/dev/null <<EOF
apiVersion: llm.nebari.dev/v1alpha1
kind: PassthroughModel
metadata:
  name: mock-team-a
  namespace: $pack_ns
spec:
  provider:
    hostname: mock-provider.$pack_ns.svc.cluster.local
    port: 8443
    credentialSecretName: mock-provider-api-key
    tls:
      caConfigMapName: mock-provider-ca
  models:
    catchAll: false
    declared: [mock/team-a]
  access:
    groups: [team-a]
EOF
kc -n "$pack_ns" wait passthroughmodel/mock-team-a --for=jsonpath='{.status.phase}'=Ready --timeout=300s >/dev/null

step "pack: the key manager trusts Tapas's client and pins azp to the SPA"
# The dev key manager comes from manifests, not the chart: these are the
# env the chart's auth.trustedClients and keyManager.keycloak.pinClientAudience render.
kc -n "$pack_ns" set env deploy/llm-key-manager \
  "LLM_TRUSTED_CLIENTS=[{\"clientId\":\"tapas\",\"audience\":\"llm-models\"}]" \
  LLM_KEYCLOAK_SPA_CLIENT_ID=nebari-frontend-spa >/dev/null
kc -n "$pack_ns" rollout status deploy/llm-key-manager --timeout=300s >/dev/null

# --- 5. Tapas in person mode ----------------------------------------------------
tapas_ns=javo-system
step "Tapas: the javo image"
docker build -q --build-arg JAVO_COMMIT="$(git rev-parse HEAD 2>/dev/null || true)" -t javo:dev . >/dev/null
kind load docker-image --name "$cluster" javo:dev >/dev/null

step "Tapas: the OIDC client secret and the pack gateway's CA"
kc create namespace "$tapas_ns" --dry-run=client -o yaml | kc apply -f - >/dev/null
kc -n "$tapas_ns" create secret generic javo-oidc --from-file=client-secret=.dev/pm-oidc-client.secret \
  --dry-run=client -o yaml | kc apply -f - >/dev/null
# The shared listener certificate is self-signed and its own anchor (the
# pack's journeys trust it the same way: target.endpoint_from_secret).
kc -n "$pack_ns" get secret nebari-llm-shared-tls -o jsonpath='{.data.ca\.crt}' | base64 -d >"$work/ca.crt"
[ -s "$work/ca.crt" ] || kc -n "$pack_ns" get secret nebari-llm-shared-tls -o jsonpath='{.data.tls\.crt}' | base64 -d >"$work/ca.crt"
kc -n "$tapas_ns" create configmap pm-llm-ca --from-file=ca.crt="$work/ca.crt" --dry-run=client -o yaml | kc apply -f - >/dev/null

cat >.dev/person-models.values.yaml <<EOF
# Written by scripts/test/person-models-up.sh: deploy/dev/values.yaml plus
# person mode against the pack in the same cluster.
publicHost: javo.localhost:$ui_port
gateway:
  service: {type: NodePort, nodePort: 30082}
  oidcClientSecret: javo-oidc
config:
  urls: {uiHost: "javo.localhost:$ui_port", appsHost: "apps.localhost:$ui_port"}
  auth:
    oidc:
      issuer: $issuer
      clientID: tapas
  roles:
    platformAdmin: {groups: [/tapas-admins]}
  agentTokens:
    enabled: true
    services:
      - {name: llm, audience: llm-models, scope: openid email llm-audience, minTokenScope: read-write}
  ai:
    enabled: true
    provider: openai
    baseURL: https://llm-internal.local/v1
    model: mock/small
    identity: person
    person:
      service: llm
      keyManagerURL: http://llm-key-manager.$pack_ns.svc:8080
EOF

step "Tapas: helm upgrade --install (person mode)"
helm --kube-context "$ctx" upgrade --install javo deploy/helm/javo -n "$tapas_ns" --create-namespace \
  -f deploy/dev/values.yaml -f .dev/person-models.values.yaml --wait --timeout 5m >/dev/null

step "Tapas: the gateway trusts the pack gateway's CA and finds llm-internal.local"
envoy_ip="$(kc -n envoy-gateway-system get svc -l gateway.envoyproxy.io/owning-gateway-name=nebari-gateway \
  -o jsonpath='{.items[0].spec.clusterIP}')"
[ -n "$envoy_ip" ] || { echo "no Service for the pack's gateway nebari-gateway" >&2; exit 1; }
for d in $(kc -n "$tapas_ns" get deploy -l app.kubernetes.io/instance=javo,app.kubernetes.io/name=javo -o name); do
  kc -n "$tapas_ns" patch "$d" --type=strategic -p "$(cat <<EOF
{"spec":{"template":{"spec":{
  "hostAliases":[{"ip":"$envoy_ip","hostnames":["llm-internal.local","llm.local"]}],
  "volumes":[{"name":"pm-llm-ca","configMap":{"name":"pm-llm-ca"}}],
  "containers":[{"name":"$(kc -n "$tapas_ns" get "$d" -o jsonpath='{.spec.template.spec.containers[0].name}')",
    "env":[{"name":"SSL_CERT_FILE","value":"/etc/pm-llm-ca/ca.crt"}],
    "volumeMounts":[{"name":"pm-llm-ca","mountPath":"/etc/pm-llm-ca","readOnly":true}]}]}}}}
EOF
)" >/dev/null
  kc -n "$tapas_ns" rollout status "$d" --timeout=300s >/dev/null
done

step "Tapas: wait for the gateway"
for _ in $(seq 1 90); do
  curl -fsS -o /dev/null "http://127.0.0.1:$ui_port/healthz" && break
  sleep 2
done
curl -fsS -o /dev/null "http://127.0.0.1:$ui_port/healthz"

# As scripts/dev/up.sh does: apps without a login of their own (pi, chat)
# start only once the controller's probe finds NetworkPolicy enforced. The
# probe runs at controller start, so after the patch's rollout above.
step "Tapas: wait for the NetworkPolicy probe"
state=""
for _ in $(seq 1 150); do
  state="$(kc -n "$tapas_ns" logs -l app.kubernetes.io/instance=javo,app.kubernetes.io/name=javo \
    --all-containers --tail=-1 2>/dev/null | grep -F 'NetworkPolicy probe' | tail -n 1 || true)"
  case "$state" in *'state=Enforced'* | *'"state":"Enforced"'*) break ;; esac
  sleep 2
done
case "$state" in *'state=Enforced'* | *'"state":"Enforced"'*) ;; *) echo "NetworkPolicy probe did not report Enforced: ${state:-not probed yet}" >&2; exit 1 ;; esac

# The local user the shared-mode tests (make e2e-ai, journey 10) sign in as;
# deploy/dev/values.yaml keeps local sign-in on.
step "Tapas: local user alice (for the shared-mode tests)"
"$root/scripts/install/ensure-local-user.sh" "$tapas_ns" alice "$root/.dev/alice.password"

echo
echo "Tapas: $ui_url (person mode; cluster $cluster, kubeconfig $KUBECONFIG)"
echo "Keycloak issuer $issuer, on the host at 127.0.0.1:$kc_port"
echo "Run the test: make e2e-person-models"
