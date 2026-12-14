# Poser une demande depuis un workflow

Pour qu'un workflow AWF pose une question à une personne et reprenne avec sa réponse, ajoutez-lui les six états du workflow type `ask` (pack factory, `packs/factory/workflows/ask.yaml`). Cette page dit comment les copier, ce que le run fait pendant l'attente et comment il reprend.

Une **demande** est une question qu'un run pose à une personne. Le **plan de contrôle** réunit l'opérateur, qui reçoit les messages du run, et le tableau de bord, qui enregistre la demande, prévient la personne et ordonne la reprise. Le run s'arrête sur l'état terminal `waiting` : son pod se termine et ne consomme plus rien en attendant.

La demande part par l'opération `nexus.ask` du plugin nexus, que l'image du run embarque. Le plugin la remet au **destinataire** du run : `nexus-collector` dans le pod, ou `nexus-operator` directement en développement local.

## Avant de commencer

- awf 0.11.8 ou plus récent, avec le plugin nexus chargé (`awf plugin list` l'affiche `loaded`). Les versions précédentes refusent de valider et de reprendre un workflow qui appelle une opération de plugin. Le workflow type est vérifié sur l'awf 0.11.8 de l'image du run.
- Le destinataire du run dans l'environnement d'awf. Le plugin lit les mêmes variables que `nexus-agent`, qui lance awf :

| Variable | Rôle |
|---|---|
| `NEXUS_AGENT_RUN_ID` | Le run de l'opérateur, auquel la demande se rattache. |
| `NEXUS_AGENT_SOCKET` | La socket de `nexus-collector` dans le pod. C'est la configuration du cluster : l'opérateur la pose. |
| `NEXUS_AGENT_ENDPOINT` | L'adresse de `nexus-operator`, à la place de la socket, pour le développement local sans collecteur. |
| `NEXUS_AGENT_TOKEN`, `NEXUS_AGENT_TLS_CERT`, `NEXUS_AGENT_TLS_KEY`, `NEXUS_AGENT_TLS_CA` | Le jeton du run et l'identité TLS, avec `NEXUS_AGENT_ENDPOINT` seulement. |

Une seule des deux variables `NEXUS_AGENT_SOCKET` et `NEXUS_AGENT_ENDPOINT` est posée. Avec la socket, le conteneur des étapes ne détient ni jeton ni certificat.

## Copier les états de la demande

Copiez ces états dans votre workflow, puis faites arriver votre étape de départ sur `check` :

| État | Rôle |
|---|---|
| `check` | Étape de décision : elle lit l'entrée `reponse_1`. Sans réponse, elle échoue et mène à `ask` ; avec une réponse, elle mène à `use`. |
| `ask` | Dépose la demande par l'opération `nexus.ask` du plugin. |
| `pause` | Sort en code 75 pour arrêter le run. |
| `use` | Votre suite : elle lit la réponse dans `{{.inputs.reponse_1}}` (voir [Lire la réponse dans une commande](#lire-la-réponse-dans-une-commande)). |
| `waiting` | État terminal en échec : le run attend une réponse. |
| `err` | État terminal en échec : une erreur, la demande n'est pas partie. |

Déclarez l'entrée `reponse_1` avec la valeur par défaut `"none"` : la reprise la remplace par la réponse. Écrivez le texte de la question, ses options et l'option recommandée dans les entrées de `ask`.

L'opération prend trois entrées obligatoires : `kind`, `question` et `resume_step`, l'étape où le run reprend. `options` (séparées par des virgules), `recommended` et `question_id` sont facultatives ; `question_id` vaut `resume_step` quand il n'est pas donné. Le workflow ne nomme ni le run, ni une adresse, ni un jeton : le plugin les tient de l'environnement.

`kind` prend l'une de ces trois valeurs :

- `decision` : un choix entre des options ;
- `validation` : une approbation avant une action qui ne se défait pas ;
- `failure-triage` : que faire d'un échec.

Une information qui n'attend aucune réponse n'est pas une demande.

## Laisser le run s'arrêter

Lancez le workflow comme d'habitude. Quand `check` n'a pas de réponse, `ask` dépose la demande, `pause` sort en code 75 et le run finit sur l'état `waiting`. awf sort alors en code 3, comme pour toute erreur : reconnaissez l'attente à l'état `waiting` du run, pas au code de sortie.

`nexus.ask` ne réussit qu'à l'accusé de réception du destinataire, et ce que cet accusé garantit dépend de la configuration :

- **Avec `nexus-collector`** (le cluster) : l'accusé suit l'écriture de la demande dans le journal du collecteur, sur le disque du run. La demande part à l'opérateur tout de suite, ou à la reconnexion si la liaison est coupée. Une coupure du réseau ne fait donc pas échouer `ask`.
- **Sans collecteur** (développement local) : l'accusé vient de l'opérateur lui-même. S'il ne répond pas dans les 10 secondes, `ask` échoue.

Si le dépôt échoue (aucun accusé dans les 10 secondes, aucun destinataire réglé), `ask` mène à `err` et le run finit en erreur. Il n'atteint jamais `waiting` : il attendrait une réponse que personne n'a reçue.

## Répondre

Répondez depuis l'une de ces trois entrées :

- la vue « À traiter par vous » (`/requests` du tableau de bord) ;
- le lien de la notification ;
- l'onglet « Conversation » de la page du run, ou « Répondre » sur la carte du tableau, qui ouvre la même conversation dans un panneau.

L'onglet « Conversation » montre les questions et les réponses de toute la chaîne de runs, dans l'ordre : le run d'origine et chacune de ses reprises affichent la même conversation. Une question encore ouverte y porte ses options et un champ de réponse libre. Une question déposée avant cette version s'affiche sans heure.

Choisissez une option ou écrivez votre réponse, puis envoyez. La règle est la même dans les trois entrées : la première réponse est retenue, et une seconde est refusée, d'où qu'elle vienne. Les décisions et les triages d'échec qui restent sans réponse à l'échéance prennent l'option recommandée ; une validation n'est jamais décidée à votre place, elle reste ouverte et une alerte part.

Une réponse envoyée depuis une page d'un autre site reçoit `403 cross_site_request` et n'est pas enregistrée ; la lecture de la conversation est gardée de la même façon. Le tableau de bord reconnaît une telle requête à son en-tête `Sec-Fetch-Site: cross-site` ou à un `Origin` dont l'hôte diffère du sien. Un client hors navigateur, sans ces en-têtes, est servi comme avant : `curl`, un script ou un agent.

## Reprendre le run

Dans un nouveau pod, `nexus-agent` demande le fichier d'état du run à son destinataire, le restaure, puis lance :

```
awf resume <run> --from check --input reponse_1=<réponse>
```

`<run>` est l'identifiant du run, `<réponse>` votre réponse. Les étapes déjà terminées ne sont pas rejouées. La reprise repart de `check`, qui lit la réponse et mène à `use`.

Reprenez toujours sur une étape déjà exécutée. `--from use` échoue avec `step not found in execution history`, parce que `use` n'a jamais tourné.

## Lire la réponse dans une commande

La réponse est un texte libre : une apostrophe, un `;` ou un `$(...)` y sont possibles. Écrite en clair dans une commande, `{{.inputs.reponse_1}}` casse la commande ou y exécute du texte. Faites-la passer par une variable du shell de l'étape, remplie par la fonction `escape` d'AWF :

```yaml
use:
  type: step
  command: REPONSE={{escape .inputs.reponse_1}}; printf 'ANSWER=%s\n' "$REPONSE"
```

Lisez ensuite `"$REPONSE"`, entre guillemets doubles, partout dans la commande. Avec la réponse `l'option B; echo $(id -u)`, la variable contient ce texte tel quel et rien ne s'exécute.

Une clé `env:` sur l'étape ne fonctionne pas : awf l'ignore sans message, et la variable arrive vide (constaté avec awf 0.13.1).

## Poser plusieurs questions

Ajoutez une entrée et une étape de décision par question : `reponse_2` pour la deuxième, avec son propre état `check_2` comme étape de reprise. Les entrées d'un run persistent d'une reprise à l'autre : `reponse_1` garde sa valeur quand la reprise fournit `reponse_2`. Le plan de contrôle numérote les questions d'un run dans l'ordre où elles sont posées.

## Ce que le workflow ne peut pas faire

- **Tourner avec un awf antérieur à 0.11.8.** `awf validate` et `awf resume` n'y chargent pas les plugins et refusent le workflow (`operation "nexus.ask" not found`). L'image du run (`deploy/runner/Dockerfile`) embarque un awf qui les charge. Détail : `docs/awf-gaps.md`, constat 64.
- **Se valider par lot.** Validez un workflow à la fois : `awf validate --dir` ne contrôle pas les opérations (`docs/awf-gaps.md`, constat 68).

## Dépanner

| Ce que vous voyez | Cause | Que faire |
|---|---|---|
| Le run finit sur `err` au lieu de `waiting` | Le dépôt de la demande n'a pas été acquitté. Le journal d'awf donne la cause : aucun destinataire réglé, ou aucun accusé dans les 10 secondes. | Vérifiez que `NEXUS_AGENT_SOCKET` ou `NEXUS_AGENT_ENDPOINT` est posée dans l'environnement d'awf et que `nexus-collector` tourne dans le pod, puis relancez le run. |
| `operation "nexus.ask" not found` | Le plugin nexus n'est pas chargé, ou awf est antérieur à 0.11.8. | Lancez `awf plugin list` : le plugin `nexus` doit être `loaded`. Sinon, utilisez l'awf de l'image du run. |
| `awf resume` répond `step not found in execution history` | `--from` désigne une étape qui n'a pas encore tourné. | Reprenez sur l'étape de décision, `check` dans le workflow type. |
| La réponse renvoie `403 cross_site_request` | Elle part d'une page d'un autre site que le tableau de bord. | Répondez depuis le tableau de bord lui-même, ou par un client hors navigateur. |
| La réponse est enregistrée mais le run ne reprend pas | La reprise a échoué (cluster injoignable, fichier d'état manquant). | Dans la vue « À traiter par vous », cliquez sur « Relancer la reprise ». Votre réponse est conservée. |
