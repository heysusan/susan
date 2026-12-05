//go:build e2e

// Scénario de bout en bout de l'opérateur sur un cluster réel : deux projets aux plafonds différents, annulation d'un run
// en file et d'un run en cours, run perdu (Job supprimé), entrées absentes des traces. La consommation de jetons, que l'essai
// rapportait en jouant l'agent avec la clé des jetons de run, est éprouvée en processus : le cas « a usage report is acknowledged »
// de contracttest et internal/operator/ui/httpapi/usage_by_model_functional_test.go.
// Le script e2e/run.sh prépare le cluster et lance ce test : go test -tags e2e ./e2e/
package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

const (
	projectA = "e2e-a" // plafond 1
	projectB = "e2e-b" // plafond 2 ; plafond global 3
	note     = "valeur-secrete-du-scenario"
)

func env(t *testing.T, name string) string {
	t.Helper()
	v := os.Getenv(name)
	if v == "" {
		t.Skipf("%s n'est pas définie : lancez le scénario avec e2e/run.sh", name)
	}
	return v
}

func kubectl(t *testing.T, args ...string) string {
	t.Helper()
	parts := strings.Fields(env(t, "E2E_KUBECTL"))
	out, err := exec.Command(parts[0], append(parts[1:], args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("kubectl %v : %v\n%s", args, err, out)
	}
	return string(out)
}

// api appelle les routes de l'opérateur que le tableau de bord relaie sous /api/operator, avec le jeton client que la commande
// susan présente (SUSAN_TOKEN) : l'essai ne lit aucun jeton dans un Secret du cluster.
type api struct {
	t         *testing.T
	dashboard string
	base      string
	token     string
	client    *http.Client
}

func newAPI(t *testing.T) *api {
	dashboard := env(t, "E2E_DASHBOARD")
	return &api{t: t, dashboard: dashboard, base: dashboard + "/api/operator", token: env(t, "SUSAN_TOKEN"), client: &http.Client{Timeout: 15 * time.Second}}
}

func (a *api) call(method, path string, body any, into any) int {
	a.t.Helper()
	var reader io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		reader = bytes.NewReader(raw)
	}
	req, _ := http.NewRequest(method, a.base+path, reader)
	req.Header.Set("Authorization", "Bearer "+a.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.client.Do(req)
	if err != nil {
		a.t.Fatalf("%s %s : %v", method, path, err)
	}
	defer resp.Body.Close()
	if into != nil {
		if err := json.NewDecoder(resp.Body).Decode(into); err != nil {
			a.t.Fatalf("%s %s : réponse illisible : %v", method, path, err)
		}
	}
	return resp.StatusCode
}

type run struct {
	ID            string `json:"id"`
	Project       string `json:"project"`
	State         string `json:"state"`
	QueuePosition *int   `json:"queue_position"`
	ExitCode      *int   `json:"exit_code"`
	Inputs        []string
	Usage         struct {
		Total     uint64 `json:"total"`
		Breakdown any    `json:"breakdown"`
	} `json:"usage"`
}

// submit lance le run par POST /api/runs du tableau de bord : le relais ne passe pas POST /v1/runs à l'opérateur.
func (a *api) submit(project string, hold int) string {
	a.t.Helper()
	var started struct {
		Run run `json:"run"`
	}
	order := map[string]any{"project": project, "workflow": "e2e-hold", "inputs": map[string]string{"hold": fmt.Sprint(hold), "note": note}}
	orders := *a
	orders.base = a.dashboard + "/api"
	if status := orders.call("POST", "/runs", order, &started); status != http.StatusCreated {
		a.t.Fatalf("la demande dans %s répond %d", project, status)
	}
	return started.Run.ID
}

func (a *api) get(id string) run {
	a.t.Helper()
	var r run
	if status := a.call("GET", "/v1/runs/"+id, nil, &r); status != http.StatusOK {
		a.t.Fatalf("lecture de %s : %d", id, status)
	}
	return r
}

func eventually(t *testing.T, timeout time.Duration, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("délai dépassé : %s", what)
		}
		time.Sleep(time.Second)
	}
}

// occupied counts the runs that hold a slot, per project, among the given runs.
func (a *api) occupied(ids ...string) map[string]int {
	counts := map[string]int{}
	for _, id := range ids {
		if r := a.get(id); r.State == "starting" || r.State == "running" {
			counts[r.Project]++
		}
	}
	return counts
}

