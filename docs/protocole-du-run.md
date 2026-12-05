# Protocole du run

Référence du protocole par lequel les messages d'un run atteignent `nexus-operator`. Le contrat est `api/agent/nexus/agent/v1/agent.proto` ; le code Go généré est dans `internal/agentproto`.

Un **run** est une exécution d'un workflow AWF que l'opérateur a enregistrée. Un **émetteur** est un programme qui envoie des messages pour ce run ; un **destinataire** est celui qui les reçoit et les acquitte.

## Émetteurs et destinataires

Le service `ControlPlane` a une méthode, `Connect`, qui ouvre un flux bidirectionnel. L'émetteur ouvre le flux et parle en premier.

| Émetteur | Valeur de `Emitter` | Ce qu'il envoie |
|---|---|---|
| `nexus-agent` | `EMITTER_AGENT` | événements lus dans le fichier d'état, battement de cœur, résultat, fichier d'état, signal de plugin absent |
| `nexus-plugin` | `EMITTER_PLUGIN` | événements du workflow et des étapes, demandes, jetons |
| `nexus-collector` | `EMITTER_COLLECTOR` | les messages des deux précédents, relayés |

| Destinataire | Adresse | Authentification |
|---|---|---|
| `nexus-collector` | socket Unix du pod | aucune : le pod est la frontière de confiance |
| `nexus-operator` | `hôte:7443` | TLS mutuel |

Avec `NEXUS_OPERATOR_ENGINE=kubernetes`, `nexus-agent` et `nexus-plugin` parlent à `nexus-collector`, qui parle à `nexus-operator`. Avec `NEXUS_OPERATOR_ENGINE=docker`, ils parlent directement à `nexus-operator`. Les messages sont les mêmes dans les deux cas.

## Numéros de séquence et acquittement

Chaque message qui doit arriver porte un numéro de séquence, `seq`, croissant et sans trou pour un émetteur et un run. Le destinataire identifie un message par le run, l'émetteur et ce numéro.

- `Ack` acquitte tous les messages de l'émetteur jusqu'à `seq` inclus.
- Après une coupure, l'émetteur rouvre un flux, donne dans `Hello.resume_after_seq` le dernier numéro acquitté qu'il connaît, et renvoie les messages suivants dans l'ordre.
- Quand `nexus-collector` relaie un message, il lui donne un numéro de sa propre séquence et inscrit l'émetteur d'origine dans `AgentMessage.origin`.

`Hello`, `Heartbeat`, `StateFileQuery`, `DeliveryQuery` et `Lost` n'ont pas de numéro de séquence : ils ne sont ni acquittés ni renvoyés. Seule exception, un `Lost` que `nexus-collector` relaie pour un émetteur du pod porte un `seq` : voir plus bas.

## Rejeu, trou et perte

Le destinataire compare le numéro d'un message au dernier numéro qu'il a reçu de cet émetteur.

| Cas | Condition | Ce que fait le destinataire |
|---|---|---|
| Nouveau | numéro égal au dernier plus un | Il prend le message en compte, puis l'acquitte. |
| Rejeu | numéro inférieur ou égal au dernier | Il l'acquitte sans le prendre en compte une seconde fois. |
| Trou | numéro supérieur au dernier plus un | Il ne le prend pas en compte et ne l'acquitte pas. Il envoie `Resend` avec le dernier numéro reçu. |

À un `Resend`, l'émetteur renvoie dans l'ordre les messages qui suivent `after_seq`. S'il ne les détient plus, il envoie `Lost` avec la plage abandonnée (`first_seq`, `last_seq`), puis les messages qu'il détient encore. Le destinataire enregistre la perte sur le run et reprend à `last_seq` plus un.

Quand `nexus-plugin` ou `nexus-agent` déclare une perte à `nexus-collector`, celui-ci l'écrit dans son journal et la relaie à l'opérateur. La plage (`first_seq`, `last_seq`) reste celle de l'émetteur d'origine, que nomme `AgentMessage.origin`, et `seq` donne à la déclaration sa place dans la séquence du collecteur. L'opérateur enregistre la perte sur l'émetteur d'origine, acquitte `seq` et ignore un rejeu, comme pour un autre message numéroté.

L'opérateur conserve avec le run le dernier numéro de chaque émetteur et les pertes enregistrées. Après un redémarrage de l'opérateur, un message déjà reçu reste un rejeu.

## Messages de l'émetteur

`AgentMessage` enveloppe un message parmi les suivants, plus le champ `origin`.

| Message | Séquencé | Contenu |
|---|---|---|
| `Hello` | non | `run_id`, `token`, `emitter`, `agent_version`, `awf_version`, `resume_after_seq`. Premier message du flux. |
| `Event` | oui | Changement d'état d'une étape : `step`, `status` (`StepStatus`), `started_at`, `completed_at`, `usage` pour une étape d'agent terminée, et `failure_output` pour une étape en échec. |
| `Heartbeat` | non | `at`. Envoyé à intervalle régulier tant que le run vit. |
| `Result` | oui | Fin du run : `exit_code` d'`awf`, `signal` s'il a été tué, `cancelled` s'il répond à une annulation, et `push` (statut, branche, commit, fin de la sortie de git) pour un run avec dépôt. |
| `Request` | oui | Question posée par `nexus.ask` : `question_id`, `kind`, `question`, `options`, `recommended`, `resume_step`. |
| `UsageReport` | oui | Jetons d'une étape envoyés par `nexus.report` : `step` et `usage`. |
| `StateFile` | oui | Fichier d'état d'`awf` : voir ci-dessous. |
| `PluginAbsent` | oui | `awf` tourne sans `nexus-plugin`. |
| `StateFileQuery` | non | Demande le fichier d'état du run à reprendre. |
| `DeliveryQuery` | non | Demande si tout ce que l'émetteur a remis est acquitté par l'opérateur. |
| `Lost` | relayé seulement | Plage de numéros que l'émetteur ne peut plus renvoyer : `first_seq`, `last_seq`. `seq` n'est renseigné que par `nexus-collector`, quand il relaie la perte d'un émetteur du pod. |

