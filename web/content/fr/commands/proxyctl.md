---
title: "proxyctl"
description: "Reverse proxy Traefik local qui sert chaque projet de l'ordinateur en HTTPS sur *.localhost, avec des certificats mkcert."
status: "Poste unique"
weight: 40
---

`proxyctl` pilote un reverse proxy [Traefik](https://traefik.io/) sur les ports 80 et 443 de votre ordinateur. Il sert chaque projet local en HTTPS sous `*.localhost`, que le projet tourne dans Docker ou directement sur l'hôte (un serveur de développement Vite ou de la CLI Symfony, par exemple). Les certificats viennent de [mkcert](https://github.com/FiloSottile/mkcert). Il fait partie de la [configuration poste unique](../../setups/workstation/).

Les domaines se terminent par `.localhost`, que systemd-resolved résout en `127.0.0.1` sans entrée DNS ni ligne dans `/etc/hosts`. Le port 80 redirige vers HTTPS. Le tableau de bord de Traefik est servi sur `https://traefik.localhost/`.

Les messages sont en français.

## Installation

`proxyctl` demande Go pour la compilation, et Docker avec Compose v2 et mkcert pour l'exécution.

```
sudo apt install mkcert && mkcert -install
make -C proxyctl install
```

`make install` compile le binaire et le copie dans `~/.local/bin/proxyctl`. `make install PREFIX=/usr/local/bin` choisit un autre dossier. La cible le signale quand le dossier n'est pas dans votre `PATH`. `make -C proxyctl uninstall` retire le binaire. Le binaire embarque les fichiers qu'il écrit dans le dossier de configuration : le dépôt peut ensuite être déplacé ou supprimé.

## Synopsis

```
proxyctl
proxyctl init
proxyctl up [service]
proxyctl down --yes [service]
proxyctl stop --yes [service]
proxyctl restart [service]
proxyctl ps
proxyctl logs [-f] [service]
proxyctl routes
proxyctl routes add <hôte> <port|url>
proxyctl routes remove <hôte>...
proxyctl certs
proxyctl domains list
proxyctl domains add <domaine>...
proxyctl domains remove <domaine>...
proxyctl domains check <hôte>...
proxyctl help | --help | -h
```

`service` vaut `traefik` ou `fallback`. Sans service, la commande s'applique aux deux. `fallback` sert une page de diagnostic quand aucune route ne correspond au nom d'hôte demandé.

## Dossier de configuration

Toute la configuration du proxy tient dans un dossier : `$LOCAL_PROXY_DIR` quand la variable est définie, sinon `proxyctl` dans le dossier de configuration de l'utilisateur (`$XDG_CONFIG_HOME/proxyctl`, par défaut `~/.config/proxyctl`). `proxyctl help` affiche le dossier employé.

| Chemin | Contenu |
|---|---|
| `compose.yaml` | Fichier Compose du proxy (projet `local-proxy`, conteneurs `local-proxy` et `local-proxy-fallback`). |
| `traefik.yaml` | Configuration statique de Traefik. |
| `domains.txt` | Domaines couverts par le certificat, un par ligne. Les lignes qui commencent par `#` sont des commentaires. |
| `routes.txt` | Routes vers les services hors Docker, une ligne `<hôte> <url>` par route. |
| `dynamic/` | Fichiers que Traefik recharge sans redémarrer : `tls.yaml` et `routes.yaml`, générés par `proxyctl`, et les fichiers de routes que vous écrivez vous-même. |
| `fallback/` | Page de diagnostic servie quand aucune route ne correspond. |
| `certs/` | Certificats et clés mkcert, en mode 700. |

Chaque commande, sauf `init`, `up` et `help`, demande `compose.yaml` dans ce dossier. Sans lui, la commande se termine avec le code 1 et nomme le dossier.

## Tableau de bord interactif

```
proxyctl
```

Sans argument, quand l'entrée et la sortie standard sont des terminaux, `proxyctl` ouvre un tableau de bord dans le terminal. Il liste les routes du proxy, groupées et triées par sous-domaine.

| Touche | Action |
|---|---|
| `↑` `↓` | Choisir une route. |
| `/` | Filtrer la liste. |
| `d` | Diagnostiquer l'hôte choisi : règle, backend, couverture du certificat, sonde HTTPS et correction proposée. |
| `l` | Afficher les journaux. |
| `u` | Démarrer le proxy, avec son réseau et son certificat. |
| `R` | Redémarrer le proxy. |
| `c` | Régénérer le certificat. |
| `D`, deux fois | Supprimer les conteneurs du proxy (`docker compose down`). |
| `q` | Quitter. |

Quand l'entrée ou la sortie standard n'est pas un terminal, `proxyctl` sans argument lance `proxyctl ps`.

## init

```
proxyctl init
```

Crée le dossier de configuration, `dynamic/` et `certs/`, puis écrit les fichiers embarqués qui manquent : `compose.yaml`, `traefik.yaml`, `domains.txt`, `routes.txt` et la page de diagnostic. Aucun fichier existant n'est écrasé. Pour obtenir la nouvelle version d'un fichier, supprimez-le, puis relancez `proxyctl init`.

## up

```
proxyctl up [service]
```

Lance `init`, crée le réseau Docker partagé s'il manque, génère le certificat quand `dynamic/tls.yaml` manque ou désigne des fichiers absents, puis lance `docker compose up -d`. Le réseau s'appelle `proxy` (`LOCAL_PROXY_NET` change ce nom) et emploie le sous-réseau `10.99.0.0/24`.

```
proxyctl up
```

## down et stop

```
proxyctl down --yes [service]
proxyctl stop --yes [service]
```

`down` supprime les conteneurs du proxy, `stop` les arrête. Les deux coupent tous les projets servis par le proxy : leurs domaines cessent de répondre. Les conteneurs et les données de ces projets ne sont pas touchés. Sans `--yes`, la commande affiche ce qu'elle couperait et se termine avec le code 3.

```
proxyctl stop --yes
```

## restart, ps et logs

```
proxyctl restart [service]
proxyctl ps
proxyctl logs [-f] [service]
```

`restart` redémarre le proxy ou un service. `ps` affiche l'état des conteneurs du proxy, arrêtés compris ; `status` en est un alias. `logs` affiche les 100 dernières lignes des journaux ; `-f` ou `--follow` continue de les suivre. Ces commandes lancent `docker compose` dans le dossier de configuration et se terminent avec son code de sortie.

```
proxyctl logs -f traefik
```

## routes

```
proxyctl routes
```

Liste les routes que sert Traefik, lues sur son API interne, groupées par domaine. Chaque ligne donne l'hôte, le backend, sa santé et le fournisseur (`docker` pour les labels de conteneurs, `file` pour `dynamic/`). Un hôte que le certificat ne couvre pas porte la mention `hors certificat`. Quand l'API de Traefik ne répond pas, la commande se termine avec le code 1 et propose `proxyctl up`.

### routes add

```
proxyctl routes add <hôte> <port|url>
```

Sert un service qui tourne hors de Docker.

| Argument | Description |
|---|---|
| `hôte` | Nom d'hôte terminé par `.localhost`, comme `app.my-project.localhost`. Un joker d'un niveau (`*.my-project.localhost`) est accepté. |
| `port` | Port de votre ordinateur. `proxyctl` écrit la cible `http://host.docker.internal:<port>`. |
| `url` | URL `http://` ou `https://` complète. Une URL sur `localhost`, `127.x.x.x` ou `::1` termine la commande avec le code 2 : depuis le conteneur Traefik, ces adresses désignent le conteneur lui-même. |

La commande vérifie qu'aucun autre routeur (labels Docker ou fichier écrit à la main) ne sert déjà l'hôte ; sinon, elle se termine avec le code 1 et nomme ce routeur. Quand l'API de Traefik ne répond pas, elle saute cette vérification et l'indique. Quand le certificat ne couvre pas l'hôte, elle ajoute le joker du niveau parent (`*.my-project.localhost`) à `domains.txt` et régénère le certificat avant d'écrire la route. Elle écrit ensuite la route dans `routes.txt`, génère `dynamic/routes.yaml` et attend jusqu'à six secondes que Traefik charge la route. Un hôte déjà présent dans `routes.txt` reçoit la nouvelle cible.

Le serveur doit écouter sur `0.0.0.0` : Traefik l'atteint par `host.docker.internal`, pas par la boucle locale de votre ordinateur.

```
proxyctl routes add app.my-project.localhost 5174
```

### routes remove

```
proxyctl routes remove <hôte>...
```

Retire des routes de `routes.txt` et régénère `dynamic/routes.yaml`. Les domaines restent dans le certificat ; `proxyctl domains remove` les retire. Une route écrite à la main dans `dynamic/` se retire en supprimant son fichier.

```
proxyctl routes remove app.my-project.localhost
```

## Exposer un service Docker

Ajoutez le service au réseau externe `proxy` avec deux labels Traefik dans le fichier Compose de votre projet. TLS est actif par défaut : aucun label `tls` n'est nécessaire.

```yaml
services:
  web:
    networks: [default, proxy]
    labels:
      - traefik.enable=true
      - traefik.http.routers.my-project-web.rule=Host(`web.my-project.localhost`)
      - traefik.http.services.my-project-web.loadbalancer.server.port=8000

networks:
  proxy:
    external: true
```

`loadbalancer.server.port` est le port qu'écoute le service dans son conteneur. Les noms de routeurs sont partagés par tous les projets de l'ordinateur ; préfixez-les par le nom du projet. Déclarez ensuite le domaine une fois avec `proxyctl domains add '*.my-project.localhost'`.

## certs

```
proxyctl certs
```

Régénère le certificat depuis `domains.txt` avec mkcert. Le nouveau certificat s'écrit sous un nouveau nom (`certs/local-<horodatage>.pem`) et `dynamic/tls.yaml` est réécrit pour le désigner, ce que Traefik recharge sans redémarrer. La commande ouvre ensuite une connexion TLS pour vérifier que Traefik sert le nouveau certificat. Sinon, elle redémarre Traefik ; si Traefik ne le sert toujours pas, elle rétablit le `tls.yaml` précédent quand ses fichiers existent encore, et se termine avec le code 1. Le certificat précédent est conservé, les plus anciens sont supprimés. Un fichier de verrou, `certs/.certs.lock`, empêche deux générations simultanées. Quand Traefik est arrêté, il lit le certificat à son prochain démarrage.

Modifiez `domains.txt` à la main seulement si nécessaire, puis lancez `proxyctl certs`. `dynamic/tls.yaml` est généré : ne le modifiez pas.

## domains

### domains list

```
proxyctl domains list
```

Affiche les domaines de `domains.txt`, un par ligne.

### domains add et domains remove

```
proxyctl domains add <domaine>...
proxyctl domains remove <domaine>...
```

Ajoute ou retire des lignes de `domains.txt`, puis régénère le certificat quand le fichier a changé. Chaque domaine est validé avant la première écriture. Un domaine s'écrit en minuscules, avec des lettres, des chiffres et des tirets, et se termine par `.localhost`. Un joker n'est permis qu'en première position. `*.localhost` seul termine la commande avec le code 2 : les navigateurs et curl ignorent un joker qui couvre un domaine de premier niveau entier. Un joker couvre un niveau : `*.my-project.localhost` couvre `web.my-project.localhost`, pas `a.b.my-project.localhost`. `remove` retire la ligne exacte.

```
proxyctl domains add '*.my-project.localhost'
```

### domains check

```
proxyctl domains check <hôte>...
```

Pour chaque hôte, ouvre une connexion TLS vers `127.0.0.1:443` avec ce nom d'hôte et vérifie le certificat avec l'autorité de certification de mkcert. Affiche `couvert` pour un hôte couvert, et `NON couvert` avec le code d'erreur (`ERR_TLS_CERT_ALTNAME_INVALID`, `UNABLE_TO_VERIFY_LEAF_SIGNATURE`, `ECONNREFUSED`…) pour les autres. Se termine avec le code 1 quand au moins un hôte n'est pas couvert.

```
proxyctl domains check app.my-project.localhost
```

## Codes de sortie

| Code | Signification |
|---|---|
| 0 | Succès. `help` se termine toujours avec 0. |
| 1 | Échec : Docker, mkcert ou l'API de Traefik ont échoué, le dossier de configuration manque, un hôte est déjà servi, ou `domains check` a trouvé un hôte non couvert. |
| 2 | Mauvais usage : commande ou service inconnu, argument manquant, domaine ou cible invalide. |
| 3 | `down` ou `stop` sans `--yes`. |

`up`, `down`, `stop`, `restart`, `ps` et `logs` se terminent avec le code de sortie de `docker compose` une fois celui-ci lancé.

## Variables d'environnement

| Variable | Rôle |
|---|---|
| `LOCAL_PROXY_DIR` | Dossier de configuration. Prime sur `$XDG_CONFIG_HOME/proxyctl`. |
| `XDG_CONFIG_HOME` | Dossier de configuration de l'utilisateur. Par défaut : `~/.config`. |
| `LOCAL_PROXY_NET` | Nom du réseau Docker partagé. Par défaut : `proxy`. |
| `PROXYCTL_DEBUG` | Quand elle est définie, une erreur affiche aussi sa chaîne de causes. |
