{{- /*
cinova.postgresKeys: the keys of the contract postgres/v1 in the order of
platform/_capabilities/postgres.yaml; chart/tests/render.sh compares the two.
*/ -}}
{{- define "cinova.postgresKeys" -}}
{{- toJson (list "type" "provider" "host" "port" "database" "username" "password" "sslmode" "ca.crt") -}}
{{- end }}

{{- /*
cinova.ready: "true" once everything is there that both programs refuse to start without: the bound
database, the generated secrets, the graph and a cache. Until then the chart renders its ServiceAccount
and its network policies alone. The render fails on a switch without the registry its image comes from,
and on another alias, contract, path or mount path of the binding.
*/ -}}
{{- define "cinova.ready" -}}
{{- $v := .Values }}
{{- range $switch, $on := dict "secrets.generate" $v.secrets.generate "cache.install" $v.cache.install "graph.install" $v.graph.install }}
{{- if and $on (not $v.global.imageRegistry) }}{{ fail (printf "bp-cinova: %s is on and global.imageRegistry is empty; set the registry of the Sovereign" $switch) }}{{ end }}
{{- end }}
{{- with $v.bindings }}
{{- if ne (keys . | sortAlpha | join ",") "db" }}{{ fail (printf "bp-cinova: bindings names %s, want db alone" (keys . | sortAlpha | join ",")) }}{{ end }}
{{- $b := .db }}
{{- if not (kindIs "map" $b) }}{{ fail "bp-cinova: bindings.db is not a map" }}{{ end }}
{{- $id := printf "%v/%v" $b.capability $b.contract }}
{{- if ne $id "postgres/v1" }}{{ fail (printf "bp-cinova: bindings.db is %s, want postgres/v1" $id) }}{{ end }}
{{- if not (regexMatch (printf "^mounted/data/%s/shared/binding-db/e[1-9][0-9]*$" $.Release.Namespace) (toString $b.path)) }}
{{- fail (printf "bp-cinova: bindings.db.path %v is not mounted/data/%s/shared/binding-db/e<N>" $b.path $.Release.Namespace) }}
{{- end }}
{{- if ne (toString $b.mountPath) "/bindings/db" }}{{ fail (printf "bp-cinova: bindings.db.mountPath %v, want /bindings/db" $b.mountPath) }}{{ end }}
{{- if and $v.secrets.generate $v.graph.install (or $v.cache.install $v.cache.host) }}true{{ end }}
{{- end }}
{{- end }}

{{- /*
cinova.pivotImage: argument repo, tag, root. imagesFrom, or else global.imageRegistry, takes the place
of the registry host of repo when set, as chargeback.pivotImage does in products/chargeback/chart.
*/ -}}
{{- define "cinova.pivotImage" -}}
{{- $repo := .repo -}}
{{- $tag := .tag -}}
{{- $registry := .root.Values.imagesFrom | default .root.Values.global.imageRegistry | default "" -}}
{{- if $registry -}}
{{- $parts := splitList "/" $repo -}}
{{- $rest := $repo -}}
{{- if gt (len $parts) 1 -}}
{{- $rest = rest $parts | join "/" -}}
{{- end -}}
{{- $repo = printf "%s/%s" (trimSuffix "/" $registry) $rest -}}
{{- end -}}
{{- printf "%s:%s" $repo $tag -}}
{{- end }}

{{- /*
cinova.image: argument root and program (api or ingestion): its image, built and signed by the platform.
cinova.proxyImage: argument root and image: a public image, through the proxy of the Sovereign's registry.
*/ -}}
{{- define "cinova.image" -}}
{{- $image := (index .root.Values .program).image -}}
{{- if not $image.tag }}{{ fail (printf "bp-cinova: %s.image.tag is empty: the platform has not built this image yet" .program) }}{{ end -}}
{{- $tag := $image.tag -}}
{{- with $image.digest }}{{ $tag = printf "%s@%s" $tag . }}{{ end -}}
{{- include "cinova.pivotImage" (dict "repo" $image.repository "tag" $tag "root" .root) | quote -}}
{{- end }}

{{- define "cinova.proxyImage" -}}
{{- printf "%s/%s" (trimSuffix "/" .root.Values.global.imageRegistry) .image -}}
{{- end }}

