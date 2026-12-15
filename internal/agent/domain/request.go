package domain

import (
	"encoding/json"
	"strings"
)

// Request est une question qu'un workflow pose à l'humain en l'écrivant sur la sortie d'une étape, sur une ligne :
//
//	{"awf_request": {"kind": "decision", "question": "A ou B ?", "options": ["A", "B"], "resume_step": "use"}}
//
// C'est le chemin de repli du plugin (constat 59). QuestionID vaut l'étape de reprise quand elle n'est pas donnée, comme
// pour l'opération `ask` du plugin : les deux voies produisent alors la même demande.
type Request struct {
	QuestionID  string   `json:"question_id"`
	Kind        string   `json:"kind"`
	Question    string   `json:"question"`
	Options     []string `json:"options"`
	Recommended string   `json:"recommended"`
	ResumeStep  string   `json:"resume_step"`
	Input       string   `json:"input"` // awf input that receives the answer at the resumption, empty when the line names none
}

// InvalidRequestOutputError signale une ligne `awf_request` mal formée. Field nomme le champ fautif, vide si la ligne n'est
// pas du JSON.
type InvalidRequestOutputError struct {
	Field string
	Err   error
}

func (*InvalidRequestOutputError) Error() string {
	return "La ligne awf_request d'une étape est invalide : elle doit être un objet JSON avec kind, question et resume_step."
}
func (e *InvalidRequestOutputError) Unwrap() error { return e.Err }

// ParseRequest cherche, en partant de la fin de la sortie, la dernière ligne qui porte une demande. Elle rend nil sans erreur
// quand aucune ligne n'en porte, et une erreur quand une ligne marquée est mal formée. Le reste de la sortie n'est pas lu.
func ParseRequest(output string) (*Request, error) {
	lines := strings.Split(output, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(line, "{") || !strings.Contains(line, `"awf_request"`) {
			continue
		}
		var wrapper struct {
			Request *Request `json:"awf_request"`
		}
		if err := json.Unmarshal([]byte(line), &wrapper); err != nil || wrapper.Request == nil {
			return nil, &InvalidRequestOutputError{Err: err}
		}
		r := wrapper.Request
		for _, f := range []struct{ name, value string }{{"kind", r.Kind}, {"question", r.Question}, {"resume_step", r.ResumeStep}} {
			if strings.TrimSpace(f.value) == "" {
				return nil, &InvalidRequestOutputError{Field: f.name}
			}
		}
		if r.QuestionID == "" {
			r.QuestionID = r.ResumeStep
		}
		return r, nil
	}
	return nil, nil
}
