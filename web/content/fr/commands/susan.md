---
title: "susan"
description: "Client en ligne de commande du tableau de bord : demander, lister, lire, suivre et annuler des runs, totaliser leurs jetons et vérifier une stack."
status: "Toutes"
weight: 1
---

`susan` dialogue avec le tableau de bord (le service `nexus-dashboard` ; voir le [glossaire](../../glossary/)) par son API HTTP. Il demande un run (une exécution d'un workflow, le fichier YAML des étapes que suit un agent d'IA) et le rattache à un item (une unité de travail du tableau de bord, sur laquelle le run dépose ses questions), liste les runs, lit l'état d'un run, le suit jusqu'à sa fin, l'annule, totalise par modèle les jetons consommés par un projet, et vérifie la stack d'un dossier avant tout commit. Le tableau de bord transmet à l'opérateur (le service `nexus-operator`, qui lance les runs et tient leur file) les lectures, le suivi, les annulations et l'essai à blanc d'une stack : `susan` ne joint jamais l'opérateur directement. Il fonctionne de la même façon dans les configurations [poste unique](../../setups/workstation/) et [homelab](../../setups/homelab/).

Le code source est dans `cmd/susan/` du dépôt. Depuis un clone, `go build ./cmd/susan` compile le binaire.

La sortie lisible et les messages d'erreur sont en français. La sortie JSON emploie des clés et des codes stables, en anglais, en snake_case (`item_created`, `queue_position`).

## Synopsis

```
susan submit --project P --workflow W [--item I] [--input nom=valeur]...
susan list [--project P] [--state S]
susan get RUN
susan watch RUN
susan cancel RUN
susan usage --project P [--since 24h|DATE] [--until DATE]
susan stack check --project P [--dir D]
susan solo login [--endpoint URL] [--project NOM]
susan help | --help | -h
```

Chaque commande accepte `--output text` (par défaut) ou `--output json`. Les options se placent avant ou après l'identifiant du run : `susan get RUN --output json` et `susan get --output json RUN` sont équivalents.

| Commande | Route du tableau de bord |
|---|---|
| `submit` | `POST /api/runs` |
| `list` | `GET /api/operator/v1/runs` |
| `get` | `GET /api/operator/v1/runs/{id}` |
| `watch` | `GET /api/operator/v1/runs/{id}/events` |
| `cancel` | `POST /api/operator/v1/runs/{id}/cancel` |
| `usage` | `GET /api/operator/v1/usage` |
| `stack check` | `POST /api/operator/v1/stacks/check` |
| `solo login` | aucune : la commande lit le jeton par Docker |

Les routes `/api/operator/v1/...` forment le relais : le tableau de bord les transmet à l'opérateur et rend sa réponse telle quelle.

## Connexion au tableau de bord

| Clé | Variable | Clé de `susan/config.json` |
|---|---|---|
| Adresse du tableau de bord | `SUSAN_ENDPOINT` | `endpoint` |
| Jeton client | `SUSAN_TOKEN` | `token` |

Le jeton client est le jeton que `susan` présente au tableau de bord, en `Authorization: Bearer <jeton>` à chaque requête. Il est distinct du jeton d'API de l'opérateur, que seul le tableau de bord détient.

- Chaque clé se lit d'abord dans l'environnement. `susan/config.json`, dans le dossier de configuration de l'utilisateur, n'est lu que si une des deux variables manque. L'adresse et le jeton peuvent venir de sources différentes.
- Le dossier de configuration de l'utilisateur est `$XDG_CONFIG_HOME`, par défaut `~/.config`, sous Linux, et `~/Library/Application Support` sous macOS.
- Un fichier absent laisse les clés manquantes vides. Un fichier illisible ou un JSON invalide termine la commande avec `config_invalid`.
- Quand le jeton utilisé vient du fichier, le fichier doit être en mode `0600`. Un droit quelconque du groupe ou des autres termine la commande avec `config_insecure`, avant toute requête : `chmod 600 ~/.config/susan/config.json` corrige le mode.
- Sans adresse, ou sans jeton, la commande se termine avec `config_missing`, avant toute requête.
- Le jeton ne se passe jamais en argument de ligne de commande.