{{- /* cinova.publicHost: route.host, else the first hostname of openova.endpoints, else empty (no route). */ -}}
{{- define "cinova.publicHost" -}}
{{- $host := .Values.route.host -}}
{{- range (dig "openova" "endpoints" (list) (.Values | toJson | fromJson)) }}{{ if not $host }}{{ $host = .hostname }}{{ end }}{{ end -}}
{{- $host -}}
{{- end }}

{{- /* cinova.labels and cinova.selector: argument root, component. */ -}}
{{- define "cinova.labels" -}}
app.kubernetes.io/name: bp-cinova
app.kubernetes.io/instance: {{ .root.Release.Name }}
app.kubernetes.io/managed-by: {{ .root.Release.Service }}
{{- with .component }}
app.kubernetes.io/component: {{ . }}
{{- end }}
catalyst.openova.io/blueprint: bp-cinova
{{- end }}

{{- define "cinova.selector" -}}
app.kubernetes.io/name: bp-cinova
app.kubernetes.io/instance: {{ .root.Release.Name }}
app.kubernetes.io/component: {{ .component }}
{{- end }}

{{- /*
cinova.clients: what the API and each job need, by name, as JSON: postgres, keys (of cinova.secrets, from
outside) and hosts. The API runs without each of its keys, a job does not. It calls YouTube only with
that key.
*/ -}}
{{- define "cinova.clients" -}}
{{- $hosts := ternary .Values.api.hosts list .Values.credentials.youtube.enabled }}
{{- $clients := dict "api" (dict "postgres" true "keys" (list "model-key" "youtube") "hosts" $hosts) }}
{{- range $name, $job := .Values.ingestion.jobs }}
{{- $_ := set $clients $name (dict "postgres" $job.postgres "keys" ($job.keys | default list) "hosts" ($job.hosts | default list)) }}
{{- end }}
{{- toJson $clients }}
{{- end }}

{{- /*
cinova.secrets: every secret besides the database login, by name, as JSON: its path and field in OpenBao,
the setting of Cinova that names its file, and whether it is there. Each is one SecretProviderClass
<release>-<name>, mounted as the file /var/run/secrets/openova/<name>/value.
*/ -}}
{{- define "cinova.secrets" -}}
{{- $at := printf "mounted/data/%s" .Release.Namespace }}
{{- $all := dict "model-key" (dict "setting" "AXON_API_KEY_FILE" "on" .Values.modelKey.enabled "path" (printf "%s/shared/model-key-cinova/e1" $at) "field" "key") }}
{{- range $name, $setting := dict "tmdb" "TMDB_API_KEY_FILE" "youtube" "YOUTUBE_API_KEY_FILE" "expo" "EXPO_ACCESS_TOKEN_FILE" }}
{{- $c := index $.Values.credentials $name }}
{{- $_ := set $all $name (dict "setting" $setting "on" $c.enabled "path" (printf "%s/shared/user-%s/e1" $at $c.name) "field" "value") }}
{{- end }}
{{- range $name, $setting := dict "jwt-secret" "JWT_SECRET_FILE" "neo4j-password" "NEO4J_PASSWORD_FILE" "valkey-password" "REDIS_PASSWORD_FILE" }}
{{- $epoch := int (index $.Values.generatedSecrets $name).epoch }}
{{- $_ := set $all $name (dict "setting" $setting "on" true "path" (printf "%s/sa/%s/%s/e%d" $at $.Release.Name $name $epoch) "field" "password") }}
{{- end }}
{{- toJson $all }}
{{- end }}

{{- /*
cinova.files: argument root and keys: the names of the secrets one client mounts, as JSON. Every run of
both programs loads the token secret and the graph password; whoever calls the models also reads the cache.
*/ -}}
{{- define "cinova.files" -}}
{{- $all := include "cinova.secrets" .root | fromJson }}
{{- $names := list "jwt-secret" "neo4j-password" }}
{{- if has "model-key" .keys }}{{ $names = append $names "valkey-password" }}{{ end }}
{{- $on := list }}
{{- range concat $names .keys }}{{ if (index $all .).on }}{{ $on = append $on . }}{{ end }}{{ end }}
{{- toJson $on }}
{{- end }}

