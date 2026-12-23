#!/usr/bin/env bash
# bp-cinova chart test: bash products/cinova/chart/tests/render.sh [<chart dir>]
#
# D  The defaults (nothing bound, every switch off) render the ServiceAccount and the policies alone.
# B  A bound release with every switch on: the workloads; no Secret object, NodePort, ClusterRole or
#    secret in an environment; probes, resources and a read-only root on every container; the name of
#    the volume; the jobs; each client reaches what it needs and no other place.
# C  The form of the card: its defaults are those of values.yaml, and a schedule takes only what
#    Kubernetes takes.
# F  Files: the binding is read as the contract file says; each client has the settings that the program
#    needs, names and mounts the secrets it uses and no other; every class that is mounted is rendered.
# I  Images: all from the registry of the Sovereign, those of others through its proxy, pinned, and in
#    the list of Chart.yaml by their public names.
# S  Switches: without the database, the secrets, the graph or a cache no workload renders; without the
#    keys from outside the API renders and the jobs that need them are suspended. A new path of a file
#    restarts the servers that mount it.
# N  /api/v1 and /healthz are the only public paths, on the host of the endpoint or of route.host.
# R  The render refuses a switch without the registry, a missing image tag and a wrong binding.
set -euo pipefail
CHART="$(cd "${1:-$(dirname "$0")/..}" && pwd)"
CONTRACT="$CHART/../../../platform/_capabilities/postgres.yaml"
SEED="$CHART/../../catalyst/chart/templates/catalog-seed/blueprints.yaml"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
[ -f "$CHART/charts/secrets-lib-0.1.0.tgz" ] || (cd "$CHART" && helm dependency build >/dev/null)
FAIL=0
same() { if [ "$2" = "$3" ]; then echo "  PASS  $1"; else echo "  FAIL  $1"; echo "        got:  $2"; echo "        want: $3"; FAIL=1; fi; }
q() { yq ea "[$2] | join(\" \")" "$TMP/$1.yaml"; }   # q <render> <expression>: its results on one line
n() { yq ea "[$2] | length" "$TMP/$1.yaml"; }
render() {  # render <name> [helm flags]: the bound release
  local out=$1
  shift
  helm template cinova "$CHART" -f "$CHART/ci/nodeport-render-values.yaml" --api-versions cilium.io/v2 "$@" >"$TMP/$out.yaml"
}
refused() {  # refused <message> [helm flags]
  local msg=$1
  shift
  if render refused "$@" 2>"$TMP/err"; then same "refuses: $msg" "rendered" "refused"; return; fi
  same "refuses: $msg" "$(grep -c -F -- "$msg" "$TMP/err")" 1
}
WORKLOADS='select(.kind == "Deployment" or .kind == "StatefulSet" or .kind == "Pod" or .kind == "CronJob")'
CLIENTS='select((.kind == "Deployment" and .metadata.name == "cinova-api") or .kind == "CronJob")'
SPEC='(.spec.jobTemplate.spec.template.spec // .spec.template.spec // .spec)'
PODS="$WORKLOADS | $SPEC"
ALL="$PODS"' | (.containers[], (select(has("initContainers")) | .initContainers[]))'
COMPONENT='.metadata.labels["app.kubernetes.io/component"]'
CNP='select(.kind == "CiliumNetworkPolicy")'

echo "D  defaults"
helm template cinova "$CHART" --api-versions cilium.io/v2 >"$TMP/none.yaml"
kinds() { yq ea '[select(. != null) | .kind] | unique | sort | join(" ")' "$TMP/$1.yaml"; }
same "the ServiceAccount and the policies alone" "$(kinds none)" "CiliumNetworkPolicy ServiceAccount"

echo "B  bound"
render on
same "the workloads" "$(q on "$WORKLOADS | .kind + \"/\" + .metadata.name")" \
  "Deployment/cinova-api Deployment/cinova-valkey StatefulSet/cinova-neo4j CronJob/cinova-copy-users CronJob/cinova-delta CronJob/cinova-enrich CronJob/cinova-full CronJob/cinova-notify CronJob/cinova-restore-users CronJob/cinova-vertical-trailers Pod/cinova-function-test"
