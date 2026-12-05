---
name: factory-orchestrator
description: Applique un lot de changes OpenSpec en parallèle avec le pack de workflows AWF « factory » (un worktree git par change, cycle TDD par tâche, fusions une à une, rapport JSON). À utiliser pour lancer, suivre ou reprendre un lot de changes, ou pour régler le parallélisme.
---

# Orchestrateur de changes (pack factory)

Le pack `factory` applique des changes OpenSpec tâche par tâche. `apply-many` crée un worktree par change, applique les changes en parallèle, vérifie l'isolation, fusionne un par un dans la branche courante, puis lance le test de bout en bout du projet.

Ce skill décrit le mode local, avec `awf run`. Le mode distant, avec `susan` et le tableau de bord, est décrit en fin de page.

## Avant de lancer

1. Le pack est installé : `awf list` montre `apply-many`, `apply-change`, `apply-task`, `tdd-slice` et `free-task`. Sinon, l'utilisateur lance lui-même `packs/factory/install.sh` depuis le dépôt qui contient le pack. N'écrivez jamais dans le dossier global d'AWF vous-même.
2. Le projet a un `.awf/factory.json` qui décrit ses hexagones (voir « Réglages du projet »). Sans lui, `openspec-tasks.sh` s'arrête et nomme le fichier.
3. La branche courante du dépôt est propre et à jour : les worktrees en partent, et les fusions y reviennent.
4. Chaque change a un `tasks.md` au format OpenSpec : groupes `## 1. Titre`, tâches `- [ ] 1.1 Texte`. Un groupe dont le titre se termine par `(parallèle)` déclare ses tâches indépendantes. Une tâche de texte `REVIEW …` est couverte par la revue complète de l'hexagone ; une tâche `RED/GREEN/REVIEW : …` est une tranche de code.

## Lancer un lot

```bash
awf run apply-many --output buffered \
  --input changes="alpha beta gamma" \
  --input max_changes=2 --input max_tasks=1 --input max_total=3
```

- `changes` : noms des changes, dans l'ordre des fusions.
- `max_changes` : changes appliqués en même temps (2 par défaut).
- `max_tasks` : tâches d'un groupe parallèle appliquées en même temps dans un change (1 par défaut).
- `max_total` : tâches parallèles en cours sur la machine, tous lots confondus (3 par défaut).

Vides, ces trois valeurs viennent de `.awf/factory.json` (`max_changes`, `max_tasks`, `max_total`), puis des variables `FACTORY_MAX_CHANGES`, `FACTORY_MAX_TASKS`, `FACTORY_MAX_TOTAL`.

Un lot dure souvent plusieurs heures : lancez-le en arrière-plan et suivez le rapport. Pour un seul change dans le dossier courant, sans worktree : `awf run apply-change --input change=alpha`.

## Suivre

| Fichier | Contenu |
|---|---|
| `.awf/status/apply-many/<identifiant>/apply-many.json` | rapport final du lot : statut, bout en bout, un objet par change |
| `.awf/status/apply-many.json` | copie du dernier rapport écrit |
| `.awf/status/apply-many/<identifiant>/<change>.json` | suivi d'un change : créé, appliqué, vérifié, fusionné, conflit, erreur |
| `.worktrees/<change>/.awf/status/apply-change.json` | tâches faites et tâche en échec, avec sa phase |
| `.worktrees/<change>/.awf/status/run-all.log` | sortie de l'application du change |

Le rapport dit `status: done` seulement si tous les changes sont fusionnés et que le bout en bout n'a pas échoué. Le test de bout en bout tourne sur la branche courante, après les fusions ; sans clé `e2e` dans `.awf/factory.json`, il est sauté et le rapport indique `skipped`.

## Reprendre après un échec

Un change en échec garde son worktree et n'est pas fusionné ; les autres continuent. Les cases cochées de `tasks.md` servent de reprise. Pour reprendre, relancez `apply-many` avec ce seul change : le worktree est repris, et l'application repart de la première tâche ouverte.

