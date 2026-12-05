# Lancer un run en local

Pour essayer l'usine sans cluster, lancez le tableau de bord et l'opérateur sur votre poste avec Docker Compose. L'opérateur tourne alors sur son **moteur docker** : il lance chaque run dans un conteneur de votre moteur Docker, au lieu d'un Job Kubernetes. Cette page dit comment démarrer la chaîne, lancer un run et l'arrêter, et ce qui manque par rapport au cluster.

## Avant de commencer

- Docker 26 ou plus (API 1.45), avec Compose v2 : `docker version --format '{{.Server.APIVersion}}'` affiche 1.45 ou plus, `docker compose version` une version 2.
- Une forge, facultative. Sans `FORGEJO_URL`, le tableau de bord démarre sans forge et ne suit aucune pull request ; le parcours de cette page n'en a pas besoin. Pour suivre une forge Forgejo ou Gitea existante, exportez `FORGEJO_URL`, `FORGEJO_TOKEN` et `FORGEJO_WEBHOOK_SECRET` avant de lancer la chaîne. Le fichier Compose ne lance pas de forge.
- Le port 8090 libre sur `127.0.0.1`. Pour en prendre un autre, posez `NEXUS_DASHBOARD_PORT`.

## Démarrer la chaîne

Depuis la racine du dépôt, lancez la chaîne :

```
docker compose up --build -d
```

Le premier lancement construit trois images (`nexus-runner:local`, `nexus-operator:local`, `nexus-dashboard:local`) et prépare deux volumes. Le service `keys` crée dans le volume `keys` trois fichiers, une fois, puis les garde : `token-key`, la clé qui signe les jetons des runs ; `api-token`, le jeton de l'API de l'opérateur ; `client-token`, le jeton client que la commande `susan` présente au tableau de bord. Le tableau de bord lit ce dernier dans le fichier que nomme `NEXUS_DASHBOARD_CLIENT_TOKEN_FILE` (`/keys/client-token` dans `compose.yaml`). Le service `keys` ne crée que les fichiers absents ou vides : un volume créé avant l'arrivée du jeton client reçoit `client-token` au prochain `docker compose up`.

Vérifiez l'état des services :

```
docker compose ps -a
```

`operator` et `dashboard` sont `running` ; `runner` et `keys` sont sortis avec le code 0, leur travail fait. Le tableau de bord répond sur `http://localhost:8090`.

Les projets servis par l'opérateur se règlent par `NEXUS_PROJECTS`, une liste séparée par des virgules d'entrées `<projet>` ou `<projet>=<dépôt>` ; par défaut, un seul projet, `local`, sans dépôt. Le dépôt sert quand une forge est branchée (voir plus bas).

## Lancer un run

`deploy/smoke-test.sh` joue par l'API du tableau de bord le parcours complet d'une demande : il crée un item, lance un run du workflow `ask` dans le projet, attend la question que le run pose, y répond, laisse le run reprendre dans un nouveau conteneur, puis attend sa fin :

```
NEXUS_DASHBOARD_URL=http://127.0.0.1:8090 deploy/smoke-test.sh local
```

Il se termine par une ligne `RÉUSSI` qui nomme l'item et les deux runs. Suivez-les dans `http://localhost:8090`.

Pendant un run, son conteneur porte le nom `nexus-run-<run>` :

```
docker ps --filter label=nexus.dashboard/run
```

L'opérateur supprime le conteneur à la fin du run.

### Lancer un run avec la commande susan

`susan` est la commande cliente de Susan : elle demande, suit et annule des runs par l'API du tableau de bord, avec le jeton client (voir `docs/susan.md`). Pour la connecter à la chaîne, construisez-la puis lancez sa connexion depuis n'importe quel dossier :

```
go build -o /tmp/susan ./cmd/susan
/tmp/susan solo login --project nexus-local
```

`solo login` lit le jeton client dans le conteneur `dashboard` du projet Compose `nexus-local`, le nom de la stack de ce dépôt, et écrit l'adresse `http://127.0.0.1:8090` et ce jeton dans `~/.config/susan/config.json`, en mode `0600`. Avec `NEXUS_DASHBOARD_PORT`, ajoutez `--endpoint http://127.0.0.1:<port>`. La commande affiche le chemin du fichier écrit, jamais le jeton.

Lancez ensuite un run du workflow `factory/ask` dans le projet `local` :

