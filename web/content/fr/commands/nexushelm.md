---
title: "nexushelm"
description: "Exécute helm sur le cluster du homelab avec un accès à durée limitée, journalise chaque appel et contrôle les droits qu'un chart exige avant une installation."
status: "Homelab"
weight: 30
---

`nexushelm` exécute `helm` sur le cluster de la [configuration homelab](../../setups/homelab/) avec les mêmes accès que [`nexusctl`](../nexusctl/) (un accès est un compte du cluster aux droits limités et à durée fixe ; voir le [glossaire](../../glossary/)). Il écrit chaque appel dans le même journal, masque les valeurs des Secrets en sortie et ajoute la sous-commande `precheck`, qui liste les droits qu'un chart exige et que l'accès n'a pas. Les accès se créent et se retirent avec [`nexusadm`](../nexusadm/). Les messages de la commande sont en français.

## Synopsis

```
nexushelm [--nexusconfig <nom|chemin>] <arguments de helm>
nexushelm [--nexusconfig <nom|chemin>] precheck <release> <chart> [options de helm template] [--detail] [--nouvel-acces]
```

## Accès

L'accès se choisit comme avec `nexusctl` : `--nexusconfig <nom>` (fichier `<nom>.json` du dossier des accès), `--nexusconfig <chemin>` (une valeur qui contient `/`), la variable `NEXUSCONFIG`, sinon l'accès nommé `read`. Le tableau et le dossier des accès sont décrits sur la page [`nexusctl`](../nexusctl/#accès).

`nexushelm` retire `KUBECONFIG` et toute variable `HELM_KUBE*` de l'environnement de `helm`, puis définit `KUBECONFIG` sur le kubeconfig temporaire de l'accès.

## Sous-commandes avec et sans le cluster

Ces sous-commandes de `helm` fonctionnent sans le cluster :

| Sous-commandes |
|---|
| `completion`, `create`, `dependency`, `env`, `help`, `lint`, `package`, `plugin` |
| `pull`, `push`, `registry`, `repo`, `search`, `show`, `template`, `verify`, `version` |

Quand l'accès est absent ou expiré, elles s'exécutent quand même, avec un kubeconfig vide pour que `helm` ne lise pas le kubeconfig par défaut du compte ; le journal enregistre le compte `(aucun accès)`. Quand l'accès est disponible, elles s'exécutent avec lui.

Toute autre sous-commande (`install`, `upgrade`, `uninstall`, `rollback`, `list`, `status`, `history`, `get`, `test`, et `precheck`) exige l'accès. Sans lui, `nexushelm` affiche la cause et se termine avec le code 1.

## Options refusées

Ces options remplaceraient le compte, le contexte ou le serveur de l'accès. `nexushelm` se termine avec le code 2 quand l'une d'elles apparaît avant `--`, sous la forme `--option valeur` ou `--option=valeur` :

| Options |
|---|
| `--kubeconfig`, `--kube-context`, `--kube-apiserver` |
| `--kube-token`, `--kube-as-user`, `--kube-as-group` |
| `--kube-ca-file`, `--kube-tls-server-name`, `--kube-insecure-skip-tls-verify` |

`nexushelm` contrôle ces options avant de lire l'accès, et enregistre la commande refusée dans le journal avec la décision `refusee` et le compte `(refusé avant l'accès)`.

## Les releases et leurs Secrets

Helm range une release (une installation d'un chart dans un namespace, sous un nom) dans des Secrets du namespace de la release. `nexushelm` ne change pas le pilote de stockage de Helm. Un accès qui installe ou met à jour une release a donc besoin de `get`, `list`, `create` et `update` sur les Secrets de ce namespace, ce que `precheck` contrôle.

Chaque Secret de release contient les valeurs passées à Helm. Quiconque peut lire les Secrets du namespace peut lire ces valeurs.

### Les références `SECRET:` sont refusées

`nexushelm` n'accepte pas de référence `SECRET:` (voir [`nexusctl`](../nexusctl/#secrets-et-références)). La commande se termine avec le code 2, avant l'exécution de `helm`, quand une référence apparaît :

- dans un argument, `--set` et `--set-string` compris ;
- dans un fichier donné avec `-f` ou `--values`.

Les fichiers donnés avec `--set-file` ne sont pas lus. Pour fournir un secret à un chart, créez le Secret avec `nexusctl` et passez son nom au chart, quand le chart lit un Secret existant (souvent une valeur nommée `existingSecret`) :

```
nexusctl --nexusconfig deploy -n my-app create secret generic my-release-db \
  --from-literal=password=SECRET:keyring/db-password
nexushelm --nexusconfig deploy upgrade --install my-release ./chart -n my-app \
  --set db.existingSecret=my-release-db
