package application_test

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

type memStacks struct {
	mu      sync.Mutex
	records map[domain.RunID]application.StackRecord
	deleted []domain.RunID
}

func (m *memStacks) Put(_ context.Context, _ domain.ProjectID, id domain.RunID, r application.StackRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.records[id] = r
	return nil
}

func (m *memStacks) Get(_ context.Context, _ domain.ProjectID, id domain.RunID) (application.StackRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.records[id]
	if !ok {
		return application.StackRecord{}, &application.StackNotFoundError{Run: id}
	}
	return r, nil
}

func (m *memStacks) Delete(_ context.Context, _ domain.ProjectID, id domain.RunID) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.records, id)
	m.deleted = append(m.deleted, id)
	return nil
}

type fakeConverter struct {
	env   domain.Environment
	err   error
	calls int
}

func (c *fakeConverter) Convert(context.Context, domain.Stack) (domain.Environment, error) {
	c.calls++
	return c.env, c.err
}

func stackRig(stacks application.StackVault, conv application.StackConverter) *rig {
	r := newRig(2, 2)
	r.op = application.New(application.Config{
		Limits: domain.Limits{Global: 2, DefaultPerProject: 2}, HeartbeatInterval: 10 * time.Second, LostAfterIntervals: 3,
		Logger: slog.New(slog.DiscardHandler),
	}, application.Deps{
		Runs: r.repo, Projects: fakeProjects{"p": true}, Executor: r.exec, Vault: r.vault, Stacks: stacks, Converter: conv, Credentials: fakeCredentials{},
		Usage: r.usage, Channel: r.channel, Requests: r.requests, States: r.states, Reports: r.reports, Rejections: r.rejects,
		IDs: &seqIDs{}, Clock: r.clock.Now,
	})
	return r
}

func goodStack() *domain.Stack {
	return &domain.Stack{
		Compose: []string{"compose.yaml"}, Files: map[string]string{"compose.yaml": "services: {}"},
		Repository: domain.Repository{URL: "https://forge.test/p.git", Ref: "ab12cd3"},
	}
}

func requestWith(r *rig, stack *domain.Stack) (application.View, error) {
	return r.op.Request(context.Background(), application.RequestRun{Project: "p", Workflow: "w", Inputs: r.secretIn, Stack: stack})
}

func environmentWithWarning() domain.Environment {
	return domain.Environment{
		Containers: []domain.Container{{Name: "db", Image: "postgres"}},
		Warnings:   []domain.Warning{{Severity: domain.WarningSeverity, Service: "db", Feature: domain.FeaturePublishedPort, Reason: "r"}},
	}
}

func TestAStackIsConvertedAtTheRequestAndHandedToTheWorkload(t *testing.T) {
	stacks := &memStacks{records: map[domain.RunID]application.StackRecord{}}
	conv := &fakeConverter{env: environmentWithWarning()}
	r := stackRig(stacks, conv)

	view, err := requestWith(r, goodStack())
	if err != nil {
		t.Fatal(err)
	}
	if conv.calls != 1 {
		t.Errorf("the stack was converted %d times, want once at the request", conv.calls)
	}
	if len(view.Warnings) != 1 || view.Warnings[0].Service != "db" {
		t.Errorf("warnings = %v, want the one of db on the view of the request", view.Warnings)
	}
	if len(r.exec.started) != 1 {
		t.Fatalf("started = %d runs", len(r.exec.started))
	}
	spec := r.exec.started[0]
	if spec.Environment == nil || len(spec.Environment.Containers) != 1 || spec.Repository == nil || spec.Repository.Ref != "ab12cd3" {
		t.Errorf("the workload got %+v with repository %+v", spec.Environment, spec.Repository)
	}
	detail, err := r.op.Get(context.Background(), view.Run.ID())
	if err != nil || len(detail.Warnings) != 1 {
		t.Errorf("Get: warnings = %v, err = %v", detail.Warnings, err)
	}
}

