package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/gplanchat/susan/internal/operator/application"
)

// ModelCredentialKeeper sets and describes the key of the model of the cluster; the application's ModelCredentialAdmin is
// one.
type ModelCredentialKeeper interface {
	Set(ctx context.Context, value string) (application.ModelCredentialStatus, error)
	Status(ctx context.Context) (application.ModelCredentialStatus, error)
}

type modelCredentialRequest struct {
	Value string `json:"value"`
}

type modelCredentialJSON struct {
	Set       bool   `json:"set"`
	Kind      string `json:"kind,omitempty"`
	UpdatedAt string `json:"updated_at,omitempty"`
}

func modelCredentialState(s application.ModelCredentialStatus) modelCredentialJSON {
	out := modelCredentialJSON{Set: s.Set, Kind: s.Kind}
	if s.Set && !s.UpdatedAt.IsZero() {
		out.UpdatedAt = s.UpdatedAt.UTC().Format(time.RFC3339)
	}
	return out
}

// modelCredential sets (PUT) or describes (GET) the key of the model of the cluster. Same guard as the preparation; the value
// is never logged nor sent back.
func (h *handler) modelCredential(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if h.opts.Admin == nil || h.opts.ModelCredential == nil {
		h.failModelCredential(w, &adminDisabledError{})
		return
	}
	if err := h.opts.Admin.Allow(r); err != nil {
		h.fail(w, err)
		return
	}
	var (
		status application.ModelCredentialStatus
		err    error
	)
	if r.Method == http.MethodGet {
		status, err = h.opts.ModelCredential.Status(r.Context())
	} else {
		var body modelCredentialRequest
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&body); err != nil {
			h.failModelCredential(w, &badBodyError{})
			return
		}
		if _, err := dec.Token(); !errors.Is(err, io.EOF) {
			h.failModelCredential(w, &badBodyError{})
			return
		}
		status, err = h.opts.ModelCredential.Set(r.Context(), body.Value)
	}
	if err != nil {
		h.failModelCredential(w, err)
		return
	}
	h.write(w, http.StatusOK, modelCredentialState(status))
}

func (h *handler) failModelCredential(w http.ResponseWriter, err error) {
	var (
		disabled *adminDisabledError
		invalid  *application.ModelCredentialInvalidError
		missing  *application.ModelCredentialStoreMissingError
		body     *badBodyError
	)
	var status int
	var code, title, hint string
	switch {
	case errors.As(err, &disabled):
		h.failProject(w, err)
		return
	case errors.As(err, &invalid):
		status, code = http.StatusUnprocessableEntity, "model_credential_invalid"
		title = "La clé du modèle est vide ou contient un espace"
		hint = "Collez la clé entière, sans espace ni retour à la ligne : une clé d'API Anthropic (sk-ant-api03-…) ou un jeton OAuth de Claude Code (sk-ant-oat01-…). La clé du cluster n'a pas changé."
	case errors.As(err, &missing):
		status, code = http.StatusServiceUnavailable, "model_credential_store_missing"
		title = "Le Secret " + missing.Secret + " manque dans le namespace " + missing.Namespace
		hint = "Le chart nexus-factory crée le Secret " + missing.Secret + " depuis la version qui porte la clé du modèle du cluster : mettez à jour la release, puis relancez nexusadm model-key set. La clé du cluster n'a pas changé."
	case errors.As(err, &body):
		status, code = http.StatusBadRequest, "input_invalid"
		title, hint = "La demande n'est pas le document JSON attendu", "Envoyez un objet avec le seul champ « value », de 1 Mo au plus."
	default:
		h.fail(w, err)
		return
	}
	var out errorBody
	out.Error.Code, out.Error.Title, out.Error.Hint = code, title, hint
	h.write(w, status, out)
}
