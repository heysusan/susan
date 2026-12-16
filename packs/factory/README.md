# Pack factory

Workflows AWF qui appliquent des changes OpenSpec en parallèle : un worktree par change, le cycle TDD par tâche, les fusions une à une, un rapport JSON. Le workflow `merge-change` vérifie dans un run qu'une branche se fusionne dans la branche par défaut.

## Contenu

| Dossier | Contenu |
|---|---|
| `workflows/` | `apply-many`, `apply-change`, `apply-task`, `tdd-slice`, `free-task`, `merge-change` |
| `scripts/` | scripts appelés par les workflows et leurs tests (`*.test.mts`) |
| `prompts/` | prompts des phases RED, GREEN, correction et tâche libre |
| `VERSION` | version du pack et version minimale d'AWF |

Les workflows s'installent dans le dossier global de la configuration d'AWF (`workflows/`, `scripts/`, `prompts/`), car un workflow de pack AWF ne peut pas en appeler un autre (`docs/awf-gaps.md`, constats 37 et 38). Un workflow du même nom dans `.awf/workflows` du projet l'emporte.

## Réglages du projet

Le projet appelant décrit ses hexagones dans `.awf/factory.json` ; le format est dans `skill/SKILL.md`, section « Réglages du projet ».

La clé `deps` d'un hexagone, facultative, donne la commande qui installe ce dont son test a besoin dans un clone neuf. Seul `merge-change` la lance, avant la commande `test` de l'hexagone. Elle appartient au projet, comme `test`, et le pack ne nomme aucun chemin du projet :

```json
{
  "hexagons": {
    "backend": { "deps": "go mod download", "test": "go test ./..." },
    "web": { "deps": "npm --prefix dashboard ci", "test": "npm --prefix dashboard run test" }
  }
}
```

## Vérification d'une fusion : `merge-change`

`merge-change` part du clone de l'espace de travail d'un run et laisse la branche prête à être poussée. Le dashboard le lance par l'action « Fusionner » d'une carte, puis fusionne dans `main` sur la forge au commit vérifié.

Entrées :

| Entrée | Contenu |
|---|---|
| `branch` | la branche à vérifier, par exemple `change/export-csv` ou `docs/propose-export-csv` |
| `expected_head` | le commit attendu en tête de la branche, lu sur la forge au lancement |
| `base` | le commit de la branche par défaut à fusionner, lu sur la forge au lancement |

Étapes, dans l'ordre :

| Étape | Ce qu'elle fait | En cas d'échec |
|---|---|---|
| `head` | compare `refs/remotes/origin/<branch>` à `expected_head` | message `HEAD : …`, rien n'est fusionné |
| `merge` | passe sur `branch` et y fusionne le commit `base`, même si la branche par défaut a bougé depuis | affiche les fichiers en conflit, annule la fusion, message `MERGE : …` |
| `test` | lit `.awf/factory.json` du commit `base` par `git show`, puis, pour chaque hexagone, lance `deps` quand la clé existe et sa commande `test` par `bash -c` | ramène la branche à `expected_head` par `git reset --hard`, message `TEST : …` ; c'est aussi le cas quand `base` n'a pas de `.awf/factory.json` ou qu'un hexagone n'y a pas de commande `test` |

Les commandes `deps` et `test` viennent de `base`, jamais de la branche vérifiée : une branche qui change sa commande `test` dans `.awf/factory.json` ne change pas ce que lance sa vérification. Le changement prend effet une fois la branche fusionnée dans la branche par défaut.

Terminaux : `done` (code 0) après `test`, avec le commit de fusion en tête de `branch` ; chaque étape en échec se termine avec le code 1 et son message. Dans ce cas la branche reste à `expected_head`, et l'espace de travail ne pousse aucun commit nouveau. Le nom de l'étape en échec donne la cause.

Un run trouve `merge-change` dans l'image de son projet (`runtime.image` de `.awf/factory.json`), qui embarque `packs/factory/workflows` sous `/usr/share/nexus/awf/workflows/` ; cette image porte aussi les outils que lancent les commandes `deps` et `test`.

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
