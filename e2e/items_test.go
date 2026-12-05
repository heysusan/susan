//go:build e2e

package e2e

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Essai d'un item de bout en bout (tâche 10.5 de agent-requests), avec un vrai Forgejo dans le cluster :
//
//	backlog         l'item est créé avec le nom de son change
//	ready           vous le confirmez ; le tableau de bord fait valider le change par openspec
//	in-progress     un run démarre pour l'item
//	awaiting-answer le workflow pose une question
//	in-progress     vous répondez, le run reprend et se termine
//	in-review       une PR s'ouvre sur la branche de l'item
//	done            la PR est fusionnée sur Forgejo
//
// L'essai tient le rôle de l'agent côté Forgejo : il crée la branche, la PR et la fusion par l'API de Forgejo, car le pod d'un run n'a
// pas le dépôt du projet (sa livraison reste à faire) et que sa politique réseau ferme les adresses privées. Le lien entre la PR et
// l'item est le nom de la branche, égal au nom du change. Le tableau de bord relit Forgejo toutes les 3 secondes ici.
//
// Le script e2e/requests.sh prépare le cluster (Forgejo, change factice monté dans le pod du tableau de bord) et lance cet essai.
const (
	itemChange = "e2e-item"
	forgeOwner = "tester"
	forgeRepo  = "e2e-item"
)

type forgejo struct {
	t      *testing.T
	base   string
	auth   string
	client *http.Client
}

func newForgejo(t *testing.T) *forgejo {
	return &forgejo{t: t, base: env(t, "E2E_FORGEJO"), auth: env(t, "E2E_FORGEJO_AUTH"), client: &http.Client{Timeout: 15 * time.Second}}
}

func (f *forgejo) do(method, path string, body any, into any) int {
	f.t.Helper()
	var reader io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		reader = bytes.NewReader(raw)
	}
	req, _ := http.NewRequest(method, f.base+"/api/v1"+path, reader)
	user, pass, _ := strings.Cut(f.auth, ":")
	req.SetBasicAuth(user, pass)
	req.Header.Set("Content-Type", "application/json")
	resp, err := f.client.Do(req)
	if err != nil {
		f.t.Fatalf("Forgejo %s %s : %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if into != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, into); err != nil {
			f.t.Fatalf("Forgejo %s %s : réponse illisible : %v\n%s", method, path, err, raw)
		}
	}
	return resp.StatusCode
}

// must échoue sauf pour l'un des codes attendus.
func (f *forgejo) must(method, path string, body any, into any, want ...int) {
	f.t.Helper()
	status := f.do(method, path, body, into)
	for _, w := range want {
		if status == w {
			return
		}
	}
	f.t.Fatalf("Forgejo %s %s : %d, attendu %v", method, path, status, want)
}

