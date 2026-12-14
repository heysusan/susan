package httpapi_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/infrastructure/compose"
	"github.com/gplanchat/susan/internal/operator/ui/httpapi"
)

// --- in-memory adapters of the ports a dry run and the list of runs reach ---

type memRuns struct {
	mu    sync.Mutex
	runs  []*domain.Run
	saves int
}

func (m *memRuns) Find(_ context.Context, id domain.RunID) (*domain.Run, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.runs {
		if r.ID() == id {
			return r, true, nil
		}
	}
	return nil, false, nil
}

func (m *memRuns) Save(_ context.Context, run *domain.Run) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.saves++
	m.runs = append(m.runs, run)
	return nil
}

func (m *memRuns) Open(context.Context) ([]*domain.Run, error) { return m.All(context.Background()) }

func (m *memRuns) All(context.Context) ([]*domain.Run, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]*domain.Run(nil), m.runs...), nil
}

func (m *memRuns) OfProject(_ context.Context, project domain.ProjectID) ([]*domain.Run, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*domain.Run
	for _, r := range m.runs {
		if r.Project() == project {
			out = append(out, r)
		}
	}
	return out, nil
}

type knownProjects map[domain.ProjectID]bool

func (k knownProjects) Known(_ context.Context, p domain.ProjectID) (bool, error) { return k[p], nil }

type countingVault struct{ puts int }

func (v *countingVault) Put(context.Context, domain.ProjectID, domain.RunID, domain.Inputs) error {
	v.puts++
	return nil
}
func (v *countingVault) Get(context.Context, domain.ProjectID, domain.RunID) (domain.Inputs, error) {
	return domain.Inputs{}, nil
}
func (v *countingVault) Delete(context.Context, domain.ProjectID, domain.RunID) error { return nil }

type countingStacks struct{ puts int }

func (s *countingStacks) Put(context.Context, domain.ProjectID, domain.RunID, application.StackRecord) error {
	s.puts++
	return nil
}
func (s *countingStacks) Get(_ context.Context, _ domain.ProjectID, id domain.RunID) (application.StackRecord, error) {
	return application.StackRecord{}, &application.StackNotFoundError{Run: id}
}
func (s *countingStacks) Delete(context.Context, domain.ProjectID, domain.RunID) error { return nil }

type noUsage struct{}

func (noUsage) Append(context.Context, domain.Consumption) error  { return nil }
func (noUsage) All(context.Context) ([]domain.Consumption, error) { return nil, nil }
func (noUsage) Between(context.Context, domain.ProjectID, []domain.RunID, time.Time, time.Time) ([]domain.Consumption, error) {
	return nil, nil
}

type countingIDs struct{ issued int }

func (c *countingIDs) New() domain.RunID {
	c.issued++
	return "wr-dry"
}

// absentImages answers that no image exists, as an engine that never pulled it.
type absentImages struct{}

func (absentImages) Exists(context.Context, string) (bool, error) { return false, nil }

// --- the rig: the real operator, with the real Compose converter, behind the real handler ---

type dryRig struct {
	t      *testing.T
	h      http.Handler
	runs   *memRuns
	vault  *countingVault
	stacks *countingStacks
	ids    *countingIDs
	tmp    string // TMPDIR of the converter, where it writes the files it receives
}

func newDryRig(t *testing.T, edit func(d *application.Deps)) *dryRig {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	r := &dryRig{t: t, runs: &memRuns{}, vault: &countingVault{}, stacks: &countingStacks{}, ids: &countingIDs{}, tmp: tmp}
	d := application.Deps{
		Runs: r.runs, Projects: knownProjects{"demo": true}, Vault: r.vault, Stacks: r.stacks,
		Converter: compose.NewStackConverter(), Usage: noUsage{}, IDs: r.ids, Clock: func() time.Time { return t0 },
	}
	if edit != nil {
		edit(&d)
	}
	op := application.New(application.Config{
		Limits: domain.Limits{Global: 2, DefaultPerProject: 2}, Logger: slog.New(slog.DiscardHandler),
	}, d)
	r.h = httpapi.NewHandler(op, httpapi.BearerToken(token), httpapi.Options{Clock: func() time.Time { return t0 }})
	return r
}

