package application_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

type fakeCluster struct {
	exists, marked bool
	ensured        []domain.ProjectStep
	failAt         domain.ProjectStep
	secret         map[string]string

	repositories    map[domain.ProjectID]string // the recorded repository of each project
	raced           string                      // set: RecordRepository finds it recorded by another preparation
	writes          int                         // repositories recorded by RecordRepository
	ensuredAtRecord int                         // steps ensured when RecordRepository was called
	namespaceReads  int

	source           string // the source of the credential of the model, as the annotation of the Secret holds it
	credentialWrites int    // calls of WriteCredentials
}

var errBroken = errors.New("broken")

func (c *fakeCluster) Namespace(context.Context, domain.ProjectID) (bool, bool, error) {
	c.namespaceReads++
	return c.exists, c.marked, nil
}

func (c *fakeCluster) Repository(_ context.Context, project domain.ProjectID) (string, bool, error) {
	repository, found := c.repositories[project]
	return repository, found, nil
}

// RecordRepository returns the repository already recorded, by an earlier or a concurrent preparation, when there is one.
func (c *fakeCluster) RecordRepository(_ context.Context, project domain.ProjectID, repository string) (string, error) {
	c.ensuredAtRecord = len(c.ensured)
	if c.raced != "" {
		return c.raced, nil
	}
	if recorded, found := c.repositories[project]; found {
		return recorded, nil
	}
	if c.repositories == nil {
		c.repositories = map[domain.ProjectID]string{}
	}
	c.repositories[project] = repository
	c.writes++
	return repository, nil
}

func (c *fakeCluster) FindByRepository(_ context.Context, repository string) (domain.ProjectID, bool, error) {
	for project, recorded := range c.repositories {
		if strings.EqualFold(recorded, repository) {
			return project, true, nil
		}
	}
	return "", false, nil
}

func (c *fakeCluster) Ensure(_ context.Context, _ domain.ProjectID, step domain.ProjectStep) error {
	if step == c.failAt {
		return errBroken
	}
	c.ensured = append(c.ensured, step)
	if step == domain.StepNamespace {
		c.exists, c.marked = true, true
	}
	return nil
}

func (c *fakeCluster) Missing(context.Context, domain.ProjectID) ([]string, error) {
	var missing []string
	for _, k := range application.CredentialKeys {
		if c.secret[k] == "" {
			missing = append(missing, k)
		}
	}
	return missing, nil
}

func (c *fakeCluster) WriteCredentials(_ context.Context, _ domain.ProjectID, values map[string]string, source string) error {
	c.credentialWrites++
	if source != "" {
		c.source = source
	}
	if c.secret == nil {
		c.secret = map[string]string{}
	}
	for k, v := range values {
		if v == "" {
			delete(c.secret, k)
			continue
		}
		c.secret[k] = v
	}
	return nil
}

type fakeForge struct {
	accounts      []string
	collaborators []string
	issued        int
	collaborator  error    // returned by AddCollaborator when set
	added         int      // calls of AddCollaborator
	branch        string   // default branch of every repository; empty: main
	protectErr    error    // returned by ProtectBranch when set
	calls         []string // AddCollaborator, DefaultBranch and ProtectBranch, in order
}

func (f *fakeForge) DefaultBranch(_ context.Context, repository string) (string, error) {
	f.calls = append(f.calls, "DefaultBranch "+repository)
	if f.branch == "" {
		return "main", nil
	}
	return f.branch, nil
}

func (f *fakeForge) ProtectBranch(_ context.Context, repository, branch, merger string) error {
	f.calls = append(f.calls, "ProtectBranch "+repository+" "+branch+" "+merger)
	return f.protectErr
}

func (f *fakeForge) Repository(_ context.Context, repository string) (string, bool, error) {
	return repository, true, nil
}

func (f *fakeForge) EnsureAccount(_ context.Context, user string) error {
	if !slices.Contains(f.accounts, user) {
		f.accounts = append(f.accounts, user)
	}
	return nil
}

func (f *fakeForge) AddCollaborator(_ context.Context, repository, user string) error {
	f.added++
	f.calls = append(f.calls, "AddCollaborator "+repository+" "+user)
	if f.collaborator != nil {
		return f.collaborator
	}
	f.collaborators = append(f.collaborators, repository+":"+user)
	return nil
}

func (f *fakeForge) IssueToken(context.Context, string) (string, error) {
	f.issued++
	return "token-value", nil
}

func preparer(c *fakeCluster, f *fakeForge) *application.Preparer {
	return &application.Preparer{Cluster: c, Forge: f, Owner: "gplanchat"}
}

func statuses(p *domain.Preparation) map[domain.ProjectStep]domain.ProjectStepStatus {
	out := map[domain.ProjectStep]domain.ProjectStepStatus{}
	for _, s := range p.Steps() {
		out[s.Step] = s.Status
	}
	return out
}

