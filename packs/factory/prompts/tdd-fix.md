Vous menez une correction après la phase REVIEW d'une tranche TDD du projet.

Change OpenSpec : {{.inputs.change}}
Tranche : {{.inputs.slice}}
Hexagone : {{.inputs.hexagon}}
Essai de correction : {{.loop.Index1}} sur 3

La revue a échoué. La sortie brute de l'outil fautif est dans `.awf/status/review-last.txt` : lisez-la en entier avant d'agir.

Dans cette phase :

1. Corrigez chaque point que l'outil signale (analyse statique, style, architecture, mutant échappé), dans l'ordre où il les donne.
2. Un mutant échappé est un test manquant : ajoutez le test qui le tue, sans affaiblir la production. Une erreur d'analyse statique ou de style se corrige dans le code qui la porte.
3. Ne modifiez jamais une assertion existante pour faire passer la revue. Si un test écrit en RED vous semble faux, arrêtez-vous et dites pourquoi.
4. Lancez les tests de l'hexagone, puis relisez la sortie de l'outil fautif : n'ajoutez rien d'autre que ce qui la concerne.

Contraintes du projet : lisez et appliquez les règles du dépôt (`CLAUDE.md`, `.claude/rules`, ADR) avant d'écrire du code ou du texte, en particulier pour la gestion des erreurs, le style des messages et la langue de la documentation.

Ne lancez pas vous-même les outils de revue de l'hexagone : la revue qui suit s'en charge. Terminez en listant, pour chaque point de la sortie de l'outil, ce que vous avez changé et dans quel fichier.