- Conflit de fusion : la fusion est annulée, les fichiers sont nommés dans le rapport (`conflict`), et les changes suivants ne sont pas tentés. Résolvez le conflit, puis relancez les changes restants.
- Un change écrit hors de son worktree : la vérification d'isolation l'écarte de la fusion et nomme les fichiers.
- Un change déjà appliqué par une autre exécution vivante est refusé avant toute création.

## Réglages du projet

`.awf/factory.json`, lu avec `jq` :

```json
{
  "e2e": "npm run e2e",
  "max_changes": 2,
  "hexagons": {
    "web": {
      "root": "web",
      "match": "web/|composant|page",
      "group_match": "interface",
      "test": "npm --prefix web run test",
      "review": "npm --prefix web run lint",
      "red": "cd web && npx vitest run --reporter=junit --outputFile=$TDD_REPORT_REL $TDD_FILES_REL",
      "test_pattern": "^web/.*\\.test\\.ts$",
      "report": "web/reports/gate-red.xml"
    }
  }
}
```

Chaque hexagone décrit : `match` et `group_match` (expressions régulières qui rattachent une tâche à l'hexagone par son texte ou par le titre de son groupe), `test`, `review`, `red` (commande de la phase RED qui écrit un rapport JUnit et reçoit `$TDD_REPORT_REL` et `$TDD_FILES_REL`), `test_pattern` (fichiers de test), `report`, `root`. Un hexagone absent arrête la phase avec le code 2 et le nom du fichier à compléter.

## Mode distant

`susan` envoie les mêmes workflows au tableau de bord (`nexus-dashboard`), qui rattache chaque run à un item, la carte de travail sur laquelle le run dépose ses questions, et le transmet à l'opérateur ; l'opérateur met les runs en file et les exécute, dans un pod par run sur le cluster ou dans un conteneur Docker sur l'édition Solo (la suite lancée par Docker Compose sur le poste). Le contrat de la commande est dans `docs/susan.md`.

La commande lit l'adresse du tableau de bord dans `SUSAN_ENDPOINT` (https, ou http vers la boucle locale seulement) et le jeton client, celui que `susan` présente au tableau de bord, dans `SUSAN_TOKEN`. Une clé absente de l'environnement se lit dans `susan/config.json` du dossier de configuration de l'utilisateur. Sans adresse ou sans jeton, la commande s'arrête avec le code 2 et l'erreur `config_missing`. Sur l'édition Solo, `susan solo login` écrit ce fichier (`susan solo login --project nexus-local` pour la stack de développement du dépôt Susan). Si l'utilisateur n'a ni édition Solo ni tableau de bord configuré, proposez le mode local.

```bash
susan solo login
susan submit --project nexus-dashboard --workflow factory/apply-change --input change=alpha --output json
susan watch wr-7f3a            # code de sortie 0 si le run est completed, 1 sinon
susan get wr-7f3a --output json
susan cancel wr-7f3a
susan usage --project nexus-dashboard --since 24h
```

Le contrat des sorties est `docs/susan/output.schema.json`. Avec `--output json`, `submit` rend `{"run": {...}, "item": "...", "item_created": ...}` : l'identifiant du run est dans `.run.id`. Sans `--item`, le tableau de bord réutilise l'item du projet qui porte le même change, ou en crée un. Un run au plafond de son projet reste `queued` : lisez `queue_position` au lieu de le relancer. Les entrées d'un run n'apparaissent que par leur nom. Un run `lost` ou `failed` n'est jamais relancé automatiquement : une nouvelle demande est nécessaire. Codes de sortie : 2 pour toute erreur (tableau de bord injoignable, jeton refusé, run inconnu), avec un code d'erreur stable dans `error.code`. Si `watch` sort en code 2 sur `unreachable` alors que le run tourne encore, relancez `susan watch` : le run continue chez l'opérateur.

## Limites

- Le lot crée des commits dans les worktrees et des commits de fusion dans la branche courante, localement. Il ne pousse rien et n'ouvre aucune demande de fusion : présentez le rapport à l'utilisateur et ne poussez qu'à sa demande.
- Un workflow du même nom dans `.awf/workflows` du projet l'emporte sur celui du pack.
- Le plafond `max_total` ne compte que les tâches parallèles, pas les tâches séquentielles.
