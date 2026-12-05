package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/gplanchat/susan/internal/susancli/application"
	"github.com/gplanchat/susan/internal/susancli/domain"
)

// Failure is what a person or a script reads when a command fails: a stable code, what happened, what to do.
type Failure struct {
	Code  string `json:"code"`
	Title string `json:"title"`
	Hint  string `json:"hint"`
	Exit  int    `json:"-"`
}

// exitCodes is the table of design D7: every error exits with 2. Exit 1 comes only from watch; 3 and 4 are reserved
// to susan-flow.
var exitCodes = map[string]int{
	"usage": 2, "config_missing": 2, "config_invalid": 2, "config_insecure": 2, "insecure_endpoint": 2, "unreachable": 2,
	"operator_unreachable": 2, "unauthorized": 2, "project_unknown": 2, "input_invalid": 2, "run_unknown": 2, "run_terminal": 2,
	"item_unknown": 2, "item_ambiguous": 2, "item_mismatch": 2, "run_not_started": 2, "operator_unauthorized": 2,
	"solo_docker_missing": 2, "solo_not_running": 2, "solo_token_missing": 2,
	"stack_invalid": 2, "stack_unsupported": 2, "stack_config_invalid": 2,
}

// ExitFor gives the exit code of an error code; an unknown code reads as an unreachable dashboard.
func ExitFor(code string) int {
	if exit, ok := exitCodes[code]; ok {
		return exit
	}
	return exitCodes["unreachable"]
}

const unreachableHint = "Vérifiez l'adresse configurée et votre réseau, puis relancez la commande."

// Describe translates an error of the client; endpoint is the configured address, empty when it is not known. What it
// does not know becomes an unreachable dashboard, without the text of the error: no path, no trace, no input value.
func Describe(err error, endpoint string) Failure {
	var (
		usage    *UsageError
		missing  *ConfigMissingError
		file     *ConfigFileError
		open     *ConfigInsecureError
		invalid  *domain.InvalidEndpointError
		insecure *domain.InsecureEndpointError
		remote   *application.DashboardError
		notRun   *SoloNotRunningError
		noDocker *SoloDockerMissingError
		noToken  *SoloTokenMissingError
		check    *StackCheckError
		local    *domain.LocalStackError
	)
	switch {
	case errors.As(err, &check):
		if f, ok := describeStackCheck(check); ok {
			return f
		}
		return Describe(check.Err, endpoint)
	case errors.As(err, &local):
		return describeLocalStack(local)
	case errors.As(err, &remote):
		return describeRemote(remote, endpoint)
	case errors.As(err, &usage):
		title := usage.Message
		if title == "" {
			title = "La ligne de commande est incorrecte."
		}
		return failure("usage", title, "Lancez susan --help pour voir les commandes et leurs options.")
	case errors.As(err, &missing):
		return failure("config_missing", "Aucun tableau de bord n'est configuré.",
			"Démarrez l'édition Solo par docker compose up -d dans son dossier (par défaut ~/.susan), puis lancez susan solo login ; "+
				"pour la stack de développement du dépôt, susan solo login --project nexus-local. "+
				"Vous pouvez aussi renseigner SUSAN_ENDPOINT et SUSAN_TOKEN.")
	case errors.As(err, &open):
		return failure("config_insecure", "Le fichier de configuration de susan contient un jeton et il est accessible à d'autres utilisateurs.",
			"Lancez chmod 600 sur ce fichier, puis relancez la commande.")
	case errors.As(err, &file) && file.Path == "":
		return failure("config_invalid", "Le dossier de configuration de l'utilisateur est introuvable.",
			"Renseignez XDG_CONFIG_HOME ou HOME, puis relancez la commande.")
	case errors.As(err, &file):
		return failure("config_invalid", fmt.Sprintf("Le fichier de configuration de susan (%s) est illisible ou n'est pas un JSON valide.", file.Path),
			"Corrigez les clés endpoint et token de ce fichier, ou relancez susan solo login, qui le réécrit.")
	case errors.As(err, &invalid):
		return failure("config_invalid",
			"L'adresse du tableau de bord n'est pas une URL valide : https:// avec un nom d'hôte, ou http:// sur la boucle locale.",
			"Corrigez SUSAN_ENDPOINT ou la clé endpoint du fichier de configuration, ou relancez susan solo login.")
	case errors.As(err, &insecure):
		return failure("insecure_endpoint", fmt.Sprintf("L'adresse du tableau de bord (%s) utilise http:// hors de la boucle locale.", insecure.Host),
			"Utilisez une adresse https://. Le clair n'est accepté que vers localhost, 127.0.0.1 ou ::1.")
	case errors.As(err, &noDocker):
		return failure("solo_docker_missing", "La commande docker est introuvable.",
			"L'édition Solo demande Docker Compose : installez-le, puis relancez susan solo login.")
	case errors.As(err, &notRun):
		return failure("solo_not_running", fmt.Sprintf("Aucun conteneur dashboard du projet Compose « %s » ne tourne.", notRun.Project),
			"Démarrez l'édition Solo par docker compose up -d dans son dossier (par défaut ~/.susan), ou nommez son projet avec --project.")
	case errors.As(err, &noToken):
		return failure("solo_token_missing", "Le volume keys de l'édition Solo ne contient pas de jeton client.",
			"Relancez docker compose up -d dans le dossier de l'édition Solo (par défaut ~/.susan), puis susan solo login.")
	}
	if endpoint == "" {
		return failure("unreachable", "Le tableau de bord ne répond pas, ou la commande n'a pas pu aboutir.", unreachableHint)
	}
	return failure("unreachable", fmt.Sprintf("Le tableau de bord ne répond pas à %s, ou la commande n'a pas pu aboutir.", endpoint), unreachableHint)
}