func TestItemLifecycle(t *testing.T) {
	project := env(t, "E2E_REQUESTS_PROJECT")
	d, op, forge := newDash(t), newAPI(t), newForgejo(t)
	repo := "/repos/" + forgeOwner + "/" + forgeRepo

	// Dépôt neuf : une exécution précédente a pu en laisser un.
	forge.must("DELETE", repo, nil, nil, 204, 404)
	forge.must("POST", "/user/repos", map[string]any{"name": forgeRepo, "auto_init": true, "default_branch": "main"}, nil, 201)

	// Un item dont le change n'existe pas ne se confirme pas : le tableau de bord fait vraiment valider le change.
	var ghost struct {
		ID string `json:"id"`
	}
	if status := d.do("POST", "/api/items", map[string]any{"type": "Task", "title": "change inconnu", "priority": "P2", "change": "ghost"}, &ghost); status != 201 {
		t.Fatalf("création de l'item au change inconnu : %d", status)
	}
	if status := d.do("POST", "/api/items/"+ghost.ID+"/confirmation", nil, nil); status != 422 {
		t.Errorf("confirmation d'un change inconnu : %d, attendu 422", status)
	}
	if got := d.itemStatus(ghost.ID); got != "backlog" {
		t.Errorf("statut de l'item au change inconnu : %q, attendu backlog", got)
	}

	var item struct {
		ID string `json:"id"`
	}
	if status := d.do("POST", "/api/items", map[string]any{"type": "Task", "title": "essai de bout en bout", "priority": "P1", "change": itemChange}, &item); status != 201 {
		t.Fatalf("création de l'item : %d", status)
	}

	var seen []string
	reach := func(want string, within time.Duration) {
		t.Helper()
		eventually(t, within, "statut "+want, func() bool {
			got := d.itemStatus(item.ID)
			if len(seen) == 0 || seen[len(seen)-1] != got {
				seen = append(seen, got)
				t.Logf("statut de l'item : %s", got)
			}
			return got == want
		})
	}

	reach("backlog", 5*time.Second)

	// ready : seule transition que vous posez vous-même, après validation du change par openspec dans le pod du tableau de bord.
	if status := d.do("POST", "/api/items/"+item.ID+"/confirmation", nil, nil); status != 200 {
		t.Fatalf("confirmation : %d", status)
	}
	reach("ready", 10*time.Second)

	// in-progress : un run démarre pour l'item.
	known := map[string]bool{}
	var before struct {
		Runs []run `json:"runs"`
	}
	op.call("GET", "/v1/runs?project="+project, nil, &before)
	for _, r := range before.Runs {
		known[r.ID] = true
	}
	var started struct {
		RunID string `json:"run_id"`
	}
	if status := d.do("POST", "/api/items/"+item.ID+"/runs", map[string]any{"project": project, "workflow": "ask"}, &started); status != 201 || started.RunID == "" {
		t.Fatalf("démarrage du run : %d", status)
	}
	reach("in-progress", 30*time.Second)

	// awaiting-answer : le workflow pose sa question et s'arrête.
	reach("awaiting-answer", 4*time.Minute)
	var open openRequests
	eventually(t, time.Minute, "la demande est ouverte", func() bool {
		d.do("GET", "/api/requests?state=open", nil, &open)
		return len(open.Requests) == 1
	})
	request := open.Requests[0]

	// in-progress de nouveau : vous répondez, le run reprend.
	// Le test répond dès que la demande apparaît, avant que le pod du premier run ait envoyé son fichier d'état : la réponse est alors
	// enregistrée mais la reprise échoue (502), et c'est à la personne de relancer la reprise, ce que l'interface lui propose. Une
	// personne répond rarement dans la seconde qui suit la question ; les deux chemins sont acceptés.
	answerPath := "/api/requests/" + url.PathEscape(request.ID)
	switch status := d.do("POST", answerPath+"/answer", map[string]any{"answer": "A"}, nil); status {
	case 202:
	case 502:
		t.Log("réponse enregistrée, reprise refusée (le fichier d'état n'est pas encore arrivé) : reprise relancée")
		eventually(t, time.Minute, "la reprise est ordonnée", func() bool { return d.do("POST", answerPath+"/resumption", nil, nil) == 202 })
	default:
		t.Fatalf("réponse : %d", status)
	}
	reach("in-progress", 30*time.Second)
	eventually(t, 4*time.Minute, "le run repris se termine en completed", func() bool {
		var list struct {
			Runs []run `json:"runs"`
		}
		op.call("GET", "/v1/runs?project="+project, nil, &list)
		for _, r := range list.Runs {
			if known[r.ID] || r.ID == started.RunID {
				continue
			}
			if r.State == "failed" || r.State == "lost" {
				t.Fatalf("le run repris %s est %s", r.ID, r.State)
			}
			if r.State == "completed" {
				return true
			}
		}
		return false
	})

	// in-review : la PR s'ouvre sur la branche de l'item.
	forge.must("POST", repo+"/branches", map[string]any{"new_branch_name": itemChange, "old_branch_name": "main"}, nil, 201)
	forge.must("POST", repo+"/contents/e2e.txt", map[string]any{
		"branch": itemChange, "message": "essai de bout en bout", "content": base64.StdEncoding.EncodeToString([]byte("essai\n")),
	}, nil, 201)
	var pr struct {
		Number int `json:"number"`
	}
	forge.must("POST", repo+"/pulls", map[string]any{"head": itemChange, "base": "main", "title": "essai de bout en bout"}, &pr, 201)
	reach("in-review", time.Minute)

	// done : la PR est fusionnée sur Forgejo.
	forge.must("POST", repo+"/pulls/"+strconv.Itoa(pr.Number)+"/merge", map[string]any{"Do": "merge"}, nil, 200)
	reach("done", time.Minute)

	if want := []string{"backlog", "ready", "in-progress", "awaiting-answer", "in-progress", "in-review", "done"}; strings.Join(seen, ",") != strings.Join(want, ",") {
		t.Errorf("statuts observés %v, attendu %v", seen, want)
	}
}