L'adresse est une URL `https://` avec un nom d'hôte. `http://` n'est accepté que sur la boucle locale (`localhost`, `127.0.0.0/8`, `::1`). Une adresse qui contient un nom d'utilisateur, un mot de passe, une chaîne de requête ou un fragment termine la commande avec `config_invalid`. Un chemin est conservé : avec `https://dashboard.example.test/base`, les requêtes partent vers `https://dashboard.example.test/base/api/...`.

`susan` suit les variables `HTTPS_PROXY`, `HTTP_PROXY` et `NO_PROXY`. Il attend au plus 30 secondes les en-têtes d'une réponse et ne fixe aucun délai global, pour que `watch` puisse suivre un run long.

### Jeton client sur le cluster

Sur un cluster homelab, le jeton client est la clé `token` du Secret `nexus-dashboard-client-token`, dans l'espace de noms de la release. `nexusctl`, l'enveloppe de `kubectl` pour le cluster, le lit :

```
nexusctl get secret nexus-dashboard-client-token -n <espace de noms de la release> -o jsonpath='{.data.token}' | base64 -d
```

Placez la valeur dans `SUSAN_TOKEN`, ou dans la clé `token` d'un `susan/config.json` en mode `0600`, avec l'adresse de l'Ingress du tableau de bord dans `SUSAN_ENDPOINT` ou la clé `endpoint`.

## solo login

```
susan solo login [--endpoint URL] [--project NOM]
```

Écrit la configuration de `susan` pour l'édition Solo, le tableau de bord et l'opérateur lancés par Docker Compose sur votre poste (configuration [poste unique](../../setups/workstation/)). La commande lit le jeton client dans le conteneur `dashboard` du projet Compose, sans envoyer de requête au tableau de bord et sans lire de fichier Compose : elle fonctionne depuis n'importe quel dossier.

| Option | Défaut | Description |
|---|---|---|
| `--endpoint URL` | `http://127.0.0.1:8090` | Adresse du tableau de bord écrite dans la configuration. Un port changé à l'installation (`SUSAN_PORT`) se donne ici. |
| `--project NOM` | `susan` | Projet Compose de l'édition Solo. La stack de développement du dépôt (`compose.yaml`) s'appelle `nexus-local`. |
| `--output text\|json` | `text` | Format de sortie. |

1. `docker ps` cherche un conteneur `running` du service `dashboard` dans le projet Compose.
2. `docker exec <id> cat /keys/client-token` lit le jeton client dans ce conteneur.
3. La commande crée `susan/config.json` dans le dossier de configuration de l'utilisateur : dossier en `0700`, fichier temporaire en `0600` dans ce dossier, puis renommage. Un `config.json` existant est remplacé en entier.

La sortie texte dit où la configuration est écrite. Avec `--output json`, elle vaut `{"login": {"endpoint": "...", "config": "<chemin>"}}`. Le jeton n'apparaît jamais dans la sortie.

```
susan solo login --project nexus-local
```

## submit

```
susan submit --project P --workflow W [--item I] [--input nom=valeur]...
```

| Option | Obligatoire | Description |
|---|---|---|
| `--project P` | Oui | Projet du run (un ensemble de dépôts et de runs ; voir le [glossaire](../../glossary/)). |
| `--workflow W` | Oui | Nom du workflow à lancer. |
| `--item I` | Non | Item auquel rattacher le run. |
| `--input nom=valeur` | Non | Entrée du workflow. Répétez l'option pour chaque entrée. Un nom donné deux fois termine la commande avec `usage`. |
| `--output text\|json` | Non | Format de sortie. |

Envoie un seul `POST /api/runs` au tableau de bord, avec le projet, le workflow, les entrées, l'item de `--item` et le nom de l'utilisateur du système (`requester`, que le tableau de bord inscrit comme créateur de l'item sans l'authentifier). Sans `--item`, le tableau de bord retrouve l'item du projet qui porte le change de l'entrée `change`, ou en crée un ; sans entrée `change`, chaque run crée son item.

La sortie montre le run tel que l'opérateur le connaît après la demande, puis une ligne `Item : <item>`, suivie de `(créé)` quand le tableau de bord vient de créer l'item. Un run d'un projet arrivé à sa limite est en état `queued`, avec sa position dans la file. Avec `--output json`, la sortie vaut `{"run": {...}, "item": "<item>", "item_created": true|false}`. La sortie liste les noms des entrées, jamais leurs valeurs.