same "no Secret, ClusterRole or ClusterRoleBinding" "$(n on 'select(.kind == "Secret" or .kind == "ClusterRole*")')" 0
same "no secretObjects and no secretKeyRef" "$(grep -c -E 'secretObjects|secretKeyRef|secretRef' "$TMP/on.yaml" || true)" 0
same "every Service is a ClusterIP" "$(q on 'select(.kind == "Service") | .spec.type')" "ClusterIP ClusterIP ClusterIP"
same "no node port" "$(grep -c -i nodeport "$TMP/on.yaml" || true)" 0
same "no entry of env has the name of a secret" "$(n on "$ALL | select(has(\"env\")) | .env[] | select(.name | test(\"PASSWORD|TOKEN|KEY|SECRET\"))")" 0
same "eleven containers and one init container" "$(n on "$ALL")" 12
same "each requests cpu and memory and has a limit of both" \
  "$(n on "$ALL | select(.resources.requests.cpu != null and .resources.requests.memory != null and .resources.limits.memory != null and .resources.limits.cpu != null)")" 12
same "each has a read-only root and no privilege" \
  "$(n on "$ALL | select(.securityContext.readOnlyRootFilesystem == true and .securityContext.allowPrivilegeEscalation == false and .securityContext.capabilities.drop[0] == \"ALL\")")" 12
same "each pod has the pull login" "$(n on "$PODS | select(.imagePullSecrets[0].name == \"ghcr-pull\")")" 11
same "each pod runs as another user than root and without an API token" \
  "$(n on "$PODS | select(.securityContext.runAsNonRoot == true and .automountServiceAccountToken == false and .serviceAccountName == \"cinova\")")" 11
same "the three servers have both probes" \
  "$(q on 'select(.kind == "Deployment" or .kind == "StatefulSet") | .spec.template.spec.containers[] | select(has("livenessProbe") and has("readinessProbe")) | .name')" "api valkey neo4j"
same "the API has five minutes to start" \
  "$(q on 'select(.kind == "Deployment") | .spec.template.spec.containers[] | select(has("startupProbe")) | .startupProbe | .httpGet.path + " " + (.periodSeconds * .failureThreshold | tostring)')" "/healthz 300"
same "the volume of the graph has the name that the card declares" \
  "$(q on 'select(.kind == "StatefulSet") | .spec.volumeClaimTemplates[].metadata.labels["openova.io/volume-name"]')" \
  graph
same "no Temporal" "$(grep -c TEMPORAL "$TMP/on.yaml" || true)" 0
same "one API with one model call at once" \
  "$(q on 'select(.kind == "Deployment" and .metadata.name == "cinova-api") | .spec.replicas') $(q on 'select(.kind == "ConfigMap" and .metadata.name == "cinova-api") | .data.AXON_MAX_CALLS')" "1 1"
# The images of Cinova have a CMD and no ENTRYPOINT: args without a command would run as the command.
same "no container has arguments without a command" "$(n on "$ALL | select(has(\"args\") and (has(\"command\") | not))")" 0
same "the command of each container; the API and Neo4j start as their image does" \
  "$(q on "$ALL | .name + \"=\" + ([.command[]] | join(\" \")) + \";\"")" \
  "api=; valkey=tini -- /bin/sh -euc; neo4j=; prepare=/bin/sh -euc; ingestion=/usr/local/bin/ingestion; ingestion=/usr/local/bin/ingestion; ingestion=/usr/local/bin/ingestion; ingestion=/usr/local/bin/ingestion; ingestion=/usr/local/bin/ingestion; ingestion=/usr/local/bin/ingestion; ingestion=/usr/local/bin/ingestion; function-test=/bin/sh -uc;"
same "the seven jobs: time, overlap, command and arguments" \
  "$(q on 'select(.kind == "CronJob") | .spec.schedule + " " + .spec.timeZone + " " + .spec.concurrencyPolicy + " " + (.spec.jobTemplate.spec.template.spec.containers[0] | .command + .args | join(" ")) + ";"')" \
  "0 1 * * * Etc/UTC Forbid /usr/local/bin/ingestion --mode=copy-users; 0 2 * * * Etc/UTC Forbid /usr/local/bin/ingestion --mode=delta --media-type=all --country=US; 0 6 * * * Etc/UTC Forbid /usr/local/bin/ingestion --mode=enrich-only --media-type=all; 0 5 * * 0 Etc/UTC Forbid /usr/local/bin/ingestion --mode=full --media-type=all --country=US --min-votes=100 --min-popularity=1; 0 17 * * * Etc/UTC Forbid /usr/local/bin/ingestion --mode=notify; 0 0 1 1 * Etc/UTC Forbid /usr/local/bin/ingestion --mode=restore-users; 30 8 * * * Etc/UTC Forbid /usr/local/bin/ingestion --mode=vertical-trailers;"
suspended() { q "$1" 'select(.kind == "CronJob") | select(.spec.suspend) | .metadata.name'; }
same "with every switch on restore-users alone is suspended" "$(suspended on)" "cinova-restore-users"
same "a run that is cut starts again, and exit code 3 of the program ends the Job" \
  "$(yq ea '[select(.kind == "CronJob") | .spec.jobTemplate.spec | (.backoffLimit | tostring) + " " + (.podFailurePolicy.rules | to_json(0))] | unique | join(" ")' "$TMP/on.yaml")" \
  '6 [{"action":"FailJob","onExitCodes":{"containerName":"ingestion","operator":"In","values":[3]}},{"action":"Ignore","onPodConditions":[{"type":"DisruptionTarget","status":"True"}]}]'
same "each store admits its own clients on its own port" \
  "$(q on 'select(.kind == "NetworkPolicy") | .metadata.name + ":" + (.spec.ingress[0].ports[0].port | tostring) + ":" + (.spec.ingress[0].from[0].podSelector.matchExpressions[0].values | join(","))')" \
  "cinova-neo4j:7687:api,copy-users,delta,enrich,full,notify,restore-users,vertical-trailers cinova-valkey:6379:api,enrich"
same "each client reaches its hosts, on 443" \
  "$(q on "$CNP | $COMPONENT + \":\" + ([.spec.egress[] | select(has(\"toFQDNs\")) | ([.toFQDNs[] | .matchName // .matchPattern] | join(\",\")) + \":\" + .toPorts[0].ports[0].port] | join(\";\"))")" \
  "api:www.googleapis.com:443 copy-users: delta:api.themoviedb.org,query.wikidata.org,www.wikidata.org,*.wikipedia.org:443 enrich: full:api.themoviedb.org,files.tmdb.org,query.wikidata.org,www.wikidata.org,*.wikipedia.org:443 function-test: notify:api.themoviedb.org,exp.host:443 restore-users:api.themoviedb.org,query.wikidata.org,www.wikidata.org,*.wikipedia.org:443 vertical-trailers:www.googleapis.com:443"