// The dashboard reads the runs by the list: the warnings of a run that keeps its stack are on it too.
func TestTheListCarriesTheWarningsOfARunThatKeepsItsStack(t *testing.T) {
	stacks := &memStacks{records: map[domain.RunID]application.StackRecord{}}
	r := stackRig(stacks, &fakeConverter{env: environmentWithWarning()})
	if _, err := requestWith(r, goodStack()); err != nil {
		t.Fatal(err)
	}
	if _, err := requestWith(r, nil); err != nil {
		t.Fatal(err)
	}
	list, err := r.op.List(context.Background(), application.ListFilter{})
	if err != nil {
		t.Fatal(err)
	}
	with := 0
	for _, d := range list {
		with += len(d.Warnings)
	}
	if len(list) != 2 || with != 1 {
		t.Errorf("list = %d runs carrying %d warnings, want 2 runs and the warning of db", len(list), with)
	}
}

func TestARunWithoutAStackStartsWithoutEnvironment(t *testing.T) {
	r := stackRig(&memStacks{records: map[domain.RunID]application.StackRecord{}}, &fakeConverter{})
	if _, err := requestWith(r, nil); err != nil {
		t.Fatal(err)
	}
	if spec := r.exec.started[0]; spec.Environment != nil || spec.Repository != nil {
		t.Errorf("the workload got a stack for a run without one: %+v", spec)
	}
}

func TestAStackThatRefusesTheRunCreatesNoRunNoInputsAndNoRecord(t *testing.T) {
	stacks := &memStacks{records: map[domain.RunID]application.StackRecord{}}
	env := environmentWithWarning()
	env.Warnings = append(env.Warnings, domain.Warning{Severity: domain.ErrorSeverity, Service: "api", Feature: domain.FeaturePrivileged, Reason: "r"})
	r := stackRig(stacks, &fakeConverter{env: env})

	_, err := requestWith(r, goodStack())
	var refused *application.StackRefusedError
	if !errors.As(err, &refused) || len(refused.Warnings) != 1 || refused.Warnings[0].Service != "api" {
		t.Fatalf("err = %v, want a refusal that names api only", err)
	}
	if runs, _ := r.repo.All(context.Background()); len(runs) != 0 {
		t.Error("a run exists for a refused stack")
	}
	if len(stacks.records) != 0 || len(r.exec.started) != 0 {
		t.Error("a record or a workload exists for a refused stack")
	}
}

func TestAnInvalidStackIsRefusedBeforeItIsConverted(t *testing.T) {
	conv := &fakeConverter{}
	r := stackRig(&memStacks{records: map[domain.RunID]application.StackRecord{}}, conv)
	stack := goodStack()
	stack.Compose = []string{"other.yaml"}

	_, err := requestWith(r, stack)
	var invalid *domain.InvalidStackError
	if !errors.As(err, &invalid) || invalid.Problem != domain.MissingFile || invalid.File != "other.yaml" {
		t.Fatalf("err = %v, want a missing file", err)
	}
	if conv.calls != 0 {
		t.Error("a stack that is not valid reached the converter")
	}
}

func TestFilesThatDoNotLoadCarryTheCauseOfTheConverter(t *testing.T) {
	cause := errors.New("yaml: line 3")
	r := stackRig(&memStacks{records: map[domain.RunID]application.StackRecord{}}, &fakeConverter{err: cause})
	_, err := requestWith(r, goodStack())
	var failed *application.StackConversionError
	if !errors.As(err, &failed) || !errors.Is(err, cause) {
		t.Fatalf("err = %v, want a conversion error with its cause", err)
	}
}

func TestAnOperatorWithoutStackSupportRefusesAStack(t *testing.T) {
	r := stackRig(nil, nil)
	_, err := requestWith(r, goodStack())
	var unsupported *application.StackUnsupportedError
	if !errors.As(err, &unsupported) {
		t.Fatalf("err = %v, want StackUnsupportedError", err)
	}
}

