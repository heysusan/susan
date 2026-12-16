# susan : contrat de la commande

Référence de `susan`, la commande cliente de Susan. `susan` demande, liste, suit et annule des runs, lit leur consommation de jetons et vérifie la stack d'un dossier auprès du tableau de bord (`nexus-dashboard`), sur le cluster nexus comme sur l'édition Solo. Le tableau de bord transmet à l'opérateur, le serveur qui exécute les workflows et tient la file des runs de chaque projet, les demandes de lecture, de suivi et d'annulation, et l'essai à blanc d'une stack ; `susan` ne joint jamais l'opérateur directement.

Le schéma des sorties JSON est `docs/susan/output.schema.json`, les exemples sont dans `docs/susan/examples/`, et `python3 -I docs/susan/check.py` valide les uns contre les autres.

Termes employés dans cette page :

- **édition Solo** : le tableau de bord et l'opérateur lancés par Docker Compose sur le poste, dans le projet Compose `susan` installé par défaut dans `~/.susan`, avec le tableau de bord publié sur `http://127.0.0.1:8090` ;
- **item** : une carte de travail du tableau de bord, à laquelle un run est rattaché et sur laquelle il dépose ses questions ;
- **jeton client** : le jeton que `susan` présente au tableau de bord, distinct du jeton d'API de l'opérateur, que seul le tableau de bord détient ;
- **relais** : les routes `/api/operator/v1/...` du tableau de bord, qui transmettent à l'opérateur une liste fermée de ses routes.

## Commandes

| Commande | Route du tableau de bord | Effet | Sortie JSON (`--output json`) |
|---|---|---|---|
| `susan submit --project P --workflow W [--item I] [--input nom=valeur]...` | `POST /api/runs` | Demande un run et le rattache à un item | `submission` |
| `susan list [--project P] [--state S]` | `GET /api/operator/v1/runs` | Liste les runs | `runs` |
| `susan get RUN` | `GET /api/operator/v1/runs/{id}` | Lit l'état d'un run | `run` |
| `susan watch RUN` | `GET /api/operator/v1/runs/{id}/events` | Suit un run jusqu'à son état terminal | un `event` par ligne (NDJSON) |
| `susan cancel RUN` | `POST /api/operator/v1/runs/{id}/cancel` | Annule un run en file ou en cours | `run` |
| `susan usage --project P [--since 24h\|DATE] [--until DATE]` | `GET /api/operator/v1/usage` | Totalise les jetons par modèle | `usage` |
| `susan stack check --project P [--dir D]` | `POST /api/operator/v1/stacks/check` | Essai à blanc de la stack du dossier `D` (par défaut `.`) : conversion et contrôle de la stack par l'opérateur, sans créer de run | `stack_check` |
| `susan solo login [--endpoint URL] [--project NOM]` | aucune | Écrit la configuration de l'édition Solo | `login` |

Sans `--output json`, chaque commande écrit une sortie lisible par une personne. `susan --help` affiche l'aide.

### submit

`submit` envoie un seul `POST /api/runs`, avec le projet, le workflow, les entrées, l'item de `--item` s'il est donné, et `requester`, le nom de l'utilisateur du système (rien quand le système ne le donne pas). La réponse porte le run tel que l'opérateur l'a rendu, l'item du run et `item_created`, vrai quand le tableau de bord vient de créer l'item :

```json
{"run": {"id": "wr-7f3a", "state": "queued", "queue_position": 2, "...": "..."}, "item": "item-abc", "item_created": false}
```

Sans `--item`, le tableau de bord retrouve l'item du projet qui porte le change de l'entrée `change`, ou en crée un. Sans entrée `change`, chaque run crée son item. Un run de projet au plafond est en état `queued`, avec `queue_position`, son rang parmi les runs en attente du projet.

`requester` est déclaratif : le tableau de bord le journalise et l'inscrit comme créateur de l'item créé, sans l'authentifier.

### watch

`watch` affiche chaque changement d'état dès sa réception, jusqu'à un état terminal. Quand le flux se coupe avant un état terminal (proxy, `readTimeout` de Traefik sur le cluster, redémarrage du tableau de bord), `watch` sort en code 2 avec `unreachable`, ou `operator_unreachable` quand le tableau de bord a répondu ce code. Le run continue chez l'opérateur : `susan watch RUN` relancé reprend le suivi.

