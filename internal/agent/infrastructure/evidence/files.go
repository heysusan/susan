// Package evidence rassemble, à la fin d'un run en échec, ce que le pod perdra avec lui : les rapports qu'awf écrit dans
// .awf/status du clone et le dernier message du modèle, lu dans la session de Claude Code. awf n'enregistre pas la sortie
// d'une étape d'agent qui échoue : sans cette preuve, « Invalid API key » ne sort jamais du pod.
package evidence

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/gplanchat/susan/internal/agent/application"
)

const (
	sessionTail = 256 << 10 // fin d'une session lue : le dernier message y est, la consigne du début n'y est pas forcément
	reportMax   = 2 << 10   // un rapport d'awf tient en quelques centaines d'octets
)

// Files lit les rapports d'awf sous WorkDir/.awf/status et la session la plus récente sous ClaudeDir/projects.
type Files struct {
	WorkDir   string // dossier de travail d'awf, le clone ; vide : le dossier courant
	ClaudeDir string // dossier de Claude Code (CLAUDE_CONFIG_DIR, ou $HOME/.claude) ; vide : pas de message du modèle
}

var _ application.Evidence = Files{}

// Collect rend une ligne pour le message du modèle, puis une par rapport. Un fichier illisible est laissé de côté.
func (f Files) Collect() string {
	var b strings.Builder
	if f.ClaudeDir != "" {
		if msg := lastModelMessage(newest(filepath.Join(f.ClaudeDir, "projects", "*", "*.jsonl"))); msg != "" {
			b.WriteString("claude: " + msg + "\n")
		}
	}
	dir := f.WorkDir
	if dir == "" {
		dir = "."
	}
	reports, _ := filepath.Glob(filepath.Join(dir, ".awf", "status", "*.json")) // motif fixe : Glob n'échoue pas
	sort.Strings(reports)
	for _, r := range reports {
		raw, err := readAtMost(r, false, reportMax)
		if err != nil || len(raw) == 0 {
			continue
		}
		var compact bytes.Buffer
		line := strings.Join(strings.Fields(string(raw)), " ")
		if json.Compact(&compact, raw) == nil {
			line = compact.String()
		}
		b.WriteString(".awf/status/" + filepath.Base(r) + ": " + line + "\n")
	}
	return b.String()
}

// newest est le fichier le plus récent du motif ; vide sans fichier.
func newest(pattern string) string {
	files, _ := filepath.Glob(pattern) // motif fixe : Glob n'échoue pas
	best, bestTime := "", int64(0)
	for _, f := range files {
		if info, err := os.Stat(f); err == nil && info.ModTime().UnixNano() > bestTime {
			best, bestTime = f, info.ModTime().UnixNano()
		}
	}
	return best
}

// readAtMost lit au plus max octets d'un fichier : les premiers, ou les derniers avec fromEnd.
func readAtMost(path string, fromEnd bool, max int64) ([]byte, error) {
	file, err := os.Open(path) // #nosec G304 -- fichiers du pod du run
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if fromEnd {
		if info, err := file.Stat(); err == nil && info.Size() > max {
			if _, err := file.Seek(info.Size()-max, io.SeekStart); err != nil {
				return nil, err
			}
		}
	}
	return io.ReadAll(io.LimitReader(file, max))
}

type entry struct {
	Type              string `json:"type"`
	IsAPIErrorMessage bool   `json:"isApiErrorMessage"`
	Error             string `json:"error"`
	Message           struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

// lastModelMessage est le dernier message d'erreur de l'API de la session, précédé de son code, et à défaut le dernier
// texte du modèle. Les messages de l'utilisateur (la consigne du workflow) ne sont jamais lus.
func lastModelMessage(path string) string {
	if path == "" {
		return ""
	}
	raw, err := readAtMost(path, true, sessionTail)
	if err != nil {
		return ""
	}
	apiError, lastText := "", ""
	for _, line := range strings.Split(string(raw), "\n") {
		var e entry
		if json.Unmarshal([]byte(line), &e) != nil || e.Type != "assistant" {
			continue
		}
		text := textOf(e.Message.Content)
		if text == "" {
			continue
		}
		if e.IsAPIErrorMessage {
			apiError = text
			if e.Error != "" {
				apiError = e.Error + ": " + text
			}
			continue
		}
		lastText = text
	}
	if apiError != "" {
		return apiError
	}
	return lastText
}

// textOf joint les blocs de texte d'un contenu de message ; un contenu sans texte (appel d'outil) est vide.
func textOf(content json.RawMessage) string {
	var blocks []struct{ Type, Text string }
	if json.Unmarshal(content, &blocks) != nil {
		return ""
	}
	var parts []string
	for _, b := range blocks {
		if b.Type == "text" && strings.TrimSpace(b.Text) != "" {
			parts = append(parts, strings.Join(strings.Fields(b.Text), " "))
		}
	}
	return strings.Join(parts, " ")
}
