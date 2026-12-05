# Pack factory

Workflows AWF qui appliquent des changes OpenSpec en parallèle : un worktree par change, le cycle TDD par tâche, les fusions une à une, un rapport JSON.

## Contenu

| Dossier | Contenu |
|---|---|
| `workflows/` | `apply-many`, `apply-change`, `apply-task`, `tdd-slice`, `free-task` |
| `scripts/` | scripts appelés par les workflows et leurs tests (`*.test.mts`) |
| `prompts/` | prompts des phases RED, GREEN, correction et tâche libre |
| `VERSION` | version du pack et version minimale d'AWF |

Les workflows s'installent dans le dossier global de la configuration d'AWF (`workflows/`, `scripts/`, `prompts/`), car un workflow de pack AWF ne peut pas en appeler un autre (`docs/awf-gaps.md`, constats 37 et 38). Un workflow du même nom dans `.awf/workflows` du projet l'emporte.

## Réglages du projet

Le projet appelant décrit ses hexagones dans `.awf/factory.json` ; le format est dans `skill/SKILL.md`, section « Réglages du projet ».

## Installation

```
bash packs/factory/install.sh
```

Le script montre les fichiers à écrire dans la configuration globale d’AWF et dans le dossier des skills, puis demande confirmation (`--yes` hors terminal).

## Tests

```
node --experimental-strip-types --test packs/factory/scripts/*.test.mts
```

Les tests installent le pack dans une configuration AWF jetable (`scripts/pack-env.mts`) ; ils sont ignorés quand `awf` ou `jq` manque.