`Usage` décrit une consommation : `provider`, `model`, `total_tokens`. Quand la source ne donne qu'un total, `breakdown_known` vaut `false` et `input_tokens`, `output_tokens` et `cache_tokens` valent zéro.

`StepStatus` vaut `STEP_STATUS_RUNNING`, `STEP_STATUS_COMPLETED` ou `STEP_STATUS_FAILED`.

Aucun message ne porte la commande d'une étape, son environnement ni les entrées du run. Deux messages portent une sortie. `Event.failure_output` porte la fin de la sortie d'une étape en échec : stdout puis stderr, 40 lignes et 4 096 octets au plus, en UTF-8 valide ; avant la coupe, l'agent remplace par `[masqué]` le jeton du run, la clé du modèle, le contenu des fichiers d'identifiants de son conteneur et les valeurs des entrées de 8 caractères ou plus. `StateFile` porte le fichier d'état d'`awf`, qui contient la sortie standard des étapes terminées.

`awf` n'enregistre pas la sortie d'une étape d'agent qui échoue, et ses rapports (`.awf/status/*.json` du clone) disparaissent avec le pod. Quand `awf` sort en échec hors annulation et hors suspension sur une demande, l'agent envoie avant le `Result` un `Event` de plus, l'étape `nexus-evidence` en `STEP_STATUS_FAILED`, dont `failure_output` porte, sous les mêmes bornes et le même masquage : une ligne `claude: <code>: <message>` (le dernier message d'erreur de l'API, à défaut le dernier texte du modèle, lu dans la session la plus récente de Claude Code sous `CLAUDE_CONFIG_DIR` ou `$HOME/.claude`), puis une ligne par rapport, en JSON compact. Les messages de l'utilisateur de la session, donc la consigne du workflow, ne sont pas lus. La page du run affiche cette sortie comme celle de toute étape en échec, par exemple :

```
claude: authentication_failed: Invalid API key · Fix external API key
.awf/status/flow-propose.json: {"command":"propose","change":"diag-test","phase":"agent","attempts":0,"waived":[],"status":"failed"}
```

## Messages du destinataire

`ControlMessage` enveloppe un message parmi les suivants.

| Message | Contenu |
|---|---|
| `Ack` | `seq` : dernier numéro acquitté. |
| `Cancel` | `reason`. L'émetteur arrête `awf`, puis envoie un `Result` avec `cancelled`. |
| `Pause` | Le journal de `nexus-collector` atteint 90 % de sa limite : `nexus-agent` suspend `awf`. |
| `Resume` | L'occupation du journal est redescendue sous 30 % : `nexus-agent` relance `awf`. |
| `Delivered` | Réponse à `DeliveryQuery` : `complete`, et `pending`, le nombre de messages non encore acquittés par l'opérateur. |
| `StateFile` | Réponse à `StateFileQuery` : le fichier d'état du run à reprendre. |
| `Resend` | `after_seq` : le destinataire a reçu un numéro en avance et demande les messages qui suivent ce numéro. |

`Pause`, `Resume` et `Delivered` ne viennent que de `nexus-collector`. Un émetteur branché directement sur `nexus-operator` ne les reçoit pas : le flux se ferme quand l'opérateur a pris en compte le `Result`, et cette fermeture vaut confirmation.

## Fichier d'état

`StateFile` voyage dans les deux sens : vers l'opérateur quand un run s'arrête sur son état `waiting`, vers l'émetteur avant un `awf resume`.

| Champ | Contenu |
|---|---|
| `execution_id` | Identifiant d'exécution d'`awf`, distinct de l'identifiant du run. |
| `size`, `sha256` | Taille et empreinte du fichier entier. |
| `path` | Chemin du fichier dans le pod. Renseigné seulement de `nexus-agent` à `nexus-collector`, qui lit alors le fichier lui-même. |
| `offset`, `chunk`, `last` | Un morceau du contenu, sa position, et la marque du dernier morceau. |

Tous les morceaux d'un fichier portent le même numéro de séquence. Le destinataire acquitte ce numéro après le dernier morceau, quand l'empreinte du contenu reçu égale `sha256`. Un fichier dont l'empreinte ne correspond pas n'est pas enregistré.

## Ce que le protocole ne porte pas

Les alertes de retard de livraison et d'occupation du journal ne sont pas des messages du run. `nexus-collector` les écrit dans son journal de conteneur, que la pile d'observabilité collecte.

## Vérifier un destinataire

Le paquet `internal/agentproto/contracttest` contient les cas de contrat du service `ControlPlane`. Un destinataire les lance depuis ses propres tests :

```go
for _, c := range contracttest.Cases() {
	t.Run(c.Name, func(t *testing.T) { c.Run(t, newServerUnderTest(t)) })
}
```

Pour régénérer le code après une modification de `agent.proto`, lancez `scripts/gen-agent-proto.sh`. L'option `--check` échoue quand le code généré diffère du dépôt.
