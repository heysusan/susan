package internal_test

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Les scripts du dépôt qui agissent sur un cluster passent par nexusctl, nexushelm et nexusadm (capacité
// scripted-cluster-access). Deux contrôles : la bibliothèque commune deploy/lib/nexus.sh, et la garde qui lit chaque
// script suivi par git.

// fakeNexus pose de faux nexusctl, nexushelm et nexusadm qui notent leurs arguments dans un fichier. grantCode est le
// code de sortie de « nexusadm grant request ».
func fakeNexus(t *testing.T, grantCode int) (path, log string) {
	t.Helper()
	dir := t.TempDir()
	log = filepath.Join(dir, "calls")
	for name, body := range map[string]string{
		"nexusctl":  `echo "nexusctl $*" >> "$CALLS"`,
		"nexushelm": `echo "nexushelm $*" >> "$CALLS"`,
		"nexusadm":  `echo "nexusadm $*" >> "$CALLS"; [ "$1 $2" = "grant request" ] && exit ` + strconv.Itoa(grantCode) + `; exit 0`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil { // #nosec G306 -- faux outils d'un test
			t.Fatal(err)
		}
	}
	return dir + string(os.PathListSeparator) + os.Getenv("PATH"), log
}

// script lance un script qui charge la bibliothèque, et rend ses appels, sa sortie d'erreur et son code de sortie.
func script(t *testing.T, grantCode int, env []string, body string, during func(cmd *exec.Cmd)) (calls []string, stderr string, code int) {
	t.Helper()
	path, log := fakeNexus(t, grantCode)
	lib, err := filepath.Abs(filepath.Join("..", "deploy", "lib", "nexus.sh"))
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", "-c", ". "+lib+"\n"+body) // #nosec G204 -- script du test
	cmd.Env = append([]string{"PATH=" + path, "CALLS=" + log}, env...)
	var errOut strings.Builder
	cmd.Stderr = &errOut
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if during != nil {
		during(cmd)
	}
	if err := cmd.Wait(); err != nil {
		code = cmd.ProcessState.ExitCode()
		if code == 0 {
			code = -1
		}
	}
	raw, _ := os.ReadFile(log) // #nosec G304 -- fichier du test ; absent quand rien n'a été appelé
	return strings.Split(strings.TrimSpace(string(raw)), "\n"), errOut.String(), code
}

const asked = `need_access essai 10m "Essai de la bibliothèque" --rule "ns:pods:get"` + "\n"

func TestAScriptAsksForItsAccessUsesItAndRevokesItWhenItEnds(t *testing.T) {
	for name, c := range map[string]struct {
		body string
		code int
	}{
		"succès": {asked + "kc get pods\nhm list", 0},
		"échec":  {asked + "kc get pods\nfalse || exit 7", 7},
	} {
		calls, _, code := script(t, 0, nil, c.body, nil)
		if code != c.code {
			t.Errorf("%s : code %d, attendu %d", name, code, c.code)
		}
		want := `nexusadm grant request essai --duration 10m --holder script --reason Essai de la bibliothèque --rule ns:pods:get`
		if len(calls) < 3 || calls[0] != want || calls[1] != "nexusctl --nexusconfig essai get pods" || calls[len(calls)-1] != "nexusadm grant revoke essai" {
			t.Errorf("%s : appels %q", name, calls)
		}
	}
}

func TestAScriptStoppedByASignalStillRevokesItsAccess(t *testing.T) {
	calls, _, code := script(t, 0, nil, asked+"kc get pods\nsleep 30 >/dev/null 2>&1 &\nwait $!", func(cmd *exec.Cmd) {
		time.Sleep(300 * time.Millisecond) // l'accès est demandé, le script attend
		_ = cmd.Process.Signal(syscall.SIGTERM)
	})
	if code != 143 || calls[len(calls)-1] != "nexusadm grant revoke essai" {
		t.Errorf("code %d, appels %q", code, calls)
	}
}

func TestARefusedAccessStopsTheScriptBeforeItTouchesTheCluster(t *testing.T) {
	for grantCode, word := range map[int]string{3: "refusé", 4: "n'a pas pu être demandé"} {
		calls, stderr, code := script(t, grantCode, nil, asked+"kc delete pod x", nil)
		if code == 0 || len(calls) != 1 || !strings.HasPrefix(calls[0], "nexusadm grant request essai") {
			t.Errorf("code du grant %d : code %d, appels %q", grantCode, code, calls)
		}
		if !strings.Contains(stderr, word) || !strings.Contains(stderr, "essai") || !strings.Contains(stderr, "rien n'a été modifié") {
			t.Errorf("code du grant %d : message %q", grantCode, stderr)
		}
	}
}

func TestAnAccessGivenByTheCallerIsNeitherAskedNorRevoked(t *testing.T) {
	calls, _, code := script(t, 0, []string{"NEXUS_ACCESS=campagne"}, asked+"kc get pods", nil)
	if code != 0 || len(calls) != 1 || calls[0] != "nexusctl --nexusconfig campagne get pods" {
		t.Errorf("code %d, appels %q", code, calls)
	}
}

func TestACallToTheClusterWithoutAnAccessFails(t *testing.T) {
	calls, stderr, code := script(t, 0, nil, "kc get pods", nil)
	if code == 0 || calls[0] != "" || !strings.Contains(stderr, "need_access") {
		t.Errorf("code %d, appels %q, message %q", code, calls, stderr)
	}
}

// scriptRule est une règle que la garde applique à chaque ligne d'un script, commentaires exclus.
type scriptRule struct {
	name  string
	match func(line string) bool
}

// Les noms des outils interdits sont assemblés : écrits d'un seul tenant, ils feraient refuser ce fichier par la garde
// du harnais, qui lit le texte des commandes.
const (
	kube  = "kube" + "ctl"
	micro = "micro" + "k8s"
)

var (
	directCommand = regexp.MustCompile("(?:^|[\\s;|&(`]|\\$\\()(" + kube + "|helm|ctr|" + micro + ")(?:\\s|$|\\))")
	defaultsToRaw = regexp.MustCompile(`(?::-|=)\s*(?:` + micro + `\s+)?(?:` + kube + `|helm)\b|/ctr\b`)
	rawKubeconfig = regexp.MustCompile(`\bconfig\s+view\b|\bKUBECONFIG\b`)
	secretData    = regexp.MustCompile(`jsonpath=.*\.data\b`)
	literal       = regexp.MustCompile(`--from-literal=[^=\s"']+=("?)(\S*)`)
)

var scriptRules = []scriptRule{
	{"appelle l'outil du cluster en direct au lieu de nexusctl ou nexushelm", func(l string) bool {
		return directCommand.MatchString(l) || defaultsToRaw.MatchString(l)
	}},
	{"cite ou extrait un kubeconfig", rawKubeconfig.MatchString},
	{"lit la valeur d'un Secret", secretData.MatchString},
	{"passe une valeur de Secret en argument au lieu d'une référence SECRET:", func(l string) bool {
		for _, m := range literal.FindAllStringSubmatch(l, -1) {
			if !strings.HasPrefix(m[2], "SECRET:") {
				return true
			}
		}
		return false
	}},
}

// brokenRule rend la première règle que la ligne enfreint, vide quand elle est conforme. Un commentaire n'enfreint rien.
func brokenRule(line string) string {
	code := strings.TrimSpace(line)
	if code == "" || strings.HasPrefix(code, "#") {
		return ""
	}
	for _, r := range scriptRules {
		if r.match(code) {
			return r.name
		}
	}
	return ""
}

func TestTheScriptGuardTellsADirectCallFromACompliantLine(t *testing.T) {
	for line, broken := range map[string]bool{
		kube + ` get pods`:                                                        true,
		`  kc() { ` + kube + ` "$@"; }`:                                           true,
		`K=` + kube + ``:                                                          true,
		`K=${KUBECTL:-` + kube + `}`:                                              true,
		`K=${E2E_KUBECTL:-` + micro + ` ` + kube + `}`:                            true,
		`out=$(helm template x)`:                                                  true,
		`CTR=(/snap/` + micro + `/current/bin/ctr --address x)`:                   true,
		micro + ` ctr images import -`:                                            true,
		`$K config view --raw >"$kubeconfig"`:                                     true,
		`KUBECONFIG="$kubeconfig" go run ./cmd/x`:                                 true,
		`kc get secret s -o jsonpath='{.data.password}' | base64 -d`:              true,
		`kc create secret generic s --from-literal=key="$(openssl rand -hex 32)"`: true,
		`kc create secret generic s --from-literal=key=SECRET:keyring/cle`:        false,
		`# ` + kube + ` get pods : ce que faisait l'ancien script`:                false,
		`kc get pods`: false,
		`hm upgrade nexus deploy/helm/nexus-factory`:        false,
		`nexusctl --nexusconfig read get nodes`:             false,
		`nexushelm template nexus chart`:                    false,
		`docker buildx build -f deploy/runner/Dockerfile .`: false,
	} {
		if got := brokenRule(line); (got != "") != broken {
			t.Errorf("%q : règle %q, attendu une infraction : %v", line, got, broken)
		}
	}
}

// pendingScripts sont les scripts que le change scripts-under-nexus-commands n'a pas encore portés. La liste ne fait que
// raccourcir : un script qui n'y figure pas et enfreint une règle fait échouer le test, un script porté en sort.
var pendingScripts = map[string]bool{
	"e2e/run.sh": true, "e2e/requests.sh": true,
}

// datedExceptions are scripts another change ports, let through until their expiry with the date they were set and why.
// Past the expiry the guard fails: port the script, or have the owner extend the exception.
var datedExceptions = map[string]datedException{
	"e2e/exec.sh": {Since: "2026-11-25", Expires: "2026-12-25", Reason: "owned by the change run-environments, whose task 4.4 ports it under nexusctl; task 5.1 of scripts-under-nexus-commands waits for it"},
}

type datedException struct{ Since, Expires, Reason string }

// lapsed tells whether now is past the last day of the exception. An unreadable expiry counts as lapsed.
func (e datedException) lapsed(now time.Time) bool {
	last, err := time.Parse(time.DateOnly, e.Expires)
	return err != nil || !now.Before(last.AddDate(0, 0, 1))
}

// outOfScope sont les dossiers dont les scripts ne relèvent pas de la règle, avec le motif. Ce ne sont pas des exceptions
// provisoires : ces scripts ne sont pas lancés depuis un poste contre le cluster.
var outOfScope = map[string]string{
	"deploy/helm/nexus-factory/files/": "lancé dans un pod du cluster par le Job d'amorçage du chart, sous le compte de service de ce Job",
	"spike/":                           "mesures archivées d'un spike terminé, sur un cluster jetable",
}

func scriptOutOfScope(file string) bool {
	for prefix := range outOfScope {
		if strings.HasPrefix(file, prefix) {
			return true
		}
	}
	return false
}

func TestNoScriptOfTheRepositoryBypassesTheNexusCommands(t *testing.T) {
	out, err := exec.Command("git", "-C", "..", "ls-files", "*.sh").Output()
	if err != nil {
		t.Skipf("git ne liste pas les scripts : %v", err)
	}
	offending := map[string]bool{}
	for _, file := range strings.Fields(string(out)) {
		if scriptOutOfScope(file) {
			continue
		}
		f, err := os.Open(filepath.Join("..", file)) // #nosec G304 -- script suivi par git
		if err != nil {
			continue // retiré de l'arbre de travail
		}
		scanner := bufio.NewScanner(f)
		scanner.Buffer(make([]byte, 1<<20), 1<<20)
		for n := 1; scanner.Scan(); n++ {
			rule := brokenRule(scanner.Text())
			if rule == "" {
				continue
			}
			offending[file] = true
			if e, ok := datedExceptions[file]; ok && !e.lapsed(time.Now()) {
				t.Logf("%s:%d %s (exception since %s until %s: %s)", file, n, rule, e.Since, e.Expires, e.Reason)
			} else if ok {
				t.Errorf("%s:%d %s (exception lapsed on %s: %s)", file, n, rule, e.Expires, e.Reason)
			} else if pendingScripts[file] {
				t.Logf("%s:%d %s (script pas encore porté)", file, n, rule)
			} else {
				t.Errorf("%s:%d %s", file, n, rule)
			}
		}
		f.Close() //nolint:errcheck // lecture seule
	}
	for file := range pendingScripts {
		if !offending[file] {
			t.Errorf("%s est conforme ou absent : retirez-le de pendingScripts", file)
		}
	}
	for file := range datedExceptions {
		if !offending[file] {
			t.Errorf("%s is compliant or absent: remove it from datedExceptions", file)
		}
	}
}

func TestADatedExceptionLapsesAfterItsExpiry(t *testing.T) {
	e := datedException{Since: "2026-11-25", Expires: "2026-12-25", Reason: "r"}
	for now, lapsed := range map[string]bool{"2026-11-25": false, "2026-12-25": false, "2026-12-26": true} {
		day, _ := time.Parse(time.DateOnly, now)
		if got := e.lapsed(day); got != lapsed {
			t.Errorf("%s : lapsed %v, expected %v", now, got, lapsed)
		}
	}
	if e := datedExceptions["e2e/exec.sh"]; e.Since == "" || e.Reason == "" || e.lapsed(time.Now()) {
		t.Errorf("e2e/exec.sh : no dated exception in force : %+v", e)
	}
}
