# Manques d'observabilité d'AWF

Constats faits avec AWF 0.11.0 (`awf serve`), contrat enregistré dans `awf-serve-0.11.0.openapi.json`.

Vérification du 2026-10-13 : 0.11.0 (publiée le 2026-06-22) est la dernière version. La branche principale n'a que deux commits de plus (`plugin init`, conventions de version), sans rapport avec ces constats. Aucun ticket ni PR ouvert n'aborde les constats 1 à 3 ni 9.

| # | Constat                                                                                                                                                                                                                       | Effet sur le dashboard                                                           | Contournement              | PR AWF       |
|---|-------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------|----------------------------------------------------------------------------------|----------------------------|--------------|
| 1 | Un `awf run` lancé en CLI n'apparaît pas dans `GET /api/executions` du serveur : la liste reste vide pendant les 12 s d'un workflow de test. Les exécutions actives du serveur ne sont que celles qu'il a lui-même démarrées. | Aucun run lancé par la CLI (le cas d'usage courant) n'est visible en cours.      | Aucun fiable.              | brouillon 01 |
| 2 | Le flux SSE est propre à une exécution (`/api/executions/{id}/events`), sans flux global.                                                                                                                                     | Il faut connaître chaque identifiant à l'avance.                                 | Interroger périodiquement. | brouillon 01 |
| 3 | `GET /api/history` ne contient pas les étapes d'un run.                                                                                                                                                                       | Pas de chronologie pour un run terminé.                                          | Aucun.                     | brouillon 01 |
| 4 | Les statuts réels (`completed`, `failed`) et le champ `workflow_name` diffèrent de la documentation (`success`, `workflow`).                                                                                                  | Le contrat d'ingestion suit le contrat OpenAPI enregistré, pas la documentation. | Couche anti-corruption.    | sans objet   |
| 5 | `--storage` ne limite pas la lecture de l'historique : `GET /api/history` d'un serveur lancé avec un dossier de stockage vide renvoyait l'historique par défaut.                                                              | Un test d'ingestion ne peut pas être isolé par ce drapeau.                       | Fixtures figées.           | à vérifier   |

## Instrumentation OpenTelemetry (F086, présente en 0.11.0)

AWF exporte des traces OTLP : span racine `workflow.run` (`workflow.name`, `execution_id`), un span `step.<nom>` par étape (`step.type`), des spans d'agent, de boucle, de parallèle, de shell et de plugin. Ils sont émis par `awf run`, donc aussi pour les runs lancés en CLI. Lecture faite dans `docs/user-guide/tracing.md` et `internal/infrastructure/otel/provider.go` du dépôt AWF ; non essayée en exécution.

| Constat | Ce que l'OTel change | Ce qui reste |
|---|---|---|
| 1, 2 | Les runs de la CLI sont observables en poussé, sans connaître leur identifiant, si un récepteur OTLP les attend. | Il faut activer `telemetry.exporter` (`.awf/config.yaml` ou `--otel-exporter`) ; sans cela, aucune donnée. L'export est en gRPC uniquement : un récepteur dans le module Caddy demanderait un serveur gRPC. |
| 3 | Les spans d'étape portent début et durée. | Seulement pour les runs tracés ; pas d'historique rétroactif. |
| Direct | Aucune. | Un span n'est exporté qu'à sa fin (export par lots) : ni « run démarré », ni « étape en cours » ne sont visibles, alors que le fichier d'état donne l'étape courante. |
| 9 | Aucune, et pire : un processus tué n'exporte pas son span racine. | Le battement de cœur reste utile. |

Conséquence : l'OTel est complémentaire. Il ne remplace pas la lecture du stockage pour le suivi en direct. Le change `extra-sources` ajoute ce récepteur comme source de plus (`otlp_listen`), à côté du stockage et d'`awf serve` ; la section « Sources fusionnées, vérifiées de bout en bout » donne ce que l'essai a confirmé.

## Lecture directe du stockage

Les constats 1 à 3 sont contournés par la lecture du dossier `states/` du stockage d'AWF, en lecture seule (`internal/runs/infrastructure/awfstore`). Chaque run y a un fichier JSON `<WorkflowID>.json`, mis à jour en direct, qui contient le nom du workflow, le statut, l'étape courante (`CurrentStep`), les étapes terminées avec leurs horodatages (`States`) et le run parent (`ParentRunID`).

| # | Constat | Traitement |
|---|---|---|
| 6 | Les fichiers sont écrits par fichier temporaire puis renommage ; les `*.tmp` sont incomplets. | L'adaptateur ne lit que les `*.json`. |
| 7 | `States` est un objet non ordonné, et une étape n'y figure qu'une fois terminée. | Ordre par heure de début ; l'étape en cours est déduite de `CurrentStep`, son début est celui de la fin de l'étape précédente (approximation). |
| 8 | Une étape peut échouer sans que le run échoue (327 étapes échouées pour 267 runs échoués sur 997 runs). | Le domaine ne déduit pas l'état du run de ses étapes ; la source seule dit quand le run se termine. |
| 9 | Un processus tué laisse un run à `running` pour toujours (pas de battement de cœur). | Non traité en v0. `UpdatedAt` permettrait de repérer un run inactif ; à décider. |
| 10 | 597 runs sur 997 ont un `ParentRunID` (sous-workflows). | Non représenté en v0 ; la liste est plate. |
| 11 | Le format n'est pas un contrat publié. | Test `TestRealFolderOpensAsRuns` à lancer sur un dossier réel à chaque version d'AWF. |