```
/tmp/susan submit --project local --workflow factory/ask --input change=essai-susan
/tmp/susan list
```

`submit` affiche le run, puis l'item (la carte de travail du tableau de bord) auquel le tableau de bord l'a rattaché, avec `(créé)` quand il vient de le créer. La question du run apparaît sur cet item dans `http://127.0.0.1:8090/requests`. Un second `submit` avec `change=essai-susan` réutilise le même item.

## Faire coder un agent sur le dépôt d'un projet

Un run lancé sur un projet qui déclare une stack (section `runtime` de `.awf/factory.json` sur la branche `main` de sa forge) travaille sur le dépôt du projet : il le clone depuis la forge avec toutes ses branches, le workflow choisit sa branche et y fait ses commits, puis le run pousse cette branche sous son nom sur la forge. C'est le parcours d'un run `flow-propose` ou `apply-change` sur le cluster.

### Ranger les identifiants du projet

Chaque projet a un dossier, dans un dossier hors du dépôt, avec un fichier par clé, les mêmes que le Secret `nexus-agent-credentials` du cluster :

| Fichier | Contenu |
|---|---|
| `anthropic-api-key` | la clé de l'API du modèle |
| `claude-code-oauth-token` | à la place de `anthropic-api-key` : un jeton OAuth de Claude Code (`claude setup-token`), que l'agent reçoit en `CLAUDE_CODE_OAUTH_TOKEN` |
| `forge-user` | le compte de forge du projet, qui clone et pousse |
| `forge-token` | un jeton de ce compte, avec le droit d'écrire dans le dépôt |

Pour le projet `susan` :

```
mkdir -p ~/.config/nexus-local/credentials/susan
cd ~/.config/nexus-local/credentials/susan
printf '%s' '<clé du modèle>' > anthropic-api-key
printf '%s' '<compte de forge>' > forge-user
printf '%s' '<jeton de forge>' > forge-token
chmod 700 . && chmod 600 *
```

La clé du modèle n'arrive que dans le conteneur de l'agent, le compte de forge que dans le conteneur qui clone et pousse, chacun comme fichier : `docker inspect` ne montre aucune de ces valeurs.

### Brancher la forge et le projet

Exportez ces variables, puis relancez la chaîne :

```
export NEXUS_CREDENTIALS_DIR=~/.config/nexus-local/credentials
export NEXUS_PROJECTS=susan=<propriétaire>/susan
export FORGEJO_URL=https://forgejo.example FORGEJO_TOKEN=<jeton de lecture de la forge>
export NEXUS_FORGE_CA_FILE=<certificat de l'autorité de la forge>   # seulement si la forge a un certificat privé
docker compose up -d
```

- Une entrée de `NEXUS_PROJECTS` de la forme `<projet>=<dépôt>` donne le dépôt de la forge qui porte le projet, `propriétaire/dépôt`. L'opérateur sert cette liste au tableau de bord, qui suit les pull requests de ce dépôt, lit la stack sur sa branche `main` et l'envoie avec chaque run. Un projet sans dépôt (`<projet>` seul) est listé et accepte des runs, mais le tableau de bord ne suit aucun dépôt pour lui et ses runs démarrent sans stack. Le dépôt s'écrit aussi `github.com:propriétaire/dépôt` ou `gitlab.com:propriétaire/dépôt` pour une forge externe, que le tableau de bord ne lit pas : les runs du projet démarrent sans stack. Avec une autre forme, l'opérateur ne démarre pas, et son journal nomme `NEXUS_OPERATOR_PROJECTS`, la variable que `compose.yaml` remplit avec `NEXUS_PROJECTS`.
- `NEXUS_FORGE_CA_FILE` donne l'autorité de la forge au tableau de bord et au clone. Sans elle, seules les autorités publiques sont reconnues.
- Les conteneurs des runs résolvent le nom de la forge avec le DNS de Docker. Vérifiez-le avant le premier run : `docker run --rm --network nexus-runs --entrypoint git nexus-runner:local ls-remote https://forgejo.example/<propriétaire>/susan.git` doit lister les branches, ou échouer sur « could not read Username » : le nom se résout et le certificat est reconnu. Pour une forge à certificat privé, ajoutez `-e GIT_SSL_CAINFO=/ca.crt -v "$NEXUS_FORGE_CA_FILE:/ca.crt:ro"` avant `--entrypoint`.

Le journal de l'opérateur ne contient plus « no folder of credentials » au démarrage.