# 53 cluster DNS, 7687 the graph, 5432 PostgreSQL, 6379 the cache, 8080 the model gateway (for the
# function test the API), 443 the hosts above
same "each client reaches what it needs" \
  "$(q on "$CNP | $COMPONENT + \":\" + ([.spec.egress[].toPorts[0].ports[0].port] | join(\",\"))")" \
  "api:53,7687,5432,6379,8080,443 copy-users:53,7687,5432 delta:53,7687,443 enrich:53,7687,6379,8080 full:53,7687,443 function-test:53,8080 notify:53,7687,5432,443 restore-users:53,7687,5432,443 vertical-trailers:53,7687,443"
same "no policy opens an address range or the world" "$(grep -c -E 'ipBlock|toCIDR|toEntities' "$TMP/on.yaml" || true)" 0
same "every pod has the policy of its client" \
  "$(q on "$CNP | .spec.endpointSelector.matchLabels[\"app.kubernetes.io/component\"]")" \
  "$(yq ea '[select(.kind == "Deployment" or .kind == "Pod" or .kind == "CronJob") | (.spec.jobTemplate.spec.template.metadata.labels // .spec.template.metadata.labels // .metadata.labels)["app.kubernetes.io/component"] | select(. != "valkey")] | sort | join(" ")' "$TMP/on.yaml")"

