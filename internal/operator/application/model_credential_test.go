package application_test

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

const (
	apiKey     = "sk-ant-api03-cluster"
	oauthToken = "sk-ant-oat01-cluster"
)

// fakeClusterKey is the Secret nexus-model-credential.
type fakeClusterKey struct {
	key   application.ClusterModelKey
	found bool
	puts  int
	err   error // returned by Get and Put when set
}

func (f *fakeClusterKey) Get(context.Context) (application.ClusterModelKey, bool, error) {
	return f.key, f.found, f.err
}

func (f *fakeClusterKey) Put(_ context.Context, key application.ClusterModelKey) error {
	if f.err != nil {
		return f.err
	}
	f.key, f.found = key, true
	f.puts++
	return nil
}

func TestTheKindOfAModelCredentialComesFromItsPrefix(t *testing.T) {
	cases := map[string]string{
		"sk-ant-oat01-abc": "claude-code-oauth-token",
		"sk-ant-api03-abc": "anthropic-api-key",
		"anything-else":    "anthropic-api-key",
	}
	for value, want := range cases {
		if got := application.ModelKeyOf(value); got != want {
			t.Errorf("ModelKeyOf(%q) = %q, want %q", value, got, want)
		}
	}
}

func preparerWithClusterKey(c *fakeCluster, key *fakeClusterKey) *application.Preparer {
	return &application.Preparer{Cluster: c, Forge: &fakeForge{}, Owner: "gplanchat", ClusterKey: key}
}

func TestAProjectWithoutAKeyOfItsOwnReceivesTheKeyOfTheCluster(t *testing.T) {
	for value, name := range map[string]string{apiKey: "anthropic-api-key", oauthToken: "claude-code-oauth-token"} {
		c := &fakeCluster{}
		p, err := preparerWithClusterKey(c, &fakeClusterKey{key: application.ClusterModelKey{Value: value}, found: true}).
			Prepare(context.Background(), application.PrepareProject{Name: "park"})
		if err != nil {
			t.Fatal(err)
		}
		if !p.Ready() {
			t.Fatalf("steps = %+v, want all done", p.Steps())
		}
		if c.secret[name] != value || len(c.secret) != 3 {
			t.Errorf("secret = %v, want %s and the forge account", keysOf(c.secret), name)
		}
		if c.source != application.ModelSourceCluster {
			t.Errorf("source = %q, want cluster", c.source)
		}
	}
}

func TestAKeyGivenToTheProjectIsItsOwn(t *testing.T) {
	c := &fakeCluster{}
	p, err := preparerWithClusterKey(c, &fakeClusterKey{key: application.ClusterModelKey{Value: apiKey}, found: true}).
		Prepare(context.Background(), application.PrepareProject{Name: "park", OAuthToken: "sk-ant-oat01-own"})
	if err != nil || !p.Ready() {
		t.Fatalf("Prepare = %v, %v", p, err)
	}
	if c.secret["claude-code-oauth-token"] != "sk-ant-oat01-own" || c.secret["anthropic-api-key"] != "" {
		t.Errorf("secret keys = %v, want the given token only", keysOf(c.secret))
	}
	if c.source != application.ModelSourceProject {
		t.Errorf("source = %q, want project", c.source)
	}
}

func TestAProjectThatHoldsAKeyKeepsItAndItsSource(t *testing.T) {
	c := &fakeCluster{secret: map[string]string{"anthropic-api-key": "own", "forge-user": "nexus-park", "forge-token": "t"}, source: "kept"}
	p, err := preparerWithClusterKey(c, &fakeClusterKey{key: application.ClusterModelKey{Value: apiKey}, found: true}).
		Prepare(context.Background(), application.PrepareProject{Name: "park"})
	if err != nil || !p.Ready() {
		t.Fatalf("Prepare = %v, %v", p, err)
	}
	if c.secret["anthropic-api-key"] != "own" || c.source != "kept" {
		t.Errorf("key changed: source %q", c.source)
	}
}

func TestWithoutAKeyOfTheClusterAProjectWithoutKeyIsNotReady(t *testing.T) {
	c := &fakeCluster{}
	p, err := preparerWithClusterKey(c, &fakeClusterKey{}).Prepare(context.Background(), application.PrepareProject{Name: "park"})
	if err != nil {
		t.Fatal(err)
	}
	if s := statuses(p); s[domain.StepCredentials] != domain.ProjectStepFailed {
		t.Fatalf("credentials = %s, want failed", s[domain.StepCredentials])
	}
}

