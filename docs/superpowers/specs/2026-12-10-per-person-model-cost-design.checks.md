# Per-person model cost: spike checks

Slice 1 of `docs/superpowers/plans/2026-12-10-per-person-model-cost.md`. Each check records the commands, an output excerpt (claims only, never a token) and an `Outcome:` line. Run 2026-12-10.

## C1: Broker token claims (Q36, Q42, Q47)

Where: powershift, Keycloak 26.8.1, realm `nebari`, client `javo-javo`. A throwaway user (`model-cost-spike-421072`, joined the realm default group `/llm`) was created with kcadm in a short-lived pod in namespace `keycloak` (the pattern of powershift `scripts/add-user-to-groups.sh`), signed in once through `javo-javo`'s authorization code flow with PKCE and `scope=openid offline_access` (the scopes of Tapas `offlineOAuth`), and was deleted when the script exited. The script then did what `internal/features/authoidc/offline.go` `Mint` does: refresh the offline token with the client authenticating in the header, then an RFC 8693 exchange for an access token with an `audience` and Tapas's configured `scope` (powershift `apps/pack-values/javo.yaml`: `audience: frames`, `scope: openid email frames-audience`). The client secret, code and tokens stayed in the operator's terminal; only claims were written.

Note: the realm's browser flow sends every sign-in to Google; an empty `kc_idp_hint=` on the authorization URL shows the password form (observed: 303 to `/broker/google/login` without it, 200 with the username field with it).

Output (claims only):

```
code exchange scope: openid offline_access groups email profile
offline token typ: Offline
refreshed access token: {"azp":"javo-javo","aud":"account","groups":["/llm"],"sub":"d3f3f1ab-...","preferred_username":"model-cost-spike-421072","scope":"openid offline_access groups email profile","typ":"Bearer"}
exchange audience=frames scope='openid email frames-audience': {"azp":"javo-javo","aud":"frames","groups":["/llm"],"sub":"d3f3f1ab-...","preferred_username":"model-cost-spike-421072","scope":"openid groups email frames-audience profile","typ":"Bearer"}
exchange audience=frames, no scope: refused {"error":"invalid_request","error_description":"Requested audience not available: frames"}
exchange audience=llm-serving, no scope: refused {"error":"invalid_client","error_description":"Audience not found"}
offline token revoke: HTTP 200
```

Observed:
- An exchanged token's `azp` is the requesting client, `javo-javo`, and `aud` is exactly the requested audience, a single string (`"frames"`).
- `groups` is present in full-path form (`["/llm"]`), from the `groups` mapper on `javo-javo` (`full.path: "true"`, powershift `apps/pack-manifests/javo/nebariapps.yaml`). The pack already compares groups in full-path form (`operator/internal/controller/reconcilers/auth.go:374`, `shared/oidc/groups.go:14`).
- `sub` and `preferred_username` survive the exchange unchanged.
- The audience is granted only when the requested scope carries a client scope with an audience mapper for it; without it Keycloak refuses (`Requested audience not available`). An audience with no client of that id is refused as `Audience not found`.

Inferred, with the check that would falsify it: the model audience Slice 31 adds behaves like `frames` once it has a client of that id and a client scope with an audience mapper that `javo-javo` may request (S2 mirrors setup.sh steps 7-10). Falsified if, after Slice 31, a broker-minted model token decodes to any `aud` other than the model audience or to an `azp` other than `javo-javo`.

Outcome: pass. `azp` = `javo-javo`, `aud` = the requested audience alone, `groups` present (full path), `sub` and `preferred_username` kept. Slice 31 must give the model audience a client and a client scope, and Tapas's person-mode config must request that scope with the audience.

## C2-C4 environment

Environment (observed):

- Pack worktree `/home/chuck/devel/worktrees/pack-model-cost-spike`, detached at `aebc0db2` (origin/main).
- kind cluster `model-cost-spike` (context `kind-model-cost-spike`), gateway NodePorts published on 127.0.0.1:49180 (http) and 127.0.0.1:49543 (https). No other cluster or context was used.
- Bring-up: `make -C dev integration-up CLUSTER_NAME=model-cost-spike GATEWAY_HOST_HTTP_PORT=49180 GATEWAY_HOST_HTTPS_PORT=49543`, exit 0 on the first try, every wait reported `ready:` (log: `/tmp/claude-1000/s/328115082903/scratchpad/integration-up.log`).
- Pins from `versions.env`: Envoy Gateway v1.9.1, AI Gateway v1.1.0, OpenMeter `ghcr.io/nebari-dev/openmeter:v1.0.0-beta.234-nebari.1`.
- Users: dev Keycloak realm `nebari`, `alice` (groups `/llm-users`, `/team-a`) and `bob` (groups `/llm-users`, `/team-b`), from `dev/demo-users.sh`. Tokens were minted in-cluster with the password grant the way `dev/tracing-resilience.sh` `mint_token` does, written to 0600 files and never printed. Decoded claims only: `iss=http://keycloak.keycloak.svc.cluster.local:8080/realms/nebari`, `azp=nebari-frontend-spa`, `preferred_username`, `groups` as above. Token lifetime is about 5 minutes: a stale token gave 401 on every call once in C4 and was re-minted (that run is discarded).
- Helper shell functions used below (`mint`, `gw`, `km`, `mq`, `bench`): `/tmp/claude-1000/s/328115082903/scratchpad/lib.sh`.

Edits and throwaway config (all reported):

1. Cluster only, C2: a second PassthroughModel `mock-team-a` (same mock provider, declared model `mock/team-a-only`, `access.groups: [team-a]`), file `/tmp/claude-1000/s/328115082903/scratchpad/c2-team-a-model.yaml`. Still applied.
2. Pack source, C3: one line added to `charts/nebari-llm-serving/charts/nebari-openmeter/templates/config.yaml` (`test_dim: $.test_dim` under `llm_tokens` groupBy). Left uncommitted in the worktree on purpose, because the cluster's stored meter now has `test_dim` and a re-run of `integration-up` from a clean checkout would crash-loop the OpenMeter API (see C3). Revert with `git -C /home/chuck/devel/worktrees/pack-model-cost-spike checkout -- charts/nebari-llm-serving/charts/nebari-openmeter/templates/config.yaml`.
3. Cluster only, C4: stub Deployment/Service and the EnvoyExtensionPolicy, all deleted at the end. Stub source: `/tmp/claude-1000/s/328115082903/scratchpad/stub-extproc/` (main.go, deploy.yaml, policy.yaml).