echo "C  the form of the card"
# From the copy that the generator writes into the seed of the catalog.
awk '$0 == "---" { on = 0 } $0 == "  name: bp-cinova" { on = 1 } on' "$SEED" | sed -n '/^  configSchema:/,/^  [a-z]/p' |
  yq -o json '.configSchema' >"$TMP/form.json"
yq -o json '.' "$CHART/values.yaml" >"$TMP/values.json"
form() { jq -r -n --slurpfile form "$TMP/form.json" --slurpfile values "$TMP/values.json" \
  "[\$form[0] | paths(type == \"object\" and has(\"default\")) as \$at | $1] | join(\" \")"; }
same "it has fields with a default" "$(form '1' | wc -w)" 17
same "each default is that of values.yaml" \
  "$(form '[$at[] | select(. != "properties")] as $value | select(getpath($at).default != ($values[0] | getpath($value))) | $value | join(".")')" ""
schedules() { jq -r --arg line "$1" '[.properties.ingestion.properties.jobs.properties[].properties.schedule.pattern as $p | $line | test($p)] | unique | join(" ")' "$TMP/form.json"; }
for line in '0 1 * * *' '59 23 31 12 6' '* * * * *'; do same "a schedule takes $line" "$(schedules "$line")" true; done
for line in '60 1 * * *' '0 24 * * *' '0 0 0 * *' '0 0 32 * *' '0 0 1 0 *' '0 0 1 13 *' '0 0 * * 7' '0 1 * *' '*/0 1 * * *' '0 1 * * * *'; do
  same "and not $line" "$(schedules "$line")" false
done
render many --set-json 'models.maxConcurrent=1000000'
same "a large number of calls stays an integer" "$(q many 'select(.kind == "ConfigMap" and .metadata.name == "cinova-api") | .data.AXON_MAX_CALLS')" 1000000

echo "F  files"
yq ea 'select(.kind == "SecretProviderClass" and .metadata.name == "cinova-db") | .spec.parameters.objects' "$TMP/on.yaml" >"$TMP/binding.yaml"
same "the binding is read as the contract file says" "$(yq '[.[] | .objectName + "=" + .secretKey] | join(" ")' "$TMP/binding.yaml")" \
  "$(yq '[.spec.contracts[] | select(.version == "v1") | .keys[] | .name + "=" + .name] | join(" ")' "$CONTRACT")"
same "from the binding's path" "$(yq '[.[].secretPath] | unique | join(" ")' "$TMP/binding.yaml")" "mounted/data/default/shared/binding-db/e1"
same "the other classes: file, path, field" \
  "$(q on 'select(.kind == "SecretProviderClass" and .metadata.name != "cinova-db") | .metadata.name + " " + (.spec.parameters.objects | from_yaml | .[] | .objectName + " " + .secretPath + " " + .secretKey) + ";"')" \
  "cinova-expo value mounted/data/default/shared/user-expo-access-token/e1 value; cinova-jwt-secret value mounted/data/default/sa/cinova/jwt-secret/e1 password; cinova-model-key value mounted/data/default/shared/model-key-cinova/e1 key; cinova-neo4j-password value mounted/data/default/sa/cinova/neo4j-password/e1 password; cinova-tmdb value mounted/data/default/shared/user-tmdb-api-key/e1 value; cinova-valkey-password value mounted/data/default/sa/cinova/valkey-password/e1 password; cinova-youtube value mounted/data/default/shared/user-youtube-api-key/e1 value;"