Aucune PR n'est ouverte : l'ouverture attend votre accord. Deux brouillons, en anglais, sont dans `docs/awf-prs/` de `heysusan/susan-dev` :

- `01-global-event-stream.md` : flux global d'événements d'`awf serve`, y compris pour les runs lancés en CLI (constats 1 à 3) ;
- `02-run-heartbeat.md` : battement de cœur des runs (constat 9) ;
- `03-otel-span-outcomes.md` : résultat des étapes et des runs, détail des jetons sur les spans OTel (constats 19, 25, 26 et 27).

## Ordonnancement par `awf serve` (spike du 2026-10-13)

Essai sur AWF 0.11.0 dans un bac à sable (deux projets A et B dans le scratchpad, stockage isolé par `XDG_DATA_HOME`, workflows en shell seul, aucun agent). `awf serve` a été lancé depuis le dossier du projet A.

| # | Constat | Conséquence pour un opérateur |
|---|---|---|
| 12 | `GET /api/workflows` ne liste que les workflows du dossier de travail du serveur ; le projet B est invisible. `POST …/run` ne prend que `inputs` : aucun projet ni dossier de travail dans la requête. | Un serveur ne sert qu'un projet. Plusieurs projets demandent un serveur par projet (et par worktree), ou une évolution d'AWF. |
| 13 | Les étapes s'exécutent dans le dossier de travail du serveur, avec l'environnement du serveur (`SPIKE_TOKEN` du serveur lu par le workflow). | Les secrets et le bac à sable se règlent au niveau du processus serveur, pas de la requête. |
| 14 | Aucune limite de concurrence : 21 exécutions soumises en 0,65 s ont tourné toutes ensemble. | La file et le plafond de parallélisme sont à construire dans l'opérateur. |
| 15 | `GET /api/executions` garde les exécutions terminées (21 `completed` après la fin), malgré la description « actives ». | Filtrer sur `status` ; la liste n'est pas bornée dans le temps. |
| 16 | Le SSE d'une exécution rejoue ses événements depuis `seq` 1 puis se ferme à la fin : `step.started`, `step.completed`, `workflow.completed` (`kind`, `run_id`, `seq`, `status`, `step`). Pas de sortie d'étape ni de consommation de jetons. | Suffisant pour l'état ; la consommation de jetons viendra de l'OTel (attributs d'agent) ou d'une évolution d'AWF. |
| 17 | Les exécutions du serveur écrivent les mêmes fichiers d'état que la CLI (`states/`, 22 fichiers pour 22 runs). | La source stockage voit aussi les runs du serveur. |

## Traces OpenTelemetry observées (spike du 2026-10-13)

Essai sur AWF 0.11.0 avec un récepteur OTLP gRPC jetable, `XDG_DATA_HOME` isolé, workflows en shell seul (étapes, échec routé, run en échec, sous-workflow, processus tué). Aucun agent n'a été lancé : les spans d'agent et la consommation de jetons ne sont pas vérifiés.

| # | Constat | Conséquence |
|---|---|---|
| 18 | `execution_id` du span `workflow.run` égale le `WorkflowID` du fichier d'état, pour le run et pour son sous-workflow. | La fusion par identifiant tient. |
| 19 | Aucun statut d'échec : tous les spans sont `STATUS_CODE_UNSET`, y compris l'étape qui sort en code 3 et le run terminé en échec (`workflow completed … status=failed`). Aucun attribut de code de sortie ni de résultat. | L'OTel ne dit pas si un run ou une étape a réussi. Le statut vient du stockage, du SSE d'`awf serve` ou du Job Kubernetes. |
| 20 | Les spans sont exportés par lots toutes les 5 secondes environ (étapes terminées à 05 s, 06 s et 07 s reçues ensemble à 09 s) ; la racine arrive à la fin du run. | Délai de réception jusqu'à 5 s ; pas de « en cours ». |
| 21 | Les attributs sont `workflow.name`, `workflow.version`, `execution_id`, `user` (racine), `step.name`, `step.type` (valeur `command` pour une commande), `shell.command` (commande complète). `service.name` vient de `--otel-service-name`. | Le projet se déduit de `service.name`. La commande complète des étapes est exposée : à traiter comme donnée sensible. |
| 22 | Un sous-workflow partage la trace du parent ; sa racine `workflow.run` a pour parent le span racine du parent. L'étape `call_workflow` n'a pas de span `step.<nom>`. Le fichier d'état de l'enfant porte `ParentRunID`. | Le lien parent-enfant se lit par la trace ou par `ParentRunID`. |
| 23 | Les variables `OTEL_EXPORTER_OTLP_ENDPOINT` et `OTEL_SERVICE_NAME` seules n'activent pas l'export : aucun span reçu. Il faut `--otel-exporter` ou `telemetry.exporter`. | Chaque projet doit être configuré (voir le constat 1 des projets). |
| 24 | Un processus tué (`SIGKILL`) perd la racine et les spans en attente : seuls les lots déjà partis arrivent, dont la racine de l'enfant sans celle du parent. | Run orphelin à écarter après la rétention ; le statut Job Kubernetes complète. |
| 25 | La documentation de `call_workflow` est inexacte : les clés `workflow`, `inputs`, `outputs` et `timeout` sont à plat sous l'étape, pas dans un bloc `call_workflow`. | À signaler à l'équipe AWF, avec un brouillon de correction. |

## Essai Grafana, Tempo et Prometheus (2026-10-13)

Image `grafana/otel-lgtm` (Grafana 13.2.3) en local, ports liés à localhost, AWF 0.11.0 exportant par `--otel-exporter` depuis deux projets (`projA`, `projB`) : un run avec échec routé et sous-workflow, un run en échec, un run simple. Conteneur supprimé après l'essai.

Ce que l'outillage existant fait sans code de notre part :
- Liste des runs avec projet, workflow et identifiant d'exécution : TraceQL `{ name = "workflow.run" } | select(resource.service.name, span.workflow.name, span.execution_id)`.
- Étapes lentes par projet : `{ resource.service.name = "projA" && name =~ "step.*" && duration > 1500ms }`.
- Sous-workflow dans la même trace que son parent, donc lisible dans la vue en cascade.
- Métriques de spans prêtes dans Prometheus (`traces_spanmetrics_calls_total` et latence) : nombre de runs et d'étapes par projet.

Ce qu'il ne fait pas, à cause des données d'AWF et non de Grafana :
- Aucun run ni étape en erreur : `{ status = error }` ne renvoie rien, et tous les compteurs de spans sont `STATUS_CODE_UNSET` (constat 19).
- Rien « en cours » : un run n'apparaît qu'à la fin, par lots de 5 s (constat 20).
- Un run dont le processus est tué reste invisible (constat 24).
- Consommation de jetons : voir l'essai suivant.

## Essai avec un agent : jetons (2026-10-13)

Un seul appel `type: agent`, fournisseur `claude`, modèle `haiku`, prompt d'un mot (« Réponds uniquement par le mot : ok »), même pile Grafana, conteneur supprimé ensuite.

| # | Constat | Conséquence |
|---|---|---|
| 26 | Le span `agent.call` porte les attributs `provider`, `model` et `tokens_used` (sans préfixe `agent.`, contrairement à la documentation). Il n'y a pas de span `step.<nom>` pour une étape d'agent : seuls `agent.call` et la racine apparaissent. | La consommation est lisible par appel, par modèle et par projet (`service.name`). La documentation et les attributs diffèrent. |
| 27 | `tokens_used` est un total unique : 37 997 pour une réponse d'un mot. Pas de séparation entre jetons d'entrée, de sortie et de cache, aucun coût. | Insuffisant pour optimiser les coûts : le prix dépend de la répartition et du modèle. Le gros volume vient très probablement du contexte chargé par la CLI `claude`, non mesuré ici. |
| 28 | Le fichier d'état porte le même total (`TokensUsed: 37997`) et la sortie de l'étape (`Output: ok`), sans détail non plus. | Le stockage donne les jetons aux runs hors OTel, avec la même limite. |
| 29 | Les requêtes de métriques TraceQL (`sum_over_time(span.tokens_used)`) ont renvoyé des séries vides. Non confirmé : fonction non prise en charge par cette image, ou données trop récentes. | Agréger les jetons par projet dans Grafana reste à prouver ; sinon via des métriques émises par un composant à nous. |

## Essai d'un pack global de workflows (2026-10-13)

Un pack `skillpack` (manifeste et un workflow `hello`) posé à la main dans le dossier global des packs du stockage isolé (`awf workflow install` ne sait installer que depuis des releases GitHub). Trois projets sans copie du workflow (A, B, C), un `awf serve` lancé depuis le projet C, qui n'a aucun workflow local.

| # | Constat | Conséquence |
|---|---|---|
| 30 | `awf workflow list` voit le pack depuis chaque projet. `awf run skillpack/hello` lancé dans le projet B exécute ses étapes dans le dossier du projet B. | Un pack global peut porter le skill commun (TDD, OpenSpec, parallélisme) sans copie dans chaque dépôt, en CLI et dans un Job Kubernetes. |
| 31 | Le même pack, lancé par `POST /api/workflows/skillpack/hello/run` sur le serveur du projet C, a été accepté et exécuté dans le dossier du projet C avec l'environnement du serveur. | Un seul serveur partagé exécuterait le skill commun, mais toujours dans son propre dossier : le projet reste non sélectionnable (constat 12). |
| 32 | `GET /api/workflows` du serveur du projet C a renvoyé une liste vide, alors que le pack global est exécutable par son URL. | Le pack global n'est pas listé par l'API (la documentation dit le contraire pour les packs). À vérifier avec un pack installé normalement. |
| 33 | `awf list` annonce un dossier global de workflows (`global`) dans le dossier de configuration de l'utilisateur, en plus des packs. | Deuxième mécanisme de partage, à examiner avant de choisir entre pack et dossier global. |

## Lancement d'un pack posé à la main (2026-10-14)

Pack `factory` (manifeste, un workflow `probe`, un dossier `scripts/`) posé dans le dossier `workflow-packs` d'un stockage isolé par `XDG_DATA_HOME`, projet git vide sans `.awf/`.

| # | Constat | Conséquence |
|---|---|---|
| 34 | `awf run factory/probe` s'exécute ; `awf workflow list` montre le pack, `awf list` répond « No workflows found » et ne le mentionne pas. | Le lancement se fait par `awf run <pack>/<workflow>` ; le contrôle d'installation passe par `awf workflow list`. |
| 35 | L'étape s'exécute dans le dossier du projet appelant. L'environnement ne contient aucune variable propre au pack (seulement `XDG_DATA_HOME`). | Un script du pack ne se retrouve pas par l'environnement. |
| 36 | `{{.awf.data_dir}}` vaut la racine du stockage (`$XDG_DATA_HOME/awf`) ; `{{.awf.scripts_dir}}` et `{{.awf.workflows_dir}}` pointent le dossier de configuration global, pas celui du pack. Le dossier `scripts/` du pack reste lisible à `{{.awf.data_dir}}/workflow-packs/<pack>/scripts`. | Les workflows du pack appellent leurs scripts par ce chemin, sans `FACTORY_HOME`. |
| 37 | Dans un pack, `call_workflow` ne retrouve pas un autre workflow du même pack : `b`, `factory/b` (« workflow not found »), `factory:b`, `factory.b` échouent ; seul un workflow local `.awf/workflows/b.yaml` répond à `b`. | Un pack ne peut pas découper un enchaînement en sous-workflows (`apply-task` appelle `tdd-slice`). |
| 38 | Avec les mêmes fichiers dans le dossier global de la configuration (`workflows/`, `scripts/`, `prompts/`), `awf list` les montre, `awf run a` s'exécute, `call_workflow` résout `b` par son nom, et `{{.awf.scripts_dir}}` et `{{.awf.prompts_dir}}` pointent les dossiers voisins. Un workflow local du même nom l'emporte. | Le dossier global convient mieux qu'un pack pour partager un enchaînement de workflows, ses scripts et ses prompts (reprend le constat 33). |

## Consommation d'un lot réel (2026-10-14)

Lot `apply-many` de deux changes Go minimaux (une tranche RED/GREEN chacun), vrais agents `claude`, stockage AWF isolé. Lecture des fichiers `states/<WorkflowID>.json`.

| # | Constat | Conséquence |
|---|---|---|
| 39 | Seules les étapes d'agent portent `TokensUsed`, `TokensInput`, `TokensOutput`, `TokensEstimated`. Pour les quatre appels du lot, `TokensInput` vaut 0, `TokensOutput` égale `TokensUsed` et `TokensEstimated` vaut `false` : le total est rangé dans `TokensOutput`, sans répartition. Total du lot : 579165 (RED 123307 et GREEN 122165 pour `add-sum` ; RED 211607 et GREEN 122086 pour `add-max`). | La répartition entrée, sortie et cache reste inconnue (constats 26 à 29) ; ne pas lire `TokensOutput` comme des jetons de sortie. Un total de l'ordre de 120000 pour une fonction de dix lignes laisse penser qu'il compte le contexte relu, ce qu'il faut confirmer avant de calculer un coût. |
| 40 | Le RED de `add-max` a coûté 211607 jetons contre 123307 pour celui d'`add-sum`, avec un prompt de même taille (1663 et 1648 caractères). Il a duré 29,2 s contre 14,6 s, a écrit trois tests au lieu de deux et une réponse plus longue (3404 contre 2268 caractères). Les GREEN des deux changes coûtent la même chose (122086 et 122165). | L'écart vient de l'agent (un tour de plus, donc un contexte relu de plus), pas du pack ni du prompt. Les transcriptions d'AWF ne gardent que le message de départ et la réponse finale : le nombre de tours n'y est pas, il faudrait la trace de l'agent. |
| 41 | Les deux RED se sont terminés sur une erreur de compilation (`undefined: Sum`, `undefined: Max`), pas sur un échec d'assertion. `go-junit.sh` la compte comme une erreur (`errors="1"`) et `tdd-gate.sh` accepte une erreur comme un RED valide. Les deux agents l'ont signalé et ont demandé s'il fallait un stub. | En Go, un symbole absent est le RED habituel, mais une faute de frappe dans le test passerait aussi. Tranché le 2026-10-14 (option 2) : `go-junit.sh` n'accepte une erreur de compilation comme RED que si toutes ses lignes sont `undefined:` ; toute autre erreur (syntaxe, méthode inconnue, import) n'écrit aucun rapport et la garde répond « le test n'a pas pu s'exécuter » (code 12). Vérifié par `.awf/scripts/go-junit.check.sh`. |

## Plugins AWF, reprise et conteneur (spike du 2026-10-27)

Essai sur AWF 0.11.0 (binaire officiel de la release, somme de contrôle vérifiée), stockage et configuration isolés par `XDG_DATA_HOME` et `XDG_CONFIG_HOME`, plugin chargé par `AWF_PLUGINS_PATH`. Plan : `docs/spike-plugin.md` de `heysusan/susan-dev` ; résultats : `docs/spike-plugin-resultats.md` de `heysusan/susan-dev`.

| # | Constat | Conséquence |
|---|---|---|
| 42 | Le SDK de plugins au tag v0.11.0 diffère de `plugin-events.md` : `HandleEvent` renvoie `([]Event, error)`, `Event.Payload` est un `[]byte`, `HostClient.Emit` prend `(ctx, type, payload, metadata)`, `HostEventServiceID` est un `uint32`, et `EventSubscriber` exige `Patterns()`. | La référence de la marketplace ne sert pas de guide pour écrire un plugin 0.11.0. |
| 43 | `go get github.com/awf-project/cli@v0.11.0` échoue : « case-insensitive file name collision » entre `internal/interfaces/cli/OFF`, `Off` et `oFF`. Les versions 0.11.1 à 0.11.3 existent (`go list -m -versions`, 2026-10-27), alors que la vérification du 2026-10-13 donnait 0.11.0 comme dernière. | Le module ne se télécharge pas par le proxy Go avec 0.11.0 : cloner le tag et utiliser `replace`. Corrigé dans 0.11.2 (issue 382 d'après les notes de version). La note sur la dernière version est périmée. |
| 44 | Un plugin se charge par `AWF_PLUGINS_PATH` sans installation. Chaque appel d'`awf` (même `plugin list`) démarre puis arrête le plugin. Lancement médian : 61 ms avec le plugin, 18 ms sans (désactivé ou `--skip-plugins`). | Surcoût de 43 ms par processus `awf`. |
| 45 | Les événements portent des métadonnées (`workflow_id`, `workflow_name`, `step_name`, `error`, `attempt`, `duration` sur `workflow.completed`) et un `Payload` vide. `step.completed` n'a ni code de sortie ni durée ; `step.failed` porte `error: "exit code N"`. `workflow_id` égale le `WorkflowID` de l'état. Un sous-workflow émet son propre `workflow_id`, sans identifiant du parent (`ParentRunID` n'est que dans l'état). `step.retrying` n'a pas de `workflow_id` et n'est émis que `max_attempts - 1` fois. Les étapes internes de `for_each` et `parallel` n'émettent rien. | Les événements ne suffisent pas à reconstruire le statut ni les liens parent-enfant. |
| 46 | Les jetons d'une étape d'agent se lisent par `{{.states.<étape>.TokensInput}}` et passent à une opération de plugin. Pour la réponse « ok » (modèle `haiku`, fournisseur `claude`) : `TokensInput` 0, `TokensOutput` 39153, `TokensEstimated` faux. | La répartition entrée et sortie est douteuse ; 39153 jetons pour un mot laisse penser que le contexte global de l'agent est compté. À confirmer avant tout calcul de coût. |
| 47 | Un workflow qui se termine sur un état terminal d'échec sort avec le code 3, l'état est `failed` avec `ExitCode` 0 et `CurrentStep` égal au nom de l'état terminal. L'événement `workflow.failed` porte ce nom dans son texte. | Un arrêt sur demande se reconnaît au nom de l'état terminal, pas au code de sortie. |
| 48 | `SIGTERM` sur `awf run` : sortie avec le code 0, état `cancelled`, avertissements « store is closed » et « audit trail write failed ». Le run annulé n'est pas listé par `awf resume --list`, mais `awf resume <id> --from <étape>` le relance. | Un code 0 ne prouve pas la réussite : lire le statut de l'état. |
| 49 | `awf resume <id> --from <étape> --input clé=valeur` relance l'étape nommée, avec l'entrée surchargée visible ; les étapes précédentes ne sont pas rejouées (horodatage inchangé) ; les états des étapes suivantes sont effacés. `--from current` reprend à l'état terminal, `--from previous` rejoue l'étape qui avait échoué. | La reprise demande le nom de l'étape de reprise, que le workflow ou le plan de contrôle fournit. |
| 50 | `awf resume` n'initialise pas le système de plugins (`resume.go` n'y fait aucune référence, `run.go` appelle `initPluginSystem`). À la reprise, `operation "dashboard.ask" not found` et aucun événement n'est livré. Les opérations intégrées (`http.request`) fonctionnent. | Un plugin ne couvre pas la phase de reprise. Vérifié par exécution sur 0.11.0 et par lecture du code sur 0.11.3 (`resume.go` ne contient toujours aucune référence aux plugins). Candidat de PR AWF, non ouverte. **Corrigé en v0.11.8** (PR #401 mergée le 2026-11-02, contenue dans la release). |
| 51 | Chaque reprise journalise « failed to record history … UNIQUE constraint failed: execution_records.id ». | Avertissement sans effet sur le résultat de la reprise. |
| 52 | Dans un `XDG_DATA_HOME` vide, `awf resume` répond « execution not found ». Avec seulement `states/<id>.json` copié (1,5 à 2,2 Ko pour 3 à 4 étapes ; 280 Ko pour 500 étapes), la reprise réussit. | Le plan de contrôle peut conserver ce fichier et le restaurer dans un pod vierge. |
| 53 | Après `SIGKILL` d'`awf`, le plugin devient orphelin et continue ses battements. Une garde sur le changement du processus parent l'arrête au tick suivant. Le processus fils d'une étape (`sleep 40`) reste aussi orphelin. | Le battement d'un plugin exige cette garde. `nexus-collector`, parent d'`awf`, n'a pas ce cas. |
| 54 | Le tampon est de 256 événements par plugin. À la saturation : « event buffer full plugin=… eventType=… », l'événement est perdu, y compris `workflow.completed`, et la durée du run ne change pas (1,8 s pour 500 étapes avec ou sans plugin). 1002 événements en 1,8 s : 0 perdu avec un consommateur instantané, 833 perdus à 10 ms. À 20 événements par seconde : 0 perdu à 10 ms, 96 sur 202 perdus à 100 ms. | Le flux d'événements d'un plugin ne garantit pas la livraison de l'événement final. La PR #404 (v0.11.8) journalise les événements perdus par erreur de livraison et vide la file à la désinscription ; le cas du tampon saturé reste (voir 70). |
| 55 | Un plugin qui ne démarre pas n'arrête pas le run : avertissement « some plugins failed to start » et code 0. Avec un dossier temporaire en lecture seule, le message cite « the plugin was not compiled for this architecture ». | Un plugin absent est silencieux : le plan de contrôle doit constater l'absence de signal d'initialisation. |
| 56 | Conteneur non-root (uid 10001), racine en lecture seule, volume d'état : le run, la demande et la reprise depuis un second conteneur réussissent. Le socket du plugin est créé dans `TMPDIR` : un `tmpfs` sur `/tmp` ou `TMPDIR` dans le volume suffit. | Compatible avec un pod durci. |
| 57 | Une opération de plugin qui bloque 95 secondes se termine normalement. Aucun délai par défaut d'opération dans le code ; l'option `timeout` d'une étape existe. Une attente de 1800 secondes se termine normalement (code 0, statut `completed`, 1802 s mesurées, mémoire stable à environ 31 Mo pour `awf` et 21 Mo pour le plugin après la première minute). Plusieurs heures non essayées. | Attente bloquante possible pour des attentes de l'ordre de 30 minutes ; elle garde l'emplacement du pod. |
| 58 | L'opération intégrée `http.request` (POST, en-têtes, corps) fonctionne avec `--skip-plugins` et pendant une reprise. | Une demande peut être postée au plan de contrôle sans plugin. |
| 59 | `states/<id>.json` conserve la sortie standard de chaque étape terminée (`Output`, `Stderr`, `ExitCode`, `Attempt`), y compris l'étape qui échoue avec le code 75, et la réponse d'une opération de plugin (`Response`, `Output`). Une étape est écrite à sa fin : pendant qu'elle tourne, `CurrentStep` et `States` montrent encore l'étape précédente. Les champs `Truncated`, `OutputPath` et `StderrPath` existent, la taille à partir de laquelle une sortie est déportée n'est pas mesurée. Vérifié sur 0.11.0. | `nexus-collector` lit une question que le workflow écrit sur la sortie standard d'une étape, après la fin de cette étape. Le plan de contrôle ne voit pas une étape en cours. Une question volumineuse doit rester courte ou passer par un fichier. |

## Sources fusionnées, vérifiées de bout en bout (2026-10-31)

Essai de `scripts/e2e.sh` sur AWF 0.11.0 : un `awf serve` par projet, un `awf run` tracé vers `otlp_listen`, stockage, données et configuration d'AWF dans un dossier jetable.

| # | Constat | Conséquence |
|---|---|---|
| 60 | L'attribut `execution_id` du span racine égale le `WorkflowID` de l'état dans le stockage, et l'identifiant du run d'un `awf serve`. Un run de la CLI tracé donne un seul run fusionné : projet de la trace (`service.name`), statut du stockage, horodatages de la trace. | Aucune table de correspondance entre sources. |
| 61 | Les spans d'un `awf run` arrivent par lots d'environ 5 s, après la fin du run court. | Un run tracé paraît « issue inconnue » jusqu'à l'arrivée de la trace ou la lecture du stockage, selon ce qui vient en premier. |
| 62 | `awf serve` n'a pas de notion de projet : il lit le dossier d'où il est lancé. | Un serveur par projet, déclaré par `awf_serve <adresse> <projet>`. |
| 63 | Le récepteur OTLP n'authentifie pas l'émetteur : le projet d'un run est le `service.name` annoncé par la trace. | Réserver `otlp_listen` à une interface locale ou à un réseau de confiance. |

## Vérification contre AWF 0.11.7 (2026-10-31)

Binaire officiel de la release v0.11.7 (publiée le 2026-10-29, somme de contrôle vérifiée), stockage et configuration isolés par `XDG_DATA_HOME` et `XDG_CONFIG_HOME`, récepteur OTLP jetable. Les constats sont ceux de 0.11.0 ; le changelog de 0.11.1 à 0.11.7 est vide.

| Constat | Résultat sur 0.11.7 |
|---|---|
| 1 | Confirmé. `GET /api/executions` reste vide pendant les 12 s d'un `awf run` lancé en CLI. |
| 2 | Confirmé. Les chemins de l'API sont ceux de 0.11.0 : aucun flux global, `/api/executions/{id}/events` seulement. |
| 3 | Confirmé. Les entrées de `GET /api/history` portent `id`, `workflow_name`, `status`, `started_at`, `completed_at` et `duration_ms`, sans étapes. |
| 9 | Confirmé. Après `SIGKILL`, `states/<id>.json` garde `Status: running` ; les champs du fichier d'état sont les mêmes qu'en 0.11.0, sans battement de cœur. |
| Spans | Confirmé. Tous les spans ont le statut `UNSET`, dont `step.broken` (`exit 3`) et le `workflow.run` d'un run qui finit sur un état terminal en échec (code de sortie 3, état `failed`). |
| Code de sortie | Nouveau. `docs/user-guide/tracing.md` documente l'attribut `shell.exit_code`, mais les spans `shell.execute` exportés n'ont aucun attribut hormis la commande. |
| `call_workflow` | Confirmé. La documentation montre toujours les options sous `call_workflow:` ; `awf validate` rejette cette forme et accepte `workflow:` directement sous l'étape. |
| Jetons d'agent | Non revérifié : demande un appel d'agent réel. |

## Reprise d'un workflow qui appelle un plugin, et version d'AWF (2026-11-01)

Relevé avec le binaire officiel de la release v0.11.7 et avec awf 0.11.0, stockage et configuration isolés, plugin du spike (`spikes/plugin` de `heysusan/susan-dev`, `awf_version: ">=0.11.0"`) puis plugin du tableau de bord.

| # | Constat | Conséquence |
|---|---|---|
| 64 | `awf resume` valide le workflow sans charger les plugins. **Awf 0.11.0 accepte** de reprendre un workflow qui contient une opération de plugin (`dashboard.ask`) ; **awf 0.11.7 le refuse** : `[USER.INPUT.VALIDATION_FAILED] operation "dashboard.ask" not found in step "ask"`. Même workflow, même plugin, même état : seule la version change. **Précision vérifiée le 2026-11-01 avec le plugin `echo` d'AWF** : 0.11.0 ne charge pas non plus les plugins à la reprise. Si la reprise exécute l'opération, l'étape échoue (`step say: operation "echo.echo" not found`) ; elle ne passe que si le chemin de reprise n'atteint pas l'opération, comme dans notre cas (la question est derrière le point de reprise). 0.11.7 refuse plus tôt, à la validation, y compris ce second cas. Le défaut de fond (la reprise ne charge pas les plugins) n'est donc pas né en 0.11.7. **Cause (lue dans la source de 0.11.7)** : `WorkflowService.validateOperationInputs` (`internal/application/service.go`) cherche chaque opération du workflow dans le registre (`GetOperation`) avant toute reprise ; `run` charge les plugins avec `initPluginSystem` (`run.go`), `resume` construit sa pile (`buildResumeFacade`, `resume.go`) sans l'appeler, donc le registre ne contient que les opérations intégrées. Je n'ai pas la source de 0.11.0 : je ne sais pas laquelle des versions intermédiaires a introduit cette validation. **Correctif** : `deploy/runner/awf-loads-plugins.patch` (`resume` et `validate` initialisent les plugins comme `run`), appliqué au tag amont par `deploy/runner/Dockerfile`. Avec ce binaire, `awf-plugin/e2e/resume.sh` reprend un workflow qui appelle `dashboard.ask`, y compris dans un conteneur non-root à racine en lecture seule ; avec l'officiel il échoue avec l'erreur ci-dessus. | Avec le binaire officiel 0.11.7, un workflow que l'on reprend ne peut pas appeler d'opération de plugin : ni `ask` (c'est tout l'objet d'une demande) ni `report`. L'image du run embarque le binaire corrigé ; le workflow type `ask` du pack garde `http.request`, qui fonctionne avec les deux binaires (poste de développement compris). Les événements du plugin ne sont pas concernés : ils n'entrent pas dans la définition du workflow. **Corrigé en v0.11.8** (PR #401, mergée le 2026-11-02) : `deploy/runner/awf-loads-plugins.patch` est supprimé et l'image du run construit l'étiquette `v0.11.8`. Vérifié le 2026-11-02 : `e2e/requests.sh` (question, arrêt, réponse, reprise dans un second Job) passe avec ce binaire amont. |
| 65 | `awf validate` ne charge pas les plugins non plus : `buildFacade` (`config.go`) ne câble que les opérations intégrées, et aucun validateur ni type d'étape de plugin (l'option `--skip-plugins` de `validate` ne change donc rien en 0.11.7). Un workflow qui appelle une opération de plugin est refusé avec `operation ... not found`. **Correctif** : le même `deploy/runner/awf-loads-plugins.patch` (`withValidationPlugins` démarre les plugins pour `validate`, sauf avec `--skip-plugins`, et câble opérations, validateurs et types d'étape). Vérifié : `validate ask-plugin` sort en 2 avec l'officiel et en 0 avec le binaire corrigé, une opération inexistante reste refusée, `--skip-plugins` garde l'ancien comportement, aucun processus de plugin ne reste ; les tests d'AWF `Validate\|Resume\|Facade\|Config` passent. | Avec l'image du run, un workflow qui appelle `dashboard.ask` se valide. **Corrigé en v0.11.8** (même PR #401). Seule la reprise a été revérifiée avec le binaire amont ; `awf validate` ne l'a pas été. |
| 68 | `awf validate --dir` ne contrôle pas l'existence des opérations : un workflow qui appelle `dashboard.nope` est déclaré `OK`, avec le binaire officiel comme avec le corrigé. Cause lue dans le code : `ValidateDir` construit son propre `WorkflowService` sans fournisseur d'opérations, donc `validateOperationInputs` rend `nil` tout de suite. **`--pack` n'est pas touché** (il passe par le service du projet) : j'avais écrit le contraire, c'était faux, vérifié par un test. PR amont #403 (https://github.com/awf-project/cli/pull/403) : `ValidateDir` donne à son service le fournisseur d'opérations du projet. Vérifié avec le binaire officiel (`noinput` et `bad` donnés `OK`), la branche (les deux échouent) et #401 combinée (une opération de plugin est acceptée en `--dir`). | Valider un workflow à la fois (`awf validate <nom>`), ou passer par `--pack`. **Corrigé en v0.11.8** (PR #403 mergée le 2026-11-02, contenue dans la release) ; pas revérifié avec le binaire de cette version. |
| 66 | La commande `awf version` de 0.11.0, qui écrit sur la sortie d'erreur, devient l'option `awf --version` en 0.11.7 (la commande n'existe plus : `unknown command "version"`), qui écrit sur la sortie standard. | Un script qui lit la version d'AWF essaie les deux et lit les deux sorties (`packs/factory/install.sh`). |
| 67 | Une propriété d'interpolation s'écrit avec sa casse exacte : `{{.workflow.ID}}`, pas `{{.workflow.id}}` (`awf validate` : `invalid workflow property "id" in value, use 'ID' instead`). | Le workflow type `ask` écrit `{{.workflow.ID}}`. |
| 69 | Le champ `Output` de chaque étape du fichier d'état garde ce que l'étape imprime. Une étape qui affiche un secret le stocke : avec `SECRET_PROBE=tok-12345` et une étape `echo hello {{.env.SECRET_PROBE}}`, le fichier contient `hello tok-12345`. Le champ `Env` du fichier reste vide. | Le fichier d'état que le plan de contrôle garde à la suspension (SQLite) peut contenir des secrets imprimés par les étapes : l'accès à la base est à restreindre comme celui d'un coffre, et un workflow n'imprime pas ses secrets. |
| 70 | Mesures sur 0.11.7 (plugin d'essai, délai fixe par événement) : un workflow d'une étape à 300 ms perd les deux événements d'étape ; un workflow de 100 étapes à 20 événements par seconde reçoit 106 événements sur 202 à 100 ms et perd `workflow.completed`, sans message `event buffer full`. Le code montre trois chemins de perte : tampon de 256 plein (journalisé), erreur de livraison (`continue` sans journal), file jetée à la désinscription. La cause de chaque perte mesurée n'est pas établie. | Un plugin ne peut pas compter sur `workflow.completed`. Le plugin du tableau de bord accuse réception tout de suite et file ses envois ; `nexus-collector` rattrape par le fichier d'état. Brouillon d'issue : `docs/awf-prs/08-plugin-event-loss.md` de `heysusan/susan-dev`. **v0.11.8** (PR #404 mergée) : les erreurs de livraison sont journalisées, l'annulation du run est détachée et la file est vidée à la désinscription (borne de 5 s). Mesure du cas 300 ms avec la branche : 4 événements sur 4 au lieu de 2 ; le cas saturé (100 ms par événement) perd encore `workflow.completed`, avec un avertissement chiffré. La mesure n'a pas été refaite avec la release. |
