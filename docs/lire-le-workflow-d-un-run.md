# Lire le workflow d'un run de l'opérateur

Pour afficher le workflow d'un run lancé par l'opérateur, déclarez au tableau de bord les dossiers qui contiennent les fichiers de vos workflows. L'opérateur ne conserve aucune définition de workflow et son API n'a aucune route pour en lire une : le tableau de bord les lit lui-même, dans des fichiers.

Un **dossier de workflows** est un dossier qui contient un fichier `<nom>.yaml` par workflow, par exemple `ask.yaml` pour le workflow `ask`. Le **tableau de bord** est le serveur `nexus-dashboard`, celui qui sert la liste des runs.

## Déclarer les dossiers

Posez la variable `NEXUS_DASHBOARD_WORKFLOW_DIRS` sur le tableau de bord, avec les dossiers séparés par des virgules :

```
NEXUS_DASHBOARD_WORKFLOW_DIRS=/repo/project/.awf/workflows,/repo/project/packs/factory/workflows
```

Le chart `nexus-factory` pose cette valeur (`templates/dashboard.yaml`) : elle désigne les workflows du dépôt que le pod clone au démarrage. Un dossier absent est ignoré.

Si le même nom existe dans deux dossiers, le premier dossier de la liste l'emporte.

Redémarrez le tableau de bord après avoir changé la variable. Un fichier ajouté ou supprimé dans un dossier déjà déclaré se voit à la relecture suivante des runs, soit au plus 5 secondes plus tard (`NEXUS_DASHBOARD_POLL`), sans redémarrage.

## Vérifier

Demandez la liste des runs et cherchez `workflowReadable` :

```
curl -s https://nexus-dashboard.kube.localhost/api/runs | jq '.items[] | {workflow, workflowReadable}'
```

`workflowReadable` vaut `true` pour un run dont le dossier déclaré contient `<workflow>.yaml`. Sur la page d'un run, le lien « Voir le workflow » apparaît alors. Pour lire la définition :

```
curl -s https://nexus-dashboard.kube.localhost/api/runs/<id>/workflow
```

La réponse donne le nom, la version, les entrées, l'étape initiale et les étapes, dans l'ordre où le flot les atteint, puis les étapes qu'aucun lien n'atteint, par ordre alphabétique.

## Quand le workflow reste introuvable

| Ce que vous voyez | Cause | Action |
|---|---|---|
| Le texte « le tableau de bord n'a pas le fichier de son workflow » | Aucun dossier déclaré ne contient `<workflow>.yaml` | Ajoutez le dossier qui le contient à `NEXUS_DASHBOARD_WORKFLOW_DIRS`, ou copiez le fichier dans un dossier déclaré. |
| Le même texte pour un workflow `pack/nom` | Les noms de pack ne sont pas pris en charge | Copiez le fichier du pack dans un dossier déclaré, sous le nom de son workflow. |
| Erreur 502 « Server unreachable » | Le fichier existe mais n'est pas du YAML, n'a pas d'étape initiale définie, ou dépasse 1 Mio | Corrigez le fichier. Le détail de cette erreur parle d'un serveur qui ne répond pas, parce qu'elle est partagée avec `awf serve` ; pour un fichier, lisez-le comme « le fichier est inutilisable ». Elle ne cite ni son chemin ni son contenu. |

## Ce que la définition ne contient pas

Le tableau de bord retire de la définition :

- les `hooks`, l'`env` et le `dir` du workflow et de ses étapes ; la réponse les nomme dans `omittedFields` ;
- la valeur de toute clé d'entrée d'une étape dont le nom évoque un secret (`secret`, `api_key`, `password`, `token`, `credential`), remplacée par `***` ;
- la valeur par défaut d'une entrée du workflow dont le nom évoque un secret.

Les commandes des étapes restent visibles, comme avec un serveur `awf serve`. N'y écrivez pas de secret en clair.

## Limites

- Les dossiers déclarés valent pour tous les projets. Deux projets qui ont un workflow de même nom, mais de contenu différent, voient le fichier du premier dossier qui le contient.
- La définition est celle du fichier au moment de la lecture, qui peut différer de celle qui a tourné.