# settings and mounts <render>: per client the secrets its settings name, and those it mounts
settings() { q "$1" "select(.kind == \"ConfigMap\") | select(.data | has(\"NEO4J_URI\")) | $COMPONENT + \":\" + ([.data | to_entries | .[] | select(.key == \"*_FILE\") | .value | sub(\"^/var/run/secrets/openova/(.*)/value\$\", \"\${1}\")] | sort | join(\",\"))"; }
mounts() { q "$1" "$CLIENTS | $COMPONENT + \":\" + ([$SPEC | .containers[0].volumeMounts[] | select(.mountPath == \"/var/run/secrets/openova/*\") | .mountPath | sub(\"^/var/run/secrets/openova/\", \"\")] | sort | join(\",\"))"; }
WANT="api:jwt-secret,model-key,neo4j-password,valkey-password,youtube copy-users:jwt-secret,neo4j-password delta:jwt-secret,neo4j-password,tmdb enrich:jwt-secret,model-key,neo4j-password,valkey-password full:jwt-secret,neo4j-password,tmdb notify:expo,jwt-secret,neo4j-password,tmdb restore-users:jwt-secret,neo4j-password,tmdb vertical-trailers:jwt-secret,neo4j-password,youtube"
same "each client names the secrets it uses" "$(settings on)" "$WANT"
same "and mounts them" "$(mounts on)" "$WANT"
same "and the database login" "$(n on "$CLIENTS | $SPEC | .containers[0].volumeMounts[] | select(.mountPath == \"/bindings/db\")")" 8
same "each client reads its own settings" "$(q on "$CLIENTS | $COMPONENT + \"=\" + ($SPEC | .containers[0].envFrom[0].configMapRef.name)")" \
  "api=cinova-api copy-users=cinova-copy-users delta=cinova-delta enrich=cinova-enrich full=cinova-full notify=cinova-notify restore-users=cinova-restore-users vertical-trailers=cinova-vertical-trailers"
classes() { q "$1" 'select(.kind == "SecretProviderClass") | .metadata.name'; }
mounted() { yq ea "[$PODS | select(has(\"volumes\")) | .volumes[] | select(has(\"csi\")) | .csi.volumeAttributes.secretProviderClass] | unique | sort | join(\" \")" "$TMP/$1.yaml"; }
same "every class that is mounted is rendered, and no other" "$(classes on)" "$(mounted on)"

echo "I  images"
D0=sha256:0000000000000000000000000000000000000000000000000000000000000000
P=registry.example.org/proxy-dockerhub
OWN="$(yq '.cache.image' "$CHART/values.yaml") $(yq '.graph.image' "$CHART/values.yaml") $(yq '.secrets.image' "$CHART/values.yaml")"
same "every image comes from the registry of the Sovereign" "$(yq ea "[$ALL | .image] | unique | sort | join(\" \")" "$TMP/on.yaml")" \
  "registry.example.org/openova-io/openova/cinova-api:0000000@$D0 registry.example.org/openova-io/openova/cinova-ingestion:0000000@$D0 registry.example.org/$(yq '.graph.image' "$CHART/values.yaml") registry.example.org/$(yq '.cache.image' "$CHART/values.yaml")"
same "so does that of the birth Job, whose identity the store knows" \
  "$(q on 'select(.kind == "Job") | .spec.template.spec | .containers[0].image + " " + .serviceAccountName')" "$P/curlimages/curl:8.10.1 cinova-secrets-birth"