// Scenario « Premier projet ».
func TestAFirstProjectGetsEveryStep(t *testing.T) {
	c, f := &fakeCluster{}, &fakeForge{}
	p, err := preparer(c, f).Prepare(context.Background(), application.PrepareProject{Name: "park", APIKey: "model-key"})
	if err != nil {
		t.Fatal(err)
	}
	if !p.Ready() {
		t.Fatalf("steps = %+v, want all done", p.Steps())
	}
	if !slices.Equal(f.accounts, []string{"nexus-park"}) || !slices.Equal(f.collaborators, []string{"gplanchat/park:nexus-park"}) {
		t.Errorf("forge: accounts %v, collaborators %v", f.accounts, f.collaborators)
	}
	want := map[string]string{"anthropic-api-key": "model-key", "forge-user": "nexus-park", "forge-token": "token-value"}
	for k, v := range want {
		if c.secret[k] != v {
			t.Errorf("secret[%s] = %q, want %q", k, c.secret[k], v)
		}
	}
}

// Scenario « Reprise après échec », and the token of the forge kept when the Secret holds one.
func TestAPreparationResumesWithoutIssuingASecondToken(t *testing.T) {
	c, f := &fakeCluster{failAt: domain.StepCertificate}, &fakeForge{}
	p, err := preparer(c, f).Prepare(context.Background(), application.PrepareProject{Name: "park", APIKey: "k"})
	if err != nil {
		t.Fatal(err)
	}
	if s := statuses(p); s[domain.StepCertificate] != domain.ProjectStepFailed || s[domain.StepForgeAccount] != domain.ProjectStepPending {
		t.Fatalf("steps = %+v, want certificate failed and forge-account pending", p.Steps())
	}
	c.failAt = ""
	// The key of the model was not written by the failed attempt: the resumed one gives it again.
	if p, err = preparer(c, f).Prepare(context.Background(), application.PrepareProject{Name: "park", APIKey: "k"}); err != nil || !p.Ready() {
		t.Fatalf("second Prepare = %+v, %v; want ready", p.Steps(), err)
	}
	if p, err = preparer(c, f).Prepare(context.Background(), application.PrepareProject{Name: "park"}); err != nil || !p.Ready() {
		t.Fatalf("third Prepare = %+v, %v; want ready", p.Steps(), err)
	}
	if f.issued != 1 {
		t.Errorf("tokens issued = %d, want 1: a complete Secret keeps its token", f.issued)
	}
}

// Without the key of the model, the credentials step fails and says how to give it.
func TestAProjectWithoutTheKeyOfTheModelIsNotReady(t *testing.T) {
	p, err := preparer(&fakeCluster{}, &fakeForge{}).Prepare(context.Background(), application.PrepareProject{Name: "park"})
	if err != nil {
		t.Fatal(err)
	}
	if s := statuses(p); s[domain.StepCredentials] != domain.ProjectStepFailed {
		t.Fatalf("credentials = %s, want failed", s[domain.StepCredentials])
	}
}

// Scenario « Namespace étranger ».
func TestAForeignNamespaceIsRefused(t *testing.T) {
	_, err := preparer(&fakeCluster{exists: true}, &fakeForge{}).Prepare(context.Background(), application.PrepareProject{Name: "billing"})
	var foreign *application.ForeignNamespaceError
	if !errors.As(err, &foreign) || foreign.Namespace != "billing" {
		t.Fatalf("err = %v, want *ForeignNamespaceError naming billing", err)
	}
}

func TestAnInvalidNameIsRefused(t *testing.T) {
	_, err := preparer(&fakeCluster{}, &fakeForge{}).Prepare(context.Background(), application.PrepareProject{Name: "Park"})
	var invalid *domain.InvalidProjectNameError
	if !errors.As(err, &invalid) {
		t.Fatalf("err = %v, want *InvalidProjectNameError", err)
	}
}

// Scenario « Rotation pendant un run », côté opérateur : un nouveau jeton remplace celui du Secret ; la clé ne change que si
// la demande en porte une. Les runs en cours gardent les valeurs montées à leur démarrage.
func TestARotationIssuesANewTokenAndKeepsTheKeyUnlessGiven(t *testing.T) {
	c := &fakeCluster{exists: true, marked: true, secret: map[string]string{"anthropic-api-key": "k1", "forge-user": "nexus-park", "forge-token": "old"}}
	f := &fakeForge{}
	if err := preparer(c, f).Rotate(context.Background(), application.RotateCredentials{Name: "park"}); err != nil {
		t.Fatal(err)
	}
	if c.secret["forge-token"] != "token-value" || c.secret["anthropic-api-key"] != "k1" || f.issued != 1 {
		t.Fatalf("secret = %v, issued %d", c.secret, f.issued)
	}
	if err := preparer(c, f).Rotate(context.Background(), application.RotateCredentials{Name: "park", APIKey: "k2"}); err != nil {
		t.Fatal(err)
	}
	if c.secret["anthropic-api-key"] != "k2" {
		t.Errorf("the key was not replaced: %v", c.secret)
	}
}

