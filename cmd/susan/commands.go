package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/gplanchat/susan/internal/susancli/application"
	"github.com/gplanchat/susan/internal/susancli/domain"
)

// Deps are what the commands need from the outside. Open builds the operator client; it fails when the configuration
// does, and it is called only once the command line is valid.
type Deps struct {
	Open           func() (Session, error)
	Requester      func() string // the name of the system user; empty when the system does not give it
	Stdout, Stderr io.Writer
	Now            func() time.Time // the clock of --since 24h; time.Now when nil
	// ConfigDir gives the user configuration directory that solo login writes susan/config.json into.
	ConfigDir func() (string, error)
	// SoloToken reads the client token of the Solo edition run by the Compose project.
	SoloToken func(ctx context.Context, project string) ([]byte, error)
	Stacks    application.StackSource // reads the local stack of stack check
}

const help = `susan demande, liste, suit et annule des runs auprès de l'opérateur.

  susan submit --project P --workflow W [--item I] [--input nom=valeur]...   demande un run
  susan list [--project P] [--state S]                                       liste les runs
  susan get RUN                                                              lit l'état d'un run
  susan cancel RUN                                                           annule un run
  susan watch RUN                                                            suit un run jusqu'à son état terminal
  susan usage --project P [--since 24h|DATE] [--until DATE]                  totalise les jetons par modèle
  susan solo login [--endpoint URL] [--project NOM]                          écrit la configuration de l'édition Solo
  susan stack check --project P [--dir D]                                    vérifie la stack d'un dossier sans lancer de run

Chaque commande accepte --output json. watch rend 0 pour un run completed, 1 pour failed, cancelled ou lost. L'adresse de l'opérateur vient de SUSAN_ENDPOINT, le jeton de SUSAN_TOKEN.
`

// Session is the dashboard client and the address it was built for, which the failure texts cite.
type Session struct {
	Dashboard application.Dashboard
	Endpoint  string
}

// Execute runs one command line and returns the exit code of docs/susan.md.
func Execute(ctx context.Context, args []string, d Deps) int {
	asJSON := wantsJSON(args)
	endpoint := "" // known once Open succeeds
	fail := func(err error) int {
		f := Describe(err, endpoint)
		if werr := f.Write(d.Stderr, asJSON); werr != nil {
			return ExitFor("unreachable")
		}
		return f.Exit
	}
	if len(args) == 0 {
		return fail(&UsageError{Message: "Aucune commande n'est donnée."})
	}
	if args[0] == "--help" || args[0] == "-h" || args[0] == "help" {
		_, _ = io.WriteString(d.Stdout, help)
		return 0
	}
	if args[0] == "solo" {
		err := soloLogin(ctx, args[1:], d)
		if errors.Is(err, flag.ErrHelp) {
			_, _ = io.WriteString(d.Stdout, soloHelp)
			return 0
		}
		if err != nil {
			return fail(err)
		}
		return 0
	}
	now := d.Now
	if now == nil {
		now = time.Now
	}
	requester := d.Requester
	if requester == nil {
		requester = func() string { return "" }
	}
	cmd, err := parseCommand(args[0], args[1:], now, requester, d.Stacks)
	if errors.Is(err, flag.ErrHelp) {
		_, _ = io.WriteString(d.Stdout, help)
		return 0
	}
	if err != nil {
		return fail(err)
	}
	session, err := d.Open()
	if err != nil {
		return fail(err)
	}
	endpoint = session.Endpoint
	if err := cmd(ctx, session.Dashboard, d.Stdout); err != nil {
		var (
			ended   *RunEndedError
			refused *StackRefusedError
		)
		if errors.As(err, &ended) || errors.As(err, &refused) {
			return 1 // the output printed already says how the run ended or why the stack is refused
		}
		return fail(err)
	}
	return 0
}

type command func(ctx context.Context, op application.Dashboard, out io.Writer) error

// wantsJSON reads --output json before the command line is parsed, so that even a usage error comes out as JSON.
func wantsJSON(args []string) bool {
	for i, a := range args {
		if a == "--output=json" || (a == "--output" && i+1 < len(args) && args[i+1] == "json") {
			return true
		}
	}
	return false
}

// inputs collects the repeated --input name=value options. Its errors never carry a value.
type inputs map[string]string

func (inputs) String() string { return "" }
func (i inputs) Set(v string) error {
	name, value, ok := strings.Cut(v, "=")
	if !ok || name == "" {
		return &UsageError{Message: "Une entrée s'écrit --input nom=valeur."}
	}
	if _, dup := i[name]; dup {
		return &UsageError{Message: fmt.Sprintf("L'entrée « %s » est donnée deux fois.", name)}
	}
	i[name] = value
	return nil
}

