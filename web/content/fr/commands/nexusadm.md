---
title: "nexusadm"
description: "Référence de nexusadm, la commande d'administration d'un cluster homelab : nœuds, mises à jour, accès, secrets du trousseau, audit, diagnostic et journal."
status: "Homelab"
weight: 10
---

`nexusadm` administre le cluster Kubernetes de la [configuration homelab](../../setups/homelab/) : il ajoute, retire et redémarre les nœuds, met à jour leurs paquets, accorde et révoque les accès (comptes du cluster aux droits limités et à durée fixe ; voir le [glossaire](../../glossary/)), range des secrets dans le trousseau de votre session de bureau, relit l'audit de l'API et contrôle l'état de chaque nœud. Les commandes courantes sur le cluster passent par [`nexusctl`](../nexusctl/) et [`nexushelm`](../nexushelm/), qui emploient les accès que crée `nexusadm`. Toute action qui accorde des droits, montre un secret du trousseau ou modifie les nœuds ouvre une fenêtre de confirmation sur votre session de bureau (voir [Fenêtre de confirmation](#fenêtre-de-confirmation)), et toute sous-commande, sauf `log` et `node remove --dry-run`, écrit dans le journal dès que ses arguments sont valides. Les messages et les en-têtes de tableau sont en français.

## Synopsis

```
nexusadm node list
nexusadm node add <nom> <ip>
nexusadm node remove [--dry-run] [--force] <nom>
nexusadm node reboot <nom>
nexusadm cluster upgrade [--ansi auto|always|never]
nexusadm grant
nexusadm grant request <accès> [--preset read-only] [--rule <portée>:<ressources>[/<nom>]:<verbes>]...
                               [--port-forward <namespace>]... [--secret <référence>]...
                               [--duration 10m..168h] [--holder <porteur>] [--reason <texte>] [--allow-sensitive]
nexusadm grant extend <accès> [--rule ...]... [--port-forward <namespace>]... [--secret <référence>]...
                              [--reason <texte>] [--allow-sensitive]
nexusadm grant list
nexusadm grant show <accès>
nexusadm grant revoke <accès> | --all
nexusadm secret add|show|rm <nom>
nexusadm audit [--since 24h] [--json]
nexusadm doctor [--fix]
nexusadm log [-n N] [--json]
```

Sans argument, avec `--help` ou avec une sous-commande inconnue, `nexusadm` affiche sa ligne d'usage et sort avec le code 2.

## Codes de sortie communs

| Code | Sens |
|---|---|
| 0 | Succès. |
| 1 | Une étape a échoué : kubectl, SSH, le trousseau, ou l'écriture du journal. Aussi rendu par `audit` et `doctor` quand ils signalent un point à examiner. |
| 2 | Argument invalide ou erreur d'usage. Rien n'est modifié. |
| 3 | L'action a été refusée dans la fenêtre de confirmation. |
| 4 | La fenêtre de confirmation n'a pas pu s'ouvrir ou n'a reçu aucune réponse. Aucune décision n'a été prise. |

`node add` rend le code de sortie d'`ansible-playbook`.

## node list : lister les nœuds

```
nexusadm node list
```

Affiche une ligne par nœud du cluster : nom, état (`Ready` ou `NotReady`), version du kubelet, adresse IP interne, et présence dans l'inventaire Ansible. Un nœud déclaré dans l'inventaire mais absent du cluster apparaît avec l'état `absent du cluster`. La commande emploie l'accès désigné par `NEXUSCONFIG`, `read` par défaut, et n'ouvre aucune fenêtre. Sans cet accès, elle sort avec le code 1 et propose `nexusadm grant`.

## node add : ajouter un nœud

```
nexusadm node add <nom> <ip>
```

| Argument | Contrainte |
|---|---|
| `<nom>` | Lettres minuscules et chiffres seulement. |
| `<ip>` | Une adresse IPv4. |

Après confirmation, la commande écrit `inventory/noeud-<nom>.yml` dans le dossier Ansible, avec la prochaine adresse WireGuard libre à partir de `192.168.77.11`. Un fichier existant qui porte la valeur `A_RENSEIGNER` reçoit l'adresse ; un fichier existant avec une autre adresse arrête la commande. Elle lance ensuite `ansible-playbook playbooks/site.yml --limit microk8s` sur tous les nœuds du groupe, pour que le pare-feu des nœuds existants accepte le nouveau. Le playbook installe WireGuard et MicroK8s, puis joint le nœud au cluster.

