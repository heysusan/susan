package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

// stackCheckJSON asks for a dry run of a stack. It has no repository: a dry run clones nothing, and the decoder rejects the
// field as unknown.
type stackCheckJSON struct {
	Project string `json:"project"`
	Stack   struct {
		Compose   []string          `json:"compose"`
		Files     map[string]string `json:"files"`
		Profiles  []string          `json:"profiles"`
		AllowRoot []string          `json:"allow_root"`
		Image     string            `json:"image"`
	} `json:"stack"`
}

type stackReportJSON struct {
	Verdict  string        `json:"verdict"`
	Warnings []warningJSON `json:"warnings"`
}

func (h *handler) checkStack(w http.ResponseWriter, r *http.Request) {
	var body stackCheckJSON
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		h.failCheck(w, &badBodyError{})
		return
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		h.failCheck(w, &badBodyError{})
		return
	}
	s := body.Stack
	report, err := h.op.CheckStack(r.Context(), domain.ProjectID(body.Project), domain.Stack{
		Compose: s.Compose, Files: s.Files, Profiles: s.Profiles, AllowRoot: s.AllowRoot, Image: s.Image,
	})
	if err != nil {
		h.failCheck(w, err)
		return
	}
	list := append([]warningJSON{}, warnings(report.Warnings)...) // [] and never null for a report without finding
	h.write(w, http.StatusOK, stackReportJSON{Verdict: string(report.Verdict), Warnings: list})
}

// failCheck translates the three errors whose text differs on the dry run, then leaves the others to fail. The cause of a
// conversion error is neither answered nor logged: the message of the Compose loader can cite the files and the paths of
// the operator.
func (h *handler) failCheck(w http.ResponseWriter, err error) {
	var (
		unsupported *application.StackUnsupportedError
		body        *badBodyError
		conversion  *application.StackConversionError
	)
	var out errorBody
	status := http.StatusUnprocessableEntity
	switch {
	case errors.As(err, &unsupported):
		out.Error.Code, out.Error.Title = "stack_unsupported", "Cet opérateur ne lance pas de stack."
		out.Error.Hint = "Les stacks demandent le moteur kubernetes, ou le moteur docker avec NEXUS_OPERATOR_CREDENTIALS_DIR ; visez un tel opérateur."
	case errors.As(err, &body):
		status, out.Error.Code, out.Error.Title = http.StatusBadRequest, "input_invalid", "La demande n'est pas le document JSON attendu."
		out.Error.Hint = "Envoyez un objet avec « project » et « stack », sans « repository », de 1 Mio au plus."
	case errors.As(err, &conversion):
		out.Error.Code, out.Error.Title = "stack_invalid", "Compose ne charge pas les fichiers de la stack."
		out.Error.Hint = "Lancez docker compose config sur ces fichiers pour voir l'erreur."
	default:
		h.fail(w, err)
		return
	}
	h.write(w, status, out)
}