// send asks for a dry run and checks the response against the contract of api/operator/openapi.yaml.
func (r *dryRig) send(body string, authorized bool) *httptest.ResponseRecorder {
	r.t.Helper()
	req := httptest.NewRequest("POST", "/v1/stacks/check", strings.NewReader(body))
	if authorized {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	r.h.ServeHTTP(rec, req)
	conformsToTheContract(r.t, "/v1/stacks/check", rec)
	return rec
}

func (r *dryRig) check(stack map[string]any) *httptest.ResponseRecorder {
	r.t.Helper()
	body, err := json.Marshal(map[string]any{"project": "demo", "stack": stack})
	must(r.t, err)
	return r.send(string(body), true)
}

// conformsToTheContract reads the specification as openapi_test.go does, and checks the body against the schema of the
// response the route declares for the status.
func conformsToTheContract(t *testing.T, path string, rec *httptest.ResponseRecorder) {
	t.Helper()
	data, err := os.ReadFile(specPath)
	must(t, err)
	doc, err := openapi3.NewLoader().LoadFromData(data)
	must(t, err)
	item := doc.Paths.Find(path)
	if item == nil || item.Post == nil {
		t.Errorf("the specification has no route post %s", path)
		return
	}
	ref := item.Post.Responses.Status(rec.Code)
	if ref == nil || ref.Value == nil {
		t.Errorf("the specification declares no response %d for post %s", rec.Code, path)
		return
	}
	media := ref.Value.Content.Get("application/json")
	if media == nil || media.Schema == nil {
		t.Errorf("the response %d of post %s has no JSON schema", rec.Code, path)
		return
	}
	var value any
	if err := json.Unmarshal(rec.Body.Bytes(), &value); err != nil {
		t.Errorf("the body is not JSON: %v\n%s", err, rec.Body)
		return
	}
	if err := media.Schema.Value.VisitJSON(value); err != nil {
		t.Errorf("the response %d does not match the contract: %v\n%s", rec.Code, err, rec.Body)
	}
}

func oneFile(body string) map[string]any {
	return map[string]any{"compose": []string{"compose.yaml"}, "files": map[string]string{"compose.yaml": body}}
}

const (
	dryPlainService      = "services:\n  api:\n    image: nginx\n    user: '1000'\n"
	dryPrivilegedService = "services:\n  api:\n    image: nginx\n    user: '1000'\n    privileged: true\n"
	dryBuiltService      = "services:\n  tools:\n    build: .\n    image: tools:dev\n    user: '1000'\n"
	dryAgentImage        = "localhost:32000/demo/runner-php:1"
)

func warningsOf(t *testing.T, rec *httptest.ResponseRecorder) (string, []map[string]any) {
	t.Helper()
	got := decode(t, rec)
	verdict, _ := got["verdict"].(string)
	list, ok := got["warnings"].([]any)
	if !ok {
		t.Fatalf("warnings is not an array: %s", rec.Body)
	}
	out := make([]map[string]any, 0, len(list))
	for _, w := range list {
		out = append(out, w.(map[string]any))
	}
	return verdict, out
}

func errorOf(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	body, ok := decode(t, rec)["error"].(map[string]any)
	if !ok {
		t.Fatalf("the body carries no error: %s", rec.Body)
	}
	return body
}

// Scénario « Stack refusée ».
func TestADryRunOfAPrivilegedServiceAnswersOKWithTheRefusedVerdict(t *testing.T) {
	r := newDryRig(t, nil)

	rec := r.check(oneFile(dryPrivilegedService))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	verdict, list := warningsOf(t, rec)
	if verdict != "refused" {
		t.Errorf("verdict = %q, want refused", verdict)
	}
	found := false
	for _, w := range list {
		if w["feature"] == string(domain.FeaturePrivileged) && w["severity"] == "error" && w["service"] == "api" {
			found = true
		}
	}
	if !found {
		t.Errorf("warnings = %v, want an error for privileged that names api", list)
	}
}

// Scénario « Aucun constat ».
func TestADryRunOfOneServiceWithoutFindingAnswersAnEmptyWarningsArray(t *testing.T) {
	r := newDryRig(t, nil)

	rec := r.check(oneFile(dryPlainService))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	verdict, list := warningsOf(t, rec)
	if verdict != "accepted" || len(list) != 0 {
		t.Errorf("verdict = %q, warnings = %v, want accepted and []", verdict, list)
	}
	if !strings.Contains(rec.Body.String(), `"warnings":[]`) {
		t.Errorf("warnings must be the empty array, never null: %s", rec.Body)
	}
}

// Scénario « Image de travail absente du registre ».
func TestADryRunWithAMissingAgentImageAnswersOKWithARuntimeImageFinding(t *testing.T) {
	r := newDryRig(t, func(d *application.Deps) { d.Images = absentImages{} })
	stack := oneFile(dryPlainService)
	stack["image"] = dryAgentImage

	rec := r.check(stack)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	verdict, list := warningsOf(t, rec)
	if verdict != "refused" {
		t.Errorf("verdict = %q, want refused", verdict)
	}
	found := false
	for _, w := range list {
		_, hasService := w["service"]
		reason, _ := w["reason"].(string)
		if w["feature"] == "runtime.image" && w["severity"] == "error" && !hasService && strings.Contains(reason, dryAgentImage) {
			found = true
		}
	}
	if !found {
		t.Errorf("warnings = %v, want an error runtime.image without service that names %s", list, dryAgentImage)
	}
}

// The detail of a build finding never shows the folder where the operator wrote the files of the stack.
func TestADryRunOfABuiltServiceShowsNoTemporaryFolderOfTheOperator(t *testing.T) {
	r := newDryRig(t, nil)

	rec := r.check(oneFile(dryBuiltService))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	_, list := warningsOf(t, rec)
	built := false
	for _, w := range list {
		if w["feature"] == string(domain.FeatureBuild) {
			built = true
		}
		detail, _ := w["detail"].(string)
		if strings.Contains(detail, r.tmp) || strings.Contains(detail, "nexus-stack-") {
			t.Errorf("the detail %q names the temporary folder of the conversion", detail)
		}
	}
	if !built {
		t.Errorf("warnings = %v, want the build finding of tools", list)
	}
}

// Scénario « Fichier Compose cité mais absent ».
func TestADryRunWhoseComposeFileIsMissingIsAnInvalidStackNamingTheFile(t *testing.T) {
	r := newDryRig(t, nil)

	rec := r.check(map[string]any{"compose": []string{"compose.yaml"}, "files": map[string]string{}})

	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	e := errorOf(t, rec)
	if e["code"] != "stack_invalid" || e["problem"] != "missing-file" || e["file"] != "compose.yaml" {
		t.Errorf("error = %v, want stack_invalid, problem missing-file, file compose.yaml", e)
	}
}

// Scénario « Aucun fichier Compose ».
func TestADryRunWithoutComposeFileIsAnInvalidStackWithoutFile(t *testing.T) {
	r := newDryRig(t, nil)

	rec := r.check(map[string]any{"compose": []string{}, "files": map[string]string{}})

	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	e := errorOf(t, rec)
	if e["code"] != "stack_invalid" || e["problem"] != "no-compose-file" {
		t.Errorf("error = %v, want stack_invalid and problem no-compose-file", e)
	}
	if _, present := e["file"]; present {
		t.Errorf("error = %v, want no file field", e)
	}
}

// Scénario « Compose qui ne se charge pas ».
func TestADryRunWhoseComposeFileDoesNotLoadShowsNeitherTheLoaderNorThePathsOfTheOperator(t *testing.T) {
	r := newDryRig(t, nil)

	rec := r.check(oneFile("services: [\n  api: {\n"))

	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	e := errorOf(t, rec)
	if e["code"] != "stack_invalid" {
		t.Errorf("code = %v, want stack_invalid", e["code"])
	}
	for _, field := range []string{"problem", "file"} {
		if _, present := e[field]; present {
			t.Errorf("error = %v, want no %s field", e, field)
		}
	}
	if e["title"] != "Compose ne charge pas les fichiers de la stack." {
		t.Errorf("title = %q", e["title"])
	}
	if e["hint"] != "Lancez docker compose config sur ces fichiers pour voir l'erreur." {
		t.Errorf("hint = %q", e["hint"])
	}
	body := rec.Body.String()
	for _, leak := range []string{r.tmp, "nexus-stack-", "yaml:", "line "} {
		if strings.Contains(body, leak) {
			t.Errorf("the body cites %q: %s", leak, body)
		}
	}
}

// Rejet en stack_unsupported : un opérateur sans convertisseur.
func TestADryRunOnAnOperatorWithoutConverterIsUnsupported(t *testing.T) {
	r := newDryRig(t, func(d *application.Deps) { d.Converter = nil })

	rec := r.check(oneFile(dryPlainService))

	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	e := errorOf(t, rec)
	if e["code"] != "stack_unsupported" {
		t.Errorf("code = %v, want stack_unsupported", e["code"])
	}
	if e["title"] != "Cet opérateur ne lance pas de stack." {
		t.Errorf("title = %q", e["title"])
	}
	if e["hint"] != "Les stacks demandent le moteur kubernetes, ou le moteur docker avec NEXUS_OPERATOR_CREDENTIALS_DIR ; visez un tel opérateur." {
		t.Errorf("hint = %q", e["hint"])
	}
}

// Scénario « Dépôt envoyé ».
func TestADryRunThatSendsARepositoryIsAnInvalidRequest(t *testing.T) {
	r := newDryRig(t, nil)
	stack := oneFile(dryPlainService)
	stack["repository"] = map[string]string{"url": "https://forge.test/demo.git", "ref": "ab12cd3"}

	rec := r.check(stack)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	e := errorOf(t, rec)
	if e["code"] != "input_invalid" {
		t.Errorf("code = %v, want input_invalid", e["code"])
	}
	if e["title"] != "La demande n'est pas le document JSON attendu." {
		t.Errorf("title = %q", e["title"])
	}
	if e["hint"] != "Envoyez un objet avec « project » et « stack », sans « repository », de 1 Mio au plus." {
		t.Errorf("hint = %q", e["hint"])
	}
}

func TestADryRunWithoutTokenIsUnauthorized(t *testing.T) {
	r := newDryRig(t, nil)
	body, err := json.Marshal(map[string]any{"project": "demo", "stack": oneFile(dryPlainService)})
	must(t, err)

	rec := r.send(string(body), false)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	if code, _ := errorOf(t, rec)["code"].(string); code != "unauthorized" {
		t.Errorf("code = %q, want unauthorized", code)
	}
}

// Scénario « Aucun run après l'essai ».
func TestADryRunLeavesNoRunNoStackAndNoInputBehind(t *testing.T) {
	r := newDryRig(t, nil)

	for name, stack := range map[string]map[string]any{"accepted": oneFile(dryPlainService), "refused": oneFile(dryPrivilegedService)} {
		if rec := r.check(stack); rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d: %s", name, rec.Code, rec.Body)
		}
	}

	req := httptest.NewRequest("GET", "/v1/runs", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	r.h.ServeHTTP(rec, req)
	if runs, _ := decode(t, rec)["runs"].([]any); rec.Code != http.StatusOK || len(runs) != 0 {
		t.Errorf("GET /v1/runs = %d %s, want no run", rec.Code, rec.Body)
	}
	if r.runs.saves != 0 || r.vault.puts != 0 || r.stacks.puts != 0 || r.ids.issued != 0 {
		t.Errorf("saved runs %d, inputs %d, stacks %d, run ids %d: want none", r.runs.saves, r.vault.puts, r.stacks.puts, r.ids.issued)
	}
}