func parseCommand(name string, args []string, now func() time.Time, requester func() string, stacks application.StackSource) (command, error) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	output := fs.String("output", "text", "")
	var (
		project, workflow, item, state, since, until string
		dir                                          string
		in                                           = inputs{}
		positional                                   int
	)
	switch name {
	case "submit":
		fs.StringVar(&project, "project", "", "")
		fs.StringVar(&workflow, "workflow", "", "")
		fs.StringVar(&item, "item", "", "")
		fs.Var(in, "input", "")
	case "list":
		fs.StringVar(&project, "project", "", "")
		fs.StringVar(&state, "state", "", "")
	case "usage":
		fs.StringVar(&project, "project", "", "")
		fs.StringVar(&since, "since", "", "")
		fs.StringVar(&until, "until", "", "")
	case "stack":
		if len(args) == 0 || args[0] != "check" {
			return nil, &UsageError{Message: "La commande stack s'écrit susan stack check --project P."}
		}
		args = args[1:]
		fs.StringVar(&project, "project", "", "")
		fs.StringVar(&dir, "dir", ".", "")
	case "get", "cancel", "watch":
		positional = 1
	default:
		return nil, &UsageError{Message: "Cette commande n'existe pas."}
	}
	rest, err := parseInterspersed(fs, args)
	if err != nil {
		return nil, err
	}
	if len(rest) != positional {
		return nil, &UsageError{Message: "Le nombre d'arguments est incorrect."}
	}
	if *output != "text" && *output != "json" {
		return nil, &UsageError{Message: "L'option --output vaut text ou json."}
	}
	asJSON := *output == "json"

	switch name {
	case "submit":
		if project == "" || workflow == "" {
			return nil, &UsageError{Message: "Les options --project et --workflow sont obligatoires."}
		}
		s := application.Submission{Project: project, Workflow: workflow, Item: item}
		if len(in) > 0 {
			s.Inputs = in
		}
		return func(ctx context.Context, op application.Dashboard, out io.Writer) error {
			s.Requester = requester()
			submitted, err := op.Submit(ctx, s)
			if err != nil {
				return err
			}
			if asJSON {
				return json.NewEncoder(out).Encode(struct {
					Run         domain.Run `json:"run"`
					Item        string     `json:"item"`
					ItemCreated bool       `json:"item_created"`
				}{submitted.Run, submitted.Item, submitted.ItemCreated})
			}
			created := ""
			if submitted.ItemCreated {
				created = " (créé)"
			}
			if err := printRun(out, submitted.Run, nil, false); err != nil {
				return err
			}
			_, err = fmt.Fprintf(out, "Item : %s%s\n", submitted.Item, created)
			return err
		}, nil
	case "watch":
		return func(ctx context.Context, op application.Dashboard, out io.Writer) error {
			var last domain.State
			err := op.Follow(ctx, rest[0], func(ev domain.Event) error {
				last = ev.State
				return printEvent(out, ev, asJSON)
			})
			if err != nil {
				return err
			}
			if last != domain.Completed {
				return &RunEndedError{State: last}
			}
			return nil
		}, nil
	case "usage":
		if project == "" {
			return nil, &UsageError{Message: "L'option --project est obligatoire."}
		}
		q, err := usageQuery(project, since, until, now())
		if err != nil {
			return nil, err
		}
		return func(ctx context.Context, op application.Dashboard, out io.Writer) error {
			u, err := op.Usage(ctx, q)
			if err != nil {
				return err
			}
			if asJSON {
				return json.NewEncoder(out).Encode(u)
			}
			_, err = fmt.Fprintf(out, "%s  du %s au %s\n", u.Project, u.Since.UTC().Format(time.RFC3339), u.Until.UTC().Format(time.RFC3339))
			for _, g := range u.Groups {
				if err == nil {
					_, err = fmt.Fprintf(out, "%s  %d runs  %s\n", g.Model, g.Runs, tokens(g.Tokens))
				}
			}
			return err
		}, nil
	case "stack":
		if project == "" {
			return nil, &UsageError{Message: "L'option --project est obligatoire."}
		}
		local, err := stacks.Read(dir)
		if err != nil {
			return nil, err
		}
		return func(ctx context.Context, op application.Dashboard, out io.Writer) error {
			report, err := op.CheckStack(ctx, domain.StackCheck{Project: project, Stack: local})
			if err != nil {
				return &StackCheckError{Compose: local.Compose, Err: err}
			}
			if err := printStackReport(out, report, asJSON); err != nil {
				return err
			}
			if report.Verdict == "refused" {
				return &StackRefusedError{}
			}
			return nil
		}, nil
	case "get":
		return func(ctx context.Context, op application.Dashboard, out io.Writer) error {
			run, err := op.Get(ctx, rest[0])
			return printRun(out, run, err, asJSON)
		}, nil
	case "cancel":
		return func(ctx context.Context, op application.Dashboard, out io.Writer) error {
			run, err := op.Cancel(ctx, rest[0])
			return printRun(out, run, err, asJSON)
		}, nil
	}
	return func(ctx context.Context, op application.Dashboard, out io.Writer) error {
		runs, err := op.List(ctx, application.ListFilter{Project: project, State: state})
		if err != nil {
			return err
		}
		if runs == nil {
			runs = []domain.Run{}
		}
		if asJSON {
			return json.NewEncoder(out).Encode(struct {
				Runs []domain.Run `json:"runs"`
			}{runs})
		}
		if len(runs) == 0 {
			_, err = fmt.Fprintln(out, "Aucun run.")
			return err
		}
		for _, r := range runs {
			if _, err := fmt.Fprintln(out, line(r)); err != nil {
				return err
			}
		}
		return nil
	}, nil
}

