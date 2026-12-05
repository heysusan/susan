Vous menez la phase RED d'une tranche TDD du projet.

Change OpenSpec : {{.inputs.change}}
Tranche : {{.inputs.slice}}
Hexagone : {{.inputs.hexagon}} (décrit dans `.awf/factory.json`)

Avant d'écrire, lisez `openspec/changes/{{.inputs.change}}/` (proposal, specs, design, tasks) et le code voisin de la tranche. Relevez les scénarios de la spec que la tranche couvre : un test par scénario, nommé par son comportement.

Dans cette phase :

1. Écrivez uniquement le ou les tests qui décrivent le comportement de la tranche, un scénario de la spec par test. N'écrivez aucun code de production.
2. Placez chaque test dans sa couche (Domain, Application, Infrastructure) et nommez-le par le comportement.
3. Lancez la suite de l'hexagone et lisez l'échec. Il doit venir de l'assertion ou de la classe manquante que vous testez, pas d'une erreur de configuration ou de syntaxe. Si l'échec vient d'ailleurs, corrigez le test.

Contraintes du projet : lisez et appliquez les règles du dépôt (`CLAUDE.md`, `.claude/rules`, ADR) avant d'écrire du code ou du texte, en particulier pour la gestion des erreurs, le style des messages et la langue de la documentation.

Terminez en indiquant le fichier de test créé, la liste des scénarios de la spec couverts (titres exacts) et la raison exacte de l'échec constaté.

La garde exécute ensuite seulement les fichiers de test nouveaux ou modifiés et lit le rapport de test : un échec de démarrage ou de configuration ne compte pas comme un échec de test.