func TestScenario(t *testing.T) {
	a := newAPI(t)

	// Deux projets, plafonds 1 et 2, plafond global 3.
	a1, a2, a3 := a.submit(projectA, 120), a.submit(projectA, 45), a.submit(projectA, 45)
	b1, b2 := a.submit(projectB, 120), a.submit(projectB, 120)
	all := []string{a1, a2, a3, b1, b2}

	eventually(t, 90*time.Second, "a1, b1 et b2 en cours", func() bool {
		counts := a.occupied(all...)
		if counts[projectA] > 1 || counts[projectB] > 2 || counts[projectA]+counts[projectB] > 3 {
			t.Fatalf("un plafond est dépassé : %v", counts)
		}
		return a.get(a1).State == "running" && a.get(b1).State == "running" && a.get(b2).State == "running"
	})
	for id, want := range map[string]int{a2: 1, a3: 2} {
		r := a.get(id)
		if r.State != "queued" || r.QueuePosition == nil || *r.QueuePosition != want {
			got := -1 // aucun rang rendu
			if r.QueuePosition != nil {
				got = *r.QueuePosition
			}
			t.Fatalf("%s : état %s, rang %d, attendu queued au rang %d", id, r.State, got, want)
		}
	}

	// Annulation d'un run en file : immédiate, et le suivant avance.
	if status := a.call("POST", "/v1/runs/"+a3+"/cancel", nil, nil); status != http.StatusOK {
		t.Fatalf("annulation de %s : %d", a3, status)
	}
	if r := a.get(a3); r.State != "cancelled" {
		t.Fatalf("%s : %s, attendu cancelled aussitôt", a3, r.State)
	}

	// Annulation d'un run en cours : l'agent confirme, puis le Job disparaît.
	if status := a.call("POST", "/v1/runs/"+b2+"/cancel", nil, nil); status != http.StatusOK {
		t.Fatalf("annulation de %s : %d", b2, status)
	}
	eventually(t, 60*time.Second, "b2 annulé", func() bool { return a.get(b2).State == "cancelled" })

	// Run perdu : le Job du run disparaît, l'agent se tait, la place revient au run suivant du projet.
	kubectl(t, "-n", projectA, "delete", "job", "nexus-run-"+a1, "--wait=false")
	eventually(t, 60*time.Second, "a1 perdu", func() bool { return a.get(a1).State == "lost" })
	eventually(t, 60*time.Second, "a2 en cours après la place libérée", func() bool { return a.get(a2).State == "running" })

	// Fin normale : b1 et a2 se terminent avec le code 0.
	for _, id := range []string{b1, a2} {
		eventually(t, 180*time.Second, id+" terminé", func() bool { return a.get(id).State == "completed" })
		if r := a.get(id); r.ExitCode == nil || *r.ExitCode != 0 {
			t.Errorf("%s : code de sortie %v", id, r.ExitCode)
		}
	}

	// Les valeurs des entrées ne sont ni dans le journal de l'opérateur, ni dans les ressources, ni dans les Secret du run.
	if logs := kubectl(t, "-n", "nexus-system", "logs", "deploy/nexus-operator", "--all-containers", "--tail=-1"); strings.Contains(logs, note) {
		t.Error("le journal de l'opérateur contient la valeur d'une entrée")
	}
	for _, id := range all {
		project := a.get(id).Project
		if specs := kubectl(t, "-n", project, "get", "workflowrun", id, "-o", "json"); strings.Contains(specs, note) {
			t.Errorf("la ressource de %s contient la valeur d'une entrée", id)
		}
		if jobs := kubectl(t, "-n", project, "get", "jobs", "-l", "nexus.dashboard/run="+id, "-o", "json"); strings.Contains(jobs, note) {
			t.Errorf("le Job de %s contient la valeur d'une entrée", id)
		}
	}
	for _, id := range []string{b1, b2, a3} { // terminés ou annulés : le Secret des entrées est supprimé
		project := a.get(id).Project
		if out := kubectl(t, "-n", project, "get", "secret", "-o", "name"); strings.Contains(out, "nexus-inputs-"+id) {
			t.Errorf("le Secret des entrées de %s existe encore", id)
		}
	}
}