func TestARotationWithAKeyMakesItTheKeyOfTheProject(t *testing.T) {
	c := &fakeCluster{exists: true, marked: true, source: application.ModelSourceCluster}
	if err := preparer(c, &fakeForge{}).Rotate(context.Background(), application.RotateCredentials{Name: "park", APIKey: "own"}); err != nil {
		t.Fatal(err)
	}
	if c.source != application.ModelSourceProject {
		t.Errorf("source = %q, want project", c.source)
	}
	c.source = application.ModelSourceCluster
	if err := preparer(c, &fakeForge{}).Rotate(context.Background(), application.RotateCredentials{Name: "park"}); err != nil {
		t.Fatal(err)
	}
	if c.source != application.ModelSourceCluster {
		t.Errorf("a rotation without key changed the source to %q", c.source)
	}
}

func TestTheKeyOfTheClusterIsSetAndOnlyItsKindAndDateAreRead(t *testing.T) {
	store := &fakeClusterKey{}
	at := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	admin := &application.ModelCredentialAdmin{Store: store, Clock: func() time.Time { return at }}

	status, err := admin.Status(context.Background())
	if err != nil || status.Set {
		t.Fatalf("Status before Set = %+v, %v; want not set", status, err)
	}
	status, err = admin.Set(context.Background(), "  "+oauthToken+"\n")
	if err != nil {
		t.Fatal(err)
	}
	want := application.ModelCredentialStatus{Set: true, Kind: "claude-code-oauth-token", UpdatedAt: at}
	if status != want {
		t.Errorf("Set = %+v, want %+v", status, want)
	}
	if store.key.Value != oauthToken || !store.key.UpdatedAt.Equal(at) {
		t.Errorf("stored %q at %v, want the trimmed value at %v", store.key.Value, store.key.UpdatedAt, at)
	}
	if status, err = admin.Status(context.Background()); err != nil || status != want {
		t.Errorf("Status = %+v, %v; want %+v", status, err, want)
	}
}

func TestAnEmptyOrBlankKeyOfTheClusterIsRefused(t *testing.T) {
	store := &fakeClusterKey{}
	admin := &application.ModelCredentialAdmin{Store: store, Clock: time.Now}
	for _, value := range []string{"", "   ", "sk-ant api03"} {
		_, err := admin.Set(context.Background(), value)
		var invalid *application.ModelCredentialInvalidError
		if !errors.As(err, &invalid) {
			t.Errorf("Set(%q) = %v, want ModelCredentialInvalidError", value, err)
		}
	}
	if store.puts != 0 {
		t.Errorf("a refused value was stored")
	}
}

// fakeProjectModels is the credentials Secret of the project p, as the operator reads it at a request.
type fakeProjectModels struct {
	fakeCluster
}

func (f *fakeProjectModels) ModelCredential(context.Context, domain.ProjectID) (application.ProjectModelState, error) {
	for _, k := range application.ModelKeys {
		if f.secret[k] != "" {
			return application.ProjectModelState{Key: k, Value: f.secret[k], Source: f.source}, nil
		}
	}
	return application.ProjectModelState{Source: f.source}, nil
}

func syncRig(project *fakeProjectModels, key *fakeClusterKey) *rig {
	stacks := &memStacks{records: map[domain.RunID]application.StackRecord{}}
	r := stackRig(stacks, &fakeConverter{env: environmentWithWarning()})
	r.op = application.New(application.Config{
		Limits: domain.Limits{Global: 2, DefaultPerProject: 2}, HeartbeatInterval: 10 * time.Second, LostAfterIntervals: 3,
		Logger: slog.New(slog.DiscardHandler),
	}, application.Deps{
		Runs: r.repo, Projects: fakeProjects{"p": true}, Executor: r.exec, Vault: r.vault, Stacks: stacks, Converter: &fakeConverter{env: environmentWithWarning()},
		Credentials: project, ProjectModels: project, ClusterKey: key,
		Usage: r.usage, Channel: r.channel, Requests: r.requests, States: r.states, Reports: r.reports, Rejections: r.rejects,
		IDs: &seqIDs{}, Clock: r.clock.Now,
	})
	return r
}

