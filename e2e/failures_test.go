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

// Essais de panne (tâche 10.3 de agent-requests). Le script e2e/requests.sh prépare le cluster et les lance :
//
//	TestAgentKilled          awf est tué pendant une étape : l'agent le constate, le run est failed, le Job n'est pas relancé
//	TestAgentLost            le Job disparaît : l'agent se tait, le run est lost et n'est pas relancé
//	TestControlPlaneRestart  le tableau de bord et l'opérateur redémarrent avec un run suspendu : la demande reste ouverte et
//	                         l'état du run est intact, la réponse reprend le run sans rejouer les étapes terminées

// dash appelle l'API du tableau de bord.
type dash struct {
	t      *testing.T
	base   string
	client *http.Client
}

func newDash(t *testing.T) *dash {
	return &dash{t: t, base: env(t, "E2E_DASHBOARD"), client: &http.Client{Timeout: 15 * time.Second}}
}

func (d *dash) do(method, path string, body any, into any) int {
	d.t.Helper()
	var reader io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		reader = bytes.NewReader(raw)
	}
	req, _ := http.NewRequest(method, d.base+path, reader)
	req.Header.Set("Content-Type", "application/json")
	resp, err := d.client.Do(req)
	if err != nil {
		d.t.Fatalf("%s %s : %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if into != nil {
		if err := json.Unmarshal(raw, into); err != nil {
			d.t.Fatalf("%s %s : réponse illisible : %v\n%s", method, path, err, raw)
		}
	}
	return resp.StatusCode
}

// reachable dit si l'adresse répond, sans échouer : après un redémarrage, la redirection de port revient au bout de quelques secondes.
func reachable(client *http.Client, method, address string, header http.Header) int {
	req, err := http.NewRequest(method, address, nil)
	if err != nil {
		return 0
	}
	req.Header = header
	resp, err := client.Do(req)
	if err != nil {
		return 0
	}
	resp.Body.Close()
	return resp.StatusCode
}

type openRequests struct {
	Requests []struct {
		ID, Run  string
		Sequence int
	} `json:"requests"`
}

// startAsk crée un item et lance le workflow « ask » : il pose sa question et s'arrête sur waiting.
func (d *dash) startAsk(project string) (item, run string) {
	d.t.Helper()
	var created struct {
		ID string `json:"id"`
	}
	if status := d.do("POST", "/api/items", map[string]any{"type": "Task", "title": "essai de panne", "priority": "P1"}, &created); status != 201 {
		d.t.Fatalf("création de l'item : %d", status)
	}
	var started struct {
		RunID string `json:"run_id"`
	}
	if status := d.do("POST", "/api/items/"+created.ID+"/runs", map[string]any{"project": project, "workflow": "ask"}, &started); status != 201 || started.RunID == "" {
		d.t.Fatalf("démarrage du run : %d", status)
	}
	return created.ID, started.RunID
}

func (d *dash) itemStatus(item string) string {
	d.t.Helper()
	var got struct {
		Status string `json:"status"`
	}
	d.do("GET", "/api/items/"+item, nil, &got)
	return got.Status
}

// podsOf liste les pods d'un run.
func podsOf(t *testing.T, project, runID string) []string {
	t.Helper()
	out := strings.Fields(kubectl(t, "-n", project, "get", "pods", "-l", "nexus.dashboard/run="+runID, "-o", "name"))
	return out
}

// killAwf envoie SIGKILL au processus awf du pod. L'image n'a ni pkill ni ps : on parcourt /proc.
func killAwf(t *testing.T, project, pod string) {
	t.Helper()
	kubectl(t, "-n", project, "exec", pod, "--", "sh", "-c",
		`for p in /proc/[0-9]*; do [ "$(cat $p/comm 2>/dev/null)" = awf ] && kill -9 "${p#/proc/}"; done; true`)
}

func TestAgentKilled(t *testing.T) {
	project := env(t, "E2E_REQUESTS_PROJECT")
	op := newAPI(t)

	id := op.submit(project, 300)
	eventually(t, 3*time.Minute, "le run démarre", func() bool { return op.get(id).State == "running" })
	pods := podsOf(t, project, id)
	if len(pods) != 1 {
		t.Fatalf("pods du run : %v", pods)
	}
	// L'étape « hold » dort 300 s : on tue awf en plein milieu.
	killAwf(t, project, pods[0])

	// L'agent, parent d'awf, constate la mort et la rapporte : le run est failed, pas lost, avec un code de sortie.
	eventually(t, time.Minute, "le run est failed", func() bool { return op.get(id).State == "failed" })
	got := op.get(id)
	if got.ExitCode == nil || *got.ExitCode == 0 {
		t.Errorf("code de sortie du run : %v, attendu un code non nul", got.ExitCode)
	}

	// L'état du Job confirme l'échec, et rien ne le relance : un seul pod a existé pour ce run.
	time.Sleep(20 * time.Second)
	job := "job/nexus-run-" + id
	succeeded := strings.TrimSpace(kubectl(t, "-n", project, "get", job, "-o", "jsonpath={.status.succeeded}"))
	failed := strings.TrimSpace(kubectl(t, "-n", project, "get", job, "-o", "jsonpath={.status.failed}"))
	t.Logf("Job %s : succeeded=%q failed=%q, pods=%v", job, succeeded, failed, podsOf(t, project, id))
	if succeeded != "" && succeeded != "0" {
		t.Errorf("le Job est réussi alors qu'awf a été tué")
	}
	if failed == "" || failed == "0" {
		t.Errorf("le Job ne compte aucun pod en échec")
	}
	if n := len(podsOf(t, project, id)); n != 1 {
		t.Errorf("le run a eu %d pods, attendu 1 : le Job a relancé un run failed", n)
	}
	if state := op.get(id).State; state != "failed" {
		t.Errorf("état du run 20 s plus tard : %s", state)
	}
}