```
nexusadm node add node2 192.168.1.12
```

## node remove : retirer un nœud

```
nexusadm node remove [--dry-run] [--force] <nom>
```

| Option | Effet |
|---|---|
| `--dry-run` | Affiche les étapes prévues et sort avec le code 0. Ni fenêtre, ni entrée au journal. |
| `--force` | Saute l'étape 2 (`microk8s leave`) : la commande ne contacte pas le nœud retiré. Pour un nœud qui ne répond plus. Avant de le rebrancher au réseau, lancez `sudo microk8s leave` sur lui, sinon il tente de rejoindre dqlite. |

Le nœud doit figurer dans l'inventaire avec une adresse, et le nœud principal (`microk8s_primary` dans `inventory/group_vars/microk8s/main.yml`) doit être connu. Le nœud principal lui-même ne se retire pas : changez d'abord `microk8s_primary`. Après confirmation, la commande enchaîne cinq étapes (quatre avec `--force`) et s'arrête au premier échec avec le code 1 :

1. Évacuer les pods du nœud (`kubectl drain --ignore-daemonsets --delete-emptydir-data --timeout=180s`).
2. Lancer `microk8s leave` sur le nœud.
3. Lancer `microk8s remove-node <ip> --force` sur le nœud principal.
4. Supprimer l'objet Kubernetes `Node`.
5. Supprimer le fichier d'inventaire du nœud.

Les données des volumes locaux du nœud ne sont pas déplacées.

```
nexusadm node remove --dry-run node2
```

## node reboot : redémarrer un nœud

```
nexusadm node reboot <nom>
```

La commande lit d'abord l'état de chaque nœud. Si un autre nœud du plan de contrôle n'est pas `Ready`, elle sort avec le code 1 : sur trois nœuds, en perdre deux coupe le quorum de dqlite. Un worker (`microk8s_worker: true` dans son fichier d'inventaire) n'a pas de vote dans dqlite et ne bloque pas le redémarrage. Après confirmation, elle programme `systemctl reboot` sur la machine trois secondes plus tard et rend la main. Suivez le retour du nœud avec `nexusadm doctor`.

```
nexusadm node reboot node2
```

## cluster upgrade : mettre à jour les paquets des nœuds

```
nexusadm cluster upgrade [--ansi auto|always|never]
```

| Option | Défaut | Effet |
|---|---|---|
| `--ansi` | `auto` | `always` dessine un tableau d'avancement redessiné sur place, `never` écrit une ligne par étape. `auto` ne dessine le tableau que si la sortie est un terminal et que `TERM` ne vaut pas `dumb`. Toute autre valeur sort avec le code 2. |

`cluster update` est accepté comme synonyme. La commande traite les nœuds de l'inventaire un par un, par ordre alphabétique, le nœud principal en dernier. Après une seule confirmation pour l'ensemble, pour chaque nœud, elle :

1. vérifie que ce nœud et tous les autres sont `Ready` ;
2. évacue le nœud (délai de 300 s) ;
3. lance `apt-get update` puis `apt-get upgrade`, en gardant les fichiers de configuration existants ;
4. redémarre la machine si `/var/run/reboot-required` existe, puis attend jusqu'à 15 minutes que le nœud revienne `Ready` avec un nouvel identifiant de démarrage ;
5. remet le nœud en service (`uncordon`).

Le premier échec arrête la commande avec le code 1. Un nœud déjà évacué reste isolé (`cordon`) ; examinez-le avec `nexusadm doctor`. Seuls les paquets `apt` sont mis à jour : ni le snap MicroK8s, ni les firmwares.

```
nexusadm cluster upgrade --ansi never
```

## grant : créer l'accès en lecture seule

```
nexusadm grant
```

Équivaut à `nexusadm grant request read --preset read-only`. `read` est l'accès qu'emploient par défaut `nexusctl` et `nexusadm node list`.

## grant request : créer un accès

```
nexusadm grant request <accès> [options]
```

Le nom de l'accès compte de 2 à 40 caractères : lettres minuscules, chiffres et tirets, avec une lettre en premier et une lettre ou un chiffre en dernier. La demande porte au moins un `--preset`, une `--rule` ou une `--secret`.

