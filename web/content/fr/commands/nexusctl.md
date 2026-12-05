---
title: "nexusctl"
description: "Exécute kubectl sur le cluster du homelab avec un accès à durée limitée, journalise chaque appel et masque les valeurs des Secrets."
status: "Homelab"
weight: 20
---

`nexusctl` exécute `kubectl` sur le cluster de la [configuration homelab](../../setups/homelab/) avec un accès (un compte du cluster aux droits limités et à durée fixe ; voir le [glossaire](../../glossary/)). Il écrit chaque appel dans un journal local, masque les valeurs des Secrets en sortie et remplace les références `SECRET:` par leur valeur sans la faire passer par la ligne de commande. Les accès se créent et se retirent avec [`nexusadm`](../nexusadm/). Les messages de la commande sont en français.

## Synopsis

```
nexusctl [--nexusconfig <nom|chemin>] <arguments de kubectl>
```

Tout argument autre que `--nexusconfig` part tel quel vers `kubectl`, sauf les valeurs de `--from-literal` qui contiennent une référence (voir [Secrets et références](#secrets-et-références)).

## Accès

| Source | Accès employé |
|---|---|
| `--nexusconfig <nom>` | Le fichier `<nom>.json` du dossier des accès |
| `--nexusconfig <chemin>` | Le fichier à ce chemin (une valeur qui contient `/`) |
| Variable d'environnement `NEXUSCONFIG` | Comme `--nexusconfig`, quand l'option est absente |
| Ni l'un ni l'autre | L'accès nommé `read` |

Le dossier des accès est `NEXUS_CONFIG_DIR`, sinon `$XDG_CONFIG_HOME/nexus`, sinon `~/.config/nexus`. Un fichier d'accès contient l'adresse du cluster, son certificat public, le nom de l'accès, sa date d'expiration et les Secrets qu'il liste. Le jeton est rangé dans le trousseau de la session graphique (`secret-tool`), jamais dans le fichier. `--nexusconfig` donné deux fois, ou sans valeur, termine la commande avec le code 2.

À chaque appel, `nexusctl` écrit un kubeconfig temporaire sans secret dans un dossier privé (sous `$XDG_RUNTIME_DIR` quand il existe), et `kubectl` obtient le jeton auprès de `nexusctl` par une socket Unix pendant l'exécution de la commande. Le jeton n'apparaît ni dans un fichier, ni dans l'environnement, ni dans les arguments de `kubectl`. Le dossier est supprimé à la fin de la commande. `nexusctl` remplace `KUBECONFIG` dans l'environnement de `kubectl`.

### L'accès `read`

`nexusadm grant`, sans argument, crée l'accès `read` pour 8 heures. Il accorde `get`, `list` et `watch` sur tout le cluster par le rôle Kubernetes `view`, plus :

- `nodes`, `persistentvolumes` ;
- `storageclasses`, `ingressclasses`, `customresourcedefinitions` ;
- `prometheuses`, `servicemonitors`, `podmonitors` et `prometheusrules` de `monitoring.coreos.com`.

Le rôle `view` ne comprend pas les Secrets : avec `read`, `kubectl get secret` renvoie `Forbidden`.

### Les autres accès

Tout autre accès se crée avec `nexusadm grant request <nom>`, avec ses règles, sa durée (de 10 minutes à 168 heures, 8 heures par défaut, 1 heure au plus quand l'accès porte sur des Secrets) et les références qu'il liste. Voir [`nexusadm`](../nexusadm/).

### Accès absent ou expiré

Quand le fichier d'accès est absent ou illisible, ou quand le trousseau ne contient aucun jeton pour l'accès ou que ce jeton a expiré, `nexusctl` affiche la cause avec la commande qui crée l'accès (`nexusadm grant request <nom>`) et se termine avec le code 1. `kubectl` ne s'exécute pas et le journal n'enregistre rien.

## Options et sous-commande refusées

Ces options remplaceraient le compte, le contexte ou le serveur de l'accès. `nexusctl` se termine avec le code 2 quand l'une d'elles apparaît avant `--`, sous la forme `--option valeur` ou `--option=valeur` :

| Options |
|---|
| `--kubeconfig`, `--context`, `--cluster`, `--user` |
| `--server`, `-s` |
| `--token`, `--username`, `--password` |
| `--as`, `--as-group`, `--as-uid` |
| `--client-certificate`, `--client-key`, `--certificate-authority`, `--insecure-skip-tls-verify` |

La sous-commande `config` se termine aussi avec le code 2, car elle peut afficher le jeton. Les arguments placés après `--` appartiennent à la commande lancée dans le pod et ne sont pas contrôlés.

Une commande refusée est enregistrée dans le journal avec la décision `refusee`.

## Journal

Chaque appel écrit des lignes JSON dans `nexus/infra/.nexusctl/journal.jsonl` du dépôt, ou dans le fichier que désigne `NEXUSCTL_JOURNAL`. Le fichier est créé avec le mode `0600`. `nexusadm log` l'affiche.

| Événement | Champs |
|---|---|
| `debut`, avant l'exécution de `kubectl` | Identifiant de l'appel, outil (`nexusctl`), heure UTC, utilisateur du système, compte du cluster (`system:serviceaccount:nexus-access:nexus-<accès>`), nom du fichier d'accès, dossier courant, arguments |
| `decision` | `refusee` quand une option, la sous-commande `config` ou une référence est refusée |
| `secret` | Les références résolues pour l'appel, jamais leurs valeurs |
| `fin` | Code de sortie et durée en millisecondes |

Dans les arguments enregistrés, les valeurs de `--from-literal`, `--docker-password`, `--password` et `--token` sont remplacées par `***`.

Quand la ligne `debut` ne peut pas s'écrire, `kubectl` ne s'exécute pas et le code de sortie vaut 1. Quand la ligne `fin` ne peut pas s'écrire, `nexusctl` affiche l'erreur et garde le code de sortie de `kubectl`.

Le journal est un fichier local que le compte qui lance `nexusctl` peut modifier. Les requêtes reçues par le serveur d'API figurent dans son journal d'audit, que lit `nexusadm audit`.

## Secrets et références

### Masquage en sortie

Le fichier d'accès liste les namespaces dont l'accès peut lire les Secrets (`*` pour tous) et les références qu'il accepte. Avant de lancer `kubectl`, `nexusctl` lit ces Secrets avec l'accès, puis remplace sur la sortie standard et la sortie d'erreur :

- chaque valeur d'un Secret du cluster, en base64 et décodée, par `SECRET:<namespace>/<nom>#<clé>` ;
- chaque valeur d'un secret du trousseau listé par `SECRET:keyring/<nom>`.

Les valeurs de moins de 8 octets ne sont pas masquées. La sortie est filtrée au fil de l'eau : `logs -f` et `get -w` continuent de s'afficher en continu. Quand l'accès ne peut lire aucun Secret, comme `read`, la sortie va directement au terminal. Un Secret que l'accès ne parvient pas à lire est ignoré sans message.

Le compte propriétaire du fichier d'accès peut le modifier : le masquage évite qu'une valeur s'affiche par accident et ne restreint pas ce que l'accès peut lire.

### Références dans `--from-literal`

Une référence désigne un secret sans en contenir la valeur :

| Référence | Valeur |
|---|---|
| `SECRET:<namespace>/<nom>#<clé>` | Clé `<clé>` du Secret `<nom>` dans `<namespace>`, lue avec l'accès |
| `SECRET:keyring/<nom>` | Secret rangé dans le trousseau avec `nexusadm secret add <nom>` |

Une référence n'est acceptée que comme valeur d'une clé de `--from-literal` :

```
nexusctl --nexusconfig deploy -n my-app create secret generic db \
  --from-literal=password=SECRET:keyring/db-password
```

`nexusctl` écrit la valeur dans un fichier privé du dossier de l'accès (mode `0600`) et passe `--from-file=password=<fichier>` à `kubectl`.

La commande se termine avec le code 2, avant l'exécution de `kubectl`, quand :

- la référence n'est pas la valeur entière (`--from-literal=url=postgres://SECRET:keyring/db-password`) ;
- la référence a une autre forme que les deux ci-dessus ;
- une référence `SECRET:` apparaît dans un autre argument ;
- l'accès ne liste pas la référence (ajoutez-la avec `--secret` à `nexusadm grant request`) ;
- le Secret, sa clé ou l'entrée du trousseau ne peut pas être lu.

Une référence du cluster listée dans l'accès accorde aussi `get` sur ce seul Secret.

## Dans le bac à sable

Dans le bac à sable que lance `nexus/infra/bin/nexus-sandbox` (bubblewrap, sans le trousseau, les fichiers d'accès ni le kubeconfig d'administration), `NEXUS_BROKER` est défini et `nexusctl` envoie la commande à un courtier qui tourne hors du bac à sable. Le courtier exécute la même commande avec les mêmes flux standard et renvoie son code de sortie. Il ne transmet que les variables `NEXUSCONFIG` et `TERM`, et n'accepte qu'un dossier courant situé dans le projet. Quand le courtier est injoignable, la commande se termine avec le code 2.

## Codes de sortie

| Code | Signification |
|---|---|
| Code de `kubectl` | `kubectl` s'est exécuté |
| 1 | Accès absent, expiré ou illisible ; journal impossible à écrire |
| 2 | `--nexusconfig` répété ou vide ; option ou sous-commande refusée ; référence refusée ou illisible ; courtier injoignable |
| 127 | `kubectl` ne peut pas démarrer (absent du `PATH`) |

## Exemples

Lister les pods d'un namespace avec l'accès `read` :

```
nexusctl get pods -n my-app
```

Suivre les journaux d'un déploiement avec l'accès `deploy` :

```
nexusctl --nexusconfig deploy logs -f deploy/my-app -n my-app
```

Choisir l'accès pour plusieurs commandes :

```
export NEXUSCONFIG=deploy
nexusctl rollout restart deploy/my-app -n my-app
```

Rediriger un port, avec un accès créé par `nexusadm grant request pf --port-forward my-app` :

```
nexusctl --nexusconfig pf port-forward svc/my-app 8080:80 -n my-app
```
