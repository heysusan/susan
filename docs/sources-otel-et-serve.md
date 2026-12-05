# Sources OpenTelemetry et awf serve

Référence des directives `otlp_listen`, `otlp_trace_retention`, `otlp_max_traces` et `awf_serve` du module Caddy `nexus_dashboard`. Elles ajoutent aux runs du dossier d'états ceux d'`awf serve` et les traces OTLP d'AWF.

## Configuration

```caddyfile
nexus_dashboard {
	otlp_listen          127.0.0.1:4317
	otlp_trace_retention 10m
	otlp_max_traces      1000
	awf_serve            http://127.0.0.1:8080 park
	awf_serve            https://serve.example:8443 shop
}
```

| Directive | Obligatoire | Contenu |
|---|---|---|
| `otlp_listen` | non | Adresse `hôte:port` où le dashboard reçoit les traces OTLP gRPC. Sans elle, aucun port n'est ouvert. |
| `otlp_trace_retention` | non | Durée pendant laquelle une trace sans span racine est gardée (10m par défaut). Exige `otlp_listen`. |
| `otlp_max_traces` | non | Nombre maximal de traces en mémoire (1000 par défaut). Exige `otlp_listen`. |
| `awf_serve` | non | Adresse d'un serveur `awf serve` et nom du projet pour lequel il tourne. Répétable : un serveur par projet. |

Les serveurs déclarés par `awf_serve` s'ajoutent à ceux enregistrés par l'API `/servers`.

## Comportement

- Le récepteur n'authentifie pas l'émetteur et le projet d'un run vient du `service.name` de la trace : donnez à `otlp_listen` une adresse locale (`127.0.0.1`) ou d'un réseau de confiance.
- Pour qu'AWF envoie ses traces, ajoutez `telemetry.exporter` pointant vers `otlp_listen` dans la configuration d'AWF.
- Les spans d'AWF 0.11.0 ne portent aucun résultat. Un run vu par les traces seules s'affiche terminé avec l'issue « inconnue » ; le stockage ou un serveur `awf serve` la remplace quand il décrit le run.
- Les horodatages des traces remplacent ceux déduits des états. Le projet vient du premier serveur qui le connaît, puis du nom de service de la trace.
- Seuls les identifiants, les horaires, `service.name`, `workflow.name`, `execution_id` et `step.name` sont lus : les commandes des étapes ne sont ni gardées ni journalisées.

## État de chaque source

`GET /source` liste, en plus de l'état global, une entrée par source dans l'ordre de priorité : `states` (dossier d'états), `serve` (serveurs `awf serve`), `otlp` (traces), `operator` (opérateur). Chaque entrée porte son état (`available`, `unavailable` ou `disabled`) et l'heure de sa dernière lecture réussie. `disabled` signale une source non configurée, comme `otlp` sans `otlp_listen` : ce n'est pas une panne. `serve` est une seule entrée pour tous les serveurs `awf serve`. `GET /servers` ne liste que les serveurs enregistrés par l'API, non ceux de `awf_serve` : un serveur déclaré et injoignable n'a pas d'état propre.

## Erreurs de configuration

| Message | Cause |
|---|---|
| « The otlp_listen directive must be a host and a port » | Adresse sans port. |
| « The otlp_trace_retention directive needs otlp_listen » (idem pour `otlp_max_traces`) | Réglage donné sans récepteur. |
| « The otlp_trace_retention directive must be a positive duration » | Durée nulle, négative ou illisible. |
| « The otlp_max_traces directive must be a positive number » | Nombre nul, négatif ou illisible. |
| « The otlp_listen address could not be opened » | Port déjà utilisé : choisissez une autre adresse. |
| « The awf_serve directive needs an address and a project » | Adresse ou projet absent. |
| « The awf_serve address must start with http:// or https:// » | Adresse sans schéma ou sans hôte. |
| « The awf_serve address must start with https:// when serve_tls is set » | Serveur en clair alors que `serve_tls` est configuré. |