| Option | Répétable | Valeur |
|---|---|---|
| `--preset read-only` | Non | Lecture (`get`, `list`, `watch`) sur tout le cluster : le rôle Kubernetes `view`, qui exclut les Secrets, plus les nœuds, les volumes persistants, les classes de stockage, les classes d'ingress, les définitions de ressources personnalisées et les ressources Prometheus de `monitoring.coreos.com`. `read-only` est le seul préréglage. |
| `--rule <portée>:<ressources>:<verbes>` | Oui | Une règle RBAC. Voir la syntaxe des règles ci-dessous. |
| `--port-forward <namespace>` | Oui | Les droits de `nexusctl port-forward` dans un namespace : `get` et `list` sur les pods et les services, `create` sur `pods/portforward`. `*` n'est pas accepté. |
| `--secret <référence>` | Oui | Un secret que `nexusctl` peut résoudre par référence : `<namespace>/<nom>#<clé>` pour un Secret du cluster, `keyring/<nom>` pour un secret du trousseau, avec ou sans le préfixe `SECRET:`. Une référence du cluster ajoute `get` sur ce seul Secret. |
| `--duration <d>` | Non | Durée de vie du jeton, de `10m` à `168h`. Par défaut `8h`, ou `1h` pour un accès qui porte sur des Secrets. |
| `--holder <porteur>` | Non | Qui se sert de l'accès : jusqu'à 63 lettres, chiffres, espaces, points, soulignés ou tirets. |
| `--reason <texte>` | Non | Pourquoi l'accès est demandé : de 1 à 200 caractères sur une ligne, affichés dans la fenêtre. |
| `--allow-sensitive` | Non | Nécessaire pour soumettre une demande sensible. Voir plus bas. |

### Syntaxe d'une règle

`<portée>:<ressources>:<verbes>`, par exemple `nexus-system:pods,services:get,list`.

| Partie | Valeur |
|---|---|
| `<portée>` | Un namespace, ou `*` pour tout le cluster. Le namespace doit exister, sinon la commande sort avec le code 1 avant d'ouvrir la fenêtre. |
| `<ressources>` | Ressources séparées par des virgules. Le groupe d'API suit un point : `deployments.apps`. `*` désigne toutes les ressources. |
| `<verbes>` | Séparés par des virgules, parmi `get`, `list`, `watch`, `create`, `update`, `patch`, `delete`, `deletecollection`, `escalate`, `bind`, `impersonate` et `*`. |

Un suffixe `/<nom>` limite la règle à un objet (`resourceNames` de Kubernetes), par exemple `*:clusterroles.rbac.authorization.k8s.io/nexus-operator:escalate,get`. Une règle nommée porte sur une seule ressource, jamais `*`, et n'accorde ni `create` ni `deletecollection`, que Kubernetes ne limite pas par nom ; écrivez ces verbes dans une règle à part. Dans une règle, toutes les ressources portent un nom, ou aucune.

### Demandes sensibles

Une demande est sensible quand l'une de ses règles :

- a la portée `*` ;
- cite l'une des ressources `secrets`, `roles`, `rolebindings`, `clusterroles`, `clusterrolebindings`, `serviceaccounts`, `nodes` ou `*` ;
- accorde l'un des verbes `*`, `escalate`, `bind` ou `impersonate`.

Les Secrets d'un seul namespace, sans nom d'objet et avec les verbes qu'emploie Helm (`get`, `list`, `watch`, `create`, `update`, `patch`, `delete`), ne sont pas sensibles : la fenêtre affiche un avertissement, et `nexusctl` et `nexushelm` masquent leurs valeurs en sortie. Les options `--preset`, `--port-forward` et `--secret` ne rendent jamais une demande sensible à elles seules.

Sans `--allow-sensitive`, une demande sensible sort avec le code 2 et en donne les raisons. Avec l'option, la fenêtre affiche un avertissement, et son bouton **Autoriser** reste inactif tant que la case « Je comprends ces droits et je les accorde. » n'est pas cochée.

### Durée limite des accès qui portent sur des Secrets

Un accès porte sur des Secrets quand une règle cite `secrets` ou `*` comme ressource, ou quand il porte une référence `--secret` du cluster. Un tel accès dure au plus 1 heure : sans `--duration`, il reçoit 1 heure, et une `--duration` plus longue sort avec le code 2. Les références du trousseau n'entrent pas en compte.

