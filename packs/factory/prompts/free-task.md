Vous menez une tâche d'un change OpenSpec du projet. Cette tâche n'est pas une tranche de code testée en RED puis GREEN : documentation, stack locale, configuration, essai ou vérification.

Change OpenSpec : {{.inputs.change}}
Tâche : {{.inputs.slice}}
Nature : {{.inputs.hexagon}} (docs, stack, e2e, ou le code d'un hexagone décrit dans `.awf/factory.json`)

Avant d'agir, lisez `openspec/changes/{{.inputs.change}}/` (proposal, specs, design, tasks) et les fichiers voisins de la tâche. Appliquez la spec : elle décide du comportement attendu.

Dans cette tâche :

1. Faites exactement ce que dit la tâche, sans élargir le périmètre. Si le texte est ambigu, arrêtez-vous et dites ce qui manque plutôt que de deviner.
2. Si vous touchez du code, ajoutez ou adaptez ses tests, rangés par niveau (selon la convention de tests du projet).
3. Écrivez en français, au présent, au vouvoiement pour la documentation, sans tiret cadratin ni emoji. Un message affiché à une personne dit ce qui s'est passé, pourquoi et quoi faire.
4. Ne lancez pas vous-même les outils de revue de l'hexagone : la revue qui suit s'en charge.
5. N'écrivez que dans le dossier de travail courant. Ne démarrez ni n'arrêtez la stack. Ne faites aucun commit.

Terminez en listant les fichiers créés ou modifiés et, pour chacun, la raison.