func TestTheStackIsDroppedWhenTheRunEnds(t *testing.T) {
	stacks := &memStacks{records: map[domain.RunID]application.StackRecord{}}
	r := stackRig(stacks, &fakeConverter{env: environmentWithWarning()})
	view, err := requestWith(r, goodStack())
	if err != nil {
		t.Fatal(err)
	}
	id := view.Run.ID()
	r.hello(t, id)
	if _, err := r.op.Receive(context.Background(), id, application.AgentMessage{Result: &domain.Outcome{ExitCode: 0}}); err != nil {
		t.Fatal(err)
	}
	if len(stacks.records) != 0 || len(stacks.deleted) == 0 {
		t.Errorf("the stack of a finished run is still kept: %v", stacks.records)
	}
}

type fakeCredentials struct{ missing []string }

func (f fakeCredentials) Missing(context.Context, domain.ProjectID) ([]string, error) {
	return f.missing, nil
}

func TestARunWithAStackIsRefusedWhenTheProjectHasNoCredentials(t *testing.T) {
	stacks := &memStacks{records: map[domain.RunID]application.StackRecord{}}
	r := stackRig(stacks, &fakeConverter{env: environmentWithWarning()})
	r.op = application.New(application.Config{
		Limits: domain.Limits{Global: 2, DefaultPerProject: 2}, HeartbeatInterval: 10 * time.Second, LostAfterIntervals: 3,
		Logger: slog.New(slog.DiscardHandler),
	}, application.Deps{
		Runs: r.repo, Projects: fakeProjects{"p": true}, Executor: r.exec, Vault: r.vault, Stacks: stacks, Converter: &fakeConverter{env: environmentWithWarning()},
		Credentials: fakeCredentials{missing: []string{"forge-token"}},
		Usage:       r.usage, Channel: r.channel, Requests: r.requests, States: r.states, Reports: r.reports, Rejections: r.rejects,
		IDs: &seqIDs{}, Clock: r.clock.Now,
	})

	_, err := requestWith(r, goodStack())

	var missing *application.CredentialsMissingError
	if !errors.As(err, &missing) || missing.Secret != "nexus-agent-credentials" || missing.Project != "p" || len(missing.Keys) != 1 || missing.Keys[0] != "forge-token" {
		t.Fatalf("err = %v, want the Secret and its missing key named", err)
	}
	if runs, _ := r.repo.All(context.Background()); len(runs) != 0 || len(stacks.records) != 0 {
		t.Error("a run or a stack exists for a project without credentials")
	}
}

// dirCredentials keeps the credentials in files, as the docker engine does: the error names their directory.
type dirCredentials struct{ fakeCredentials }

func (dirCredentials) Directory(project domain.ProjectID) string {
	return "/credentials/" + string(project)
}

func TestMissingCredentialsInFilesNameTheirDirectory(t *testing.T) {
	stacks := &memStacks{records: map[domain.RunID]application.StackRecord{}}
	r := stackRig(stacks, &fakeConverter{env: environmentWithWarning()})
	r.op = application.New(application.Config{
		Limits: domain.Limits{Global: 2, DefaultPerProject: 2}, HeartbeatInterval: 10 * time.Second, LostAfterIntervals: 3,
		Logger: slog.New(slog.DiscardHandler),
	}, application.Deps{
		Runs: r.repo, Projects: fakeProjects{"p": true}, Executor: r.exec, Vault: r.vault, Stacks: stacks, Converter: &fakeConverter{env: environmentWithWarning()},
		Credentials: dirCredentials{fakeCredentials{missing: []string{"anthropic-api-key", "claude-code-oauth-token"}}},
		Usage:       r.usage, Channel: r.channel, Requests: r.requests, States: r.states, Reports: r.reports, Rejections: r.rejects,
		IDs: &seqIDs{}, Clock: r.clock.Now,
	})

	_, err := requestWith(r, goodStack())

	var missing *application.CredentialsMissingError
	if !errors.As(err, &missing) || missing.Directory != "/credentials/p" || missing.Keys[0] != "anthropic-api-key" {
		t.Fatalf("err = %v, want the directory named", err)
	}
}

