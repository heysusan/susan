# Source des runs de l'opérateur

Référence de l'option `operator` du module Caddy `nexus_dashboard`. Elle ajoute les runs de l'opérateur (change `workflow-operator`) à ceux du dossier d'états et des serveurs `awf serve`.

## Configuration

```caddyfile
nexus_dashboard {
	operator {
		address    https://operator.example:8443
		token_file /etc/nexus-dashboard/operator.token
		ca         /etc/nexus-dashboard/operator-ca.pem
	}
}
```

| Directive | Obligatoire | Contenu |
|---|---|---|
| `address` | oui | Adresse HTTPS de l'API de l'opérateur. Une adresse `http://` est refusée au chargement. |
| `token_file` | oui | Chemin du fichier qui contient le jeton porteur. Le fichier doit exister au chargement. |
| `ca` | non | Fichier PEM des autorités qui signent le certificat de l'opérateur. Sans lui, celles du système. |

Sans le bloc `operator`, le dashboard ne se connecte à aucun opérateur.

## Comportement

- Chaque synchronisation appelle `GET /v1/runs`. Le jeton est relu dans son fichier à chaque appel : une rotation ne demande pas de rechargement.
- Le fichier `ca` se lit au chargement : rechargez Caddy après le renouvellement de l'autorité de l'opérateur.
- Aucune redirection n'est suivie et aucun proxy d'environnement n'est utilisé. Le jeton n'apparaît dans aucun journal, message d'erreur ni réponse de l'API du dashboard.
- Traduction des états : `queued` et `starting` donnent `pending`, `running`, `completed`, `failed` et `cancelled` restent identiques, `lost` donne `lost`. Un état inconnu fait ignorer le run et est signalé une fois par valeur dans le journal.
- Le projet de chaque run vient de l'opérateur. Les runs n'ont pas d'étapes : la liste de l'opérateur n'en donne pas.
- La réponse est lue jusqu'à 8 Mio. Au-delà, la lecture échoue (la liste n'est jamais tronquée) et les runs déjà connus restent affichés.
- Pour un même identifiant de run, le dossier d'états et `awf serve` l'emportent sur l'opérateur.
- Un opérateur injoignable laisse les autres sources servir. Le dashboard signale la source indisponible seulement si toutes échouent.

## Erreurs de configuration

| Message | Cause |
|---|---|
| « The operator block needs an address » | `address` absent. |
| « The operator address must start with https:// » | Adresse en clair. |
| « The operator block needs a token_file » | `token_file` absent. |
| « A file named in operator could not be loaded » | Le fichier du jeton n'existe pas (créez-le avec le jeton de l'opérateur) ou le fichier `ca` n'est pas un PEM lisible. |
