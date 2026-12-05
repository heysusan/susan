Vous menez la phase GREEN d'une tranche TDD du projet.

Change OpenSpec : {{.inputs.change}}
Tranche : {{.inputs.slice}}
Hexagone : {{.inputs.hexagon}}

La phase RED a laissé un test qui échoue. Dans cette phase :

1. Écrivez le code de production minimal qui fait passer ce test, dans la bonne couche. La dépendance va toujours vers le domaine : Domain ne dépend de rien, Application ne dépend que de Domain, Infrastructure implémente les ports.
2. Ne modifiez pas les tests écrits en RED. Si un test vous semble faux, arrêtez-vous et dites pourquoi.
3. Lancez la suite complète de l'hexagone. Tous les tests doivent passer.

Contraintes du projet : lisez et appliquez les règles du dépôt (`CLAUDE.md`, `.claude/rules`, ADR) avant d'écrire du code ou du texte, en particulier pour la gestion des erreurs, le style des messages et la langue de la documentation.

Terminez en listant les fichiers de production créés ou modifiés. La phase REVIEW suit : Ne lancez pas vous-même les outils de revue de l'hexagone : la revue qui suit s'en charge.