// parseInterspersed accepts options before and after the arguments (susan get RUN --output json). A flag error
// becomes a UsageError with a fixed message: the flag package would echo the offending value.
func parseInterspersed(fs *flag.FlagSet, args []string) ([]string, error) {
	var positional []string
	for {
		if err := fs.Parse(args); err != nil {
			var usage *UsageError
			if errors.Is(err, flag.ErrHelp) || errors.As(err, &usage) {
				return nil, err
			}
			return nil, &UsageError{Message: "Une option est inconnue ou n'a pas de valeur."}
		}
		rest := fs.Args()
		if len(rest) == 0 {
			return positional, nil
		}
		positional, args = append(positional, rest[0]), rest[1:]
	}
}

func printRun(out io.Writer, run domain.Run, err error, asJSON bool) error {
	if err != nil {
		return err
	}
	if asJSON {
		return json.NewEncoder(out).Encode(run)
	}
	_, err = fmt.Fprintf(out, "%s\njetons : %s\n", line(run), tokens(run.Usage))
	return err
}

func line(r domain.Run) string {
	state := string(r.State)
	switch {
	case r.QueuePosition != nil:
		state += fmt.Sprintf(" (position %d)", *r.QueuePosition)
	case r.ExitCode != nil:
		state += fmt.Sprintf(" (code de sortie %d)", *r.ExitCode)
	}
	return fmt.Sprintf("%s  %s  %s  %s", r.ID, state, r.Project, r.Workflow)
}

func tokens(t domain.Tokens) string {
	if t.Breakdown == nil {
		return fmt.Sprintf("%d (répartition inconnue)", t.Total)
	}
	return fmt.Sprintf("%d (entrée %d, sortie %d, cache %d)", t.Total, t.Breakdown.Input, t.Breakdown.Output, t.Breakdown.Cache)
}

// printStackReport prints the report of a dry run: the answer of the operator as JSON, or the readable lines of D5.
func printStackReport(out io.Writer, report domain.StackReport, asJSON bool) error {
	if asJSON {
		return json.NewEncoder(out).Encode(report)
	}
	verdict := "Stack acceptée"
	if report.Verdict == "refused" {
		verdict = "Stack refusée"
	}
	var b strings.Builder
	b.WriteString(verdict + "\nVérifié sur le dossier local ; le run lira le commit de la forge.\n")
	for _, w := range report.Warnings {
		service := w.Service
		if service == "" {
			service = "-"
		}
		b.WriteString(w.Severity + "  " + service + "  " + w.Feature + "  " + w.Reason)
		if w.Detail != "" {
			b.WriteString("  (" + w.Detail + ")")
		}
		b.WriteString("\n")
	}
	_, err := io.WriteString(out, b.String())
	return err
}

func printEvent(out io.Writer, ev domain.Event, asJSON bool) error {
	if asJSON {
		return json.NewEncoder(out).Encode(ev)
	}
	text := fmt.Sprintf("%s  %s  %s", ev.At.UTC().Format(time.RFC3339), ev.RunID, ev.State)
	if ev.Step != "" {
		text += "  " + ev.Step
	}
	if ev.ExitCode != nil {
		text += fmt.Sprintf("  (code de sortie %d)", *ev.ExitCode)
	}
	_, err := fmt.Fprintln(out, text)
	return err
}

// usageQuery reads --since as a duration (24h, counted back from --until or now) or as an RFC 3339 date.
func usageQuery(project, since, until string, now time.Time) (application.UsageQuery, error) {
	q := application.UsageQuery{Project: project}
	bad := &UsageError{Message: "Les options --since et --until valent une date RFC 3339 (2026-10-14T09:00:00Z) ; --since accepte aussi une durée (24h)."}
	if until != "" {
		t, err := time.Parse(time.RFC3339, until)
		if err != nil {
			return q, bad
		}
		q.Until = t
	}
	if since == "" {
		return q, nil
	}
	if d, err := time.ParseDuration(since); err == nil {
		if q.Until.IsZero() {
			q.Until = now
		}
		q.Since = q.Until.Add(-d)
		return q, nil
	}
	t, err := time.Parse(time.RFC3339, since)
	if err != nil {
		return q, bad
	}
	q.Since = t
	return q, nil
}