```

### Masquage

La sortie de `helm` est masquée comme celle de `nexusctl` : chaque valeur d'un Secret que l'accès peut lire, et chaque secret du trousseau listé, est remplacée par sa référence. Voir [Masquage en sortie](../nexusctl/#masquage-en-sortie).

## Journal

`nexushelm` écrit dans le même journal que `nexusctl` (`nexus/infra/.nexusctl/journal.jsonl`, ou `NEXUSCTL_JOURNAL`), avec l'outil `nexushelm`. Les événements et leurs champs sont décrits sur la page [`nexusctl`](../nexusctl/#journal).

Dans les arguments enregistrés, `nexushelm` remplace par `***` :

- les valeurs de `--from-literal`, `--docker-password`, `--password` et `--token` ;
- dans `--set`, `--set-string` et `--set-file`, la valeur de chaque clé dont le nom contient `pass`, `secret`, `token`, `key` ou `credential`, sans distinction de casse.

## `precheck`

`nexushelm precheck` rend le chart et demande au serveur d'API, pour chaque droit que l'installation exige, si l'accès le détient. Il affiche les règles à demander avec `nexusadm grant request --rule`.

```
nexushelm --nexusconfig deploy precheck my-release ./chart -n my-app -f values.yaml
```

### Arguments

| Argument | Description |
|---|---|
| `<release> <chart>` et autres options | Passés à `helm template` : `-n`/`--namespace`, `-f`/`--values`, `--set`, `--create-namespace`… |
| `--detail` | Ajoute une ligne par objet et par droit manquant |
| `--nouvel-acces` | Liste tous les droits que le chart exige, sans interroger le serveur d'API, pour un accès demandé à partir de rien |

Sans `-n` ni `--namespace`, le namespace de la release est `default`.

### Droits contrôlés

| Objet | Droits |
|---|---|
| Secret de release | `get`, `list`, `create`, `update` sur les `secrets` du namespace de la release |
| `--create-namespace` | `create` sur `namespaces` |
| Chaque objet rendu | `get`, `create`, `patch` sur sa ressource, dans son namespace ou celui de la release |
| `Role` ou `ClusterRole` avec des règles | Chaque droit qu'il accorde, ou `escalate` sur le rôle (limité à son nom quand le rôle existe déjà) |
| `RoleBinding` ou `ClusterRoleBinding` | Les droits du rôle lié quand le chart le rend, ou `bind` sur ce rôle |

Avant le contrôle, `precheck` lit `kubectl api-versions` et passe chaque groupe à `helm template` avec `--api-versions`, pour qu'un chart qui teste la présence d'une API se rende comme avec `helm upgrade`. Quand l'accès ne peut pas lire si un rôle existe, ce rôle compte comme une création et le rapport commence par le nombre de ces rôles.

### Rapport

Par défaut, le rapport liste chaque règle à demander sous la forme d'une ligne `--rule "<portée>:<ressource>[/<nom>]:<verbes>"`, suivie d'au plus trois objets du chart qui en ont besoin. `--detail` remplace ces listes d'objets par un bloc par objet. Quand un `escalate` sans nom est requis, le rapport indique que ce droit permet de créer un rôle avec n'importe quels droits.

Sans `--nouvel-acces`, le rapport ne liste que les droits qui manquent à l'accès. Un accès demandé avec `nexusadm grant request` part d'aucun droit : les règles d'un nouvel accès viennent donc de `--nouvel-acces`.

### Ce que `precheck` ne voit pas

- les hooks qui ne rendent aucun objet ;
- les CRD du dossier `crds/` du chart ;
- les suppressions : `uninstall`, et les objets retirés entre deux versions du chart ;
- les `nonResourceURLs`.

Pour un objet dont le cluster ne connaît pas encore le type (une CRD pas encore installée), le nom de la ressource est deviné : le kind en minuscules suivi de `s`.

### Codes de sortie de `precheck`

| Code | Signification |
|---|---|
| 0 | L'accès couvre chaque droit contrôlé |
| 1 | Des droits manquent, ou une étape a échoué (`helm template`, un appel à `kubectl`, une réponse inattendue) |

## Dans le bac à sable

Dans le bac à sable que lance `nexus/infra/bin/nexus-sandbox`, `nexushelm` envoie la commande au courtier hors du bac à sable, comme `nexusctl`. Voir [Dans le bac à sable](../nexusctl/#dans-le-bac-à-sable).

## Codes de sortie

| Code | Signification |
|---|---|
| Code de `helm` | `helm` s'est exécuté |
| 0 ou 1 | `precheck` (voir plus haut) |
| 1 | Accès absent ou expiré pour une sous-commande qui exige le cluster ; journal impossible à écrire |
| 2 | `--nexusconfig` répété ou vide ; option refusée ; référence `SECRET:` dans les arguments ou un fichier de valeurs ; courtier injoignable |
| 127 | `helm` est absent du `PATH` ou ne peut pas démarrer |

## Exemples

Lister les releases d'un namespace avec l'accès `deploy` (l'accès `read` ne peut pas lire les Secrets, où les releases sont rangées) :

```
nexushelm --nexusconfig deploy list -n my-app
```

Rendre un chart sans accès :

```
nexushelm template my-release ./chart -n my-app -f values.yaml
```

Lister les règles dont un nouvel accès a besoin pour installer un chart, puis l'installer :

```
nexushelm precheck my-release ./chart -n my-app -f values.yaml --nouvel-acces
nexushelm --nexusconfig deploy upgrade --install my-release ./chart -n my-app -f values.yaml
```
