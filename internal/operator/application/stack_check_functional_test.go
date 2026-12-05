package application_test

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/infrastructure/compose"
)

// dryRun is an operator with the real Compose converter, in-memory stores and the ports a test sets in deps.
type dryRun struct {
	*rig
	stacks *memStacks
	ids    *seqIDs
}

func newDryRun(edit func(d *application.Deps)) *dryRun {
	r := &dryRun{rig: newRig(2, 2), stacks: &memStacks{records: map[domain.RunID]application.StackRecord{}}, ids: &seqIDs{}}
	d := application.Deps{
		Runs: r.repo, Projects: fakeProjects{"p": true}, Executor: r.exec, Vault: r.vault,
		Stacks: r.stacks, Converter: compose.NewStackConverter(), Credentials: fakeCredentials{},
		Usage: r.usage, Channel: r.channel, Requests: r.requests, States: r.states, Reports: r.reports, Rejections: r.rejects,
		IDs: r.ids, Clock: r.clock.Now,
	}
	if edit != nil {
		edit(&d)
	}
	r.op = application.New(application.Config{
		Limits: domain.Limits{Global: 2, DefaultPerProject: 2}, HeartbeatInterval: 10 * time.Second, LostAfterIntervals: 3,
		Logger: slog.New(slog.DiscardHandler),
	}, d)
	return r
}

// composeStack is a stack of one file, without repository, as the dry run receives it.
func composeStack(body string) domain.Stack {
	return domain.Stack{Compose: []string{"compose.yaml"}, Files: map[string]string{"compose.yaml": body}}
}

const (
	plainService      = "services:\n  api:\n    image: nginx\n    user: '1000'\n"
	privilegedService = "services:\n  api:\n    image: nginx\n    user: '1000'\n    privileged: true\n"
	publishedService  = "services:\n  api:\n    image: nginx\n    user: '1000'\n    ports: ['8080:80']\n"
	builtService      = "services:\n  tools:\n    build: .\n    image: tools:dev\n    user: '1000'\n"
	agentImage        = "localhost:32000/p/runner-php:1"
	runtimeImage      = domain.Feature("runtime.image")
)

func (r *dryRun) check(t *testing.T, stack domain.Stack) application.StackReport {
	t.Helper()
	report, err := r.op.CheckStack(context.Background(), "p", stack)
	if err != nil {
		t.Fatalf("CheckStack: %v", err)
	}
	return report
}

func findingOf(report application.StackReport, feature domain.Feature) (domain.Warning, bool) {
	for _, w := range report.Warnings {
		if w.Feature == feature {
			return w, true
		}
	}
	return domain.Warning{}, false
}

// Scénario « Stack refusée ».
func TestADryRunOfAPrivilegedServiceIsRefusedWithTheErrorFinding(t *testing.T) {
	report := newDryRun(nil).check(t, composeStack(privilegedService))

	if report.Verdict != application.VerdictRefused {
		t.Errorf("verdict = %q, want refused", report.Verdict)
	}
	w, ok := findingOf(report, domain.FeaturePrivileged)
	if !ok || w.Severity != domain.ErrorSeverity || w.Service != "api" {
		t.Errorf("warnings = %+v, want an error for privileged that names api", report.Warnings)
	}
}

// Scénario « Avertissements seuls ».
func TestADryRunOfAPublishedPortIsAcceptedWithItsWarning(t *testing.T) {
	report := newDryRun(nil).check(t, composeStack(publishedService))

	if report.Verdict != application.VerdictAccepted {
		t.Errorf("verdict = %q, want accepted", report.Verdict)
	}
	w, ok := findingOf(report, domain.FeaturePublishedPort)
	if !ok || w.Severity != domain.WarningSeverity || w.Service != "api" {
		t.Errorf("warnings = %+v, want the ports.published warning that names api", report.Warnings)
	}
}

// Scénario « Image de travail absente du registre ».
func TestADryRunWithAMissingAgentImageIsRefusedWithARuntimeImageFinding(t *testing.T) {
	r := newDryRun(func(d *application.Deps) { d.Images = &fakeImages{} })
	stack := composeStack(plainService)
	stack.Image = agentImage

	report := r.check(t, stack)

	if report.Verdict != application.VerdictRefused {
		t.Errorf("verdict = %q, want refused", report.Verdict)
	}
	want := domain.Warning{Severity: domain.ErrorSeverity, Service: "", Feature: runtimeImage,
		Reason: "image " + agentImage + " is not found by the engine of the operator"}
	if w, ok := findingOf(report, runtimeImage); !ok || w != want {
		t.Errorf("warnings = %+v, want %+v", report.Warnings, want)
	}
}

// Scénario « Image de travail d'un autre registre ».
func TestADryRunWithAnAgentImageOfAnotherRegistryIsRefusedWithARuntimeImageFinding(t *testing.T) {
	ref := "docker.io/library/php:8.4"
	r := newDryRun(func(d *application.Deps) {
		d.Images = &fakeImages{err: &application.ImageOutsideRegistryError{Image: ref, Registry: "localhost:32000"}}
	})
	stack := composeStack(plainService)
	stack.Image = ref

	report := r.check(t, stack)

	if report.Verdict != application.VerdictRefused {
		t.Errorf("verdict = %q, want refused", report.Verdict)
	}
	want := domain.Warning{Severity: domain.ErrorSeverity, Service: "", Feature: runtimeImage,
		Reason: "image " + ref + " names another registry than the one of the cluster"}
	if w, ok := findingOf(report, runtimeImage); !ok || w != want {
		t.Errorf("warnings = %+v, want %+v", report.Warnings, want)
	}
}