func failure(code, title, hint string) Failure {
	return Failure{Code: code, Title: title, Hint: hint, Exit: ExitFor(code)}
}

// Write prints the failure: one JSON line of the error schema, or the title then the hint.
func (f Failure) Write(w io.Writer, asJSON bool) error {
	if asJSON {
		return json.NewEncoder(w).Encode(struct {
			Error Failure `json:"error"`
		}{f})
	}
	_, err := fmt.Fprintf(w, "%s\n%s\n", f.Title, f.Hint)
	return err
}

// describeRemote words the codes of the dashboard. Only the code and the fields of the error are used: the cause
// stays out.
func describeRemote(e *application.DashboardError, endpoint string) Failure {
	switch e.Code {
	case "unauthorized":
		return failure("unauthorized", "Le jeton client est absent ou ne correspond pas à celui du tableau de bord.",
			"Relancez susan solo login pour l'édition Solo, ou vérifiez SUSAN_TOKEN.")
	case "operator_unreachable":
		return failure("operator_unreachable", "Le tableau de bord a répondu, mais l'opérateur derrière lui ne répond pas.",
			"Vérifiez l'état de l'opérateur : pour l'édition Solo, docker compose ps dans son dossier (par défaut ~/.susan) ; "+
				"sur le cluster, signalez-le à la personne qui l'administre.")
	case "operator_unauthorized":
		return failure("operator_unauthorized", "Le tableau de bord n'a pas pu s'authentifier auprès de l'opérateur.",
			"Le jeton d'API de l'opérateur que lit le tableau de bord ne correspond plus. Redémarrez l'édition Solo par "+
				"docker compose restart dashboard dans son dossier (par défaut ~/.susan) : le tableau de bord relit ce jeton dans le volume keys. "+
				"Sur le cluster, signalez-le à la personne qui l'administre.")
	case "project_unknown":
		return failure("project_unknown", fmt.Sprintf("Le projet « %s » n'existe pas.", e.Subject),
			"Déclarez-le avec l'opérateur, ou vérifiez son nom avec susan list.")
	case "run_unknown":
		return failure("run_unknown", fmt.Sprintf("Le run « %s » n'existe pas.", e.Subject),
			"Vérifiez son identifiant avec susan list.")
	case "run_terminal":
		return failure("run_terminal", fmt.Sprintf("Le run « %s » est déjà terminé.", e.Subject),
			"Un run terminé ne s'annule pas : lisez son état avec susan get.")
	case "input_invalid":
		return failure("input_invalid", "Le workflow a refusé une entrée.",
			"Les noms d'entrée ne contiennent que des lettres, des chiffres, - _ et . ; vérifiez-les, puis relancez la commande.")
	case "item_unknown":
		return failure("item_unknown", fmt.Sprintf("L'item « %s » n'existe pas.", e.Subject),
			"Vérifiez son identifiant dans la page des items du tableau de bord.")
	case "item_ambiguous":
		return failure("item_ambiguous",
			fmt.Sprintf("Plusieurs items de ce projet portent le change « %s » : %s.", e.Change, strings.Join(e.Items, ", ")),
			"Choisissez l'un d'eux avec --item.")
	case "item_mismatch":
		return failure("item_mismatch",
			fmt.Sprintf("L'item « %s » appartient à un autre projet ou porte un autre change que la commande de run.", e.Subject),
			"Retirez --item pour que le tableau de bord retrouve ou crée l'item du change, ou nommez un item de ce projet et de ce change.")
	case "run_not_started":
		title, hint := "L'opérateur n'a pas démarré le run.",
			"La page des runs du tableau de bord montre le motif ou l'erreur ; corrigez-le, puis relancez la commande."
		if e.Refusal != nil {
			title = "L'opérateur a rendu un refus pour la commande de run. " + e.Refusal.Title
			if e.Refusal.Hint != "" {
				hint = e.Refusal.Hint
			}
		}
		return failure("run_not_started", title, hint)
	case "stack_unsupported":
		return failure("stack_unsupported", "L'opérateur derrière ce tableau de bord ne lance pas de stack.",
			"Visez un tableau de bord dont l'opérateur est configuré pour les stacks, avec SUSAN_ENDPOINT ou susan solo login.")
	case "stack_invalid":
		hint := "Vérifiez les fichiers de runtime.files et runtime.include, puis relancez la commande."
		if e.File != "" {
			hint = fmt.Sprintf("Vérifiez le fichier « %s » de runtime.files ou runtime.include, puis relancez la commande.", e.File)
		}
		return failure("stack_invalid", "Les fichiers de la stack ne sont pas valables pour l'opérateur.", hint)
	}
	if endpoint == "" {
		return failure("unreachable", "Le tableau de bord n'a pas répondu.", unreachableHint)
	}
	return failure("unreachable", fmt.Sprintf("Le tableau de bord n'a pas répondu à %s.", endpoint), unreachableHint)
}