### Étapes

1. La commande supprime les accès expirés.
2. Une première fenêtre montre la commande, le dossier, le compte `nexus-<accès>`, le porteur, la raison, les droits accordés et le manifeste appliqué.
3. Une seconde fenêtre propose les durées jusqu'à celle demandée (10 minutes, 30 minutes, 1, 2, 8, 24 ou 168 heures). Vous pouvez raccourcir la durée, pas l'allonger.
4. La commande applique le manifeste : un ServiceAccount `nexus-<accès>` dans le namespace `nexus-access`, avec ses Roles, ClusterRoles et liaisons. Elle crée un jeton pour la durée choisie et vérifie pendant une quinzaine de secondes que l'API accepte le jeton et les droits ; passé ce délai, elle affiche un avertissement et continue.
5. Le jeton part dans le trousseau, et le fichier d'accès (la nexusconfig, le fichier que lit `nexusctl --nexusconfig <accès>`) est écrit. Aucun secret n'est affiché.

```
nexusadm grant request deploy --rule nexus-system:deployments.apps,pods:get,list,patch \
  --duration 2h --holder ci --reason "Déployer la version 1.4 du tableau de bord"
```

## grant extend : ajouter des droits à un accès

```
nexusadm grant extend <accès> [--rule ...]... [--port-forward <namespace>]... [--secret <référence>]... [--reason <texte>] [--allow-sensitive]
```

Ajoute des règles et des références de Secrets à un accès existant et non expiré. Les options suivent la syntaxe de `grant request`. `--preset`, `--duration` et `--holder` sortent avec le code 2 : le jeton, l'expiration et le porteur ne changent pas.

- Les droits que l'accès accorde déjà sont retirés de la demande. S'il ne reste rien, la commande affiche un message et sort avec le code 0.
- Le contrôle des demandes sensibles et `--allow-sensitive` s'appliquent aux droits ajoutés.
- Ajouter des Secrets à un accès qui n'en avait pas sort avec le code 2 quand l'accès a encore plus d'une heure de validité : demandez alors un nouvel accès.
- Une seule fenêtre montre les droits ajoutés. Après confirmation, le manifeste est appliqué de nouveau et le fichier d'accès est mis à jour.

```
nexusadm grant extend deploy --rule nexus-system:services:get
```

## grant list : lister les accès

```
nexusadm grant list
```

Supprime les accès expirés, puis affiche une ligne par accès : nom, porteur, expiration (UTC) et nombre de règles, le préréglage comptant pour une règle. Aucune fenêtre.

## grant show : afficher un accès

```
nexusadm grant show <accès>
```

Affiche le porteur, la raison et l'expiration de l'accès, puis le manifeste appliqué au cluster. Sort avec le code 1 si aucun accès ne porte ce nom.

```
nexusadm grant show deploy
```

## grant revoke : supprimer un accès

```
nexusadm grant revoke <accès> | --all
```

Supprime le ServiceAccount, les Roles, les ClusterRoles et les liaisons de l'accès, son jeton dans le trousseau et son fichier d'accès. `--all` supprime tous les accès que gère `nexusadm`, ainsi que les objets de l'accès unique employé avant les accès nommés. Aucune fenêtre ne s'ouvre.

```
nexusadm grant revoke deploy
```

## secret add, show, rm : secrets du trousseau

```
nexusadm secret add <nom>
nexusadm secret show <nom>
nexusadm secret rm <nom>
```

Le nom compte de 1 à 40 caractères : lettres minuscules, chiffres et tirets, sans tiret au début ni à la fin. Le secret est rangé dans le trousseau de votre session de bureau, par `secret-tool`.

| Sous-commande | Effet |
|---|---|
| `add` | Ouvre une fenêtre de saisie masquée. La valeur ne passe jamais par les arguments ni par la sortie standard. Une valeur vide compte comme un refus (code 3). |
| `show` | Affiche la valeur dans une fenêtre, jamais sur la sortie standard. Sort avec le code 1 si le secret n'existe pas. |
| `rm` | Supprime le secret, sans fenêtre. |