### Placer l'image du projet sur le poste

`runtime.image` désigne l'image de l'agent, dérivée de `nexus-runner`. Le moteur docker ne tire aucune image : elle doit être sur le poste sous ce nom exact. Pour une image construite sur le poste :

```
docker tag nexus-runner-flow:<version> <runtime.image>
```

Sans elle, la demande de run échoue avec `image_missing`, qui nomme l'image.

### Ce qui se passe pendant le run

Le run a deux conteneurs : `nexus-run-<run>-workspace` clone le dépôt dans le volume `nexus-run-<run>-state`, puis attend que l'agent lui demande le push ; `nexus-run-<run>`, l'agent, travaille dans ce clone (`/state/work`). Quand la stack déclare des services, l'opérateur les lance à côté (voir la section suivante), et l'agent ne démarre `nexus-agent` qu'une fois ces services prêts. Après le push, l'opérateur retire les conteneurs, les volumes et le réseau du run.

### Le clone et la branche du run

Le clone porte toutes les branches de la forge. Il est sur la branche par défaut que la forge déclare (`main` quand elle n'en déclare aucune), au commit demandé ; quand la demande nomme une autre branche de la forge, il est sur cette branche. Le workflow choisit sa branche : `git switch feature/x` pour une branche de la forge, `git switch -c feature/x` pour une nouvelle. Un run ne crée pas de worktree : le workflow travaille dans le clone. La variable `NEXUS_AGENT_RUN_ID` dit à une étape qu'elle tourne dans un run.

Quand `awf` se termine, qu'il réussisse, échoue ou soit annulé, `nexus-agent` demande le push à l'espace de travail, qui pousse la branche courante du clone sous son nom, en avance rapide et jamais en force, puis l'agent remet le résultat du run avec le compte rendu du push. Le détail du run (`/api/runs/{id}`, champ `push`) et son journal donnent la branche et le commit poussés, ou la raison de l'absence de push :

| Statut | Ce qui s'est passé |
|---|---|
| `pushed` | La branche est sur la forge, à ce commit. |
| `unchanged` | La branche n'a aucun commit que la forge n'a pas : rien n'est poussé. |
| `default_branch` | Le run a fini sur la branche par défaut, qu'un run ne pousse jamais : ses commits sur cette branche ne sont pas sur la forge. |
| `detached` | Le run a fini sur une tête détachée : rien n'est poussé. |
| `rejected` | La forge a refusé le push, qui n'était pas en avance rapide : le run passe à `failed` avec la cause `BranchPushRejected`. |
| `failed` | Le push a échoué pour une autre raison : le run passe à `failed` avec la cause `BranchPushFailed`. |

Le conteneur de l'agent n'a pas le jeton de la forge : une étape ne pousse pas elle-même. Le push vise l'adresse du dépôt du run, pas le remote `origin` du clone, et n'exécute aucun hook du clone.

## Lancer les services de la stack dans un run

La stack d'un run est le fichier Compose que `runtime.files` de `.awf/factory.json` liste, lu au commit du run. Les chemins relatifs y partent de la racine du dépôt. Le moteur docker lance ses services pendant tout le run, comme le pod d'environnement du cluster, sans jamais donner le socket Docker à l'agent.

### Comment la pile tourne

1. Le conteneur d'espace de travail clone le dépôt.
2. L'opérateur construit les images à construire, crée les volumes du run et démarre chaque service dans l'ordre de `depends_on`, sur le réseau `nexus-run-<run>` propre au run. Chaque service y porte le nom de son service : l'agent joint PostgreSQL à `db:5432`.
3. L'opérateur attend chaque condition de `depends_on` (`service_started`, `service_healthy`, `service_completed_successfully`), puis que chaque service à healthcheck soit sain.
4. L'agent démarre. Il est sur `nexus-runs`, le réseau des runs, et sur le réseau du run ; les services ne sont que sur le réseau du run. `nexus-runs` porte l'opérateur, pas le tableau de bord : l'agent joint l'opérateur, qui relaie ses demandes au tableau de bord.

La pile a 15 minutes pour être prête. Pendant ce temps, le run reste en démarrage et n'est pas déclaré perdu.

Un service qui sort, devient `unhealthy`, dépasse ce délai, ou dont l'image manque fait échouer le run avec la cause `StackServicesFailed`. Le message nomme le service, la condition attendue et les 20 dernières lignes de son journal ; pour une construction, les dernières lignes de sa sortie.

### Montages, volumes et utilisateur

| Dans la stack | Dans le run |
|---|---|
| `./api:/app`, `./docker/init.sh:/init.sh:ro` | Le dossier ou le fichier du clone du run, au commit du run. Rien ne vient du disque de votre poste. |
| Volume nommé (`postgres-data:`) | Un volume `nexus-run-<run>-postgres-data`, vide au départ (ou avec le contenu de l'image), retiré à la fin du run. Un volume `external` est créé de la même façon, vide. |
| `tmpfs` | Un `tmpfs` du conteneur. |
| `${UID}` et `${GID}` | 65532, le propriétaire du clone et l'utilisateur de l'agent, quelle que soit la valeur du `.env` du dépôt. |
| Autres variables | Lues dans le `.env` à la racine du dépôt, s'il figure dans `runtime.include`, puis vides avec un avertissement. L'environnement de l'opérateur n'y entre pas. |

Un service lancé en `user: "${UID}:${GID}"` écrit dans le clone, et l'agent lit ses fichiers : un rapport JUnit que phpunit écrit dans `/app/var/junit.xml` se lit dans `api/var/junit.xml` du clone. L'utilisateur de votre poste n'a pas de sens dans le volume du run, et le prendre donnerait aux fichiers du run le propriétaire de votre compte.

Chaque conteneur de la pile tourne sans capacité Linux, avec `no-new-privileges`, sous le runtime de `NEXUS_DOCKER_RUNTIME`. Aucun port n'est publié sur votre poste. Un service doit nommer un utilisateur numérique autre que 0, sauf s'il figure dans `runtime.allow_root` ; il tourne alors en root, sans capacité. Une image qui démarre en root pour changer d'utilisateur échoue sans capacité : donnez-lui son utilisateur non root, par exemple `user: "70:70"` pour `postgres:16-alpine` (`999:999` pour l'image Debian).

### Construire les images

Un service avec `build:` dont le contexte est un dossier du dépôt est construit par le moteur Docker depuis le clone du run, avec le constructeur classique de l'API Docker. Les fonctions propres à BuildKit (`RUN --mount`, par exemple) font échouer la construction ; la cause du run montre sa sortie. Un service qui nomme aussi `image:` réutilise cette image si votre poste la détient, comme `docker compose up` : `docker compose build` sur votre poste évite la construction dans le run.

L'image construite garde l'étiquette `nexus-stack-<projet>-<service>:latest`, qui sert de cache au run suivant. Pour retirer ces images :

```
docker image prune -a --filter label=nexus.dashboard/project=<projet>
```

Le moteur docker ne tire aucune image : une image de service absente fait échouer le run avec la commande `docker pull` à lancer.

### Règles de la stack : refus et éléments non repris

La demande de run échoue avec `stack_refused`, avant tout lancement, quand la stack contient l'un des éléments suivants ; l'erreur nomme le service et la règle :

| Règle | Dans la stack |
|---|---|
| `volumes.host-path` | Un montage hors du dépôt, dont `/var/run/docker.sock` et `${HOME}/…`, ou `volumes_from`. |
| `network_mode` | `network_mode`, quelle que soit sa valeur. |
| `pid-ipc` | `pid` ou `ipc`. |
| `devices` | `devices`. |
| `privileged` | `privileged: true`. |
| `user.root` | Un service sans utilisateur numérique non root, absent de `runtime.allow_root`. |
| `build` | Un contexte de construction distant ou hors du dépôt, ou `dockerfile_inline`. |

Le run démarre sans les éléments suivants, et un avertissement affiché sur le run les nomme :

| Dans la stack | Dans le run |
|---|---|
| `ports: ["5432:5432"]` | Rien n'est publié ; joignez le service par son nom. |
| Réseau `external: true` (`proxy`) | Ignoré : les services partagent le réseau du run. |
| `cap_add` | Aucune capacité n'est ajoutée. |
| `extra_hosts` vers `host-gateway` | Entrée retirée. Les autres entrées de `extra_hosts` sont conservées. |
| `sysctls`, `ulimits`, `configs`, `secrets`, `shm_size` | Non repris. |

Si votre fichier Compose de développement monte un chemin de votre poste (une autorité `mkcert`, par exemple), donnez aux runs un fichier à eux dans `runtime.files`, avec les seuls services dont les tests ont besoin.

### Exécuter une commande dans un service avec nexus-exec

L'image de l'agent reste `runtime.image`, générique ; l'outillage du projet (PHP, composer, psql) reste dans l'image de ses services. Une étape du workflow lance une commande dans un service avec :

```
nexus-exec [--timeout 10m] <service> -- <programme> [arguments...]
```

`nexus-exec` relaie l'entrée, la sortie, l'erreur et le code de sortie du programme. Le répertoire courant de l'agent se traduit en celui du service par ses montages du clone : depuis `/state/work/api/src`, un service qui monte `./api:/app` exécute dans `/app/src`. Un SIGINT, un SIGTERM ou la fin de `--timeout` envoient SIGTERM au programme, puis SIGKILL 10 secondes après.

L'opérateur exécute la commande pour l'agent : `nexus-exec` lui envoie la demande avec le jeton du run, sur `NEXUS_EXEC_ENDPOINT` (le port 7444 de l'opérateur, `NEXUS_OPERATOR_EXEC_ADDR`). L'opérateur exécute seulement les programmes que le service déclare par son label `nexus.exec`, la même règle que la politique d'admission du cluster :

```yaml
services:
  api-tools:
    labels:
      nexus.exec: "composer,vendor/bin/phpunit,sh"
```

Le programme se compare mot pour mot au premier argument après `--`. Un programme absent de la liste donne « <programme> is not declared for the service <service> » et le code 70, sans rien exécuter. Déclarer `sh` autorise toute commande shell dans ce service.

### Ce qu'un projet adapte

- **Un service à usage ponctuel**, fait pour `docker compose run` (un `api-tools` sans processus long), doit rester en vie pendant le run : déclarez sa commande dans le fichier de stack des runs, `command: ["sleep", "infinity"]`. L'opérateur ne remplace aucune commande.
- **Un script du projet** teste la variable `NEXUS_AGENT_RUN_ID`, posée dans l'agent d'un run sur le poste comme sur le cluster. Quand elle est posée, il appelle `nexus-exec <service> -- <programme>` au lieu de `docker compose run` ou `docker compose exec`, et joint les services par leur nom (`psql -h db`). Dans un run, `docker` n'a pas de démon à joindre.

Exemple de stack de run pour un projet PHP et PostgreSQL :

```yaml
services:
  db:
    image: postgres:16-alpine
    user: "70:70"
    environment: { POSTGRES_PASSWORD: postgres }
    volumes:
      - postgres-data:/var/lib/postgresql/data
      - ./docker/postgres/init.sh:/docker-entrypoint-initdb.d/10-init.sh:ro
    healthcheck:
      test: ["CMD", "pg_isready", "-U", "postgres", "-h", "127.0.0.1"]
      interval: 3s
      retries: 20
  api-tools:
    build: ./docker/php
    image: park-php:dev
    user: "${UID}:${GID}"
    working_dir: /app
    command: ["sleep", "infinity"]
    environment: { DATABASE_URL: "postgresql://park:park@db:5432/park" }
    labels: { nexus.exec: "composer,vendor/bin/phpunit,php,psql" }
    volumes: ["./api:/app"]
    depends_on: { db: { condition: service_healthy } }
volumes:
  postgres-data: {}
```

Avec `-h 127.0.0.1`, `pg_isready` attend le serveur définitif : pendant l'initialisation, l'image de PostgreSQL ne lance qu'un serveur sur son socket Unix.

## Isoler les runs sous gVisor

Le conteneur d'un run tourne sans aucune capacité Linux et sans gain de privilège (`no-new-privileges`), comme le pod d'un run sur le cluster. Sous Linux, vous pouvez en plus le lancer sous [gVisor](https://gvisor.dev), un noyau en espace utilisateur qui intercepte ses appels système : le code qu'un agent exécute ne parle plus directement au noyau de votre poste.

**Expérimental : sous gVisor, un run ne fonctionne pas aujourd'hui.** Sur un réseau Docker comme `nexus-local`, Docker répond aux noms par un serveur intégré joint à l'adresse `127.0.0.11`, par des règles iptables de l'espace réseau du conteneur. gVisor remplace la pile réseau du conteneur par la sienne, que ces règles n'atteignent pas : le conteneur du run ne résout plus aucun nom, ni `operator` ni celui de la forge, et le run échoue dès son démarrage (constaté le 2026-11-17 avec `runsc` 20230807). Laissez `NEXUS_DOCKER_RUNTIME` vide tant que cette limite n'est pas levée.

1. Installez `runsc` en suivant la [documentation de gVisor](https://gvisor.dev/docs/user_guide/install/), puis déclarez-le à Docker et redémarrez le démon :

   ```
   sudo runsc install
   sudo systemctl restart docker
   ```

   `docker info --format '{{json .Runtimes}}'` doit maintenant lister `runsc`.

2. Redémarrez la chaîne avec la variable `NEXUS_DOCKER_RUNTIME` :

   ```
   NEXUS_DOCKER_RUNTIME=runsc docker compose up -d
   ```

   Le journal de l'opérateur (`docker compose logs operator`) contient « the containers of the runs use the runtime set » avec `runtime=runsc`. Les runs suivants démarrent sous gVisor ; l'opérateur lui-même reste sous le runtime par défaut, car il lit la socket Docker.

Si Docker ne déclare pas `runsc`, l'opérateur ne démarre pas. Aucun run ne part sans l'isolation demandée. Docker Desktop, sur macOS et Windows, ne permet pas d'ajouter `runsc` simplement : laissez la variable vide.

gVisor ralentit les commandes qui font beaucoup d'entrées-sorties, comme `npm install` ou `composer install`.

## Arrêter la chaîne

Les conteneurs, volumes et réseaux des runs ne sont pas des objets Compose : `docker compose down` ne les arrête pas, et il ne peut pas retirer le réseau `nexus-runs` tant qu'un run y est (« Resource is still in use »). Attendez la fin des runs, ou retirez leurs conteneurs, puis arrêtez la chaîne :

```
docker rm -f -v $(docker ps -aq --filter label=nexus.dashboard/run)
docker volume rm $(docker volume ls -q --filter label=nexus.dashboard/run)
docker network rm $(docker network ls -q --filter label=nexus.dashboard/run)
docker compose down
```

Un run dont le conteneur est retiré ainsi passe à `lost` au redémarrage suivant de la chaîne.

Les volumes restent : les runs, la base du tableau de bord et les clés se retrouvent au lancement suivant. Pour tout effacer, ajoutez `-v`.

## Ce qui manque par rapport au cluster

Le moteur docker est fait pour le développement local. L'opérateur le rappelle dans son journal à chaque démarrage.

| Sur le cluster | En local |
|---|---|
| `nexus-collector` garde les messages du run dans un journal sur disque, et un Job de rattrapage les livre après la fin du pod. | Pas de collecteur : `nexus-agent` parle directement à l'opérateur. Si l'opérateur ne répond pas, `nexus.ask` échoue après 10 secondes, et un conteneur qui disparaît fait passer son run à `lost`. |
| La pause d'`awf` quand le journal se remplit. | Absente, faute de journal. |
| Le flux du run et l'API de l'opérateur en TLS mutuel. | En clair : le flux du run sur le réseau `nexus-runs`, l'API de l'opérateur sur le réseau `nexus-local`. Aucun des deux ne quitte le poste. Le jeton du run authentifie l'agent. |
| Le jeton du run et le certificat ne sont que dans le sidecar. | Le jeton du run est dans l'environnement du conteneur, donc lisible par les étapes du workflow. |
| Kueue admet les runs sous un plafond global du cluster. | Seuls les plafonds de l'opérateur s'appliquent (`NEXUS_OPERATOR_LIMIT_GLOBAL`, `NEXUS_OPERATOR_LIMIT_PER_PROJECT`). |
| Une politique réseau borne ce que le pod d'un run peut joindre. | Le conteneur joint l'opérateur et tout ce que votre poste joint, sauf le tableau de bord. |
| Un projet est un namespace préparé, et son dépôt est enregistré dans une ressource `Project`. | Un projet est une entrée de `NEXUS_PROJECTS`, `<projet>=<dépôt>` ou `<projet>` sans dépôt. |
| Les services de la stack sont des conteneurs du pod du run ; une politique d'admission borne `nexus-exec`. | Les services sont des conteneurs sur un réseau du run ; l'opérateur borne `nexus-exec` avec la même règle. Les montages hors du dépôt, `network_mode`, `pid`, `ipc` et `devices` sont refusés au lieu d'être retirés. |
| Les identifiants d'un projet sont dans le Secret `nexus-agent-credentials` de son namespace. | Ils sont dans des fichiers, sous `NEXUS_CREDENTIALS_DIR/<projet>/`. |

Comme sur le cluster, l'image du run ne contient que les workflows du pack `factory` : seul `ask` tourne seul.

## Dépanner

| Ce que vous voyez | Cause | Que faire |
|---|---|---|
| Le run passe à `failed` avec « Le run n'a pas pu démarrer » | L'opérateur n'a pas pu lancer le conteneur du run : socket Docker inaccessible, ou image `nexus-runner:local` absente. | Lisez `docker compose logs operator`, qui donne la cause, puis relancez `docker compose up --build -d`. |
| `operator` redémarre en boucle, et son journal contient `variable=NEXUS_OPERATOR_DOCKER_RUNTIME` | `NEXUS_DOCKER_RUNTIME` nomme un runtime que Docker ne déclare pas ; le champ `declared` liste ceux qu'il connaît. Aucun run n'a démarré. | Installez le runtime (`sudo runsc install`, puis `sudo systemctl restart docker`), ou relancez la chaîne sans `NEXUS_DOCKER_RUNTIME`. |
| La demande de run échoue avec `stack_unsupported` | `NEXUS_CREDENTIALS_DIR` n'est pas posée : l'opérateur ne lance aucun run avec stack. | Rangez les identifiants du projet (voir « Faire coder un agent sur le dépôt d'un projet »), posez la variable, puis `docker compose up -d`. |
| La demande de run échoue avec `credentials_missing` | Un fichier du dossier du projet manque ou est vide ; l'erreur nomme le dossier et les clés. | Créez les fichiers nommés, en mode 600. Aucun run n'a été créé. |
| La demande de run échoue avec `image_missing` | Docker ne détient pas l'image de `runtime.image`. | `docker pull` ou `docker tag` vers ce nom exact, puis relancez le run. |
| Le run passe à `failed` avec la cause `BranchPushRejected` | Un autre run ou une personne a poussé sur la même branche pendant le run ; le message nomme la branche. La forge garde sa branche, les commits du run n'y sont pas. | Relancez le run : il repart de l'état actuel de la branche sur la forge. |
| Le run passe à `failed` avec la cause `BranchPushFailed` | Le push n'a pas abouti (forge injoignable, droits du compte) ; le champ `push.message` du détail du run donne la fin de la sortie de git. | Vérifiez que `forge-user` peut pousser sur le dépôt, puis relancez le run. |
| Une étape a échoué et son message renvoie à sa sortie | Le journal du run montre, sous l'étape en échec, les 40 dernières lignes de sa sortie (4 Kio au plus), le jeton du run, la clé du modèle et les valeurs des entrées masqués. | Lisez cette sortie dans la page du run. |
| Le run passe à `failed` avec la cause `WorkspaceCloneFailed` | La forge a refusé le clone, ou les conteneurs ne la joignent pas ; le message nomme le dépôt et le commit, sans le jeton. | Vérifiez `forge-user` et `forge-token`, `NEXUS_FORGE_CA_FILE`, et la commande `git ls-remote` de la section sur la forge. |
| Des conteneurs, volumes ou réseaux `nexus-run-<run>-…` restent après un arrêt de l'opérateur | L'opérateur retire ce qu'un run a créé après son push ; arrêté avant, il ne l'a pas fait. | Redémarrez l'opérateur : à son démarrage, il retire ce que les runs terminés ont laissé. Les commits poussés restent sur la forge. |
| La demande de run échoue avec `stack_refused` | Un service de la stack enfreint une règle du moteur docker ; l'erreur nomme le service et la règle (voir « Règles de la stack : refus et éléments non repris »). | Retirez ce que la règle nomme du fichier de stack des runs. Aucun run n'a été créé. |
| Le run passe à `failed` avec la cause `StackServicesFailed` | Un service n'a pas atteint son état, son image manque ou sa construction a échoué ; le message nomme le service et cite la fin de son journal. L'agent n'a pas démarré. | Lisez la fin du journal dans la cause. Une base qui échoue sur un droit de fichier demande souvent son utilisateur non root (`user: "70:70"`). |
| `nexus-exec` sort avec le code 70 et « is not declared for the service » | Le programme ne figure pas dans le label `nexus.exec` du service. | Ajoutez-le au label dans le fichier de stack des runs. |
| La source de l'opérateur reste indisponible dans le tableau de bord | Le tableau de bord n'atteint pas l'API de l'opérateur. | Vérifiez que `operator` est `running` (`docker compose ps`) ; `docker compose logs dashboard` donne la cause. |