## C2: Model list agreement (Q38)

Commands (alice is in `team-a`; bob is not):

```
kubectl --context kind-model-cost-spike apply -f c2-team-a-model.yaml      # PassthroughModel mock-team-a, groups [team-a]
kubectl ... -n llm-operator-system port-forward svc/llm-key-manager 49280:8080
km /api/models <user>                                   # GET http://127.0.0.1:49280/api/models, Bearer <user token>
gw POST /v1/chat/completions <user> '{"model":"<m>","messages":[...],"max_tokens":4}'   # https://llm-internal.local:49543
gw GET /v1/models <user>
curl (no Authorization) GET /v1/models and POST /v1/chat/completions
kubectl ... get securitypolicy mock-team-a-internal-auth -o jsonpath='{.spec.authorization}'
```

Output excerpt (observed):

```
alice  GET /api/models  -> 200  resources: [mock-provider (Groups llm, llm-users), mock-team-a (Groups team-a)]
alice  chat mock/small         -> 200
alice  chat mock/team-a-only   -> 200
alice  GET /v1/models          -> 200  ids: [mock/team-a-only, mock/small, mock/large]

bob    GET /api/models  -> 200  resources: [mock-provider (Groups llm, llm-users)]        # mock-team-a absent
bob    chat mock/small         -> 200
bob    chat mock/team-a-only   -> 403  body "RBAC: access denied"
bob    GET /v1/models          -> 200  ids: [mock/team-a-only, mock/small, mock/large]   # NOT filtered

no token  GET /v1/models -> 401 ; chat mock/small -> 401 "Jwt is missing"

SecurityPolicy mock-team-a-internal-auth authorization:
{"defaultAction":"Deny","rules":[{"action":"Allow","name":"allow-groups",
 "principal":{"jwt":{"claims":[{"name":"groups","valueType":"StringArray","values":["/team-a"]}],"provider":"oidc"}}}]}
```

Shape of one key-manager entry (observed): `{"Name":"mock-team-a","Namespace":"llm-operator-system","ModelName":"mock-provider.llm-operator-system.svc.cluster.local","Public":false,"Groups":["team-a"],"Passthrough":true,"Provider":"mock-provider..."}`.

Observed:

- key-manager `GET /api/models` and the gateway agree for both people at the resource level: the resource bob cannot use (`mock-team-a`) is absent from his list and its model is 403 on `llm-internal`; the resource he can use is listed and its model is 200. Same for alice (both listed, both 200).
- `GET /api/models` lists model resources (LLMModel / PassthroughModel), not callable model ids. For a PassthroughModel, `ModelName` is the provider hostname, and the declared ids (`mock/small`, `mock/large`, `mock/team-a-only`) do not appear anywhere in the response.
- `GET /v1/models` on `llm-internal` requires a valid JWT (401 without) but is not filtered by groups: bob gets `mock/team-a-only`, which he gets 403 for.

Inferred:

