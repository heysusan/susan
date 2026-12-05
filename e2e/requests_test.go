//go:build e2e

package e2e

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// Essai de bout en bout des demandes (tâche 10.1 de agent-requests) : un workflow pose une question, le Job se termine, la réponse
// arrive par le tableau de bord, un nouveau Job restaure l'état et le run finit en completed sans rejouer les étapes terminées.
// Le script e2e/requests.sh prépare le cluster et lance ce test : go test -tags e2e -run TestRequestsScenario ./e2e/
func TestRequestsScenario(t *testing.T) {
	dash := env(t, "E2E_DASHBOARD")
	project := env(t, "E2E_REQUESTS_PROJECT")
	op := newAPI(t)
	client := &http.Client{Timeout: 15 * time.Second}

	do := func(method, path string, body any, into any) int {
		t.Helper()
		var reader io.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			reader = bytes.NewReader(raw)
		}
		req, _ := http.NewRequest(method, dash+path, reader)
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s %s : %v", method, path, err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		if into != nil {
			if err := json.Unmarshal(raw, into); err != nil {
				t.Fatalf("%s %s : réponse illisible : %v\n%s", method, path, err, raw)
			}
		}
		return resp.StatusCode
	}

	var item struct {
		ID string `json:"id"`
	}
	if status := do("POST", "/api/items", map[string]any{"type": "Task", "title": "essai des demandes", "priority": "P1"}, &item); status != 201 {
		t.Fatalf("création de l'item : %d", status)
	}
	var started struct {
		RunID string `json:"run_id"`
	}
	if status := do("POST", "/api/items/"+item.ID+"/runs", map[string]any{"project": project, "workflow": "ask"}, &started); status != 201 || started.RunID == "" {
		t.Fatalf("démarrage du run : %d", status)
	}
	first := started.RunID
	t.Logf("item %s, premier run %s", item.ID, first)

	// Le workflow pose sa question et s'arrête sur waiting : le Job se termine en code 3 et le run de l'opérateur est failed.
	eventually(t, 4*time.Minute, "le premier run se termine", func() bool { return op.get(first).State == "failed" })
	if code := op.get(first).ExitCode; code == nil || *code != 3 {
		t.Fatalf("code de sortie du premier run : %v", code)
	}
	var open struct {
		Requests []struct {
			ID, Run  string
			Sequence int
		} `json:"requests"`
	}
	eventually(t, time.Minute, "la demande est ouverte", func() bool {
		do("GET", "/api/requests?state=open", nil, &open)
		return len(open.Requests) == 1
	})
	request := open.Requests[0]
	var got struct {
		Status string `json:"status"`
	}
	do("GET", "/api/items/"+item.ID, nil, &got)
	t.Logf("demande %s, statut de l'item : %s", request.ID, got.Status)
	if got.Status != "awaiting-answer" {
		t.Errorf("statut de l'item : %q", got.Status)
	}

	// La réponse déclenche un nouveau Job : l'état de la chaîne est restauré et awf reprend à l'étape de décision.
	// Le projet peut déjà contenir d'autres runs (les essais de panne tournent avant celui-ci) : seul le run créé par la réponse compte.
	known := map[string]bool{}
	var before struct {
		Runs []run `json:"runs"`
	}
	op.call("GET", "/v1/runs?project="+project, nil, &before)
	for _, r := range before.Runs {
		known[r.ID] = true
	}
	if status := do("POST", "/api/requests/"+url.PathEscape(request.ID)+"/answer", map[string]any{"answer": "A"}, nil); status != 202 {
		t.Fatalf("réponse : %d", status)
	}
	var resumed string
	eventually(t, 4*time.Minute, "le run repris se termine en completed", func() bool {
		var list struct {
			Runs []run `json:"runs"`
		}
		op.call("GET", "/v1/runs?project="+project, nil, &list)
		for _, r := range list.Runs {
			if known[r.ID] {
				continue
			}
			if r.State == "completed" {
				resumed = r.ID
				return true
			}
			if r.State == "failed" || r.State == "lost" {
				t.Fatalf("le run repris %s est %s", r.ID, r.State)
			}
		}
		return false
	})
	t.Logf("run repris %s", resumed)

	// Aucune étape terminée n'est rejouée : le premier Job a exécuté « before », le Job de reprise repart de « check ».
	firstLog := kubectl(t, "-n", project, "logs", "-l", "nexus.dashboard/run="+first, "--tail=-1")
	resumedLog := kubectl(t, "-n", project, "logs", "-l", "nexus.dashboard/run="+resumed, "--tail=-1")
	if !strings.Contains(firstLog, "before") {
		t.Errorf("le premier Job n'a pas exécuté « before » :\n%s", firstLog)
	}
	if !strings.Contains(resumedLog, "from=check") || strings.Contains(resumedLog, "before") {
		t.Errorf("le Job de reprise ne repart pas de « check » sans rejouer « before » :\n%s", resumedLog)
	}
	if strings.Contains(firstLog+resumedLog, "valeur-secrete") {
		t.Error("une valeur d'entrée est dans les journaux")
	}
}
