---
title: "harnessctl"
description: "Garde de Claude Code sur votre poste : modifications du harnais de l'agent après confirmation, hook qui confine les appels d'outils, et exceptions limitées dans le temps."
status: "Toutes"
weight: 50
---

`harnessctl` garde une installation de Claude Code sur votre poste. Elle couvre trois domaines :

- Les modifications du harnais (les fichiers qui orientent l'agent : règles, skills, hooks, réglages et consignes), après votre autorisation dans une fenêtre de confirmation.
- La garde du compte, un hook `PreToolUse` que Claude Code lance avant chaque appel d'outil : elle garde l'agent dans le dossier du projet et lui refuse l'écriture directe dans le harnais.
- Un registre d'exceptions : les dossiers hors du projet que vous ouvrez à l'agent pour 30 jours au plus.

Elle s'applique à toutes les configurations, [poste unique](../../setups/workstation/) compris. C'est un outil publié à part, le dépôt `heysusan/harnessctl` (module Go `github.com/heysusan/harnessctl`), dont le code vit dans le dossier `harnessctl/` de `heysusan/susan-dev`. Ses messages et ses fenêtres de confirmation sont en anglais.

## Installation

`harnessctl` s'installe comme un binaire, `~/.local/bin/harnessctl`, et non comme un lien vers un clone : un `git pull` ne le met pas à jour, relancez l'installation. Go, git et [zenity](https://help.gnome.org/users/zenity/stable/) (pour les fenêtres, sur votre session graphique) sont requis.

Depuis un clone de `heysusan/harnessctl`, ou depuis le dossier `harnessctl/` de `heysusan/susan-dev` :

```
make install
```

La cible lance `go vet` et `go test`, compile dans un fichier temporaire du dossier de destination, puis fait l'essai de ce fichier comme garde : un `Read` de `go.mod` du dossier doit passer, un `Read` de `$HOME/.harnessctl-trial` doit recevoir `deny`. Si l'essai échoue, elle affiche `make: the built harnessctl failed the trial run; the installed one is unchanged.`, retire le fichier temporaire et se termine avec un code non nul. Sinon, elle garde le binaire ou le lien remplacé sous `.harnessctl.previous` quand il diffère, puis renomme le nouveau fichier en `harnessctl` en une seule étape, et affiche `harnessctl <version> installed to <chemin>`. `PREFIX` choisit un autre dossier que `~/.local/bin` ; ce dossier doit être dans le `PATH` de vos sessions de Claude Code, car le hook appelle `harnessctl` par son nom.

Inscrivez ensuite la garde du compte :

```
harnessctl hook install sandbox
```

Sur le poste d'administration de la [configuration homelab](../../setups/homelab/), `make -C nexus/infra install` installe `harnessctl` avec les commandes de nexus. Lancez-le depuis le checkout principal de `heysusan/susan-dev` (le clone qui n'est pas un worktree), sur la branche `main` sans modification en cours : sinon la cible s'arrête avant toute compilation, avec un message qui nomme le contrôle en échec et la commande à lancer. Dans l'ordre, elle inscrit la garde nexus sur `nexusadm hook nexus` dans `.claude/settings.json` du projet, installe `harnessctl` par `make install` de `harnessctl/`, puis lance `harnessctl hook install sandbox`. Avant de la lancer, fermez les sessions de Claude Code de ce projet : une session lit ses hooks au démarrage.

`make -C nexus/infra uninstall` retire les commandes de nexus et la garde nexus. Il garde `harnessctl` et la garde du compte : un hook inscrit dont la commande manque bloque tous les appels d'outils. Pour les retirer, lancez `harnessctl hook install sandbox --remove`, puis supprimez `~/.local/bin/harnessctl`.

### Retour arrière

Si un `harnessctl` installé bloque vos sessions, rétablissez le précédent depuis un terminal, sans `harnessctl` :

```
mv -fT ~/.local/bin/.harnessctl.previous ~/.local/bin/harnessctl
```

Remplacez `~/.local/bin` par votre `PREFIX` si vous en avez choisi un. Sur le poste homelab, la première installation du binaire publié garde aussi les réglages du projet d'avant l'installation ; pour revenir à l'ancienne garde nexus, lancez depuis la racine du checkout principal :

```
cp .claude/settings.json.before-harnessctl-switch .claude/settings.json
```

Claude Code lit ses hooks au démarrage : ouvrez une nouvelle session après le retour arrière.

## Synopsis

```
harnessctl edit <chemin> --old <texte> --new <texte> [--replace-all] [--reason <texte>]
harnessctl hook sandbox
harnessctl hook install sandbox [--remove]
harnessctl allow <dossier> --reason <texte> [--days 1..30] [--project <nom>]
harnessctl revoke <dossier>
harnessctl list [--json]
harnessctl import
harnessctl report [--days N]
harnessctl version
```

Sans argument, ou avec une sous-commande inconnue, `harnessctl` affiche cet usage sur la sortie d'erreur et se termine avec le code 2.

## Fenêtre de confirmation

`edit`, `allow`, `import` et `hook install` montrent ce qu'ils vont faire dans une fenêtre à deux boutons, `Allow` et `Refuse`. Seul un clic sur `Allow` permet à la commande d'écrire. Un clic sur `Refuse` ou la fermeture de la fenêtre termine la commande avec le code 3. Quand zenity manque, qu'aucun affichage n'est joignable ou que cinq minutes passent sans réponse, rien n'est écrit : `edit` et `hook install` se terminent avec le code 4, `allow` et `import` avec le code 1. Les demandes et les décisions de `hook install` vont dans le journal des fenêtres (voir la dernière section).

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

La fenêtre montre le fichier, le dossier de travail, le nombre d'occurrences, les lignes retirées (préfixées par `-`) et les lignes ajoutées (préfixées par `+`). La raison vient en dernier, sous `Reason given by the agent, not checked:`, chacune de ses lignes préfixée par `|` : `harnessctl` vérifie les autres informations sur le fichier, pas la raison. Après votre autorisation, `harnessctl` relit le fichier : s'il a changé entre-temps, rien n'est écrit et la commande se termine avec le code 1. L'écriture passe par un fichier temporaire et un renommage, et garde le mode du fichier.

Le chemin se résout depuis le dossier courant, par rapport aux racines du projet : `CLAUDE_PROJECT_DIR`, le haut de l'arbre de travail du dossier courant (`git rev-parse --show-toplevel`) et le dépôt principal de ce dossier, ou le dossier courant hors d'un dépôt. Dans un worktree, `harnessctl edit CLAUDE.md …` modifie le `CLAUDE.md` de ce worktree. Un chemin hors du harnais termine la commande avec le code 1, sans fenêtre : modifiez-le directement.

```
harnessctl edit CLAUDE.md --old "Node 20" --new "Node 22" --reason "Passage du runtime"
```

## Listes du harnais

Le harnais est la réunion de deux listes au même format.

La liste intégrée, `harness.txt`, est embarquée dans le binaire :

| Chemin | Contenu |
|---|---|
| `~/.claude/rules/`, `~/.claude/skills/`, `~/.claude/hooks/`, `~/.claude/commands/` | Dossiers, avec tout ce qu'ils contiennent. |
| `~/.claude/CLAUDE.md`, `~/.claude/settings.json`, `~/.claude/settings.local.json` | Consignes et réglages valables pour tout le compte. |
| `CLAUDE.md` | Consignes, à la racine du projet. |
| `.claude/` | Dossier à la racine du projet, avec tout ce qu'il contient. |
| `**/AGENTS.md` | Consignes pour les agents, dans n'importe quel dossier du projet. |

La liste du projet, `<racine>/.claude/harness.txt`, est lue pour chaque racine du projet quand elle existe. Elle est sous `.claude/`, donc dans la liste intégrée : elle se modifie par `harnessctl edit`. Celle de `heysusan/susan-dev` contient `openspec/config.yaml`, `.agents/`, `.vibe/` et `susan/internal/costs/infrastructure/prices/prices.json` (la table des prix des modèles, d'où les coûts sont calculés).

Format :

- une entrée par ligne ; `#` ouvre un commentaire ;
- `~/` désigne le dossier personnel, toute autre entrée est relative à la racine du projet ;
- un `/` final désigne un dossier et tout ce qu'il contient ; sans lui, un fichier ;
- `**/NOM` désigne un fichier de ce nom dans tout dossier sous la racine.

Une entrée de la liste du projet qui commence par `~/` ou `/`, ou qui contient `..`, est ignorée : un projet ne protège que ses propres fichiers. Une liste du projet illisible termine `edit` avec le code 1, et la garde du compte rend `deny` pour l'appel, avec un message qui nomme le fichier. Les liens symboliques sont suivis avant la vérification.

## hook sandbox

```
harnessctl hook sandbox
```

Garde du compte : elle maintient les appels d'outils dans le dossier du projet et protège le harnais. Claude Code la lance avant `Bash`, `Read`, `Write`, `Edit`, `MultiEdit`, `NotebookEdit`, `Glob`, `Grep`, `EnterWorktree`, `Agent` et `Task`. La commande lit l'appel d'outil en JSON sur l'entrée standard.

Un chemin est permis quand il tombe dans l'un de ces emplacements :

- les racines du projet (voir `edit`), worktrees compris ;
- `~/.claude/` ;
- `/tmp/claude-*` ;
- un dossier du registre des exceptions dont l'octroi n'a pas expiré ;
- tout emplacement hors de votre dossier personnel et hors de `/mnt`, `/media`, `/srv`, `/opt`, `/data` et du dossier personnel de root. Les chemins système comme `/usr`, `/etc` ou `/tmp` ne sont pas gardés.

Pour les outils de fichiers, la garde vérifie les champs `file_path`, `path`, `notebook_path` et `directory`. Pour `Bash`, elle lit le texte de la commande : chemins absolus, chemins qui commencent par `~`, `$HOME` ou `${HOME}`, chemins relatifs qui remontent par `..` (`../x`, `./../x`), et cibles de `cd` et `pushd`, relatives comprises. Un chemin relatif se résout depuis le dossier de travail de l'appel, pas depuis un `cd` placé plus tôt dans la même commande. Un chemin gardé cité dans une chaîne ou un commentaire est bloqué aussi. Dans le corps d'un heredoc (`<<'EOF'` ... `EOF`), les chemins relatifs ne sont pas lus : ce corps est le plus souvent du texte de programme, dont les imports et les liens en `../` ne sont pas des chemins du shell. Les chemins absolus et ceux qui commencent par `~` y sont lus comme partout ailleurs.

La garde bloque aussi :

- la création d'un worktree sous `.claude/worktrees/` : `EnterWorktree` avec un `name` ou sans `path`, un sous-agent avec `isolation: "worktree"`, et une commande `git worktree add` qui vise `.claude/worktrees`. Les worktrees se placent sous `<projet>/.worktrees/<nom>` ;
- les écritures dans un fichier du harnais : `Write`, `Edit`, `MultiEdit` et `NotebookEdit`, et les commandes `Bash` qui y écrivent (redirection, `tee`, `mv`, `cp`, `rm`, `sed -i` et semblables). Le message renvoie à `harnessctl edit`. Les arguments de `harnessctl` lui-même ne comptent pas comme une écriture ;
- pour les sous-agents de lecture de Claude Code (`agent_type` `Explore`, `Plan` ou `claude-code-guide`), qui ont Bash mais ni Write ni Edit, les commandes Bash qui écrivent : une redirection de sortie vers un autre fichier que `/dev/null` ou un flux standard, `tee`, `mv`, `rm`, `cp`, `touch` et les autres programmes qui écrivent leurs arguments, `sed -i` et `perl -i`, et les sous-commandes git qui modifient l'arbre de travail, l'index, l'historique ou un dépôt distant (`commit`, `checkout`, `reset`, `stash`, `push`…). `git worktree list`, `git stash list` et `git stash show` passent. La même vérification s'applique dans `bash -c`, `eval`, `$(...)` et les accents graves. Un script qui écrit de lui-même (`python3 -c`, un heredoc) n'est pas vu.

Chaque blocage, et chaque usage d'une exception, ajoute une ligne au journal d'audit, `sandbox-audit.log` à côté du registre des exceptions (mode 600) : date, genre (`DENIED`, `DENIED-WORKTREE`, `DENIED-READONLY` ou `exception-used`), dossier de travail, outil, chemin et détail. L'ancien `~/.claude/sandbox-audit.log` n'est plus écrit et reste l'archive.

La garde se termine avec le code 0. Quand l'appel est permis, elle n'affiche rien. Quand il est bloqué, elle affiche la décision `PreToolUse` de Claude Code sur la sortie standard, avec la raison :

```json
{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny","permissionDecisionReason":"..."}}
```

Une entrée qui n'est pas du JSON valide ne produit aucune décision.

## hook install

```
harnessctl hook install sandbox [--remove]
```

Inscrit la garde du compte dans `~/.claude/settings.json`, ou la retire avec `--remove`, après confirmation. L'entrée porte le matcher `Bash|Read|Write|Edit|MultiEdit|NotebookEdit|Glob|Grep|EnterWorktree|Agent|Task` et lance `harnessctl hook sandbox || exit 2` avec un délai de 10 secondes : quand la garde manque ou plante, Claude Code bloque l'appel. L'inscription remplace les inscriptions antérieures de la même garde, anciennes gardes Python comprises, et garde l'ordre des autres clés. Quand la garde est déjà inscrite comme prévu, ou absente pour `--remove`, la commande affiche `unchanged` et se termine avec le code 0 sans ouvrir de fenêtre. Avant la première modification, le fichier d'origine est sauvegardé à côté de lui avec le suffixe `.avant-harnessctl`. Un fichier de réglages qui n'est pas un objet JSON termine la commande avec le code 1, et rien n'est écrit. `harnessctl hook install nexus` se termine avec le code 2 et l'usage : la garde nexus s'inscrit par `nexusadm` (section suivante).

```
harnessctl hook install sandbox
```

## Garde nexus de la configuration homelab

La garde qui maintient les commandes du cluster sur `nexusctl`, `nexushelm` et `nexusadm` n'est pas dans `harnessctl` : c'est `nexusadm hook nexus`, inscrite dans `.claude/settings.json` du projet `heysusan/susan-dev` par `nexusadm hook install nexus [--remove]`, avec la commande `nexusadm hook nexus || exit 2`. Cette inscription retire l'ancienne ligne `harnessctl hook nexus`. Claude Code la lance avant `Bash`, `Read`, `Write`, `Edit`, `MultiEdit`, `NotebookEdit`, `Glob` et `Grep`. Elle bloque :

- les programmes `kubectl`, `helm`, `secret-tool` et le binaire interne de `nexusctl`, en position de commande, y compris derrière `sudo`, `env`, `xargs`, `bash -c`, `eval`, `ssh`, `$(...)` et les accents graves ;
- `microk8s kubectl`, `microk8s helm`, `microk8s config`, `microk8s ctr`, et `kubectl`, `helm` ou `microk8s` lancés par `snap run` ;
- tout texte qui nomme le dossier `.kube`, le kubeconfig d'administration, le dossier de configuration des accès de nexus, la socket du jeton ou le port 16443 de l'API Kubernetes, dans une commande ou dans le chemin d'un outil de fichiers.

Chaque blocage ajoute une ligne à `nexus/infra/.nexusctl/guard.log` du projet quand ce dossier existe. La garde lit le texte des commandes : un chemin construit à l'exécution, un script écrit puis lancé, ou un autre langage de script passent outre.

## allow

```
harnessctl allow <dossier> --reason <texte> [--days 1..30] [--project <nom>]
```

Ouvre à l'agent un dossier hors du projet, après confirmation.

| Option | Description |
|---|---|
| `--reason <texte>` | Obligatoire. Raison montrée dans la fenêtre et enregistrée dans le registre. |
| `--days N` | Validité, de 1 à 30 jours. Par défaut : 30. L'octroi se termine à la date du jour plus `N` jours. |
| `--project <nom>` | Nom du projet enregistré dans le registre. |

Le dossier doit exister. La commande se termine avec le code 1 pour votre dossier personnel ou l'un de ses parents, pour un dossier de secrets ou un dossier qui en contient un (`.kube`, `.ssh`, `.gnupg`, `.config/nexus`, `.config/harnessctl`, `.local/share/keyrings`, `.claude` dans votre dossier personnel), et pour un dossier déjà dans le projet. Quand une exception couvre le même dossier, la fenêtre l'indique et l'octroi la renouvelle. Après votre autorisation, la commande ajoute un octroi au registre et affiche la date d'expiration.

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

Affiche les exceptions en vigueur, triées par dossier : une ligne par dossier avec le dossier, la date d'expiration, le projet et la raison, séparés par des tabulations. Sans aucune exception, la sortie est `No exception in force.` Avec `--json`, chaque exception est un objet JSON sur sa propre ligne, et l'absence d'exception n'affiche rien.

## report

```
harnessctl report [--days N]
```

Affiche les décisions prises dans les fenêtres de confirmation de `harnessctl` sur les `N` derniers jours (30 par défaut, de 1 à 3650), lues dans le journal des fenêtres. Une ligne par outil et par commande, avec les colonnes `TOOL`, `COMMAND`, `GRANTED` (fenêtres autorisées), `REFUSED` (refusées), `UNANSWERED` (fenêtre non affichée ou délai écoulé) et `ACCEPTED` (part des autorisations parmi les fenêtres qui ont reçu une réponse). Les lignes illisibles du journal sont ignorées et comptées sur la dernière ligne. Un journal absent termine la commande avec le code 1. Les fenêtres de `nexusctl` et `nexusadm`, et celles de `harnessctl` antérieures au binaire publié, se lisent par `nexusadm log`.

```
harnessctl report --days 7
```

## import

```
harnessctl import
```

Reprend l'ancien registre dans un registre vide, après confirmation. La commande lit deux anciens fichiers de `~/.claude/` : `sandbox-exceptions.md`, dont les lignes deviennent des archives qui n'accordent rien, et `sandbox-allow.txt`, dont les lignes `AAAA-MM-JJ /chemin` non expirées deviennent des octrois. Elle se termine avec le code 1 quand aucun des deux fichiers n'existe ou quand le registre contient déjà des événements.

## version

```
harnessctl version
```

Affiche la version inscrite à la compilation par `make install` (`git describe`), ou `dev` pour un `go build` simple.

## Registre des exceptions

Le registre est `harnessctl/exceptions.jsonl` dans votre dossier de configuration de l'utilisateur (`$XDG_CONFIG_HOME`, par défaut `~/.config`). Il contient un objet JSON par événement : `octroi`, `revocation` ou `archive`, avec la date, le projet, le dossier, la raison, l'auteur de l'octroi et la date d'expiration (`AAAA-MM-JJ`). Les clés et les valeurs restent en français, compatibles avec les registres écrits avant la version publiée. L'état d'un dossier est son dernier événement. Un octroi vaut jusqu'à la fin de sa date d'expiration ; ensuite, il n'ouvre plus rien tant que vous ne l'accordez pas de nouveau. Le fichier est créé en mode 600 dans un dossier en mode 700. La garde du compte le lit à chaque appel ; un registre illisible n'ouvre rien.

Le registre est sous `~/.config`, que la garde du compte tient hors de portée de l'agent : seul `harnessctl`, après votre confirmation, y écrit.

## Codes de sortie

| Code | Signification |
|---|---|
| 0 | Succès, ou rien à changer. La garde `hook sandbox` se termine toujours avec 0. |
| 1 | Échec : chemin hors du harnais, texte introuvable ou ambigu, fichier modifié pendant la confirmation, dossier qui ne peut pas être ouvert, registre ou journal illisible ou impossible à écrire, fenêtre indisponible pour `allow` et `import`. |
| 2 | Mauvais usage. |
| 3 | Vous avez cliqué sur `Refuse` ou fermé la fenêtre. |
| 4 | La fenêtre de `edit` ou de `hook install` n'a pas pu s'ouvrir ou n'a reçu aucune réponse en cinq minutes. |

## Fichiers et variables d'environnement

Les chemins ne dépendent pas de l'emplacement du binaire.

| Nom | Rôle |
|---|---|
| `$XDG_CONFIG_HOME/harnessctl/exceptions.jsonl` | Registre des exceptions. Par défaut sous `~/.config`. |
| `HARNESSCTL_REGISTRY` | Chemin du registre, à la place du chemin par défaut. Son dossier contient aussi `sandbox-audit.log` et, sans `HARNESSCTL_JOURNAL`, `journal.jsonl`. L'ancienne variable `HARNESSCTL_REGISTRE` n'est plus lue. |
| `sandbox-audit.log`, dans le dossier du registre | Journal d'audit de la garde du compte. |
| `journal.jsonl`, dans le dossier du registre | Journal des fenêtres : sessions et décisions, lu par `report`. |
| `HARNESSCTL_JOURNAL` | Chemin du journal des fenêtres, à la place du chemin par défaut. |
| `CLAUDE_PROJECT_DIR` | Première racine du projet, définie par Claude Code pour les hooks. |
| `<racine>/.claude/harness.txt` | Liste du harnais du projet. |
| `~/.claude/settings.json` | Réglages où `hook install` inscrit la garde du compte. |
| `~/.local/bin/.harnessctl.previous` | Binaire ou lien remplacé par la dernière installation, pour le retour arrière. |