func TestARunWithoutAStackDoesNotNeedTheCredentials(t *testing.T) {
	r := stackRig(nil, nil)
	if _, err := requestWith(r, nil); err != nil {
		t.Fatalf("err = %v", err)
	}
}

type fakeImages struct {
	present map[string]bool
	err     error
	asked   []string
}

func (f *fakeImages) Exists(_ context.Context, ref string) (bool, error) {
	f.asked = append(f.asked, ref)
	return f.present[ref], f.err
}

func imageRig(stacks *memStacks, images application.Images) *rig {
	r := stackRig(stacks, &fakeConverter{env: environmentWithWarning()})
	r.op = application.New(application.Config{
		Limits: domain.Limits{Global: 2, DefaultPerProject: 2}, HeartbeatInterval: 10 * time.Second, LostAfterIntervals: 3,
		Logger: slog.New(slog.DiscardHandler),
	}, application.Deps{
		Runs: r.repo, Projects: fakeProjects{"p": true}, Executor: r.exec, Vault: r.vault, Stacks: stacks, Converter: &fakeConverter{env: environmentWithWarning()},
		Credentials: fakeCredentials{}, Images: images,
		Usage: r.usage, Channel: r.channel, Requests: r.requests, States: r.states, Reports: r.reports, Rejections: r.rejects,
		IDs: &seqIDs{}, Clock: r.clock.Now,
	})
	return r
}

// Scénario « Image absente du registre » : refus qui nomme l'image, avant toute création de run, de stack ou de pod.
func TestARunWhoseImageIsNotInTheRegistryIsRefusedBeforeAnything(t *testing.T) {
	stacks := &memStacks{records: map[domain.RunID]application.StackRecord{}}
	r := imageRig(stacks, &fakeImages{})
	stack := goodStack()
	stack.Image = "localhost:32000/p/runner-php:1"

	_, err := requestWith(r, stack)

	var missing *application.ImageMissingError
	if !errors.As(err, &missing) || missing.Image != stack.Image {
		t.Fatalf("err = %v, want the image named", err)
	}
	if runs, _ := r.repo.All(context.Background()); len(runs) != 0 || len(stacks.records) != 0 || len(r.exec.started) != 0 {
		t.Error("a run, a stack or a workload exists for a missing image")
	}
}

// Scénario « Outillage dans l'image de travail » : le Job reçoit l'image du projet pour l'agent.
func TestTheImageOfTheProjectReachesTheWorkload(t *testing.T) {
	stacks := &memStacks{records: map[domain.RunID]application.StackRecord{}}
	ref := "localhost:32000/p/runner-php:1"
	r := imageRig(stacks, &fakeImages{present: map[string]bool{ref: true}})
	stack := goodStack()
	stack.Image = ref

	if _, err := requestWith(r, stack); err != nil {
		t.Fatal(err)
	}
	if len(r.exec.started) != 1 || r.exec.started[0].Image != ref {
		t.Fatalf("started = %+v", r.exec.started)
	}
}

func TestARegistryThatDoesNotAnswerIsNotTakenForAMissingImage(t *testing.T) {
	r := imageRig(&memStacks{records: map[domain.RunID]application.StackRecord{}}, &fakeImages{err: errors.New("connection refused")})
	stack := goodStack()
	stack.Image = "localhost:32000/p/runner-php:1"

	_, err := requestWith(r, stack)

	var missing *application.ImageMissingError
	var dependency *application.DependencyError
	if errors.As(err, &missing) || !errors.As(err, &dependency) {
		t.Fatalf("err = %v, want a dependency failure", err)
	}
}

func TestAStackWithoutImageAsksNothingOfTheRegistry(t *testing.T) {
	images := &fakeImages{}
	r := imageRig(&memStacks{records: map[domain.RunID]application.StackRecord{}}, images)
	if _, err := requestWith(r, goodStack()); err != nil || len(images.asked) != 0 {
		t.Fatalf("err = %v, asked = %v", err, images.asked)
	}
}