Un secret du trousseau s'emploie par la référence `SECRET:keyring/<nom>`, dans `nexusctl ... --from-literal=<clé>=SECRET:keyring/<nom>`, avec un accès qui la liste (`--secret keyring/<nom>`). `nexushelm` rejette les références.

```
nexusadm secret add registry-password
```

## audit : relire l'audit de l'API

```
nexusadm audit [--since 24h] [--json]
```

| Option | Défaut | Effet |
|---|---|---|
| `--since <d>` | `24h` | Période relue, de `1m` à `720h`. |
| `--json` | | Un objet JSON par ligne, avec les champs `heure`, `noeud`, `compte`, `verbe`, `ressource`, `groupe`, `sous_ressource`, `namespace`, `nom`, `code` et `verdict`. |

La commande lit, par SSH, les fichiers d'audit du serveur d'API dans `/var/snap/microk8s/common/audit` sur chaque nœud de l'inventaire. La politique d'audit du cluster enregistre les requêtes sur les Secrets, lectures comprises, et toutes les modifications. La commande garde les requêtes des comptes d'accès (`nexus-*`) et donne à chacune un verdict :

| Verdict | Sens |
|---|---|
| `conforme` | Les droits de l'accès couvrent la requête. |
| `hors accès` | La requête a réussi mais sort des droits de l'accès. |
| `refusé` | L'API a répondu 401 ou 403. |
| `accès supprimé` | L'accès n'existe plus. |

Le contrôle du préréglage `read-only` est une approximation : il couvre toute lecture hors Secrets. La commande sort avec le code 1 quand une requête est `hors accès` ou `refusé`, ou quand le journal d'un nœud n'a pas pu être lu.

```
nexusadm audit --since 2h
```

## doctor : contrôler les nœuds

```
nexusadm doctor [--fix]
```

Contrôle chaque nœud de l'inventaire par SSH et affiche une ligne par contrôle, `ok` ou `ÉCHEC` avec un détail :

| Contrôle | Échoue quand |
|---|---|
| `inventaire` | Le nœud n'a pas d'adresse dans l'inventaire. |
| `ssh` | Le nœud est injoignable. |
| `kubelite` | Le service `snap.microk8s.daemon-kubelite` n'est pas actif. |
| `readyz` | Le rapport `/readyz` de l'API locale est incomplet. Non lancé sur les nœuds workers. |
| `dqlite` | dqlite a journalisé « no known leader » ou « no route to host » dans les 3 dernières minutes. Non lancé sur les nœuds workers. |
| `réseau` | Le nœud ne joint pas un autre nœud de l'inventaire par ping. |
| `kubelet` | Le kubelet a journalisé « node is not registered yet » dans la dernière minute. |
| `crash` | kubelite s'est arrêté avec `status=255` au moins 3 fois en 10 minutes. |
| `wifi` | Le lien Wi-Fi emploie la bande 2,4 GHz ou émet sous 200 Mbit/s. Les nœuds en filaire ne sont pas contrôlés. |
| `Ready` | Un autre nœud dont l'API est saine voit ce nœud autrement que `Ready`. |
| `pods` | Un pod est `Pending` ou en cours de suppression depuis plus de 5 minutes. |

| Option | Effet |
|---|---|
| `--fix` | Relance kubelite sur les nœuds dont le contrôle `kubelite`, `readyz`, `kubelet`, `Ready` ou `pods` échoue, après confirmation. |

Sans `--fix`, la commande sort avec le code 1 quand un nœud demande une relance de kubelite, est injoignable, redémarre en boucle ou a un lien Wi-Fi dégradé, et avec le code 0 sinon. Un échec du seul contrôle `dqlite` ou `réseau` donne le code 0. Avec `--fix`, la commande sort avec le code 0 une fois chaque nœud relancé revenu.

`--fix` ne relance pas :

- les nœuds workers, qui n'ont pas d'API : ils sont listés ;
- les nœuds où kubelite redémarre déjà en boucle ;
- aucun nœud quand `dqlite` ou `réseau` échoue : une relance ne corrige pas ces défauts et coupe l'API d'un nœud de plus.

La relance traite un nœud à la fois, ceux dont l'API est en défaut d'abord. Après chaque relance, la commande attend jusqu'à 3 minutes un `/readyz` complet, un kubelet qui voit son nœud et l'état `Ready`, et s'arrête au premier nœud qui ne revient pas.

```
nexusadm doctor --fix
```