### stack check

`stack check` lit la section `runtime` de `D/.awf/factory.json`, puis les fichiers de `runtime.files` et de `runtime.include`, sans sortir du dossier, ni par un nom ni par un lien symbolique. Une stack locale invalide échoue avec `stack_config_invalid` avant toute lecture de la configuration de `susan` et tout appel au tableau de bord. La sortie lisible donne `Stack acceptée` ou `Stack refusée`, la ligne `Vérifié sur le dossier local ; le run lira le commit de la forge.`, puis une ligne par constat (élément de `warnings`) : sévérité, service (`-` s'il est vide), fonctionnalité et raison, séparés par deux espaces, puis le détail entre parenthèses s'il existe. La sortie JSON est la réponse de l'opérateur, sans la ligne de rappel.

Les titres et indices des rejets (`project_unknown`, `input_invalid`, `stack_invalid`, `stack_unsupported`) viennent de `susan`, tirés du code, des champs typés `problem` et `file` de la réponse et des fichiers Compose de la demande ; `susan` n'affiche ni l'indice ni la cause de l'opérateur.

### solo login

`susan solo login [--endpoint URL] [--project NOM] [--output json]` lit le jeton client dans le conteneur `dashboard` du projet Compose nommé, puis écrit la configuration de `susan`. La commande n'envoie aucune requête au tableau de bord et ne lit aucun fichier Compose : elle fonctionne depuis n'importe quel dossier.

| Option | Défaut | Rôle |
|---|---|---|
| `--endpoint` | `http://127.0.0.1:8090` | Adresse du tableau de bord écrite dans la configuration. Un port changé à l'installation (`SUSAN_PORT`) se donne ici. |
| `--project` | `susan` | Projet Compose de l'édition Solo. La stack de développement du dépôt (`compose.yaml`) s'appelle `nexus-local`. |

Étapes :

1. `docker ps`, filtré sur les étiquettes Compose du projet et du service `dashboard` et sur l'état `running`.
2. `docker exec <id> cat /keys/client-token` sur le premier conteneur trouvé.
3. Écriture atomique de `<UserConfigDir>/susan/config.json` : dossier en `0700`, fichier temporaire en `0600` dans ce dossier, puis renommage. Un `config.json` existant est remplacé en entier.

La sortie dit où la configuration est écrite ; avec `--output json`, elle vaut :

```json
{"login": {"endpoint": "http://127.0.0.1:8090", "config": "/home/alice/.config/susan/config.json"}}
```

Le jeton n'apparaît jamais dans la sortie.

## Configuration

| Clé | Variable | Clé de `susan/config.json` |
|---|---|---|
| Adresse du tableau de bord | `SUSAN_ENDPOINT` | `endpoint` |
| Jeton client | `SUSAN_TOKEN` | `token` |

- Chaque clé se lit d'abord dans l'environnement. `<UserConfigDir>/susan/config.json` n'est lu que si une des deux variables manque ; l'adresse et le jeton peuvent venir de sources différentes.
- `<UserConfigDir>` vaut `$XDG_CONFIG_HOME`, sinon `~/.config`, sous Linux, et `~/Library/Application Support` sous macOS. `susan` n'est ni construit ni documenté pour Windows.
- Un fichier absent laisse les clés manquantes vides. Un fichier illisible ou un JSON invalide donne `config_invalid`.
- Quand le jeton utilisé vient du fichier, le fichier doit être en mode `0600` : un droit quelconque du groupe ou des autres (bits `0o077`) donne `config_insecure`, avant toute requête. `chmod 600 ~/.config/susan/config.json` corrige le mode.
- Sans adresse, ou sans jeton : `config_missing`, avant toute requête.
- Une adresse `http://` n'est acceptée que vers `localhost`, `127.0.0.1` ou `::1`. Une adresse ne porte ni identifiants, ni chaîne de requête, ni fragment.
- Le jeton ne se passe jamais en argument de ligne de commande.

### Jeton client sur le cluster

Sur le cluster nexus, le jeton client est la clé `token` du Secret `nexus-dashboard-client-token`, dans l'espace de noms de la release (`nexus-system`). `nexusctl` est l'enveloppe de `kubectl` pour le cluster nexus ; la lecture d'un Secret demande un accès ouvert par `nexusadm grant request` avec `--allow-sensitive` :

```sh
nexusadm grant request client-token --rule 'nexus-system:secrets/nexus-dashboard-client-token:get' --allow-sensitive --duration 15m --holder <nom> --reason "Lire le jeton client de susan"
nexusctl --nexusconfig client-token -n nexus-system get secret nexus-dashboard-client-token -o jsonpath='{.data.token}' | base64 -d
```

Placez la valeur dans `SUSAN_TOKEN`, ou dans la clé `token` d'un `susan/config.json` en mode `0600`, avec `https://dashboard.nexus.kube.home` dans `SUSAN_ENDPOINT` ou la clé `endpoint`.

Le tableau de bord du cluster se trouve derrière la connexion Forgejo (oauth2-proxy). Celle-ci laisse passer sans session `POST /api/runs` et les routes du relais, que le tableau de bord n'ouvre qu'au jeton client ; toutes les autres routes, `GET /api/runs` compris, demandent la connexion. Ce passage repose sur l'option `preserveRequestMethod` du forwardAuth de Traefik (version 3.4 ou plus). Pour le vérifier, envoyez `curl -s -o /dev/null -w '%{http_code}\n' -X POST -H 'Content-Type: application/json' -d '{"project":"x","workflow":"y"}' https://dashboard.nexus.kube.home/api/runs` : le tableau de bord répond `401` sans jeton. Une réponse `302` signale que la connexion intercepte encore la demande : `susan` échoue alors. Le détail est dans la section « Single sign-on » du README du chart `deploy/helm/nexus-factory`.

### Rotation du jeton client

Le jeton client est partagé par tous les postes. Qui le lit (fichier de `susan`, volume `keys` de l'édition Solo, Secret `nexus-dashboard-client-token`) peut lancer, lire et annuler les runs par le relais. Pour le remplacer :

- **Édition Solo**, dans son dossier (par défaut `~/.susan`) :
  1. `docker compose run --rm --no-deps keys 'rm -f /keys/client-token'` supprime le fichier du volume `keys` ; le service `keys` a pour point d'entrée `sh -c`, qui reçoit la commande en un seul argument.
  2. `docker compose up -d` relance le service `keys`, qui recrée le fichier.
  3. `docker compose restart dashboard` fait relire le jeton au tableau de bord.
  4. `susan solo login` sur chaque poste.
- **Cluster** :
  1. Supprimez le Secret `nexus-dashboard-client-token`.
  2. Mettez à jour la release par `nexushelm upgrade` (`nexushelm` est l'enveloppe de `helm` pour le cluster nexus) : le chart tire un nouveau jeton.
  3. Redémarrez le tableau de bord.
  4. Distribuez le nouveau jeton, lu comme dans la section précédente.

## Routes du tableau de bord sans jeton

Le jeton client protège seulement `POST /api/runs` et le relais. Les routes appelées par la PWA restent sans authentification, `POST /api/items` et `POST /api/items/{id}/runs` compris : un hôte qui joint le tableau de bord peut créer un item et démarrer un run par ces routes sans jeton. L'édition Solo n'écoute que sur `127.0.0.1`. Sur le cluster, l'Ingress du tableau de bord n'est joignable que depuis le réseau du homelab, et ces routes demandent en plus la connexion Forgejo ; seules `POST /api/runs` et les routes du relais passent sans elle, avec le jeton client.

## Codes de sortie

| Code de sortie | Sens | Codes d'erreur |
|---|---|---|
| 0 | Succès. `watch` : run `completed`. `stack check` : stack `accepted`. `get`, `list` et `cancel` : quel que soit l'état affiché. | |
| 1 | Seulement `watch` qui voit le run finir en `failed`, `cancelled` ou `lost`, et `stack check` qui reçoit le verdict `refused`. | |
| 2 | Entrée invalide, tableau de bord absent, injoignable ou qui répond par une erreur. | `usage`, `config_missing`, `config_invalid`, `config_insecure`, `insecure_endpoint`, `unreachable`, `operator_unreachable`, `unauthorized`, `project_unknown`, `input_invalid`, `run_unknown`, `run_terminal`, `item_unknown`, `item_ambiguous`, `item_mismatch`, `run_not_started`, `operator_unauthorized`, `solo_docker_missing`, `solo_not_running`, `solo_token_missing`, `stack_invalid`, `stack_unsupported`, `stack_config_invalid` |
| 3 | Run en attente d'une réponse. | Réservé ; aucune commande ne le rend. |
| 4 | Run toujours en cours. | Réservé ; aucune commande ne le rend. |

Ces valeurs restent stables d'une version à l'autre.

## Erreurs

Avec `--output json`, une erreur est écrite sur la sortie d'erreur sous la forme `error` du schéma : un `code` stable, un `title` qui dit ce qui s'est passé, un `hint` qui dit quoi faire. Sans `--output json`, le même texte est écrit pour une personne. Aucune trace, aucune valeur d'entrée, aucun jeton, aucun détail interne ne figure dans la sortie.

| `code` | Cas |
|---|---|
| `usage` | Option inconnue, argument manquant, sous-commande inconnue. |
| `config_missing` | Aucune adresse, ou une adresse sans jeton. |
| `config_invalid` | `susan/config.json` illisible ou JSON invalide ; adresse qui n'est pas une URL `https://` avec un nom d'hôte, ou `http://` sur la boucle locale ; dossier de configuration introuvable (ni `XDG_CONFIG_HOME` ni `HOME`). |
| `config_insecure` | Le jeton utilisé vient de `susan/config.json`, accessible au groupe ou aux autres. |
| `insecure_endpoint` | Adresse en `http://` hors de la boucle locale. |
| `unreachable` | Le tableau de bord ne répond pas, ou le flux de `watch` s'est coupé. |
| `operator_unreachable` | Le tableau de bord répond, mais l'opérateur derrière lui ne répond pas. |
| `unauthorized` | Jeton client absent ou refusé par le tableau de bord. |
| `operator_unauthorized` | L'opérateur refuse le jeton d'API du tableau de bord. |
| `project_unknown` | L'opérateur ne sert pas ce projet. |
| `input_invalid` | Entrée refusée par l'opérateur. |
| `run_unknown` | Identifiant de run inconnu. |
| `run_terminal` | Annulation d'un run déjà terminé. |
| `item_unknown` | L'item de `--item` n'existe pas. |
| `item_ambiguous` | Plusieurs items du projet portent le change de la commande ; le titre les liste. |
| `item_mismatch` | L'item de `--item` appartient à un autre projet ou porte un autre change que la commande. |
| `run_not_started` | L'opérateur n'a pas démarré le run, sans refus connu, ou le run démarré n'a pas pu être rattaché à son item. |
| `solo_docker_missing` | La commande `docker` est introuvable. |
| `solo_not_running` | Aucun conteneur `dashboard` du projet Compose nommé ne tourne. |
| `solo_token_missing` | Le volume `keys` de l'édition Solo n'a pas de jeton client. |
| `stack_invalid` | `stack check` : fichiers de la stack rejetés par l'opérateur, ou que Compose ne charge pas. |
| `stack_unsupported` | `stack check` : l'opérateur derrière le tableau de bord ne lance pas de stack. |
| `stack_config_invalid` | `stack check` : stack locale invalide (`.awf/factory.json` absent ou invalide, section `runtime` absente, image de travail sans fichier Compose, dossier ou fichier illisible, fichier listé absent, nom ou lien qui sort du dossier) ; le tableau de bord n'est pas joint. |

## Règles de sortie

- Les entrées d'un run apparaissent par leur nom, jamais par leur valeur (`inputs` est une liste de noms).
- `usage.breakdown` vaut `"unknown"` quand la source ne donne qu'un total, ce qui est le cas d'AWF 0.11.0 ; la commande n'invente pas de répartition.
- Les horodatages sont en RFC 3339, en UTC.
- Les champs de la sortie sont en snake_case (`item_created`, `queue_position`), ceux de l'API du tableau de bord en camelCase (`itemCreated`).