func TestARotationNeedsAPreparedProject(t *testing.T) {
	err := preparer(&fakeCluster{}, &fakeForge{}).Rotate(context.Background(), application.RotateCredentials{Name: "park"})
	var unknown *application.UnknownProjectError
	if !errors.As(err, &unknown) {
		t.Fatalf("err = %v, want *UnknownProjectError", err)
	}
}

// A project runs with the key of the model or with the OAuth token of Claude Code (claude setup-token): either one is enough,
// and giving one removes the other, so that a former key never shadows the token.
func TestTheOAuthTokenOfClaudeCodeReplacesTheKeyOfTheModel(t *testing.T) {
	c := &fakeCluster{exists: true, marked: true, secret: map[string]string{"anthropic-api-key": "old", "forge-user": "nexus-park", "forge-token": "t"}}
	if err := preparer(c, &fakeForge{}).Rotate(context.Background(), application.RotateCredentials{Name: "park", OAuthToken: "oat"}); err != nil {
		t.Fatal(err)
	}
	if c.secret["claude-code-oauth-token"] != "oat" || c.secret["anthropic-api-key"] != "" {
		t.Fatalf("secret = %v, want the token and no key", c.secret)
	}
	p, err := preparer(c, &fakeForge{}).Prepare(context.Background(), application.PrepareProject{Name: "park"})
	if err != nil || !p.Ready() {
		t.Fatalf("a project with the OAuth token only is not ready: %+v, %v", p.Steps(), err)
	}
	if got := application.RequiredMissing([]string{"anthropic-api-key"}); len(got) != 0 {
		t.Errorf("RequiredMissing with the token = %v, want none", got)
	}
	if got := application.RequiredMissing([]string{"anthropic-api-key", "claude-code-oauth-token"}); len(got) != 1 || got[0] != "anthropic-api-key" {
		t.Errorf("RequiredMissing without either = %v, want anthropic-api-key", got)
	}
}

func TestTheKeyAndTheTokenCannotBeGivenTogether(t *testing.T) {
	err := preparer(&fakeCluster{exists: true, marked: true}, &fakeForge{}).Rotate(context.Background(),
		application.RotateCredentials{Name: "park", APIKey: "k", OAuthToken: "oat"})
	var both *application.ModelCredentialsConflictError
	if !errors.As(err, &both) {
		t.Fatalf("err = %v, want *ModelCredentialsConflictError", err)
	}
}

func failedCause(p *domain.Preparation, step domain.ProjectStep) string {
	for _, s := range p.Steps() {
		if s.Step == step && s.Status == domain.ProjectStepFailed {
			return s.Cause
		}
	}
	return ""
}

// The repository of the project is missing on the forge: the cause names the account, the repository and the way out, and
// the failure is logged once with the call and the status.
func TestAMissingRepositoryNamesItselfInTheCauseOfTheForgeStep(t *testing.T) {
	var logs bytes.Buffer
	f := &fakeForge{collaborator: &application.ForgeStatusError{Call: application.ForgeCallCollaborator, Status: http.StatusNotFound}}
	pr := preparer(&fakeCluster{}, f)
	pr.Log = slog.New(slog.NewJSONHandler(&logs, nil))
	p, err := pr.Prepare(context.Background(), application.PrepareProject{Name: "sso-check", APIKey: "model-key"})
	if err != nil {
		t.Fatal(err)
	}
	cause := failedCause(p, domain.StepForgeAccount)
	for _, want := range []string{"404", "nexus-sso-check", "gplanchat/sso-check", "--repository"} {
		if !strings.Contains(cause, want) {
			t.Errorf("cause %q does not name %q", cause, want)
		}
	}
	line := logs.String()
	if strings.Count(line, "\n") != 1 || strings.Count(line, `"step":"forge-account"`) != 1 ||
		!strings.Contains(line, `"forge_call":"collaborator"`) || !strings.Contains(line, `"forge_status":404`) ||
		!strings.Contains(line, `"level":"WARN"`) {
		t.Errorf("log = %s, want one warning with the step, the call and the status", line)
	}
	if strings.Contains(line, "model-key") {
		t.Error("the log names the key of the model")
	}
}

// A refused admin token points to the Secret that holds it, whatever the call.
func TestARefusedAdminTokenPointsToItsSecret(t *testing.T) {
	f := &fakeForge{collaborator: &application.ForgeStatusError{Call: application.ForgeCallCollaborator, Status: http.StatusForbidden}}
	p, err := preparer(&fakeCluster{}, f).Prepare(context.Background(), application.PrepareProject{Name: "park", APIKey: "model-key"})
	if err != nil {
		t.Fatal(err)
	}
	if cause := failedCause(p, domain.StepForgeAccount); !strings.Contains(cause, "403") || !strings.Contains(cause, "nexus-operator-forge") {
		t.Errorf("cause = %q, want the status and the Secret of the token", cause)
	}
}