```
susan submit --project my-app --workflow factory/ask --input change=release
```

## list

```
susan list [--project P] [--state S]
```

| Option | Description |
|---|---|
| `--project P` | Liste les runs d'un seul projet. |
| `--state S` | Liste les runs dans un état : `queued`, `starting`, `running`, `completed`, `failed`, `cancelled` ou `lost`. |
| `--output text\|json` | Format de sortie. |

La sortie texte compte une ligne par run : identifiant, état, projet, workflow. Un run en file affiche `(position N)`, un run terminé son code de sortie. Sans aucun run, la sortie est `Aucun run.` La sortie JSON est un objet `{"runs": [...]}`, avec une liste vide quand aucun run ne correspond.

```
susan list --project my-app --state running
```

## get

```
susan get RUN
```

Affiche l'état d'un run : la même ligne que `list`, puis sa consommation de jetons (le total, puis l'entrée, la sortie et le cache quand la source donne la répartition). Avec `--output json`, affiche l'objet du run : `id`, `project`, `workflow`, `state`, `queue_position`, `exit_code`, `inputs` (noms seulement), `created_at`, `started_at`, `finished_at` et `usage` (`total` et `breakdown`). Les dates sont en RFC 3339, en UTC.

```
susan get 7f3c2a --output json
```

## watch

```
susan watch RUN
```

Suit les événements d'un run et affiche une ligne par événement jusqu'à ce que le run atteigne un état terminal : `completed`, `failed`, `cancelled` ou `lost`. Une ligne de texte contient la date en UTC, l'identifiant du run, l'état, l'étape en cours quand il y en a une, et le code de sortie quand il y en a un. Avec `--output json`, chaque événement est un objet JSON sur sa propre ligne (NDJSON), avec les clés `at`, `run_id`, `state`, `step` et `exit_code`.

| Le run se termine en | Code de sortie |
|---|---|
| `completed` | 0 |
| `failed`, `cancelled` ou `lost` | 1, sans autre message : le dernier événement donne déjà l'état |

Si le flux d'événements se coupe avant un état terminal (proxy, délai de lecture de Traefik sur le cluster, redémarrage du tableau de bord), ou si vous interrompez la commande par Ctrl+C, `susan` se termine avec le code 2 et l'erreur `unreachable`, ou `operator_unreachable` quand le tableau de bord a répondu ce code. Le run continue chez l'opérateur : relancez `susan watch RUN` pour reprendre le suivi.

```
susan watch 7f3c2a && echo "run completed"
```

## cancel

```
susan cancel RUN
```

Annule un run en file ou en cours et affiche le run tel que l'opérateur le connaît après la demande. L'annulation d'un run déjà terminé se termine avec le code 2 et le code d'erreur `run_terminal`.

```
susan cancel 7f3c2a
```

## usage

```
susan usage --project P [--since 24h|DATE] [--until DATE]
```

| Option | Obligatoire | Description |
|---|---|---|
| `--project P` | Oui | Projet à totaliser. |
| `--since` | Non | Début de la période : une date RFC 3339 (`2026-10-14T09:00:00Z`) ou une durée Go (`24h`, `90m`) comptée à rebours depuis `--until`, ou depuis maintenant sans `--until`. |
| `--until` | Non | Fin de la période, une date RFC 3339. |
| `--output text\|json` | Non | Format de sortie. |

Sans `--since` ni `--until`, `susan` n'envoie aucune borne et l'opérateur applique sa propre période. La sortie texte commence par le projet et la période, puis donne une ligne par modèle : modèle, nombre de runs, jetons. Quand la source ne donne qu'un total, la répartition s'affiche `répartition inconnue` en texte et `"unknown"` en JSON ; `susan` ne calcule aucune répartition de lui-même.

```
susan usage --project my-app --since 24h --output json
```

## stack check

```
susan stack check --project P [--dir D]
```

| Option | Obligatoire | Description |
|---|---|---|
| `--project P` | Oui | Projet dont l'opérateur applique les règles. |
| `--dir D` | Non | Dossier du projet, par défaut le dossier courant. |
| `--output text\|json` | Non | Format de sortie. |

Fait un essai à blanc de la stack (les services Compose lancés à côté de l'agent) : par le relais du tableau de bord, l'opérateur la convertit avec le convertisseur de son moteur et contrôle l'image de travail, sans créer de run ni rien enregistrer. `susan` lit la section `runtime` de `D/.awf/factory.json`, puis les fichiers de `runtime.files` et de `runtime.include`. Un nom qui sort du dossier (`..`, chemin absolu) ou un lien symbolique vers l'extérieur termine la commande avec le code `stack_config_invalid`, sans lire le fichier. Une stack locale invalide échoue avant que `susan` ne lise sa configuration ou ne joigne le tableau de bord.

La sortie texte commence par `Stack acceptée` ou `Stack refusée`, puis la ligne `Vérifié sur le dossier local ; le run lira le commit de la forge.`, puis une ligne par constat : sévérité, service (`-` pour un constat qui ne vise pas un service), fonctionnalité et raison, séparés par deux espaces, puis le détail entre parenthèses s'il existe.

```
Stack refusée
Vérifié sur le dossier local ; le run lira le commit de la forge.
error  worker  privileged  privileged mode is not granted to the pod; remove it from the stack
warning  api  ports.published  the port is not published outside the pod; reach it by the name of the service, inside the pod  (8080:80)
```

Avec `--output json`, la sortie est un objet `stack_check`, `{"verdict": "accepted"|"refused", "warnings": [...]}`, égal à la réponse de l'opérateur, sans la ligne de rappel ; `warnings` vaut `[]` sans constat. Chaque constat porte `severity` (`warning` ou `error`), `feature`, `reason`, et selon le cas `service` et `detail`.

| Verdict | Code de sortie |
|---|---|
| `accepted` | 0 |
| `refused` (au moins un constat `error`) | 1 |

Une demande rejetée (`project_unknown`, `input_invalid`, `stack_invalid`, `stack_unsupported`) termine la commande avec le code 2. Le message vient de `susan`, jamais de l'opérateur : pour `stack_invalid` sans détail, il dit que Compose ne charge pas les fichiers de la stack et donne la commande `docker compose -f <fichier> config`, avec un `-f` par fichier Compose de la stack, à lancer dans le dossier pour voir l'erreur.

L'essai lit la copie de travail, alors qu'un run lit le commit de la forge. Il ne contrôle ni les identifiants d'agent du projet ni les images des services : une stack `accepted` peut encore échouer à la demande de run.

```
susan stack check --project my-app --dir ../my-app
```

## Rotation du jeton client

Le jeton client est partagé par tous les postes. Toute personne qui le lit (fichier de `susan`, volume `keys` de l'édition Solo, Secret `nexus-dashboard-client-token`) peut lancer, lire et annuler les runs par le relais. Pour le remplacer sur l'édition Solo, dans son dossier (par défaut `~/.susan`) :

1. `docker compose run --rm --no-deps keys 'rm -f /keys/client-token'` supprime le fichier du volume `keys`.
2. `docker compose up -d` relance le service `keys`, qui recrée le fichier.
3. `docker compose restart dashboard` fait relire le jeton au tableau de bord.
4. Lancez `susan solo login` sur chaque poste.

Sur un cluster homelab :

1. Supprimez le Secret `nexus-dashboard-client-token`.
2. Mettez à jour la release par `nexushelm upgrade` : le chart tire un nouveau jeton.
3. Redémarrez le tableau de bord.
4. Distribuez le nouveau jeton, lu comme dans la section [Jeton client sur le cluster](#jeton-client-sur-le-cluster).

## Routes du tableau de bord sans jeton

Le jeton client protège seulement `POST /api/runs` et le relais. Les routes qu'appelle l'interface web du tableau de bord restent sans authentification, `POST /api/items` et `POST /api/items/{id}/runs` compris : un hôte qui joint le tableau de bord peut créer un item et démarrer un run par ces routes sans jeton. L'édition Solo n'écoute que sur `127.0.0.1` ; sur le cluster, l'Ingress du tableau de bord n'est joignable que depuis le réseau du homelab.

## Erreurs

Une commande en échec écrit sur la sortie d'erreur. En texte, elle écrit deux lignes : ce qui s'est passé, puis quoi faire. Avec `--output json`, elle écrit une ligne JSON, `{"error": {"code": "...", "title": "...", "hint": "..."}}`. `--output json` s'applique aussi aux erreurs, y compris à une ligne de commande incorrecte. Aucune erreur ne contient de trace, de valeur d'entrée ni le jeton.

Toutes ces erreurs terminent la commande avec le code de sortie 2.

| `code` | Cas |
|---|---|
| `usage` | Commande ou option inconnue, argument manquant, option obligatoire absente, valeur de `--output`, `--since` ou `--until` incorrecte. |
| `config_missing` | Aucune adresse, ou une adresse sans jeton. |
| `config_invalid` | `susan/config.json` illisible ou qui n'est pas du JSON ; adresse qui n'est pas une URL valide ; dossier de configuration introuvable (ni `XDG_CONFIG_HOME` ni `HOME`). |
| `config_insecure` | Le jeton utilisé vient de `susan/config.json`, accessible au groupe ou aux autres. |
| `insecure_endpoint` | Adresse `http://` hors de la boucle locale. |
| `unreachable` | Le tableau de bord ne répond pas, envoie une réponse illisible pour `susan`, ou le flux de `watch` se coupe. |
| `operator_unreachable` | Le tableau de bord répond, mais l'opérateur derrière lui ne répond pas. |
| `unauthorized` | Jeton client absent ou rejeté par le tableau de bord. |
| `operator_unauthorized` | L'opérateur rejette le jeton d'API du tableau de bord. |
| `project_unknown` | L'opérateur ne sert pas ce projet. |
| `input_invalid` | Le workflow a rejeté une entrée. |
| `run_unknown` | Aucun run ne porte cet identifiant. |
| `run_terminal` | Annulation d'un run déjà terminé. |
| `item_unknown` | L'item de `--item` n'existe pas. |
| `item_ambiguous` | Plusieurs items du projet portent le change de la commande ; le message les liste. |
| `item_mismatch` | L'item de `--item` appartient à un autre projet ou porte un autre change que la commande. |
| `run_not_started` | L'opérateur n'a pas démarré le run, ou le run démarré n'a pas pu être rattaché à son item. |
| `solo_docker_missing` | La commande `docker` est introuvable. |
| `solo_not_running` | Aucun conteneur `dashboard` du projet Compose nommé ne tourne. |
| `solo_token_missing` | Le volume `keys` de l'édition Solo n'a pas de jeton client. |
| `stack_invalid` | `stack check` : l'opérateur rejette les fichiers de la stack, ou Compose ne les charge pas. |
| `stack_unsupported` | `stack check` : l'opérateur derrière le tableau de bord ne lance pas de stack. |
| `stack_config_invalid` | `stack check` : `.awf/factory.json` absent ou qui n'est pas du JSON, section `runtime` absente, image de travail sans fichier Compose, dossier ou fichier illisible, fichier listé absent, nom ou lien symbolique qui sort du dossier. Le tableau de bord n'est pas joint. |

## Codes de sortie

| Code | Signification |
|---|---|
| 0 | La commande a réussi. Pour `watch`, le run s'est terminé en `completed`. Pour `stack check`, la stack est `accepted`. Pour `get`, `list` et `cancel`, quel que soit l'état affiché. `help` se termine aussi avec 0. |
| 1 | `watch` : le run s'est terminé en `failed`, `cancelled` ou `lost`. `stack check` : la stack est `refused`. |
| 2 | Entrée invalide, tableau de bord absent ou injoignable, ou demande rejetée : toutes les erreurs de la section précédente. |
| 3 | Réservé au run en attente d'une réponse ; aucune commande ne le rend. |
| 4 | Réservé au run toujours en cours ; aucune commande ne le rend. |

Ces valeurs restent stables d'une version à l'autre.

## Fichiers et variables d'environnement

| Nom | Rôle |
|---|---|
| `SUSAN_ENDPOINT` | Adresse du tableau de bord. Prime sur le fichier de configuration. |
| `SUSAN_TOKEN` | Jeton client du tableau de bord. Prime sur le fichier de configuration. |
| `$XDG_CONFIG_HOME/susan/config.json` | Fichier de configuration, clés `endpoint` et `token`, en mode `0600`. Par défaut `~/.config/susan/config.json` ; `susan solo login` l'écrit. |
| `HTTPS_PROXY`, `HTTP_PROXY`, `NO_PROXY` | Proxy HTTP employé pour joindre le tableau de bord. |