// describeStackCheck words the two operator errors that only the stack dry run can explain: a Compose file that does
// not load, and a body too large for the operator. Any other error keeps its usual translation.
func describeStackCheck(e *StackCheckError) (Failure, bool) {
	var remote *application.DashboardError
	if !errors.As(e.Err, &remote) {
		return Failure{}, false
	}
	switch {
	case remote.Code == "stack_invalid" && remote.Problem == "":
		return failure("stack_invalid", "Compose ne charge pas les fichiers de la stack.",
			"Lancez docker compose -f "+strings.Join(e.Compose, " -f ")+" config dans le dossier pour voir l'erreur."), true
	case remote.Code == "input_invalid":
		return failure("input_invalid", "Les fichiers de la stack dépassent la taille qu'accepte l'opérateur une fois encodés.",
			"Retirez de runtime.include les fichiers dont le run n'a pas besoin."), true
	}
	return Failure{}, false
}

// describeLocalStack words a local stack that cannot be read. The chained cause stays out.
func describeLocalStack(e *domain.LocalStackError) Failure {
	title, hint := "", ""
	switch e.Problem {
	case domain.NoFactoryFile:
		title, hint = "Le dossier n'a pas de fichier .awf/factory.json.",
			"Lancez la commande à la racine du projet, ou indiquez ce dossier avec --dir."
	case domain.Unreadable:
		if e.Dir != "" {
			title, hint = fmt.Sprintf("Le dossier « %s » ne s'ouvre pas.", e.Dir),
				"Vérifiez le chemin donné à --dir et votre droit de lire ce dossier."
		} else {
			title, hint = fmt.Sprintf("« %s » ne se lit pas.", e.File),
				"Vérifiez que vous avez le droit de lire ce fichier."
		}
	case domain.InvalidJSON:
		title, hint = "Le fichier .awf/factory.json n'est pas un document JSON valable.",
			"Corrigez sa syntaxe ; python3 -m json.tool .awf/factory.json indique la ligne fautive."
	case domain.NoRuntime:
		title, hint = "Le fichier .awf/factory.json n'a pas de section runtime.",
			"Ajoutez une section runtime qui liste vos fichiers Compose dans runtime.files."
	case domain.ImageWithoutFiles:
		title, hint = "La section runtime déclare une image de travail sans fichier Compose.",
			"Ajoutez vos fichiers Compose à runtime.files, ou retirez runtime.image."
	case domain.MissingFile:
		title, hint = fmt.Sprintf("Le fichier « %s » listé dans runtime n'existe pas dans le dossier.", e.File),
			"Ajoutez le fichier, ou retirez-le de runtime.files ou runtime.include."
	case domain.UnsafeName:
		title, hint = fmt.Sprintf("Le fichier « %s » listé dans runtime sort du dossier du projet.", e.File),
			"Utilisez un chemin relatif au dossier, sans « .. », et un fichier plutôt qu'un lien vers l'extérieur."
	}
	return failure("stack_config_invalid", title, hint)
}