## log : lire le journal

```
nexusadm log [-n N] [--json]
```

| Option | Défaut | Effet |
|---|---|---|
| `-n N` | `20` | Nombre de commandes affichées, les plus récentes. `N` est un entier positif. |
| `--json` | | Un objet JSON par commande, avec les champs `id`, `outil`, `heure`, `compte`, `args`, `decision`, `code_sortie` et `duree_ms`. |

Le tableau montre l'heure locale, le compte, la commande (coupée à 70 caractères), l'issue et la durée. L'issue vaut `refusée` pour une fenêtre refusée ou restée sans réponse, `en cours ou interrompue` quand la commande n'a pas d'entrée de fin, `accordée, ok` ou `accordée, code N` après une confirmation, et `code N` sinon. Le journal contient aussi les commandes de `nexusctl` et de `nexushelm`.

```
nexusadm log -n 50
```

## Fenêtre de confirmation

`node add`, `node remove`, `node reboot`, `cluster upgrade`, `grant`, `grant request`, `grant extend`, `secret add`, `secret show` et `doctor --fix` ouvrent une fenêtre `zenity` sur votre session de bureau. La fenêtre décrit l'action, avec les boutons **Autoriser** et **Refuser**, et se ferme au bout de 120 secondes.

| Issue | Décision au journal | Code de sortie |
|---|---|---|
| Clic sur **Autoriser** | `accordee` | Le code de l'action |
| Clic sur **Refuser**, ou fenêtre fermée | `refusee` | 3 |
| `zenity` absent, aucun affichage joignable, ou 120 secondes sans réponse | `indisponible` | 4 |

Le code 4 signifie qu'aucune décision n'a été prise : relancez la commande depuis une session de bureau. Deux cas s'écartent de ce tableau. Pour `secret show`, toute fin autre que **Fermer** donne le code 4. Pour `grant request`, une durée qui ne vient pas de la liste donne aussi le code 4.

## Fichiers et variables d'environnement

| Fichier | Contenu |
|---|---|
| `nexus/infra/.nexusctl/journal.jsonl` dans le dépôt | Le journal, partagé avec `nexusctl` et `nexushelm`. Une ligne JSON par événement : `debut` (outil, heure, utilisateur du système, compte, dossier, arguments), `decision`, `secret` (références résolues, jamais leurs valeurs) et `fin` (code de sortie, durée). Créé avec le mode 0600 dans un dossier en mode 0700. Si l'entrée de début ne peut pas s'écrire, la commande ne se lance pas et sort avec le code 1. |
| `<nom>.json` dans le dossier des accès | Le fichier d'accès : adresse du serveur, certificat du cluster, nom de l'accès, porteur, expiration, et les références de Secrets et namespaces qu'emploient `nexusctl` et `nexushelm`. Il ne contient aucun jeton. |
| Trousseau de la session | Le jeton de chaque accès (`service nexus grant <accès>`) et les secrets de `nexusadm secret` (`service nexus secret <nom>`). |
| `inventory/noeud-<nom>.yml` dans le dossier Ansible | Écrit par `node add`, supprimé par `node remove`. |

| Variable | Défaut | Rôle |
|---|---|---|
| `NEXUSCTL_JOURNAL` | `nexus/infra/.nexusctl/journal.jsonl` | Chemin du journal. |
| `NEXUS_CONFIG_DIR` | `$XDG_CONFIG_HOME/nexus`, sinon `~/.config/nexus` | Dossier des accès. |
| `NEXUS_ADMIN_KUBECONFIG` | `config.yaml` du dossier de configuration de nexus (`NEXUS_CONFIG_DIR`, sinon `$XDG_CONFIG_HOME/nexus`, sinon `~/.config/nexus`) | Kubeconfig d'administration, produit par le playbook (tag `kubeconfig`). Nécessaire à toute sous-commande qui lit ou modifie le cluster, sauf `node list` et `node add`. |
| `NEXUS_ANSIBLE_DIR` | `~/.config/nexus/ansible` | Dossier Ansible : `inventory/`, `playbooks/site.yml`. Exigé par `node add`, `node remove`, `node reboot`, `cluster upgrade`, `audit` et `doctor` ; `node list` le lit pour comparer avec le cluster. |
| `NEXUSCONFIG` | `read` | Accès employé par `node list`. |