same "the stores are pinned by version and digest" \
  "$(n on "$ALL | select(.image | test(\"/(valkey|neo4j):[0-9]+\\.[0-9]+\\.[0-9]+[a-z-]*@sha256:[0-9a-f]{64}\$\"))")" 3
same "Chart.yaml lists the public images by their public names" \
  "$(yq '.annotations["artifacthub.io/images"]' "$CHART/Chart.yaml" | yq '[.[].image] | join(" ")')" "${OWN//proxy-dockerhub/docker.io}"

same "the graph takes its password from the file that prepare writes, and no setting from the addresses of Services" \
  "$(q on 'select(.kind == "StatefulSet") | .spec.template.spec | (.containers[0] | (.env[] | select(.name == "NEO4J_AUTH_PATH") | .value) + " " + (.volumeMounts[] | select(.name == "auth") | .mountPath)) + " " + (.enableServiceLinks | tostring)')" \
  "/run/neo4j-auth/neo4j /run/neo4j-auth false"

render own --set imagesFrom=ghcr.io,api.image.repository=ghcr.io/example/api,ingestion.image.repository=ghcr.io/example/ingestion
same "imagesFrom: the two images of Cinova from there, the others through the proxy" \
  "$(q own "$ALL | .image | sub(\"[:@].*\", \"\")" | tr ' ' '\n' | sort -u | tr '\n' ' ')" \
  "ghcr.io/example/api ghcr.io/example/ingestion registry.example.org/proxy-dockerhub/library/neo4j registry.example.org/proxy-dockerhub/valkey/valkey "
render noregistry --set global.imageRegistry=
same "without a registry: the images of others through the proxy of the platform" \
  "$(q noregistry "$ALL | .image | select(test(\"proxy-dockerhub\")) | sub(\"/.*\", \"\")" | tr ' ' '\n' | sort -u) $(q noregistry 'select(.kind == "Job") | .spec.template.spec.containers[0].image')" \
  "harbor.openova.io harbor.openova.io/proxy-dockerhub/curlimages/curl:8.10.1"

echo "S  switches"
for off in secrets.generate cache.install graph.install; do
  render off --set "$off=false"
  same "no workload without $off" "$(n off "$WORKLOADS")$(n off 'select(.kind == "Job" or .kind == "HTTPRoute" or .kind == "SecretProviderClass")')" 00
done
render unbound --set-json 'bindings={}'
same "no workload without the database" "$(n unbound "$WORKLOADS")" 0
render bare --set modelKey.enabled=false,credentials.tmdb.enabled=false,credentials.youtube.enabled=false,credentials.expo.enabled=false
same "without the keys from outside the API and the stores render" "$(q bare 'select(.kind == "Deployment" or .kind == "StatefulSet") | .metadata.name')" "cinova-api cinova-valkey cinova-neo4j"
same "and no class of a key" "$(classes bare)" "cinova-db cinova-jwt-secret cinova-neo4j-password cinova-valkey-password"
BARE="api:jwt-secret,neo4j-password,valkey-password copy-users:jwt-secret,neo4j-password delta:jwt-secret,neo4j-password enrich:jwt-secret,neo4j-password,valkey-password full:jwt-secret,neo4j-password notify:jwt-secret,neo4j-password restore-users:jwt-secret,neo4j-password vertical-trailers:jwt-secret,neo4j-password"
# What the program refuses to start without in every mode (config.Load), each as a value or as a file.
for name in DATABASE_BINDING_DIR NEO4J_URI NEO4J_USER NEO4J_PASSWORD REDIS_URL JWT_SECRET AXON_URL; do
  same "each client still has $name" "$(n bare "select(.kind == \"ConfigMap\") | .data | select(((.$name // .${name}_FILE) | length) > 0)")" 8
done
same "no setting names one and no pod mounts one" "$(settings bare) $(mounts bare)" "$BARE $BARE"
same "the API does not reach YouTube" "$(q bare "$CNP | select($COMPONENT == \"api\") | .spec.egress[] | select(has(\"toFQDNs\")) | .toFQDNs[].matchName")" ""
same "the jobs that need one are suspended" "$(suspended bare)" "cinova-delta cinova-enrich cinova-full cinova-notify cinova-restore-users cinova-vertical-trailers"
render nomodel --set modelKey.enabled=false
same "without the model key: enrich" "$(suspended nomodel)" "cinova-enrich cinova-restore-users"
render notmdb --set credentials.tmdb.enabled=false
same "without TMDB: delta, full and notify" "$(suspended notmdb)" "cinova-delta cinova-full cinova-notify cinova-restore-users"
render noyoutube --set credentials.youtube.enabled=false
same "without YouTube: vertical-trailers" "$(suspended noyoutube)" "cinova-restore-users cinova-vertical-trailers"
render noexpo --set credentials.expo.enabled=false
same "without Expo: notify" "$(suspended noexpo)" "cinova-notify cinova-restore-users"
checksums() { yq ea '[select(.kind == "Deployment" or .kind == "StatefulSet") | .metadata.name + " " + .spec.template.metadata.annotations["checksum/config"]] | .[]' "$TMP/$1.yaml" | sort; }
checksums on >"$TMP/on.sums"
restarts() {  # restarts <servers> <helm flags>
  local want=$1
  shift
  render again "$@"
  checksums again >"$TMP/again.sums"
  same "$* restarts $want" "$(comm -13 "$TMP/on.sums" "$TMP/again.sums" | cut -d' ' -f1 | paste -sd' ')" "$want"
}
restarts "" --set modelKey.enabled=true
restarts "cinova-api" --set modelKey.enabled=false
restarts "cinova-api" --set models.chat=other
restarts "cinova-api" --set bindings.db.path=mounted/data/default/shared/binding-db/e2
restarts "cinova-api" --set generatedSecrets.jwt-secret.epoch=2
restarts "cinova-api cinova-neo4j" --set generatedSecrets.neo4j-password.epoch=2
restarts "cinova-api cinova-valkey" --set generatedSecrets.valkey-password.epoch=2
render cache --set cache.install=false,cache.host=other,cache.port=6380,cache.passwordFile=
same "another cache: its address, no password, and no Valkey of the chart" \
  "$(q cache 'select(.kind == "ConfigMap" and .metadata.name == "cinova-api") | .data | .REDIS_URL + " " + .REDIS_PASSWORD_FILE') $(n cache 'select(.metadata.name == "cinova-valkey")')" \
  "redis://other:6380/0  0"

echo "N  public route"
same "two paths and no other" "$(q on 'select(.kind == "HTTPRoute") | .spec.rules[].matches[].path | .type + ":" + .value')" "PathPrefix:/api/v1 Exact:/healthz"
same "the host of the endpoint, to the API" \
  "$(q on 'select(.kind == "HTTPRoute") | .spec.hostnames[0] + " " + .spec.rules[0].backendRefs[0].name + ":" + (.spec.rules[0].backendRefs[0].port | tostring)')" "cinova.example.org cinova:8080"
render host --set route.host=api.example.org
same "route.host wins" "$(q host 'select(.kind == "HTTPRoute") | .spec.hostnames | join(",")')" "api.example.org"
render nohost --set-json 'openova.endpoints=[]'
same "no host, no route" "$(n nohost 'select(.kind == "HTTPRoute")')" 0

echo "R  refusals"
refused 'api.image.tag is empty' --set api.image.tag=
refused 'ingestion.image.tag is empty' --set ingestion.image.tag=
render alias --set bindings.db.path=mounted/data/default/shared/binding-cinova-db/e1
same "takes the binding under the name of the product" "$(n alias "$WORKLOADS")" 11
refused 'is not mounted/data/other/shared/binding-db/e<N>' --namespace other
refused 'is not mounted/data/default/shared/binding-db/e<N> or binding-cinova-db/e<N>' --set bindings.db.path=mounted/data/default/shared/binding-other-db/e1
refused 'want postgres/v1' --set bindings.db.contract=v2
refused 'mountPath /data, want /bindings/db' --set bindings.db.mountPath=/data
refused 'want db alone' --set bindings.other.path=x

[ "$FAIL" = 0 ] || { echo "bp-cinova chart test: FAIL"; exit 1; }
echo "bp-cinova chart test: PASS"