- `/v1/models` is answered by the AI Gateway from every AIGatewayRoute on the Gateway (`owned_by` is the route's resource name), and the group check never applies to it because the authorization SecurityPolicy is per model route and Envoy picks one route (probably the oldest catch-all, `mock-provider-internal`, which allows `llm-users`). Falsify: call `/v1/models` as a user in no allowed group of the oldest model route; if this inference holds it is 403, and if it is 200 the endpoint is not covered by any model's authorization at all.
- A consumer that needs "the model ids a person may call" cannot take them from `GET /api/models` alone; it must map resource name to declared ids from the PassthroughModel/LLMModel specs. Falsify: find a key-manager field that carries declared ids (none in the handler at `key-manager/internal/api/handler.go:97-114`, which returns `FilterModelsForUser` as is).

Outcome: pass, with two caveats. Pass: key-manager list and gateway authorization agree (absent => 403, present => 200) for a person outside one model's group. Caveat 1: the list is per resource, not per model id, so a per-model-id cost view needs a resource-to-ids mapping. Caveat 2: `/v1/models` on `llm-internal` is not group-filtered, so it must not be used as "models this person may call".

## C3: Meter history (Q37)

Commands:

```
# pre-change traffic: 10 x alice mock/small, 5 x bob mock/large (plus the C2 calls), all 200
kubectl ... -n usage-openmeter port-forward svc/usage-openmeter-api 49290:80
mq() { curl -s -G "http://127.0.0.1:49290/api/v1/meters/$1/query" "${@:2}"; }      # the API usage-console uses (usage.go:86)
mq llm_tokens --data-urlencode from=2026-12-10T17:00:00Z --data-urlencode to=2026-12-10T17:26:00Z
mq llm_tokens ... -d groupBy=user
POST /api/v3/openmeter/features/01M9GFNT0EFP7X0624A581EB09/cost/query  {"from":...,"to":...,"group_by_dimensions":["user","model"]}   # usage.go:97

# the change, as the dev tooling deploys the subchart (integration-up.sh step 6)
edit config.yaml: llm_tokens groupBy += test_dim: $.test_dim
helm --kube-context kind-model-cost-spike upgrade --install usage ../charts/nebari-llm-serving/charts/nebari-openmeter \
  -n usage-openmeter -f manifests/usage-openmeter-values.yaml --timeout 10m
```

Output excerpt, pre-change window [17:00, 17:26) UTC (observed):

```
llm_tokens total            : 144
llm_tokens by user          : alice 96, bob 48
llm_requests total          : 19
cost feature mock_provider_tokens, no grouping   : usage 136, cost 0.6237 USD
cost by user,model : bob mock/large 40 / 0.4665 ; alice mock/small 88 / 0.1441 ; bob mock/small 8 / 0.0131
```

(136 vs 144: the feature filters `model_resource=mock-provider`; the 8 other tokens are alice's `mock-team-a` calls.)

What happened on the config change (observed):

```
helm upgrade -> STATUS: deployed, REVISION 2 (checksum/config rolls api and sink-worker)
new usage-openmeter-api pod: CrashLoopBackOff, old pod kept serving (rollout stuck)
log: ERROR cmd/server/main.go:153 "failed to initialize meters from config"
     error.message = "failed to create config meters in database: meter llm_tokens in database
                      is not equal to the meter in config: group by mismatch"
```

Mechanism, from OpenMeter source at tag v1.0.0-beta.234 (upstream, commit f32c3d6; the pack runs the `-nebari.1` build of it, and the logged message matches upstream word for word):

- `cmd/server/main.go:150-155`: config meters are initialized at startup; any error is `os.Exit(1)`.
- `app/common/meter.go:145-167`: a config meter that does not exist is created; one that exists must be `Equal` to the stored meter or startup fails ("is not equal to the meter in config").
- `openmeter/meter/meter.go:228-235`: `Equal` fails with "group by mismatch" when the groupBy maps differ in length or any key/value.

So the config file cannot change an existing meter: it only creates meters. The stored meter has to be changed through the API first.

The workaround that worked (observed):

```
# through the old, still-serving API pod
PUT /api/v1/meters/llm_tokens  {"name":"llm_tokens","description":...,"groupBy":{<7 existing keys>,"test_dim":"$.test_dim"}}
-> HTTP 200, groupBy now includes test_dim
kubectl delete pod <crash-looping api pod>   -> new pod Ready
log: "meter in config already exists in database" meter=llm_tokens (and llm_requests)
```

Source for why the update is allowed: `openmeter/meter/service/manage.go:161-210`, `UpdateMeter` only checks groupBy keys being dropped (against features that filter on them); adding a key is unchecked.

Post-change traffic (observed): 5 x alice mock/small through the gateway (200), plus 3 `llm.tokens` CloudEvents posted straight to OpenMeter ingest (`POST /api/v1/events`, HTTP 204) carrying `test_dim` (alpha 100, alpha 50, beta 7; user `c3user`, `model_resource=mock-provider`). The direct ingest was used because the pack's usage collector builds events from a fixed field list (`charts/nebari-llm-serving/files/usage-collector.yaml:147-154`), so a gateway call cannot carry a new field without collector and access-log changes; that was out of scope for this check.

Queries after the change (observed):

```
(a) pre-change window [17:00, 17:26) again
    llm_tokens total                 : 144            (was 144)
    llm_tokens by user               : alice 96, bob 48   (unchanged)
    llm_tokens groupBy=test_dim      : {test_dim:""} 144
    cost by user,model (feature)     : identical to before (40/0.4665, 88/0.1441, 8/0.0131)
    cost, no grouping                : 136 / 0.6237   (unchanged)
(b) post-change window [17:29, 17:40)
    llm_tokens groupBy=test_dim      : "" 40 ; alpha 150 ; beta 7
    llm_tokens groupBy=test_dim,user : alpha/c3user 150 ; beta/c3user 7 ; ""/alice 40
    llm_requests groupBy=test_dim    : HTTP 400 "validation error: invalid group by: test_dim"  (not added to that meter)
Feature cost query grouped by the new dimension:
    POST .../features/<mock_provider_tokens>/cost/query {"group_by_dimensions":["test_dim"]}
      -> 200: alpha usage 150 cost 0.15 ; "" usage 40 cost 0.0655 ; beta usage 7 cost 0.007
    {"group_by_dimensions":["test_dim","user","model"]} -> 200, same split with user and model
```

Inferred: the meter groupBy is applied at query time to the stored raw events (the old window answers `groupBy=test_dim` with every old event as `""`, and totals are unchanged), so adding a dimension neither rewrites nor loses history, and events from before the change report the empty value. Falsify: ingest an old-timestamped event that already carried `test_dim` before the meter update (i.e. send one before the PUT next time) and check whether it shows its value after the update; if it shows `""` the dimension is materialized at ingest instead.

Outcome: pass for history, fail for the deploy path as written. History: pre-change totals and cost are identical after the change, the new dimension groups both meter and feature cost queries, and old events report `""`. Deploy path: editing the chart's `meters` groupBy and running the dev tooling's helm upgrade crash-loops the new OpenMeter API pod, because OpenMeter v1.0.0-beta.234 only creates config meters and refuses to start when a stored meter differs (`app/common/meter.go:163-164`). Adding a dimension needs an API `PUT /api/v1/meters/{slug}` (or a bootstrap step that does it) before the new config rolls out; the old pod keeps serving meanwhile, so it is a stuck rollout, not an outage.

## C4: Processor latency and fail-open (Q39)

Stub: Go gRPC server, `github.com/envoyproxy/go-control-plane/envoy v1.40.0` (resolved by `go mod tidy`, as grpc v1.85.1 requires it; v1.37.0 was asked for first and refused) `service/ext_proc/v3`, answers every ProcessingRequest with a CONTINUE headers/body response and logs one `STUB_EXTPROC msg=<kind> n=<count>` line each. Built as a static binary into `gcr.io/distroless/static`, image `stub-extproc:spike`, `kind load`ed, Deployment + Service (port 9002, `appProtocol: kubernetes.io/h2c`) in `llm-operator-system`.

Policy (schema checked against the EG v1.9.1 chart CRD `gateway-helm/charts/crds/crds/generated/gateway.envoyproxy.io_envoyextensionpolicies.yaml`: `failOpen` line 1616, default false; `messageTimeout` line 1628, default 200ms; `processingMode` line 1661, "request: if present, request headers are sent"):

```yaml
apiVersion: gateway.envoyproxy.io/v1alpha1
kind: EnvoyExtensionPolicy
metadata: {name: stub-extproc, namespace: llm-operator-system}
spec:
  targetRefs:
    - {group: gateway.networking.k8s.io, kind: HTTPRoute, name: mock-provider-internal}
    - {group: gateway.networking.k8s.io, kind: HTTPRoute, name: mock-team-a-internal}
  extProc:
    - backendRefs: [{name: stub-extproc, port: 9002}]
      processingMode: {request: {}}
      failOpen: true
      messageTimeout: 200ms
```

Status after apply: `nebari-gateway Accepted=True(Accepted)`.

Commands: `bench N LABEL` = N sequential alice `POST /v1/chat/completions` `mock/small` (mock provider) via `https://llm-internal.local:49543`, new curl and TLS handshake per call, 5 warm-up calls discarded; it reports curl `time_total` and a server-side figure `time_starttransfer - time_appconnect` (request sent to first byte, TLS excluded). Policy deleted/applied between runs, 10 s settle, stub log count read before and after each run. Rounds alternated off/on three times.

Output excerpt (observed, ms):

```
run    policy  codes     total p50  total p99  server p50  server p99  stub log delta
off1   no      200 x50   39.4       82.4       21.6        60.2        0
on1    yes     200 x50   11.3       36.1        5.8        17.9        55  (5 warm-up + 50)
off2   no      200 x50   43.0      137.9       21.8       104.2        0
on2    yes     200 x50   14.5       34.3        7.4        23.6        55
off3   no      200 x50   13.8       18.7        7.0         9.8        0
on3    yes     200 x50   14.1       20.6        6.8         9.1        55
(earlier single runs: no policy p50 11.3 / 39.4, policy p50 42.6; host load average 16 at the end)
stub log: 55 x msg=request_headers per policy-on run, no other message kinds
```

Fail-open (observed):

```
stub scaled to 0 (Service present, EndpointSlice endpoints=null), failOpen true:
  5 calls: 200 x5, total 12.6-18.9 ms ; 30 s later 5 more: 200 x5, 6.7-15.2 ms
Service deleted, failOpen true:
  policy status: Accepted=False(Invalid) "ExtProc: service llm-operator-system/stub-extproc not found."
  5 calls: 200 x5, 9.7-20.6 ms ; 20 s later 5 more: 200 x5, p99 25.5 ms
Control, failOpen false, Service present with 0 endpoints:  500 x5 (4-8 ms)
Control, failOpen false, Service deleted (policy Invalid):  500 x5 (7-12 ms)
After deleting the policy and stub: 200 x5, p50 7.0 ms
```

Observed:

- The stub is called exactly once per request (log delta 55 for 55 requests when on, 0 when off), only for request headers.
- Every call succeeded with the policy attached. Run-to-run variation on this host (off1/off2 p50 about 40 ms vs off3 p50 13.8 ms, all without the policy) is far larger than any on/off difference. In the quietest adjacent pair (off3/on3) the difference is +0.3 ms p50 and +1.9 ms p99 total, and -0.2 ms / -0.7 ms server-side, i.e. within noise.
- With the processor dead (no endpoints, or no Service), failOpen true gives 200 with no added delay (no call near the 200 ms messageTimeout); failOpen false gives fast 500s. So failOpen is what keeps traffic flowing, and both failure kinds fail fast rather than waiting out the timeout.
- A deleted Service makes EG mark the policy `Invalid`, and EG still honours `failOpen` for it (200 when true, 500 when false), matching the CRD text "If set to true, the ExtProc extension will also be bypassed if the configuration is invalid".

Inferred:

- Added latency of a request-headers-only, in-cluster processor that answers at once is around 1 ms or less; this setup cannot resolve it more finely. Falsify: repeat on a quiet host with 500+ calls over a kept-alive connection (or read Envoy's ext_proc filter stats/access-log durations) and check that the p50 difference stays under about 2 ms.
- Fail-fast with no endpoints is because Envoy fails the gRPC stream at once (no healthy upstream), not because of messageTimeout. Not tested: a processor that is up but hangs; there messageTimeout (200 ms) should bound the delay per request. Falsify: make the stub sleep 1 s before answering; with failOpen true calls should return 200 after about 200 ms.

Outcome: pass. Added latency is within measurement noise (quietest pair +0.3 ms p50), the stub is confirmed called once per request, and with the stub scaled to 0 or its Service deleted, calls succeed at normal latency without hanging; the failOpen false control returns 500, which shows failOpen is the mechanism.

## Cluster state left running

`kind-model-cost-spike` is left running (gateway https on 127.0.0.1:49543). Differences from a fresh kind-dev profile: PassthroughModel `mock-team-a` (C2) still applied; the OpenMeter meter `llm_tokens` has the extra groupBy key `test_dim`, matching the uncommitted one-line config.yaml edit in the pack worktree; OpenMeter holds the C3 test events (user `c3user`). C4 resources were removed. Port-forwards were stopped. Delete with `make -C dev teardown CLUSTER_NAME=model-cost-spike`.

## C5: Envoy Gateway, ext_proc and OpenTelemetry APIs

Sources read (all at exact tags, cloned or downloaded into `/tmp/claude-1000/s/328115082903/scratchpad/c5src`):

- envoyproxy/gateway `v1.9.1` (commit 0260554fd4f33b787aad77a129fc0ffeb00c1f29)
- envoyproxy/ai-gateway `v1.1.0` (commit c217da8a539570ba3f6014a60c2687c29a945f1f)
- `github.com/envoyproxy/go-control-plane/envoy` `v1.39.0` (tag `envoy/v1.39.0`), plus `v1.40.0` and Envoy Gateway's pinned pseudo-version for comparison
- `google.golang.org/grpc` `v1.82.0`, `go.opentelemetry.io/otel{,/sdk,/sdk/metric,/exporters/otlp/...}` `v1.43.0`, `go.opentelemetry.io/contrib/exporters/autoexport` `v0.68.0`, `sigs.k8s.io/gateway-api` `v1.6.1`
- pack checkout `/home/chuck/devel/worktrees/pack-model-cost-spike` at aebc0db20412771fcee2bbeb2986d409ad568f7c

Legend: **[O]** observed (read in source or run), **[I]** inferred.

### C5.1 EnvoyExtensionPolicy and ExtProc (Envoy Gateway v1.9.1)

Note: in v1.9.1 the file is misspelled `api/v1alpha1/envoyextensionypolicy_types.go` (not `envoyextensionpolicy_types.go`). [O]

**Targeting HTTPRoutes by label**

- [O] `EnvoyExtensionPolicySpec` inlines `PolicyTargetReferences` and has `extProc []ExtProc` (max 16): [envoyextensionypolicy_types.go#L45-L73](https://github.com/envoyproxy/gateway/blob/v1.9.1/api/v1alpha1/envoyextensionypolicy_types.go#L45-L73).
- [O] `PolicyTargetReferences` has `targetRef` (deprecated), `targetRefs`, `targetSelectors []TargetSelector`: [policy_helpers.go#L28-L42](https://github.com/envoyproxy/gateway/blob/v1.9.1/api/v1alpha1/policy_helpers.go#L28-L42).
- [O] `TargetSelector` fields: `group` (default `gateway.networking.k8s.io`), `kind` (required), `namespaces`, `matchLabels map[string]string`, `matchExpressions`: [policy_helpers.go#L44-L78](https://github.com/envoyproxy/gateway/blob/v1.9.1/api/v1alpha1/policy_helpers.go#L44-L78).
- [O] `namespaces.from` is `Same` (default) | `All` | `Selector` (+ `selector`): [policy_helpers.go#L80-L107](https://github.com/envoyproxy/gateway/blob/v1.9.1/api/v1alpha1/policy_helpers.go#L80-L107). Unset means only HTTPRoutes in the policy's own namespace are matched.
- [O] CEL on the spec accepts a policy with only `targetSelectors` (rule is `targetRef xor targetRefs` OR `targetSelectors.size() > 0`): [envoyextensionypolicy_types.go#L39](https://github.com/envoyproxy/gateway/blob/v1.9.1/api/v1alpha1/envoyextensionypolicy_types.go#L39). There is no CEL restriction on `targetSelectors[*].kind` except under `mergeType` ([#L44](https://github.com/envoyproxy/gateway/blob/v1.9.1/api/v1alpha1/envoyextensionypolicy_types.go#L44)).
- [O] HTTPRoute kind is supported via selectors: the xRoute pass calls `resolvePolicyTargets(currPolicy.Spec.PolicyTargetReferences, routes, ...)` ([envoyextensionpolicy.go#L163-L172](https://github.com/envoyproxy/gateway/blob/v1.9.1/internal/gatewayapi/envoyextensionpolicy.go#L163-L172)), and `resolvePolicyTargetsFromSelectors` matches by GVK kind/group, namespace, then `labelSelector.Matches(obj.GetLabels())`, then a ReferenceGrant check for cross-namespace targets: [helpers.go#L1255-L1324](https://github.com/envoyproxy/gateway/blob/v1.9.1/internal/gatewayapi/helpers.go#L1255-L1324) (kind check L1271, labels L1289, cross-namespace L1294). Selectors cannot target route rules / sectionName ([envoyextensionpolicy.go#L146](https://github.com/envoyproxy/gateway/blob/v1.9.1/internal/gatewayapi/envoyextensionpolicy.go#L146)).
- [O] The model HTTPRoutes carry usable labels: AI Gateway v1.1.0 copies all `AIGatewayRoute` labels onto the generated HTTPRoute ([ai_gateway_route.go#L203-L206](https://github.com/envoyproxy/ai-gateway/blob/v1.1.0/internal/controller/ai_gateway_route.go#L203-L206), and on update [#L354-L357](https://github.com/envoyproxy/ai-gateway/blob/v1.1.0/internal/controller/ai_gateway_route.go#L354-L357)); the pack operator puts `StandardLabels(model)` on LLMModel AIGatewayRoutes (`operator/internal/controller/reconcilers/routing.go:67`, `:83`; labels at `common.go:44-51`), and PassthroughModel uses `PassthroughStandardLabels` (`passthrough.go:50-57`). Both share `app.kubernetes.io/managed-by: nebari-llm-operator` and `llm.nebari.dev/model`; `app.kubernetes.io/name` is `llmmodel` vs `passthroughmodel`.

**Processing mode: request headers only**

- [O] `processingMode` is `ExtProcProcessingMode{ request *ProcessingModeOptions, response *ProcessingModeOptions, allowModeOverride bool }`; `ProcessingModeOptions{ body *ExtProcBodyProcessingMode, attributes []string }`; body enum `Streamed | Buffered | BufferedPartial | FullDuplexStreamed`: [ext_proc_types.go#L12-L65](https://github.com/envoyproxy/gateway/blob/v1.9.1/api/v1alpha1/ext_proc_types.go#L12-L65).
- [O] Presence of `request` (even `{}`) is what turns on request-header sending: `RequestHeaderProcessing = true` when `ProcessingMode.Request != nil` ([envoyextensionpolicy.go#L1497-L1520](https://github.com/envoyproxy/gateway/blob/v1.9.1/internal/gatewayapi/envoyextensionpolicy.go#L1497-L1520)).
- [O] xDS default is everything off: `RequestHeaderMode/ResponseHeaderMode/trailers = SKIP`, `RequestBodyMode/ResponseBodyMode = NONE`; only flipped to `SEND` / a body mode when the matching field is set: [extproc.go#L231-L265](https://github.com/envoyproxy/gateway/blob/v1.9.1/internal/xds/translator/extproc.go#L231-L265). So with `processingMode: {request: {}}`: request headers SEND, request body NONE, response headers SKIP, response body NONE, trailers SKIP.
- [O] **Gotcha:** if `processingMode` is omitted entirely, nothing is sent (doc: "Default: header and body are not sent to the external processor", [ext_proc_types.go#L95-L99](https://github.com/envoyproxy/gateway/blob/v1.9.1/api/v1alpha1/ext_proc_types.go#L95-L99)). This differs from raw Envoy, whose proto default is request headers SEND. The policy MUST set `processingMode.request: {}`.

**failOpen**

- [O] `failOpen *bool`, kubebuilder default `false`; true means "bypasses the ExtProc extension and allows the traffic to pass through", and also bypasses it if the config is invalid: [ext_proc_types.go#L82-L93](https://github.com/envoyproxy/gateway/blob/v1.9.1/api/v1alpha1/ext_proc_types.go#L82-L93). Maps to Envoy `failure_mode_allow` ([extproc.go#L115-L117](https://github.com/envoyproxy/gateway/blob/v1.9.1/internal/xds/translator/extproc.go#L115-L117)), which covers stream-establish failure, stream error, message timeout and spurious responses (go-control-plane `ext_proc.pb.go` L200-L214, see C5.2). CEL forbids `failOpen: true` only with `FullDuplexStreamed` ([#L71](https://github.com/envoyproxy/gateway/blob/v1.9.1/api/v1alpha1/ext_proc_types.go#L71)); not relevant to headers-only.
- [O] `statusOnError` (4xx/5xx enum, default 500) exists but only matters when fail-closed: [ext_proc_types.go#L120-L126](https://github.com/envoyproxy/gateway/blob/v1.9.1/api/v1alpha1/ext_proc_types.go#L120-L126).

**messageTimeout**

- [O] Type `*gwapiv1.Duration` ([ext_proc_types.go#L76-L80](https://github.com/envoyproxy/gateway/blob/v1.9.1/api/v1alpha1/ext_proc_types.go#L76-L80)), a string with pattern `^([0-9]{1,5}(h|m|s|ms)){1,4}$` (gateway-api v1.6.1 `apis/v1/shared_types.go:879-880`, the version in EG's go.mod L77). Parsed with `time.ParseDuration` ([envoyextensionpolicy.go#L1477-L1483](https://github.com/envoyproxy/gateway/blob/v1.9.1/internal/gatewayapi/envoyextensionpolicy.go#L1477-L1483)) and emitted as Envoy `message_timeout` only when set ([extproc.go#L119-L121](https://github.com/envoyproxy/gateway/blob/v1.9.1/internal/xds/translator/extproc.go#L119-L121)).
- [O] Default: unset, so Envoy's default 200ms applies (EG doc says "Default: 200ms"; Envoy proto comment "If not configured, default is 200 milliseconds", go-control-plane envoy v1.39.0 `extensions/filters/http/ext_proc/v3/ext_proc.pb.go:232-241`).
- [O] Max: no EG CRD max; Envoy validates `message_timeout` in `[0s, 1h]` (`ext_proc.pb.validate.go:164-170` at envoy/v1.39.0). EG CRD would accept e.g. `99999h`, which Envoy would then reject at xDS time [I: rejection path not exercised].
- [O] Separately, EG hard-codes the gRPC stream `GrpcService.Timeout` to 10s (`defaultExtServiceRequestTimeout`, [utils.go#L31](https://github.com/envoyproxy/gateway/blob/v1.9.1/internal/xds/translator/utils.go#L31), used at [extproc.go#L105](https://github.com/envoyproxy/gateway/blob/v1.9.1/internal/xds/translator/extproc.go#L105)).

**Minimal valid YAML** [I: assembled from the types above; not applied to a cluster]

```yaml
apiVersion: gateway.envoyproxy.io/v1alpha1
kind: EnvoyExtensionPolicy
metadata:
  name: model-limit-checker
  namespace: llm-models            # policy namespace
spec:
  targetSelectors:
    - group: gateway.networking.k8s.io
      kind: HTTPRoute
      matchLabels:
        app.kubernetes.io/managed-by: nebari-llm-operator
      # namespaces:                # only if model routes live outside the policy namespace;
      #   from: All                # then each target namespace needs a ReferenceGrant
      #                            # from EnvoyExtensionPolicy -> HTTPRoute
  extProc:
    - backendRefs:
        - name: limit-checker      # Service; cross-namespace also needs a ReferenceGrant
          port: 9002
      failOpen: true
      messageTimeout: 250ms
      processingMode:
        request: {}                # REQUIRED: request headers SEND, body NONE
                                   # response omitted: response headers SKIP, body NONE
```

Outcome: pass, with two corrections to the assumptions. (a) `processingMode.request: {}` must be set explicitly; omitting `processingMode` sends nothing (Envoy Gateway's default differs from raw Envoy's). (b) Label selection defaults to the policy's own namespace; cross-namespace needs `namespaces.from` plus a ReferenceGrant in each route namespace. Also note the misspelled filename `envoyextensionypolicy_types.go`.

### C5.2 Envoy version and go-control-plane ext_proc protos

- [O] Envoy Gateway v1.9.1 default proxy image: `docker.io/envoyproxy/envoy:distroless-v1.39.1@sha256:eb2c01c1...` ([shared_types.go#L30](https://github.com/envoyproxy/gateway/blob/v1.9.1/api/v1alpha1/shared_types.go#L30)).
- [O] **The pack overrides this**: `examples/envoy-gateway.yaml:81` sets `global.images.envoyProxy.image: docker.io/envoyproxy/envoy:distroless-v1.39.6@sha256:1cac8b3a...` (generated from `operator/cmd/render-pins/templates/envoy-gateway.yaml.tmpl`). So the running proxy is Envoy 1.39.6, not 1.39.1.
- [O] Envoy Gateway's own go.mod ([go.mod#L15-L18](https://github.com/envoyproxy/gateway/blob/v1.9.1/go.mod#L15-L18)) pins `go-control-plane/envoy v1.37.1-0.20260729145720-a2d8c7492908` (pseudo-version; its `COMMIT` file is Envoy main `3bd01c3`, 2026-07-29). Its `service/ext_proc` generated code is byte-identical to `envoy/v1.39.0` (`diff -rq` empty).
- [O] Choice: **`github.com/envoyproxy/go-control-plane/envoy v1.39.0`** (tag `envoy/v1.39.0`, 2026-07-13). Its `COMMIT` is Envoy `c7c7b0d009e6`, an ancestor of Envoy `v1.39.0` by 11 commits (GitHub compare: status `behind`, 59 files, none under ext_proc). The Envoy API blob SHAs of `api/envoy/service/ext_proc/v3/external_processor.proto`, `api/envoy/extensions/filters/http/ext_proc/v3/{ext_proc,processing_mode}.proto` and `api/envoy/type/v3/http_status.proto` are identical at `c7c7b0d`, `v1.39.0`, `v1.39.1` and `v1.39.6` (GitHub contents API). So v1.39.0 matches both the EG default (1.39.1) and the pack's override (1.39.6) exactly for these protos. `envoy/v1.40.0` adds fields (flow control, drain) and needs `go 1.26.0` + grpc v1.84.0; not needed.
- [O] Go types at `envoy/v1.39.0` (`envoy/service/ext_proc/v3/external_processor.pb.go`):
  - `ProcessingRequest` [L174](https://github.com/envoyproxy/go-control-plane/blob/envoy/v1.39.0/envoy/service/ext_proc/v3/external_processor.pb.go#L174); oneof wrapper `ProcessingRequest_RequestHeaders` [L337](https://github.com/envoyproxy/go-control-plane/blob/envoy/v1.39.0/envoy/service/ext_proc/v3/external_processor.pb.go#L337); `HttpHeaders` [L688](https://github.com/envoyproxy/go-control-plane/blob/envoy/v1.39.0/envoy/service/ext_proc/v3/external_processor.pb.go#L688)
  - `ProcessingResponse` [L404](https://github.com/envoyproxy/go-control-plane/blob/envoy/v1.39.0/envoy/service/ext_proc/v3/external_processor.pb.go#L404) (oneof `Response` L418); `ProcessingResponse_RequestHeaders` [L605](https://github.com/envoyproxy/go-control-plane/blob/envoy/v1.39.0/envoy/service/ext_proc/v3/external_processor.pb.go#L605); `ProcessingResponse_ImmediateResponse` [L641](https://github.com/envoyproxy/go-control-plane/blob/envoy/v1.39.0/envoy/service/ext_proc/v3/external_processor.pb.go#L641)
  - `HeadersResponse` [L892](https://github.com/envoyproxy/go-control-plane/blob/envoy/v1.39.0/envoy/service/ext_proc/v3/external_processor.pb.go#L892); `CommonResponse` [L1142](https://github.com/envoyproxy/go-control-plane/blob/envoy/v1.39.0/envoy/service/ext_proc/v3/external_processor.pb.go#L1142)
  - `ImmediateResponse` [L1244](https://github.com/envoyproxy/go-control-plane/blob/envoy/v1.39.0/envoy/service/ext_proc/v3/external_processor.pb.go#L1244): `Status *v32.HttpStatus` (L1247, `v32` = `envoy/type/v3`), `Headers *HeaderMutation` (L1249), `Details string` (L1258)
  - `HeaderMutation` [L1376](https://github.com/envoyproxy/go-control-plane/blob/envoy/v1.39.0/envoy/service/ext_proc/v3/external_processor.pb.go#L1376) (`SetHeaders []*corev3.HeaderValueOption`, L1383)
  - `ExternalProcessorServer` / `RegisterExternalProcessorServer` / `ExternalProcessor_ProcessServer`: `external_processor_grpc.pb.go` [L78](https://github.com/envoyproxy/go-control-plane/blob/envoy/v1.39.0/envoy/service/ext_proc/v3/external_processor_grpc.pb.go#L78), [L101](https://github.com/envoyproxy/go-control-plane/blob/envoy/v1.39.0/envoy/service/ext_proc/v3/external_processor_grpc.pb.go#L101), [L109](https://github.com/envoyproxy/go-control-plane/blob/envoy/v1.39.0/envoy/service/ext_proc/v3/external_processor_grpc.pb.go#L109)
  - `HttpStatus` [type/v3/http_status.pb.go#L298](https://github.com/envoyproxy/go-control-plane/blob/envoy/v1.39.0/envoy/type/v3/http_status.pb.go#L298); `StatusCode_TooManyRequests StatusCode = 429` [#L121](https://github.com/envoyproxy/go-control-plane/blob/envoy/v1.39.0/envoy/type/v3/http_status.pb.go#L121)
- [O] Module requirements, [envoy/go.mod](https://github.com/envoyproxy/go-control-plane/blob/envoy/v1.39.0/envoy/go.mod): `go 1.25.0` (L3, toolchain go1.25.7), `google.golang.org/grpc v1.82.0` (L19), `google.golang.org/protobuf v1.36.11` (L20), `go.opentelemetry.io/proto/otlp v1.10.0` (L16).
- [O] Probe: a scratch module (`/tmp/claude-1000/s/328115082903/scratchpad/c5probe/main.go`) importing envoy v1.39.0 ext_proc + type/v3 + grpc, building a 429 `ImmediateResponse` with a `retry-after` header and a `ProcessingResponse_RequestHeaders{&HeadersResponse{}}` continue, plus `RegisterExternalProcessorServer`, passes `go vet` and `go build`.

Outcome: pass with differences. The pack runs Envoy 1.39.6 (override), not EG's default 1.39.1; ext_proc protos are identical across 1.39.0 to 1.39.6, so use `go-control-plane/envoy v1.39.0`. That module needs `go 1.25.0` and grpc `>= v1.82.0` / protobuf `>= v1.36.11`, so the operator module's `go 1.24.5` and grpc `v1.72.1` cannot host it unchanged [I: limit checker should get its own go.mod, or the operator bumps to go 1.25 / grpc 1.82].

### C5.3 OpenTelemetry Go SDK and OTLP exporters

**Version: v1.43.0, not v1.35.0**

- [O] grpc v1.82.0 (forced by go-control-plane, above) requires `go.opentelemetry.io/otel`, `/metric`, `/sdk`, `/sdk/metric`, `/trace` at `v1.43.0` ([grpc-go go.mod#L16-L20](https://github.com/grpc/grpc-go/blob/v1.82.0/go.mod#L16-L20)), and `go 1.25.0` (L3). Under MVS the OTel floor is therefore v1.43.0.
- [O] Probe: in the scratch module, `go get go.opentelemetry.io/otel@v1.35.0 go.opentelemetry.io/otel/sdk@v1.35.0` made Go **downgrade** `go-control-plane/envoy` to v1.35.0 and grpc to `v1.74.0-dev`, i.e. v1.35.0 is incompatible with the Envoy 1.39 protos.
- [O] OTel v1.43.0 set is internally consistent: `otel`, `sdk`, `otlptracegrpc`, `otlpmetricgrpc` (and the `*http` variants) all exist at v1.43.0 with `go 1.25.0`; `otlptracegrpc`/`otlpmetricgrpc` require grpc v1.80.0 and protobuf v1.36.11 ([otlptracegrpc go.mod](https://github.com/open-telemetry/opentelemetry-go/blob/v1.43.0/exporters/otlp/otlptrace/otlptracegrpc/go.mod#L17-L18)). The resolved probe go.mod: go-control-plane/envoy v1.39.0, grpc v1.82.0, protobuf v1.36.11, otel v1.43.0. Newer exists (v1.48.0) [I: v1.43.0 is the minimum that satisfies the graph; picking higher is fine but buys nothing for this spike].
- [O] If env-driven exporter selection is wanted, `go.opentelemetry.io/contrib/exporters/autoexport v0.68.0` pairs with otel v1.43.0 (its go.mod L9-L15).

**Standard env vars**

- [O] `OTEL_EXPORTER_OTLP_ENDPOINT` / `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` honoured: env reader namespace `OTEL_EXPORTER_OTLP` with keys `ENDPOINT` and `TRACES_ENDPOINT` ([otlptracegrpc internal/otlpconfig/envconfig.go#L22-L62](https://github.com/open-telemetry/opentelemetry-go/blob/v1.43.0/exporters/otlp/otlptrace/otlptracegrpc/internal/otlpconfig/envconfig.go#L22-L62)), applied in `NewGRPCConfig` ([options.go#L110-L122](https://github.com/open-telemetry/opentelemetry-go/blob/v1.43.0/exporters/otlp/otlptrace/otlptracegrpc/internal/otlpconfig/options.go#L110-L122)). Metric exporter uses the same generated config package [I: same template, not line-checked].
- [O] **`OTEL_SDK_DISABLED` is NOT honoured** by any OTel Go module read: `grep -rl OTEL_SDK_DISABLED` over the downloaded `otel`, `sdk`, `sdk/metric`, all four OTLP exporters (v1.43.0) and `contrib/exporters/autoexport` v0.68.0 returns nothing. The service must read it itself and skip provider setup (or install no-op providers). Alternative: autoexport honours `OTEL_TRACES_EXPORTER=none` / `OTEL_METRICS_EXPORTER=none` ([spans.go#L95](https://github.com/open-telemetry/opentelemetry-go-contrib/blob/exporters/autoexport/v0.68.0/exporters/autoexport/spans.go#L95), [metrics.go#L157](https://github.com/open-telemetry/opentelemetry-go-contrib/blob/exporters/autoexport/v0.68.0/exporters/autoexport/metrics.go#L157)); note autoexport defaults to `http/protobuf` ([metrics.go#L119-L121](https://github.com/open-telemetry/opentelemetry-go-contrib/blob/exporters/autoexport/v0.68.0/exporters/autoexport/metrics.go#L119-L121)).

**No endpoint / unreachable endpoint does not block startup**

- [O] With no endpoint set the gRPC exporter defaults to `localhost:4317` ([optiontypes.go#L10-L16](https://github.com/open-telemetry/opentelemetry-go/blob/v1.43.0/exporters/otlp/otlptrace/otlptracegrpc/internal/otlpconfig/optiontypes.go#L10-L16), [options.go#L114](https://github.com/open-telemetry/opentelemetry-go/blob/v1.43.0/exporters/otlp/otlptrace/otlptracegrpc/internal/otlpconfig/options.go#L114)); it does not error.
- [O] `otlptracegrpc.New` -> `otlptrace.New` -> `client.Start` -> `grpc.NewClient` ([client.go#L86-L98](https://github.com/open-telemetry/opentelemetry-go/blob/v1.43.0/exporters/otlp/otlptrace/otlptracegrpc/client.go#L86-L98)); `otlpmetricgrpc` likewise calls `grpc.NewClient` in `newClient` ([client.go#L57](https://github.com/open-telemetry/opentelemetry-go/blob/v1.43.0/exporters/otlp/otlpmetric/otlpmetricgrpc/client.go#L57)). grpc v1.82.0 `NewClient`: "No I/O is performed" and `WithBlock`/`WithTimeout` are ignored ([clientconn.go#L159-L185](https://github.com/grpc/grpc-go/blob/v1.82.0/clientconn.go#L159-L185)).
- [O] Exports run in background goroutines: `BatchSpanProcessor` ([batch_span_processor.go#L90](https://github.com/open-telemetry/opentelemetry-go/blob/v1.43.0/sdk/trace/batch_span_processor.go#L90), goroutine L166) and `PeriodicReader` (`go r.run(...)`, [periodic_reader.go#L131-L134](https://github.com/open-telemetry/opentelemetry-go/blob/v1.43.0/sdk/metric/periodic_reader.go#L131-L134)); errors go to `otel.Handle`.
- [O] Probe run: the scratch binary created both gRPC exporters, a TracerProvider with batcher and a MeterProvider with periodic reader, and exited in 0.007s both with `OTEL_EXPORTER_OTLP_ENDPOINT` unset and with it set to an unroutable `http://10.255.255.1:4317`.
- [I] `Shutdown` / `ForceFlush` against an unreachable collector can wait up to the export timeout (`DefaultTimeout` 10s, [options.go#L36](https://github.com/open-telemetry/opentelemetry-go/blob/v1.43.0/exporters/otlp/otlptrace/otlptracegrpc/internal/otlpconfig/options.go#L36); BSP `DefaultExportTimeout` 30s, batch_span_processor.go L26). Falsify: run the probe with a `Shutdown(ctx)` call and an unroutable endpoint and time it. Mitigation: pass a bounded context to Shutdown.

Outcome: differs. Use OTel Go **v1.43.0** (not v1.35.0), because grpc v1.82.0, required by go-control-plane/envoy v1.39.0, requires otel v1.43.0; pinning v1.35.0 drags go-control-plane back to the Envoy 1.35 API. `OTEL_EXPORTER_OTLP_ENDPOINT` is honoured; `OTEL_SDK_DISABLED` is not (implement it in the service, or use autoexport with `OTEL_*_EXPORTER=none`). Startup does not block with no or an unreachable endpoint (source and probe agree).

### Open note (not in C5 scope)

- [I] Filter order relative to AI Gateway's own ext_proc (router-level `envoy.filters.http.ext_proc/aigateway`, inserted by its extension server) was not checked. Since each model has its own HTTPRoute, the limit checker can identify the model from the route/labels without needing AI Gateway's body-derived headers, but if it needs those headers it must run after AI Gateway's filter. Check: `egctl config envoy-proxy listener` on a cluster with both attached and read the HCM filter order.