func TestAgentLost(t *testing.T) {
	project := env(t, "E2E_REQUESTS_PROJECT")
	op := newAPI(t)

	id := op.submit(project, 300)
	eventually(t, 3*time.Minute, "le run démarre", func() bool { return op.get(id).State == "running" })

	// Le Job disparaît : plus de pod, plus de battement.
	kubectl(t, "-n", project, "delete", "job", "nexus-run-"+id, "--wait=false")
	eventually(t, 2*time.Minute, "le run est lost", func() bool { return op.get(id).State == "lost" })

	// Un run lost n'est pas relancé.
	time.Sleep(20 * time.Second)
	if state := op.get(id).State; state != "lost" {
		t.Errorf("état du run 20 s plus tard : %s", state)
	}
	if pods := podsOf(t, project, id); len(pods) != 0 {
		t.Errorf("pods d'un run lost : %v", pods)
	}
}

func TestControlPlaneRestart(t *testing.T) {
	project := env(t, "E2E_REQUESTS_PROJECT")
	d := newDash(t)
	op := newAPI(t)

	item, first := d.startAsk(project)
	eventually(t, 4*time.Minute, "le premier run se termine", func() bool { return op.get(first).State == "failed" })
	var before openRequests
	eventually(t, time.Minute, "la demande est ouverte", func() bool {
		d.do("GET", "/api/requests?state=open", nil, &before)
		return len(before.Requests) == 1
	})
	request := before.Requests[0]

	// Le tableau de bord (SQLite sur volume) et l'opérateur (runs dans la ressource WorkflowRun) redémarrent avec un run suspendu.
	kubectl(t, "-n", "nexus-system", "rollout", "restart", "deploy/nexus-dashboard", "deploy/nexus-operator")
	kubectl(t, "-n", "nexus-system", "rollout", "status", "deploy/nexus-dashboard", "--timeout=240s")
	kubectl(t, "-n", "nexus-system", "rollout", "status", "deploy/nexus-operator", "--timeout=240s")
	eventually(t, 2*time.Minute, "le tableau de bord répond de nouveau", func() bool {
		return reachable(d.client, "GET", d.base+"/healthz", nil) == 204
	})
	eventually(t, 2*time.Minute, "l'API de l'opérateur répond de nouveau", func() bool {
		return reachable(op.client, "GET", op.base+"/v1/runs", http.Header{"Authorization": {"Bearer " + op.token}}) == 200
	})

	// La demande est intacte : même identifiant, toujours ouverte, l'item attend toujours une réponse, le premier run reste failed.
	var after openRequests
	d.do("GET", "/api/requests?state=open", nil, &after)
	if len(after.Requests) != 1 || after.Requests[0].ID != request.ID {
		t.Fatalf("demandes ouvertes après le redémarrage : %+v, attendu %s", after.Requests, request.ID)
	}
	if status := d.itemStatus(item); status != "awaiting-answer" {
		t.Errorf("statut de l'item après le redémarrage : %q", status)
	}
	if state := op.get(first).State; state != "failed" {
		t.Errorf("état du premier run après le redémarrage : %s", state)
	}

	// L'état du run est intact : la réponse reprend le run à l'étape de décision, sans rejouer « before ».
	known := map[string]bool{}
	var listed struct {
		Runs []run `json:"runs"`
	}
	op.call("GET", "/v1/runs?project="+project, nil, &listed)
	for _, r := range listed.Runs {
		known[r.ID] = true
	}
	if status := d.do("POST", "/api/requests/"+url.PathEscape(request.ID)+"/answer", map[string]any{"answer": "A"}, nil); status != 202 {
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
			if r.State == "failed" || r.State == "lost" {
				t.Fatalf("le run repris %s est %s", r.ID, r.State)
			}
			if r.State == "completed" {
				resumed = r.ID
				return true
			}
		}
		return false
	})
	resumedLog := kubectl(t, "-n", project, "logs", "-l", "nexus.dashboard/run="+resumed, "--tail=-1")
	if strings.Contains(resumedLog, "before") {
		t.Errorf("le Job de reprise a rejoué « before » :\n%s", resumedLog)
	}
	// awf n'imprime pas la sortie des étapes. La réponse est arrivée au run si l'étape « check » a réussi et mené à la fin : sans
	// réponse, « check » échoue, le run repasse par la question et s'arrête sur « waiting ».
	if strings.Contains(resumedLog, "waiting") || !strings.Contains(resumedLog, "step=done status=completed") {
		t.Errorf("le run repris ne s'est pas terminé par la réponse :\n%s", resumedLog)
	}
}
