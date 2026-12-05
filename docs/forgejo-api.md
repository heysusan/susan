# API de Forgejo pour le port `Forge`

Résultat de la tâche 1.3 de `agent-requests`, relevé le 2026-10-31 dans la documentation de Forgejo. Le port `Forge` lit l'état des PR et de leur CI et reçoit les webhooks ; il n'écrit rien. Aucune instance n'a été lancée : les points marqués « à confirmer » sont repris par la tâche 7.5, qui teste l'adaptateur contre une instance jetable.

## Version visée

| Version | Publication | Fin de vie | LTS |
|---|---|---|---|
| 15.0 | 2026-04-16 | 2027-07-15 | oui |
| 16.0 | 2026-07-16 | 2026-10-29 | non |
| 17.0 (v17.0.1) | 2026-10-15 | 2027-01-28 | non |
| 18.0 | 2027-01-14 (prévue) | 2027-04-29 | non |

La dernière version stable est la 17.0. Une version sans LTS reste supportée trois mois : l'adaptateur n'utilise que des routes de l'API v1 et du webhook de base, pour survivre à un changement de version. Source : [calendrier des versions](https://forgejo.org/docs/latest/admin/release-schedule/).

## Lecture d'une PR et de sa CI

| Besoin | Route | État |
|---|---|---|
| Lister les PR d'un dépôt | `GET /repos/{owner}/{repo}/pulls`, filtres `state`, `base`, `head`, pagination `page` et `limit` | Vérifié dans le contrat OpenAPI |
| Lire une PR | `GET /repos/{owner}/{repo}/pulls/{index}` | À confirmer, y compris le champ qui indique la fusion |
| Résultats de la CI d'un commit | `GET /repos/{owner}/{repo}/commits/{ref}/statuses`, filtres `state` et `sort`, pagination | Vérifié dans le contrat OpenAPI |
| Journal d'un job Forgejo Actions | `GET /repos/{owner}/{repo}/actions/jobs/{job_id}/logs`, paramètre `attempt` | Vérifié ; hors besoin du port |

`GET /actions/run` n'est pas utilisable : il n'accepte que le jeton automatique d'un job en cours. La CI se lit donc par les statuts du commit de tête de la PR. Source : [contrat OpenAPI de Forgejo](https://codeberg.org/swagger.v1.json).

## Webhooks

- **Signature.** L'en-tête `X-Forgejo-Signature` porte le HMAC-SHA256 du corps brut, en hexadécimal, calculé avec le secret du webhook. L'adaptateur compare en temps constant et refuse un webhook sans signature ou sans corps.
- **Type et livraison.** `X-Forgejo-Event` donne le type d'événement et `X-Forgejo-Delivery` un identifiant unique de livraison, utile pour ignorer un rejeu. Des en-têtes `X-Gitea-*`, `X-GitHub-*` et `X-Gogs-*` portent les mêmes valeurs.
- **Format.** Le corps est du JSON (`Content-Type: application/json`), méthode POST.
- **Livraison.** Réglages du serveur : `[webhook] DELIVER_TIMEOUT` 5 s, `QUEUE_LENGTH` 1000, `SKIP_TLS_VERIFY` faux. `ALLOWED_HOST_LIST` vaut `external` par défaut : un plan de contrôle sur une adresse privée du cluster demande probablement de l'ajouter à cette liste (à confirmer).
- **Pas de garantie de livraison.** Un webhook perdu n'est pas rejoué : la relecture de rattrapage de la spécification `forge-status` reste nécessaire.

