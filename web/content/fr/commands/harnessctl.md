---
title: "harnessctl"
description: "Garde de Claude Code sur votre poste : modifications du harnais de l'agent après confirmation, hooks qui confinent les appels d'outils, et exceptions limitées dans le temps."
status: "Toutes"
weight: 50
---

`harnessctl` garde une installation de Claude Code sur votre poste. Elle couvre trois domaines :

- Les modifications du harnais (les fichiers qui orientent l'agent : règles, skills, hooks, réglages et consignes), après votre autorisation dans une fenêtre de confirmation.
- Deux hooks `PreToolUse` que Claude Code lance avant chaque appel d'outil : `sandbox` garde l'agent dans le dossier du projet, `nexus` le garde sur `nexusctl`, `nexushelm` et `nexusadm` pour le cluster de la [configuration homelab](../../setups/homelab/) et protège le harnais.
- Un registre d'exceptions : les dossiers hors du projet que vous ouvrez à l'agent pour 30 jours au plus.

Elle s'applique à toutes les configurations, [poste unique](../../setups/workstation/) compris. Les messages et les fenêtres de confirmation sont en français.

## Installation

Depuis la racine d'un clone du dépôt :

```
make install
```

La cible compile et teste les commandes, crée les liens de `nexusctl`, `nexusadm`, `nexushelm` et `harnessctl` dans `~/.local/bin` (`PREFIX` choisit un autre préfixe), puis lance `harnessctl hook install sandbox` et `harnessctl hook install nexus`. Chaque inscription ouvre une fenêtre de confirmation. Les liens pointent vers le clone : un `git pull` met les commandes à jour.

`make uninstall` retire les liens et le hook `nexus`. Il garde `harnessctl` et le hook `sandbox` : un hook inscrit dont la commande manque bloque tous les appels d'outils. Pour les retirer, lancez `harnessctl hook install sandbox --remove`, puis supprimez le lien `harnessctl`.

Les fenêtres de confirmation emploient [zenity](https://help.gnome.org/users/zenity/stable/) sur votre session graphique.

## Synopsis

```
harnessctl edit <chemin> --old <texte> --new <texte> [--replace-all] [--reason <texte>]
harnessctl hook sandbox
harnessctl hook nexus
harnessctl hook install sandbox|nexus [--remove]
harnessctl allow <dossier> --reason <texte> [--days 1..30] [--project <nom>]
harnessctl revoke <dossier>
harnessctl list [--json]
harnessctl import
harnessctl report [--days N]
```

Sans argument, ou avec une sous-commande inconnue, `harnessctl` affiche cet usage sur la sortie d'erreur et se termine avec le code 2.

## Fenêtre de confirmation

`edit`, `allow`, `import` et `hook install` montrent ce qu'ils vont faire dans une fenêtre à deux boutons, `Autoriser` et `Refuser`. Seul un clic sur `Autoriser` permet à la commande d'écrire. Un clic sur `Refuser` ou la fermeture de la fenêtre termine la commande avec le code 3. Quand zenity manque, qu'aucun affichage n'est joignable ou que deux minutes passent sans réponse, la commande se termine avec le code 4 ; aucune décision n'est enregistrée comme une autorisation. Chaque demande et sa décision vont dans le journal du clone (voir la dernière section). Quand le journal ne peut pas être écrit, la commande se termine avec le code 1 avant toute action.

## edit

```
harnessctl edit <chemin> --old <texte> --new <texte> [--replace-all] [--reason <texte>]
```

Remplace du texte dans un fichier du harnais, comme l'outil Edit de Claude Code, après confirmation.

| Option | Description |
|---|---|
| `--old <texte>` | Texte à remplacer. Il doit apparaître exactement une fois, sauf avec `--replace-all`. Une valeur vide sur un fichier absent crée le fichier avec le texte de `--new`. |
| `--new <texte>` | Texte de remplacement. Il doit différer de `--old`. |
| `--replace-all` | Remplace toutes les occurrences. |
| `--reason <texte>` | Raison montrée dans la fenêtre. |

Une valeur qui commence par `@` est lue dans un fichier du projet : `--new @brouillon.md` lit `brouillon.md`. Un fichier hors du projet termine la commande avec le code 1. Commencez la valeur par `@@` pour passer un texte qui commence par un seul `@`.

La fenêtre montre le fichier, le dossier de travail, le nombre d'occurrences, le nombre de lignes retirées et ajoutées, les lignes retirées (préfixées par `-`) et les lignes ajoutées (préfixées par `+`). La raison vient en dernier, sous `TEXTE FOURNI PAR L'AGENT, NON VÉRIFIÉ`, chacune de ses lignes préfixée par `|` : `harnessctl` vérifie les autres informations sur le fichier, pas la raison. Quand la modification retire une occurrence de `exit 2`, `harnessctl hook`, `PreToolUse` ou du nom d'un dossier de secrets, la fenêtre commence par `ATTENTION : cette modification retire une garde`, suivi des marqueurs retirés. Quand elle ajoute `disableAllHooks`, `bypassPermissions`, `dangerously` ou une clé `"allow"`, la fenêtre commence par `ATTENTION : cette modification ajoute un réglage qui affaiblit les gardes`. Dans les informations de la fenêtre, un retour à la ligne à l'intérieur d'une valeur s'affiche `\n`, de sorte qu'une valeur ne puisse pas ajouter de ligne. Après votre autorisation, `harnessctl` relit le fichier : s'il a changé entre-temps, rien n'est écrit et la commande se termine avec le code 1. L'écriture passe par un fichier temporaire et un renommage, et garde le mode du fichier.

Les fichiers du harnais sont :

| Chemin | Contenu |
|---|---|
| `~/.claude/rules/`, `~/.claude/skills/`, `~/.claude/hooks/`, `~/.claude/commands/` | Dossiers, avec tout ce qu'ils contiennent. |
| `~/.claude/CLAUDE.md`, `~/.claude/settings.json`, `~/.claude/settings.local.json` | Consignes et réglages valables pour tout le compte. |
| `CLAUDE.md`, `openspec/config.yaml` | Fichiers à la racine du projet. |
| `.claude/`, `.agents/`, `.vibe/` | Dossiers à la racine du projet, avec tout ce qu'ils contiennent. |
| `internal/costs/infrastructure/prices/prices.json` | Table des prix des modèles, embarquée dans les binaires, d'où les coûts sont calculés. |
| `AGENTS.md` | Consignes pour les agents, dans n'importe quel dossier du projet. |

Les liens symboliques sont suivis avant la vérification. Tout autre chemin termine la commande avec le code 1 : modifiez-le directement. Le projet est le clone depuis lequel `harnessctl` s'exécute.

```
harnessctl edit CLAUDE.md --old "Node 20" --new "Node 22" --reason "Passage du runtime"
```

## hook sandbox

```
harnessctl hook sandbox
```

Garde de Claude Code qui maintient les appels d'outils dans le dossier du projet. Claude Code la lance avant `Bash`, `Read`, `Write`, `Edit`, `MultiEdit`, `NotebookEdit`, `Glob`, `Grep`, `EnterWorktree`, `Agent` et `Task`. La commande lit l'appel d'outil en JSON sur l'entrée standard.

Un chemin est permis quand il tombe dans l'un de ces emplacements :

- le projet : `CLAUDE_PROJECT_DIR`, et le dépôt principal du dossier de travail, worktrees compris ;
- `~/.claude/` ;
- `/tmp/claude-*` ;
- un dossier du registre des exceptions dont l'octroi n'a pas expiré ;
- tout emplacement hors de votre dossier personnel et hors de `/mnt`, `/media`, `/srv`, `/opt`, `/data` et `/root`. Les chemins système comme `/usr`, `/etc` ou `/tmp` ne sont pas gardés.

Pour les outils de fichiers, la garde vérifie les champs `file_path`, `path`, `notebook_path` et `directory`. Pour `Bash`, elle lit le texte de la commande : chemins absolus, chemins qui commencent par `~`, `$HOME` ou `${HOME}`, chemins relatifs qui remontent par `..` (`../x`, `./../x`), et cibles de `cd` et `pushd`, relatives comprises. Un chemin relatif se résout depuis le dossier de travail de l'appel, pas depuis un `cd` placé plus tôt dans la même commande. Un chemin gardé cité dans une chaîne ou un commentaire est bloqué aussi. Dans le corps d'un heredoc (`<<'EOF'` ... `EOF`), les chemins relatifs ne sont pas lus : ce corps est le plus souvent du texte de programme, dont les imports et les liens en `../` ne sont pas des chemins du shell. Les chemins absolus et ceux qui commencent par `~` y sont lus comme partout ailleurs.

La garde bloque aussi la création d'un worktree sous `.claude/worktrees/` : `EnterWorktree` avec un `name` ou sans `path`, un sous-agent avec `isolation: "worktree"`, et une commande `git worktree add` qui vise `.claude/worktrees`. Les worktrees se placent sous `<projet>/.worktrees/<nom>`.

Pour les sous-agents de lecture de Claude Code (`agent_type` `Explore`, `Plan` ou `claude-code-guide`), qui ont Bash mais ni Write ni Edit, la garde bloque aussi les commandes Bash qui écrivent : une redirection de sortie vers un autre fichier que `/dev/null` ou un flux standard, `tee`, `mv`, `rm`, `cp`, `touch` et les autres programmes qui écrivent leurs arguments, `sed -i` et `perl -i`, et les sous-commandes git qui modifient l'arbre de travail, l'index, l'historique ou un dépôt distant (`commit`, `checkout`, `reset`, `stash`, `push`…). `git worktree list`, `git stash list` et `git stash show` passent. La même vérification s'applique dans `bash -c`, `eval`, `$(...)` et les accents graves. Un script qui écrit de lui-même (`python3 -c`, un heredoc) n'est pas vu.

Chaque blocage, et chaque usage d'une exception, ajoute une ligne au journal d'audit, `sandbox-audit.log` à côté du registre des exceptions (`$XDG_CONFIG_HOME/harnessctl/`, mode 600) ; l'ancien `~/.claude/sandbox-audit.log` n'est plus écrit et reste l'archive : date, genre (`DENIED`, `DENIED-WORKTREE` ou `exception-used`), dossier de travail, outil, chemin et détail.

## hook nexus

```
harnessctl hook nexus
```

Garde de Claude Code qui maintient les commandes du cluster sur `nexusctl`, `nexushelm` et `nexusadm`, qui journalisent chaque appel, masquent les valeurs des Secrets et demandent une confirmation. Claude Code la lance avant `Bash`, `Read`, `Write`, `Edit`, `MultiEdit`, `NotebookEdit`, `Glob` et `Grep`. Elle bloque :

- les programmes `kubectl`, `helm`, `secret-tool` et le binaire interne de `nexusctl`, en position de commande, y compris derrière `sudo`, `env`, `xargs`, `bash -c`, `eval`, `ssh`, `$(...)` et les accents graves ;
- `microk8s kubectl`, `microk8s helm`, `microk8s config`, `microk8s ctr`, et `kubectl`, `helm` ou `microk8s` lancés par `snap run` ;
- tout texte qui nomme le dossier `.kube`, le kubeconfig d'administration (y compris le chemin de `NEXUS_ADMIN_KUBECONFIG`), le dossier de configuration des accès de nexus (y compris le dossier résolu par `NEXUS_CONFIG_DIR` ou `XDG_CONFIG_HOME`), la socket du jeton ou le port 16443 de l'API Kubernetes, dans une commande ou dans le chemin d'un outil de fichiers ;
- les écritures dans un fichier du harnais : `Write`, `Edit`, `MultiEdit` et `NotebookEdit`, et les commandes `Bash` qui y écrivent (redirection, `tee`, `mv`, `cp`, `rm`, `sed -i` et semblables). Le message renvoie à `harnessctl edit`.

La racine du projet est `CLAUDE_PROJECT_DIR`, ou le dossier de travail de l'appel. Chaque blocage ajoute une ligne à `nexus/infra/.nexusctl/guard.log` du projet quand ce dossier existe.

La garde lit le texte des commandes. Un chemin construit à l'exécution, un script écrit puis lancé, ou un autre langage de script passent outre. Le contenu d'un fichier écrit par `Write` ou `Edit` n'est pas lu.

## Sortie et code de retour des hooks

Les deux gardes se terminent avec le code 0. Quand l'appel est permis, elles n'affichent rien. Quand il est bloqué, elles affichent la décision `PreToolUse` de Claude Code sur la sortie standard, avec la raison :

```json
{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny","permissionDecisionReason":"..."}}
```

Une entrée qui n'est pas du JSON valide ne produit aucune décision. `hook` avec un nom de garde absent ou inconnu se termine avec le code 2.

## hook install

```
harnessctl hook install sandbox|nexus [--remove]
```

Inscrit une garde dans les réglages de Claude Code, ou la retire avec `--remove`, après confirmation.

| Garde | Fichier de réglages | Outils concernés |
|---|---|---|
| `sandbox` | `~/.claude/settings.json` (tout le compte) | `Bash\|Read\|Write\|Edit\|MultiEdit\|NotebookEdit\|Glob\|Grep\|EnterWorktree\|Agent\|Task` |
| `nexus` | `.claude/settings.json` du clone | `Bash\|Read\|Write\|Edit\|MultiEdit\|NotebookEdit\|Glob\|Grep` |

Le hook inscrit lance `harnessctl hook <garde> || exit 2` avec un délai de 10 secondes : quand la garde manque ou plante, Claude Code bloque l'appel. L'inscription remplace les inscriptions antérieures de la même garde, anciennes gardes Python comprises, et garde l'ordre des autres clés. Quand la garde est déjà inscrite comme prévu, ou absente pour `--remove`, la commande affiche `inchangé` et se termine avec le code 0 sans ouvrir de fenêtre. Avant la première modification, le fichier d'origine est sauvegardé à côté de lui avec le suffixe `.avant-harnessctl`. Un fichier de réglages qui n'est pas un objet JSON termine la commande avec le code 1, et rien n'est écrit.

```
harnessctl hook install sandbox
```

## allow

```
harnessctl allow <dossier> --reason <texte> [--days 1..30] [--project <nom>]
```

Ouvre à l'agent un dossier hors du projet, après confirmation.

| Option | Description |
|---|---|
| `--reason <texte>` | Obligatoire. Raison montrée dans la fenêtre et enregistrée dans le registre. |
| `--days N` | Validité, de 1 à 30 jours. Par défaut : 30. L'octroi se termine à la date du jour plus `N` jours. |
| `--project <nom>` | Nom du projet enregistré dans le registre. Par défaut : le nom du dossier du clone. |

Le dossier doit exister. La commande se termine avec le code 1 pour votre dossier personnel ou l'un de ses parents, pour un dossier de secrets ou un dossier qui en contient un (`.kube`, `.ssh`, `.gnupg`, `.config/nexus`, `.config/harnessctl`, `.local/share/keyrings`, `.claude` dans votre dossier personnel), et pour un dossier déjà dans le projet. Quand une exception couvre le même dossier, la fenêtre l'indique et l'octroi la renouvelle. La fenêtre liste aussi les exceptions en vigueur sur un dossier parent, qui ouvrent déjà celui-ci, et celles sur un sous-dossier, qu'une révocation ne referme plus tant que ce dossier reste ouvert. La raison vient en dernier, sous `TEXTE FOURNI PAR L'AGENT, NON VÉRIFIÉ`, chacune de ses lignes préfixée par `|`. Après votre autorisation, la commande ajoute un octroi au registre et affiche la date d'expiration.

```
harnessctl allow ../shared-fixtures --reason "Lire les jeux de test partagés" --days 7
```

## revoke

```
harnessctl revoke <dossier>
```

Referme un dossier ouvert : la commande ajoute une révocation au registre. Elle retire un droit, donc elle n'ouvre aucune fenêtre. Un dossier sans exception en vigueur termine la commande avec le code 1.

## list

```
harnessctl list [--json]
```

Affiche les exceptions en vigueur, triées par dossier : une ligne par dossier avec le dossier, la date d'expiration, le projet et la raison, séparés par des tabulations. Sans aucune exception, la sortie est `Aucune exception en vigueur.` Avec `--json`, chaque exception est un objet JSON sur sa propre ligne, et l'absence d'exception n'affiche rien.

## report

```
harnessctl report [--days N]
```

Affiche les décisions prises dans les fenêtres de confirmation de `nexusctl`, `nexusadm` et `harnessctl` sur les `N` derniers jours (30 par défaut, 3650 au plus), lues dans le journal du clone. Une ligne par outil et par commande, avec le nombre de fenêtres autorisées (`ACCORDÉES`), refusées (`REFUSÉES`) et restées sans réponse (`SANS RÉPONSE` : fenêtre non affichée ou deux minutes écoulées), et la part des autorisations parmi les fenêtres qui ont reçu une réponse (`ACCEPTÉES`). La commande est le premier argument qui n'est ni une option ni la valeur d'une option sans `=`. Les lignes illisibles du journal sont ignorées et comptées sur la dernière ligne. Un journal absent termine la commande avec le code 1.

```
harnessctl report --days 7
```

## import

```
harnessctl import
```

Reprend l'ancien registre dans un registre vide, après confirmation. La commande lit deux anciens fichiers de `~/.claude/` : `sandbox-exceptions.md`, dont les lignes deviennent des archives qui n'accordent rien, et `sandbox-allow.txt`, dont les lignes `AAAA-MM-JJ /chemin` non expirées deviennent des octrois. Elle se termine avec le code 1 quand aucun des deux fichiers n'existe ou quand le registre contient déjà des événements.

## Registre des exceptions

Le registre est `harnessctl/exceptions.jsonl` dans votre dossier de configuration de l'utilisateur (`$XDG_CONFIG_HOME`, par défaut `~/.config`). Il contient un objet JSON par événement : `octroi`, `revocation` ou `archive`, avec la date, le projet, le dossier, la raison, l'auteur de l'octroi et la date d'expiration (`AAAA-MM-JJ`). L'état d'un dossier est son dernier événement. Un octroi vaut jusqu'à la fin de sa date d'expiration ; ensuite, il n'ouvre plus rien tant que vous ne l'accordez pas de nouveau. Le fichier est créé en mode 600 dans un dossier en mode 700. La garde `sandbox` le lit à chaque appel ; un registre illisible n'ouvre rien.

Le registre est sous `~/.config`, que la garde `sandbox` tient hors de portée de l'agent : seul `harnessctl`, après votre confirmation, y écrit.

## Codes de sortie

| Code | Signification |
|---|---|
| 0 | Succès, ou rien à changer. Les gardes `hook sandbox` et `hook nexus` se terminent toujours avec 0. |
| 1 | Échec : chemin hors du harnais, texte introuvable ou ambigu, fichier modifié pendant la confirmation, dossier qui ne peut pas être ouvert, registre ou journal illisible ou impossible à écrire. |
| 2 | Mauvais usage. |
| 3 | Vous avez cliqué sur `Refuser` ou fermé la fenêtre. |
| 4 | La fenêtre n'a pas pu s'ouvrir ou n'a reçu aucune réponse en deux minutes. |

## Fichiers et variables d'environnement

| Nom | Rôle |
|---|---|
| `$XDG_CONFIG_HOME/harnessctl/exceptions.jsonl` | Registre des exceptions. Par défaut sous `~/.config`. |
| `HARNESSCTL_REGISTRE` | Chemin du registre, à la place du chemin par défaut. |
| `$XDG_CONFIG_HOME/harnessctl/sandbox-audit.log` | Journal d'audit de la garde `sandbox`, dans le dossier du registre. Par défaut sous `~/.config`. |
| `nexus/infra/.nexusctl/journal.jsonl` du clone | Journal des commandes : début, décision et fin de chaque demande. |
| `NEXUSCTL_JOURNAL` | Chemin du journal, à la place du chemin par défaut. |
| `nexus/infra/.nexusctl/guard.log` du projet | Blocages de la garde `nexus`, quand le dossier existe. |
| `CLAUDE_PROJECT_DIR` | Racine du projet pour les gardes, définie par Claude Code. |
| `~/.claude/settings.json`, `.claude/settings.json` | Réglages où `hook install` inscrit les gardes. |