{{- /*
cinova.settings: argument root and keys: the settings of one client, as JSON. Both programs load the same
settings and refuse to start without the addresses, also in a run that does not use them.
*/ -}}
{{- define "cinova.settings" -}}
{{- $v := .root.Values }}
{{- $release := .root.Release.Name }}
{{- $settings := dict
  "PORT" "8080"
  "DATABASE_BINDING_DIR" "/bindings/db"
  "NEO4J_URI" (printf "bolt://%s-neo4j:7687" $release)
  "NEO4J_USER" "neo4j"
  "REDIS_URL" (printf "redis://%s:%d/0" ($v.cache.host | default (printf "%s-valkey" $release)) (int $v.cache.port))
  "AXON_URL" $v.models.baseURL
  "AXON_MAX_CALLS" (int $v.models.maxConcurrent | toString)
  "AXON_CHAT_MODEL" $v.models.chat
  "AXON_SEARCH_MODEL" $v.models.search
  "AXON_ENRICHMENT_MODEL" $v.models.enrichment }}
{{- $all := include "cinova.secrets" .root | fromJson }}
{{- range include "cinova.files" . | fromJsonArray }}
{{- $_ := set $settings (index $all .).setting (printf "/var/run/secrets/openova/%s/value" .) }}
{{- end }}
{{- if hasKey $settings "REDIS_PASSWORD_FILE" }}{{ $_ := set $settings "REDIS_PASSWORD_FILE" $v.cache.passwordFile }}{{ end }}
{{- toJson $settings }}
{{- end }}

{{- /*
cinova.checksum: the annotation that starts a server again. Argument root, names (the secrets of
cinova.secrets a server mounts) and also (whatever else it reads). A server reads its files only when it
starts, so another path has to start it again.
*/ -}}
{{- define "cinova.checksum" -}}
{{- $all := include "cinova.secrets" .root | fromJson }}
{{- $read := .also | default list }}
{{- range .names }}{{ $read = append $read (index $all .).path }}{{ end -}}
checksum/config: {{ toJson $read | sha256sum | trunc 16 | quote }}
{{- end }}

{{- /* cinova.pod: the identity and the pull login of every pod. */ -}}
{{- define "cinova.pod" -}}
serviceAccountName: {{ .Release.Name }}
automountServiceAccountToken: false
{{- with .Values.imagePullSecrets }}
imagePullSecrets:
  {{- toYaml . | nindent 2 }}
{{- end }}
{{- end }}

{{- /*
cinova.secretMounts and cinova.secretVolumes: argument root and names, the secrets of cinova.secrets a pod
mounts. cinova.mounts and cinova.volumes: argument root and keys, those of one client and the database
login.
*/ -}}
{{- define "cinova.secretMounts" -}}
{{- range .names }}
- name: {{ . }}
  mountPath: /var/run/secrets/openova/{{ . }}
  readOnly: true
{{- end }}
{{- end }}

{{- define "cinova.secretVolumes" -}}
{{- $release := .root.Release.Name }}
{{- range .names }}
- name: {{ . }}
  csi:
    driver: secrets-store.csi.k8s.io
    readOnly: true
    volumeAttributes:
      secretProviderClass: {{ $release }}-{{ . }}
{{- end }}
{{- end }}

{{- define "cinova.mounts" -}}
- name: db
  mountPath: /bindings/db
  readOnly: true
{{- include "cinova.secretMounts" (dict "names" (include "cinova.files" . | fromJsonArray)) }}
{{- end }}

{{- define "cinova.volumes" -}}
{{- include "cinova.secretVolumes" (dict "root" .root "names" (prepend (include "cinova.files" . | fromJsonArray) "db")) }}
{{- end }}

{{- /* cinova.podSecurity: argument uid, gid. */ -}}
{{- define "cinova.podSecurity" -}}
runAsNonRoot: true
runAsUser: {{ .uid }}
runAsGroup: {{ .gid }}
fsGroup: {{ .gid }}
fsGroupChangePolicy: OnRootMismatch
seccompProfile:
  type: RuntimeDefault
{{- end }}

{{- define "cinova.containerSecurity" -}}
allowPrivilegeEscalation: false
readOnlyRootFilesystem: true
capabilities:
  drop: [ALL]
{{- end }}