Sources : [webhooks](https://forgejo.org/docs/latest/user/webhooks/), [fiche de configuration](https://forgejo.org/docs/latest/admin/config-cheat-sheet/).

À confirmer : la liste des événements du webhook (ouverture, fusion et fermeture d'une PR, résultat de la CI), le champ qui distingue une PR fermée d'une PR fusionnée, et l'événement qui annonce un résultat de CI.

## Jeton de service

- Les jetons ont des portées par famille de routes. `read:repository` couvre `/repos/*` en lecture, `write:repository` ajoute l'écriture (création de PR, mise à jour de fichiers).
- Un jeton sans portée n'est pas accepté, même pour un dépôt public.
- Un jeton limité à des dépôts précis n'admet que `read:repository`, `write:repository`, `read:issue` et `write:issue`.
- Droits minimaux retenus pour le port : `read:repository`, plus `read:issue` pour les jalons (`/repos/{o}/{r}/milestones`) et `read:organization` pour `GET /orgs`. Le webhook utilise un secret, pas ce jeton.

À confirmer : que `read:repository` suffit pour lire les statuts d'un commit, la page des portées ne les citant pas. Source : [portées des jetons](https://forgejo.org/docs/latest/user/token-scope/).

## Limites de débit

La fiche de configuration de la 17.0 ne contient aucun réglage de limitation du débit de l'API. Les seules limites sont celles de la pagination : `[api] MAX_RESPONSE_ITEMS` 50 éléments par page au plus et `DEFAULT_PAGING_NUM` 30 par défaut. L'adaptateur demande `limit=50` et suit les pages. Un reverse proxy placé devant Forgejo peut ajouter une limite, que l'instance du projet ne documente pas.

## Reprise dans la conception

- Le point 2 du suivi de `design.md` passe à tranché pour la lecture, les webhooks et le jeton.
- La tâche 7.5 teste, sur une instance jetable, les cinq points « à confirmer » : route d'une PR et champ de fusion, événements du webhook, événement de CI, portée des statuts, `ALLOWED_HOST_LIST`.

## Points confirmés sur une instance Forgejo 17.0.1 (2026-11-01)

Relevés sur une instance jetable (`codeberg.org/forgejo/forgejo:17`, version `17.0.1+gitea-1.22.0`), par le test
`internal/projects/infrastructure/forgejo/contract_realforgejo_test.go` (balise `realforgejo`).

| # | Point | Résultat |
|---|---|---|
| 1 | Lecture d'une PR | `GET /repos/{o}/{r}/pulls/{n}` répond avec `read:repository` seul. `merged` (booléen) distingue une PR fusionnée d'une PR fermée : fusionnée `state: closed, merged: true`, fermée sans fusion `state: closed, merged: false`. `head.ref` donne la branche et `head.sha` le commit de tête. |
| 2 | Événements du webhook | Une PR ouverte envoie `pull_request` avec `action: opened`, une PR fusionnée ou fermée `pull_request` avec `action: closed` et `pull_request.merged`. Un `push` accompagne chaque commit. En-têtes `X-Forgejo-Event`, `X-Forgejo-Delivery` et `X-Forgejo-Signature` présents, la signature est le HMAC-SHA256 hexadécimal du corps brut avec le secret du webhook (vérifié). |
| 3 | Événement de CI | Il n'y a **aucun événement `status`** : Forgejo accepte de le déclarer sur un webhook mais l'ignore (la liste d'événements enregistrée reste vide) et ne livre rien quand un statut de commit est posé. Les résultats de Forgejo Actions ont `action_run_success` et `action_run_failure` (acceptés, non déclenchés ici faute de runner : leur corps n'est pas vérifié). La CI se rattrape donc par la relecture à intervalle (7.3), qui est la voie sûre. |
| 4 | Portée des statuts | `GET /repos/{o}/{r}/commits/{sha}/statuses` répond avec `read:repository` seul. **L'ordre par défaut est du plus ancien au plus récent** (`sort=leastindex` donne l'inverse) : l'adaptateur retient le plus grand `id` de chaque contexte, quel que soit l'ordre. Un jeton `read:repository` ne peut pas fusionner une PR (refusé). |
| 5 | `ALLOWED_HOST_LIST` | La valeur par défaut (`external`) bloque une cible en loopback ou en réseau privé : le webhook déclaré n'est livré à personne. Avec `loopback`, les livraisons arrivent. Un plan de contrôle sur une adresse du cluster demande d'ajouter son réseau à `[webhook] ALLOWED_HOST_LIST`. |

Réglages du déploiement : le Secret `forgejo-forge` porte `FORGEJO_URL`, `FORGEJO_TOKEN` (portées `read:repository`,
`read:issue` et `read:organization`, posé par le Job d'amorçage) et `FORGEJO_WEBHOOK_SECRET` (créé par le chart `nexus-factory`, `templates/dashboard.yaml`).
