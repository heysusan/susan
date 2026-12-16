package application_test

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

// memCluster is a cluster with several namespaces and a registry of Project resources, safe for concurrent calls.
type memCluster struct {
	mu         sync.Mutex
	namespaces map[domain.ProjectID]bool // the namespaces, true when marked as a project
	projects   map[domain.ProjectID]string
	secrets    map[domain.ProjectID]map[string]string
	failAt     domain.ProjectStep
	records    int
}

func newMemCluster() *memCluster {
	return &memCluster{namespaces: map[domain.ProjectID]bool{}, projects: map[domain.ProjectID]string{}, secrets: map[domain.ProjectID]map[string]string{}}
}

func (c *memCluster) Namespace(_ context.Context, project domain.ProjectID) (bool, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	marked, exists := c.namespaces[project]
	return exists, marked, nil
}

func (c *memCluster) Repository(_ context.Context, project domain.ProjectID) (string, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	repository, found := c.projects[project]
	return repository, found, nil
}

func (c *memCluster) RecordRepository(_ context.Context, project domain.ProjectID, repository string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if recorded, found := c.projects[project]; found {
		return recorded, nil
	}
	c.projects[project] = repository
	c.records++
	return repository, nil
}

func (c *memCluster) FindByRepository(_ context.Context, repository string) (domain.ProjectID, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for project, recorded := range c.projects {
		if strings.EqualFold(recorded, repository) {
			return project, true, nil
		}
	}
	return "", false, nil
}

func (c *memCluster) Ensure(_ context.Context, project domain.ProjectID, step domain.ProjectStep) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if step == c.failAt {
		return errBroken
	}
	if step == domain.StepNamespace {
		c.namespaces[project] = true
	}
	return nil
}

func (c *memCluster) Missing(_ context.Context, project domain.ProjectID) ([]string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var missing []string
	for _, k := range application.CredentialKeys {
		if c.secrets[project][k] == "" {
			missing = append(missing, k)
		}
	}
	return missing, nil
}

func (c *memCluster) WriteCredentials(_ context.Context, project domain.ProjectID, values map[string]string, _ string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.secrets[project] == nil {
		c.secrets[project] = map[string]string{}
	}
	for k, v := range values {
		c.secrets[project][k] = v
	}
	return nil
}

// memForge is a forge with repositories, keyed by their lowercased full name. When gate is set, Repository waits on it,
// and inFlight counts the preparations inside the forge at the same time.
type memForge struct {
	mu            sync.Mutex
	repositories  map[string]string
	repoErr       error
	collaborators []string
	protected     []string // ProtectBranch calls, repository:branch:merger
	issued        int
	repoCalls     int
	gate          chan struct{}
	inFlight, max int
}

