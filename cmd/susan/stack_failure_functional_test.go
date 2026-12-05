package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/gplanchat/susan/internal/susancli/application"
	"github.com/gplanchat/susan/internal/susancli/domain"
)

// Scenario: Opérateur sans stack.
func TestStackUnsupportedSaysTheOperatorRunsNoStack(t *testing.T) {
	f := Describe(&application.DashboardError{Code: "stack_unsupported", Err: errors.New("operator says no")}, "")
	want := failureWant{"stack_unsupported", "L'opérateur derrière ce tableau de bord ne lance pas de stack.",
		"Visez un tableau de bord dont l'opérateur est configuré pour les stacks, avec SUSAN_ENDPOINT ou susan solo login.", 2}
	want.check(t, f)
}

func TestStackInvalidWithProblemAndFileNamesTheFile(t *testing.T) {
	f := Describe(&application.DashboardError{Code: "stack_invalid", Problem: "missing-file", File: "compose.yaml"}, "")
	want := failureWant{"stack_invalid", "Les fichiers de la stack ne sont pas valables pour l'opérateur.",
		"Vérifiez le fichier « compose.yaml » de runtime.files ou runtime.include, puis relancez la commande.", 2}
	want.check(t, f)
}

func TestStackInvalidWithProblemWithoutFileNamesNoFile(t *testing.T) {
	f := Describe(&application.DashboardError{Code: "stack_invalid", Problem: "no-compose-file"}, "")
	want := failureWant{"stack_invalid", "Les fichiers de la stack ne sont pas valables pour l'opérateur.",
		"Vérifiez les fichiers de runtime.files et runtime.include, puis relancez la commande.", 2}
	want.check(t, f)
}

// Scenario: Compose qui ne se charge pas.
func TestComposeThatDoesNotLoadGivesTheComposeCommand(t *testing.T) {
	f := Describe(&StackCheckError{Compose: []string{"a.yaml", "b.yaml"},
		Err: &application.DashboardError{Code: "stack_invalid", Err: errors.New("yaml: line 3: mapping values")}}, "")
	want := failureWant{"stack_invalid", "Compose ne charge pas les fichiers de la stack.",
		"Lancez docker compose -f a.yaml -f b.yaml config dans le dossier pour voir l'erreur.", 2}
	want.check(t, f)
}

func TestStackTooLargeForTheOperatorBody(t *testing.T) {
	f := Describe(&StackCheckError{Compose: []string{"compose.yaml"},
		Err: &application.DashboardError{Code: "input_invalid"}}, "")
	want := failureWant{"input_invalid", "Les fichiers de la stack dépassent la taille qu'accepte l'opérateur une fois encodés.",
		"Retirez de runtime.include les fichiers dont le run n'a pas besoin.", 2}
	want.check(t, f)
}

func TestStackCheckOfAnUnknownProjectKeepsItsTranslation(t *testing.T) {
	inner := &application.DashboardError{Code: "project_unknown", Subject: "demo"}
	got := Describe(&StackCheckError{Compose: []string{"compose.yaml"}, Err: inner}, "")
	if want := Describe(inner, ""); got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestEveryLocalStackProblemIsAStackConfigFailure(t *testing.T) {
	cases := []struct {
		name  string
		err   *domain.LocalStackError
		title string
		hint  string
	}{
		{"no factory file", &domain.LocalStackError{Problem: domain.NoFactoryFile},
			"Le dossier n'a pas de fichier .awf/factory.json.",
			"Lancez la commande à la racine du projet, ou indiquez ce dossier avec --dir."},
		{"unreadable folder", &domain.LocalStackError{Problem: domain.Unreadable, Dir: "../ailleurs", Err: errors.New("open ../ailleurs: permission denied")},
			"Le dossier « ../ailleurs » ne s'ouvre pas.",
			"Vérifiez le chemin donné à --dir et votre droit de lire ce dossier."},
		{"unreadable file", &domain.LocalStackError{Problem: domain.Unreadable, File: "compose.yaml", Err: errors.New("read compose.yaml: permission denied")},
			"« compose.yaml » ne se lit pas.",
			"Vérifiez que vous avez le droit de lire ce fichier."},
		{"invalid JSON", &domain.LocalStackError{Problem: domain.InvalidJSON, Err: errors.New("invalid character '}' looking for beginning of value")},
			"Le fichier .awf/factory.json n'est pas un document JSON valable.",
			"Corrigez sa syntaxe ; python3 -m json.tool .awf/factory.json indique la ligne fautive."},
		{"no runtime", &domain.LocalStackError{Problem: domain.NoRuntime},
			"Le fichier .awf/factory.json n'a pas de section runtime.",
			"Ajoutez une section runtime qui liste vos fichiers Compose dans runtime.files."},
		{"image without files", &domain.LocalStackError{Problem: domain.ImageWithoutFiles},
			"La section runtime déclare une image de travail sans fichier Compose.",
			"Ajoutez vos fichiers Compose à runtime.files, ou retirez runtime.image."},
		{"missing file", &domain.LocalStackError{Problem: domain.MissingFile, File: "compose.override.yaml"},
			"Le fichier « compose.override.yaml » listé dans runtime n'existe pas dans le dossier.",
			"Ajoutez le fichier, ou retirez-le de runtime.files ou runtime.include."},
		{"unsafe name", &domain.LocalStackError{Problem: domain.UnsafeName, File: "../secret.yaml"},
			"Le fichier « ../secret.yaml » listé dans runtime sort du dossier du projet.",
			"Utilisez un chemin relatif au dossier, sans « .. », et un fichier plutôt qu'un lien vers l'extérieur."},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			failureWant{"stack_config_invalid", c.title, c.hint, 2}.check(t, Describe(c.err, ""))
		})
	}
}

func TestStackFailuresCarryNoCause(t *testing.T) {
	const secret = "/var/lib/operator/tmp/stack-123/compose.yaml: yaml line 3"
	cause := errors.New(secret)
	for _, err := range []error{
		&application.DashboardError{Code: "stack_unsupported", Err: cause},
		&application.DashboardError{Code: "stack_invalid", Problem: "too-large", Err: cause},
		&StackCheckError{Compose: []string{"compose.yaml"}, Err: &application.DashboardError{Code: "stack_invalid", Err: cause}},
		&StackCheckError{Compose: []string{"compose.yaml"}, Err: &application.DashboardError{Code: "input_invalid", Err: cause}},
		&domain.LocalStackError{Problem: domain.Unreadable, File: "compose.yaml", Err: cause},
		&domain.LocalStackError{Problem: domain.InvalidJSON, Err: cause},
	} {
		f := Describe(err, "")
		if f.Code == "unreachable" {
			t.Errorf("%T: not translated: %+v", err, f)
		}
		if text := f.Title + f.Hint; strings.Contains(text, "/var/lib/operator") || strings.Contains(text, "yaml line 3") {
			t.Errorf("%T: cause leaked: %q", err, text)
		}
	}
}

type failureWant struct {
	code, title, hint string
	exit              int
}

func (w failureWant) check(t *testing.T, f Failure) {
	t.Helper()
	if f.Code != w.code || f.Title != w.title || f.Hint != w.hint || f.Exit != w.exit {
		t.Fatalf("got %+v\nwant code %s, title %q, hint %q, exit %d", f, w.code, w.title, w.hint, w.exit)
	}
}
