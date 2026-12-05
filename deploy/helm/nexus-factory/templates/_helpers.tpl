{{/* Registre des images : celui de Forgejo par défaut. */}}
{{- define "nexus.registry" -}}
{{ .Values.images.registry | default (printf "forgejo.%s" .Values.domain) }}
{{- end }}

{{/* Image de ce dépôt : include "nexus.image" (dict "ctx" . "name" "nexus-operator") */}}
{{- define "nexus.image" -}}
{{ include "nexus.registry" .ctx }}/{{ .ctx.Values.images.owner | default .ctx.Values.forge.user }}/{{ .name }}:{{ .ctx.Values.images.tag }}
{{- end }}

{{/*
Valeur d'un Secret déjà présent dans le cluster, sinon `default`. Garde les secrets générés d'une mise à jour à l'autre.
include "nexus.keep" (dict "ns" "nexus-system" "name" "nexus-x" "key" "k" "default" (randAlphaNum 48))
*/}}
{{- define "nexus.keep" -}}
{{- $s := lookup "v1" "Secret" .ns .name -}}
{{- if and $s $s.data (hasKey $s.data .key) -}}{{ index $s.data .key | b64dec }}{{- else -}}{{ .default }}{{- end -}}
{{- end }}

{{/* Ingress d'un service public : include "nexus.ingress" (dict "ctx" . "name" "forgejo" "ns" ns "host" "forgejo.x" "service" "forgejo" "port" 3000) */}}
{{- define "nexus.ingress" -}}
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: {{ .name }}
  namespace: {{ .ns }}
  {{- $ann := dict }}
  {{- if .ctx.Values.ingress.tls.enabled }}{{ $_ := set $ann "cert-manager.io/cluster-issuer" .ctx.Values.ingress.tls.clusterIssuer }}{{ end }}
  {{- $_ := merge $ann .ctx.Values.ingress.annotations }}
  {{- /* Optional "middlewares": the full Traefik annotation value, set after the merge so that no value overrides it. */}}
  {{- with .middlewares }}{{ $_ := set $ann "traefik.ingress.kubernetes.io/router.middlewares" . }}{{ end }}
  {{- with $ann }}
  annotations:
    {{- toYaml . | nindent 4 }}
  {{- end }}
spec:
  ingressClassName: {{ .ctx.Values.ingress.className }}
  {{- if .ctx.Values.ingress.tls.enabled }}
  tls:
    - hosts: [{{ .host }}]
      secretName: {{ .name }}-tls
  {{- end }}
  rules:
    - host: {{ .host }}
      http:
        paths:
          - path: /
            pathType: Prefix
            backend: { service: { name: {{ .service }}, port: { number: {{ .port }} } } }
{{- end }}

{{/* Échoue si cert-manager ou Kueue manquent. */}}
{{- define "nexus.requirements" -}}
{{- if .Values.requirements.check -}}
{{- if not (.Capabilities.APIVersions.Has "cert-manager.io/v1") -}}
{{- fail "cert-manager manque : installez-le avant ce chart (voir README.md, section Prérequis)." -}}
{{- end -}}
{{- if not (.Capabilities.APIVersions.Has "kueue.x-k8s.io/v1beta2") -}}
{{- fail "Kueue manque, ou ne sert pas kueue.x-k8s.io/v1beta2 : installez-le avant ce chart (voir README.md, section Prérequis)." -}}
{{- end -}}
{{- end -}}
{{- end }}