func (f *memForge) Repository(_ context.Context, repository string) (string, bool, error) {
	f.mu.Lock()
	f.repoCalls++
	f.inFlight++
	f.max = max(f.max, f.inFlight)
	gate := f.gate
	f.mu.Unlock()
	if gate != nil {
		<-gate
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.inFlight--
	if f.repoErr != nil {
		return "", false, f.repoErr
	}
	full, found := f.repositories[strings.ToLower(repository)]
	return full, found, nil
}

func (f *memForge) EnsureAccount(context.Context, string) error { return nil }

func (f *memForge) AddCollaborator(_ context.Context, repository, user string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.collaborators = append(f.collaborators, repository+":"+user)
	return nil
}

func (f *memForge) DefaultBranch(context.Context, string) (string, error) { return "main", nil }

func (f *memForge) ProtectBranch(_ context.Context, repository, branch, merger string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.protected = append(f.protected, repository+":"+branch+":"+merger)
	return nil
}

func (f *memForge) IssueToken(context.Context, string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.issued++
	return "token-value", nil
}

func repositoryPreparer(c *memCluster, f *memForge, random []byte) *application.Preparer {
	return &application.Preparer{
		Cluster: c, Forge: f, Owner: "gplanchat",
		ClusterKey: &fakeClusterKey{key: application.ClusterModelKey{Value: "cluster-key"}, found: true},
		Random:     bytes.NewReader(random),
	}
}

// draws are the random bytes of the ids: "aaaaaaaa" is ten, "bbbbbbbb" eleven, "cccccccc" twelve.
func draws(letters ...byte) []byte {
	var out []byte
	for _, l := range letters {
		out = append(out, bytes.Repeat([]byte{l - 'a' + 10}, 8)...)
	}
	return out
}

func forgeWith(full ...string) *memForge {
	f := &memForge{repositories: map[string]string{}}
	for _, r := range full {
		f.repositories[strings.ToLower(r)] = r
	}
	return f
}

// A repository of the forge of the cluster becomes a project at its first preparation: the id is attributed, the Project
// records the full name the forge gives, and every step is done.
func TestANewRepositoryBecomesAProjectWithAnAttributedID(t *testing.T) {
	c, f := newMemCluster(), forgeWith("GPlanchat/Park")
	got, err := repositoryPreparer(c, f, draws('a')).PrepareRepository(context.Background(), "gplanchat/park")
	if err != nil {
		t.Fatal(err)
	}
	if got.Preparation.Project() != "prj-aaaaaaaa" || !got.Created || got.Repository != "GPlanchat/Park" {
		t.Fatalf("got project %q, created %v, repository %q", got.Preparation.Project(), got.Created, got.Repository)
	}
	if !got.Preparation.Ready() {
		t.Fatalf("steps = %+v, want all done", got.Preparation.Steps())
	}
	if c.projects["prj-aaaaaaaa"] != "GPlanchat/Park" {
		t.Errorf("registry = %v", c.projects)
	}
	if !slices.Equal(f.collaborators, []string{"GPlanchat/Park:nexus-prj-aaaaaaaa"}) {
		t.Errorf("collaborators = %v", f.collaborators)
	}
	if c.secrets["prj-aaaaaaaa"]["forge-user"] != "nexus-prj-aaaaaaaa" {
		t.Errorf("forge-user = %q", c.secrets["prj-aaaaaaaa"]["forge-user"])
	}
}

// A second preparation, under any case of the name, finds the project by its repository and attributes no other id.
func TestASecondPreparationReturnsTheSameProjectWhateverTheCase(t *testing.T) {
	c, f := newMemCluster(), forgeWith("gplanchat/park")
	p := repositoryPreparer(c, f, draws('a', 'b'))
	if _, err := p.PrepareRepository(context.Background(), "gplanchat/park"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"gplanchat/park", "GPLANCHAT/Park"} {
		got, err := p.PrepareRepository(context.Background(), name)
		if err != nil {
			t.Fatal(err)
		}
		if got.Preparation.Project() != "prj-aaaaaaaa" || got.Created || !got.Preparation.Ready() {
			t.Errorf("%s: got project %q, created %v, ready %v", name, got.Preparation.Project(), got.Created, got.Preparation.Ready())
		}
	}
	if c.records != 1 || f.issued != 1 {
		t.Errorf("records %d, tokens issued %d; want 1 and 1", c.records, f.issued)
	}
}

// A project recorded by hand (park, susan-dev) keeps its name: the lookup by repository finds it.
func TestAProjectNamedByHandIsFoundByItsRepository(t *testing.T) {
	c, f := newMemCluster(), forgeWith("gplanchat/park")
	c.projects["park"] = "gplanchat/park"
	got, err := repositoryPreparer(c, f, draws('a')).PrepareRepository(context.Background(), "gplanchat/Park")
	if err != nil {
		t.Fatal(err)
	}
	if got.Preparation.Project() != "park" || got.Created {
		t.Errorf("got project %q, created %v; want park, not created", got.Preparation.Project(), got.Created)
	}
}

// An id whose namespace exists, or that the registry holds for another repository, is drawn again.
func TestAnIDThatCollidesIsDrawnAgain(t *testing.T) {
	c, f := newMemCluster(), forgeWith("gplanchat/park")
	c.namespaces["prj-aaaaaaaa"] = false
	c.projects["prj-bbbbbbbb"] = "someone/else"
	got, err := repositoryPreparer(c, f, draws('a', 'b', 'c')).PrepareRepository(context.Background(), "gplanchat/park")
	if err != nil {
		t.Fatal(err)
	}
	if got.Preparation.Project() != "prj-cccccccc" || c.projects["prj-bbbbbbbb"] != "someone/else" {
		t.Errorf("got project %q, registry %v", got.Preparation.Project(), c.projects)
	}
}

func TestTheAttributionStopsAfterABoundedNumberOfCollisions(t *testing.T) {
	c, f := newMemCluster(), forgeWith("gplanchat/park")
	c.namespaces["prj-aaaaaaaa"] = true
	_, err := repositoryPreparer(c, f, bytes.Repeat(draws('a'), 50)).PrepareRepository(context.Background(), "gplanchat/park")
	var exhausted *application.ProjectIDExhaustedError
	if !errors.As(err, &exhausted) || exhausted.Attempts == 0 {
		t.Fatalf("err = %v, want *ProjectIDExhaustedError", err)
	}
	if c.records != 0 {
		t.Errorf("records = %d, want 0", c.records)
	}
}

// A repository of an external forge is refused, before any call to the forge or the cluster.
func TestARepositoryOfAnExternalForgeIsRefused(t *testing.T) {
	for _, name := range []string{"github.com:gplanchat/park", "gitlab.com:gplanchat/park"} {
		c, f := newMemCluster(), forgeWith()
		_, err := repositoryPreparer(c, f, draws('a')).PrepareRepository(context.Background(), name)
		var external *application.RepositoryExternalError
		if !errors.As(err, &external) || external.Repository != name {
			t.Errorf("%s: err = %v, want *RepositoryExternalError", name, err)
		}
		if f.repoCalls != 0 || c.records != 0 {
			t.Errorf("%s: forge calls %d, records %d; want none", name, f.repoCalls, c.records)
		}
	}
}

func TestAMalformedRepositoryIsRefused(t *testing.T) {
	_, err := repositoryPreparer(newMemCluster(), forgeWith(), draws('a')).PrepareRepository(context.Background(), "../park")
	var invalid *domain.InvalidRepositoryError
	if !errors.As(err, &invalid) {
		t.Errorf("err = %v, want *InvalidRepositoryError", err)
	}
}

// A repository the forge of the cluster does not hold is refused, and nothing is recorded.
func TestARepositoryUnknownToTheForgeIsRefusedAndNothingIsCreated(t *testing.T) {
	c, f := newMemCluster(), forgeWith()
	_, err := repositoryPreparer(c, f, draws('a')).PrepareRepository(context.Background(), "gplanchat/nowhere")
	var unknown *application.RepositoryUnknownError
	if !errors.As(err, &unknown) || unknown.Repository != "gplanchat/nowhere" {
		t.Fatalf("err = %v, want *RepositoryUnknownError", err)
	}
	if c.records != 0 || len(c.namespaces) != 0 {
		t.Errorf("records %d, namespaces %v; want none", c.records, c.namespaces)
	}
}

// A refusal of the forge on the lookup of the repository goes up as it is: 502 forge_refused at the interface.
func TestARefusalOfTheForgeOnTheRepositoryGoesUp(t *testing.T) {
	c, f := newMemCluster(), forgeWith()
	f.repoErr = &application.ForgeStatusError{Call: application.ForgeCallRepository, Status: 401}
	_, err := repositoryPreparer(c, f, draws('a')).PrepareRepository(context.Background(), "gplanchat/park")
	var refused *application.ForgeStatusError
	if !errors.As(err, &refused) || refused.Call != application.ForgeCallRepository {
		t.Fatalf("err = %v, want *ForgeStatusError of the repository call", err)
	}
}

// A failed step leaves the project recorded; the next preparation takes the same project and resumes.
func TestAFailedStepIsResumedOnTheSameProject(t *testing.T) {
	c, f := newMemCluster(), forgeWith("gplanchat/park")
	c.failAt = domain.StepCertificate
	p := repositoryPreparer(c, f, draws('a', 'b'))
	first, err := p.PrepareRepository(context.Background(), "gplanchat/park")
	if err != nil {
		t.Fatal(err)
	}
	if first.Preparation.Ready() || statuses(first.Preparation)[domain.StepCertificate] != domain.ProjectStepFailed {
		t.Fatalf("steps = %+v, want certificate failed", first.Preparation.Steps())
	}
	c.failAt = ""
	second, err := p.PrepareRepository(context.Background(), "gplanchat/park")
	if err != nil {
		t.Fatal(err)
	}
	if second.Preparation.Project() != first.Preparation.Project() || second.Created || !second.Preparation.Ready() {
		t.Errorf("second: project %q, created %v, ready %v", second.Preparation.Project(), second.Created, second.Preparation.Ready())
	}
}

// Two preparations of one repository run one after the other: the second finds the project of the first, and the token
// the first issued is not wiped by a second one.
func TestConcurrentPreparationsOfOneRepositoryAreSerialized(t *testing.T) {
	c, f := newMemCluster(), forgeWith("gplanchat/park")
	f.gate = make(chan struct{})
	p := repositoryPreparer(c, f, draws('a', 'b', 'c', 'd'))
	results := make(chan application.PreparedRepository, 4)
	var wg sync.WaitGroup
	for _, name := range []string{"gplanchat/park", "GPlanchat/park", "gplanchat/PARK", "gplanchat/park"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := p.PrepareRepository(context.Background(), name)
			if err != nil {
				t.Error(err)
				return
			}
			results <- got
		}()
	}
	for range 4 {
		f.gate <- struct{}{}
	}
	wg.Wait()
	close(results)
	var created int
	for r := range results {
		if r.Preparation.Project() != "prj-aaaaaaaa" {
			t.Errorf("project = %q, want prj-aaaaaaaa", r.Preparation.Project())
		}
		if r.Created {
			created++
		}
	}
	if f.max != 1 || created != 1 || c.records != 1 || f.issued != 1 {
		t.Errorf("in flight %d, created %d, records %d, tokens %d; want 1 each", f.max, created, c.records, f.issued)
	}
}