func TestADryRunWhoseImageCheckFailsGivesADependencyErrorAndNoReport(t *testing.T) {
	r := newDryRun(func(d *application.Deps) { d.Images = &fakeImages{err: errors.New("connection refused")} })
	stack := composeStack(plainService)
	stack.Image = agentImage

	_, err := r.op.CheckStack(context.Background(), "p", stack)

	var dependency *application.DependencyError
	if !errors.As(err, &dependency) {
		t.Fatalf("err = %v, want a DependencyError", err)
	}
}

func TestADryRunWithoutImagesPortGivesNoRuntimeImageFinding(t *testing.T) {
	stack := composeStack(plainService)
	stack.Image = agentImage

	report := newDryRun(nil).check(t, stack)

	if _, ok := findingOf(report, runtimeImage); ok {
		t.Errorf("warnings = %+v, want no runtime.image finding without an Images port", report.Warnings)
	}
	if report.Verdict != application.VerdictAccepted {
		t.Errorf("verdict = %q, want accepted", report.Verdict)
	}
}

func TestADryRunAsksTheEngineForTheAgentImageOnlyNotForABuiltService(t *testing.T) {
	images := &fakeImages{present: map[string]bool{agentImage: true}}
	r := newDryRun(func(d *application.Deps) { d.Images = images })
	stack := composeStack(builtService)
	stack.Image = agentImage

	report := r.check(t, stack)

	if len(images.asked) != 1 || images.asked[0] != agentImage {
		t.Errorf("asked = %v, want only the agent image %s", images.asked, agentImage)
	}
	if _, ok := findingOf(report, domain.FeatureBuild); !ok {
		t.Errorf("warnings = %+v, want the build finding of the converter kept", report.Warnings)
	}
}

func TestADryRunForAnUnknownProjectGivesUnknownProjectError(t *testing.T) {
	_, err := newDryRun(nil).op.CheckStack(context.Background(), "x", composeStack(plainService))

	var unknown *application.UnknownProjectError
	if !errors.As(err, &unknown) || unknown.Project != "x" {
		t.Fatalf("err = %v, want UnknownProjectError for x", err)
	}
}

func TestADryRunWithoutConverterGivesStackUnsupportedError(t *testing.T) {
	r := newDryRun(func(d *application.Deps) { d.Converter = nil })

	_, err := r.op.CheckStack(context.Background(), "p", composeStack(plainService))

	var unsupported *application.StackUnsupportedError
	if !errors.As(err, &unsupported) {
		t.Fatalf("err = %v, want StackUnsupportedError", err)
	}
}

func TestADryRunIgnoresAMissingStackStoreAndMissingCredentials(t *testing.T) {
	r := newDryRun(func(d *application.Deps) { d.Stacks = nil; d.Credentials = nil })

	report := r.check(t, composeStack(publishedService))

	if report.Verdict != application.VerdictAccepted {
		t.Errorf("verdict = %q, want accepted", report.Verdict)
	}
	if _, ok := findingOf(report, domain.FeaturePublishedPort); !ok {
		t.Errorf("warnings = %+v, want the ports.published warning", report.Warnings)
	}
}

// Scénario « Aucun run après l'essai ».
func TestADryRunStoresNothingAndTakesNoRunID(t *testing.T) {
	for name, body := range map[string]string{"accepted": publishedService, "refused": privilegedService} {
		t.Run(name, func(t *testing.T) {
			r := newDryRun(nil)

			report := r.check(t, composeStack(body))

			if string(report.Verdict) != name {
				t.Errorf("verdict = %q, want %s", report.Verdict, name)
			}
			if len(r.vault.ops) != 0 {
				t.Errorf("vault calls = %v, want none", r.vault.ops)
			}
			if len(r.stacks.records) != 0 {
				t.Errorf("stacks = %v, want none", r.stacks.records)
			}
			if runs, _ := r.repo.All(context.Background()); len(runs) != 0 {
				t.Errorf("runs = %d, want none", len(runs))
			}
			if r.ids.n != 0 {
				t.Errorf("%d run IDs taken, want none", r.ids.n)
			}
		})
	}
}

// Request keeps its rejections with the real converter: the dry run does not change it.
func TestARequestStillRejectsAPrivilegedStack(t *testing.T) {
	r := newDryRun(nil)
	stack := composeStack(privilegedService)
	stack.Repository = domain.Repository{URL: "https://forge.test/p.git", Ref: "ab12cd3"}

	_, err := requestWith(r.rig, &stack)

	var refused *application.StackRefusedError
	if !errors.As(err, &refused) || len(refused.Warnings) != 1 || refused.Warnings[0].Service != "api" {
		t.Fatalf("err = %v, want StackRefusedError naming api", err)
	}
}

func TestARequestStillRejectsAStackWithoutRepository(t *testing.T) {
	stack := composeStack(plainService)

	_, err := requestWith(newDryRun(nil).rig, &stack)

	var invalid *domain.InvalidStackError
	if !errors.As(err, &invalid) || invalid.Problem != domain.NoRepository {
		t.Fatalf("err = %v, want InvalidStackError NoRepository", err)
	}
}

func TestARequestStillRejectsAMissingAgentImage(t *testing.T) {
	r := newDryRun(func(d *application.Deps) { d.Images = &fakeImages{} })
	stack := composeStack(plainService)
	stack.Repository = domain.Repository{URL: "https://forge.test/p.git", Ref: "ab12cd3"}
	stack.Image = agentImage

	_, err := requestWith(r.rig, &stack)

	var missing *application.ImageMissingError
	if !errors.As(err, &missing) || missing.Image != agentImage {
		t.Fatalf("err = %v, want ImageMissingError for %s", err, agentImage)
	}
}