func forgeAccount(model map[string]string) map[string]string {
	out := map[string]string{"forge-user": "nexus-p", "forge-token": "t"}
	for k, v := range model {
		out[k] = v
	}
	return out
}

func TestANewKeyOfTheClusterReachesAProjectThatUsesItAtItsNextRun(t *testing.T) {
	project := &fakeProjectModels{fakeCluster{secret: forgeAccount(map[string]string{"anthropic-api-key": "sk-ant-api03-old"}), source: application.ModelSourceCluster}}
	r := syncRig(project, &fakeClusterKey{key: application.ClusterModelKey{Value: oauthToken}, found: true})

	if _, err := requestWith(r, goodStack()); err != nil {
		t.Fatal(err)
	}
	if project.secret["claude-code-oauth-token"] != oauthToken || project.secret["anthropic-api-key"] != "" {
		t.Errorf("project keys = %v, want the token of the cluster only", keysOf(project.secret))
	}
	if project.source != application.ModelSourceCluster || project.credentialWrites != 1 {
		t.Errorf("source %q after %d writes, want cluster after 1", project.source, project.credentialWrites)
	}
}

func TestAProjectWithAKeyOfItsOwnKeepsItAtItsNextRun(t *testing.T) {
	project := &fakeProjectModels{fakeCluster{secret: forgeAccount(map[string]string{"anthropic-api-key": "own"}), source: application.ModelSourceProject}}
	r := syncRig(project, &fakeClusterKey{key: application.ClusterModelKey{Value: apiKey}, found: true})

	if _, err := requestWith(r, goodStack()); err != nil {
		t.Fatal(err)
	}
	if project.secret["anthropic-api-key"] != "own" || project.credentialWrites != 0 {
		t.Errorf("the key of the project was replaced (%d writes)", project.credentialWrites)
	}
}

func TestAProjectAlreadyUpToDateIsNotWritten(t *testing.T) {
	project := &fakeProjectModels{fakeCluster{secret: forgeAccount(map[string]string{"anthropic-api-key": apiKey}), source: application.ModelSourceCluster}}
	r := syncRig(project, &fakeClusterKey{key: application.ClusterModelKey{Value: apiKey}, found: true})

	if _, err := requestWith(r, goodStack()); err != nil {
		t.Fatal(err)
	}
	if project.credentialWrites != 0 {
		t.Errorf("%d writes, want none", project.credentialWrites)
	}
}

func TestAProjectWithoutAnyModelKeyReceivesTheKeyOfTheClusterAtItsNextRun(t *testing.T) {
	project := &fakeProjectModels{fakeCluster{secret: forgeAccount(nil)}}
	r := syncRig(project, &fakeClusterKey{key: application.ClusterModelKey{Value: apiKey}, found: true})

	if _, err := requestWith(r, goodStack()); err != nil {
		t.Fatal(err)
	}
	if project.secret["anthropic-api-key"] != apiKey || project.source != application.ModelSourceCluster {
		t.Errorf("project keys = %v, source %q; want the key of the cluster", keysOf(project.secret), project.source)
	}
}

func TestWithoutAKeyOfTheClusterARunStillNamesTheMissingCredential(t *testing.T) {
	project := &fakeProjectModels{fakeCluster{secret: forgeAccount(nil)}}
	r := syncRig(project, &fakeClusterKey{})

	_, err := requestWith(r, goodStack())
	var missing *application.CredentialsMissingError
	if !errors.As(err, &missing) || len(missing.Keys) != 1 || missing.Keys[0] != "anthropic-api-key" {
		t.Fatalf("err = %v, want the key of the model missing", err)
	}
}

func TestAnUnreadableKeyOfTheClusterIsAFailureOfADependency(t *testing.T) {
	project := &fakeProjectModels{fakeCluster{secret: forgeAccount(nil), source: application.ModelSourceCluster}}
	r := syncRig(project, &fakeClusterKey{err: errBroken})

	_, err := requestWith(r, goodStack())
	var outage *application.DependencyError
	if !errors.As(err, &outage) || !errors.Is(err, errBroken) {
		t.Fatalf("err = %v, want a DependencyError that wraps the cause", err)
	}
}

func keysOf(m map[string]string) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}