// A project named by hand does not take the prefix of the attributed ids; an attributed project is resumed by its id.
func TestAManualNameDoesNotTakeTheAttributedPrefix(t *testing.T) {
	c := &fakeCluster{}
	_, err := preparer(c, &fakeForge{}).Prepare(context.Background(), application.PrepareProject{Name: "prj-abcdefgh", APIKey: "k"})
	var reserved *domain.ReservedProjectNameError
	if !errors.As(err, &reserved) {
		t.Fatalf("err = %v, want *ReservedProjectNameError", err)
	}
	c.repositories = map[domain.ProjectID]string{"prj-abcdefgh": "gplanchat/park"}
	p, err := preparer(c, &fakeForge{}).Prepare(context.Background(), application.PrepareProject{Name: "prj-abcdefgh", APIKey: "k"})
	if err != nil || !p.Ready() {
		t.Fatalf("resume of an attributed project: %v", err)
	}
}

// A Project resource whose namespace exists without the mark of a project is refused, as in Prepare.
func TestTheProjectOfARepositoryOnAForeignNamespaceIsRefused(t *testing.T) {
	c, f := newMemCluster(), forgeWith("gplanchat/park")
	c.projects["billing"] = "gplanchat/park"
	c.namespaces["billing"] = false
	_, err := repositoryPreparer(c, f, draws('a')).PrepareRepository(context.Background(), "gplanchat/park")
	var foreign *application.ForeignNamespaceError
	if !errors.As(err, &foreign) || foreign.Namespace != "billing" {
		t.Fatalf("err = %v, want *ForeignNamespaceError naming billing", err)
	}
}
