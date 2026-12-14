package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

// merges returns the service of the merge requests, or ForgeUnavailableError when the operator has no forge adapter.
func (h *handler) merges() (*application.Service, error) {
	if h.opts.Merges == nil || h.opts.Merges.Forge == nil {
		return nil, &application.ForgeUnavailableError{}
	}
	return h.opts.Merges, nil
}

// decodeStrict reads a JSON body of 1 MiB at most, with no unknown field and nothing after it.
func decodeStrict(w http.ResponseWriter, r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return &badBodyError{}
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return &badBodyError{}
	}
	return nil
}

func (h *handler) mergeState(w http.ResponseWriter, r *http.Request) {
	s, err := h.merges()
	if err != nil {
		h.fail(w, err)
		return
	}
	q := r.URL.Query()
	merged, commit, err := s.MergeState(r.Context(), domain.ProjectID(r.PathValue("name")), q.Get("branch"), q.Get("commit"))
	if err != nil {
		h.fail(w, err)
		return
	}
	h.write(w, http.StatusOK, map[string]any{"merged": merged, "mergedCommit": commit})
}

func (h *handler) openMergeRequest(w http.ResponseWriter, r *http.Request) {
	s, err := h.merges()
	if err != nil {
		h.fail(w, err)
		return
	}
	var body struct {
		Branch string `json:"branch"`
	}
	if err := decodeStrict(w, r, &body); err != nil {
		h.fail(w, err)
		return
	}
	mr, err := s.OpenMergeRequest(r.Context(), domain.ProjectID(r.PathValue("name")), body.Branch)
	if err != nil {
		h.fail(w, err)
		return
	}
	h.write(w, http.StatusOK, map[string]any{"number": mr.Number, "head": mr.Head})
}

func (h *handler) mergeAt(w http.ResponseWriter, r *http.Request) {
	s, err := h.merges()
	if err != nil {
		h.fail(w, err)
		return
	}
	number, err := strconv.Atoi(r.PathValue("number"))
	if err != nil || number <= 0 {
		h.fail(w, &badQueryError{Field: "number"})
		return
	}
	var body struct {
		Commit string `json:"commit"`
	}
	if err := decodeStrict(w, r, &body); err != nil {
		h.fail(w, err)
		return
	}
	merged, err := s.MergeAt(r.Context(), domain.ProjectID(r.PathValue("name")), number, body.Commit)
	if err != nil {
		h.fail(w, err)
		return
	}
	h.write(w, http.StatusOK, map[string]any{"mergedCommit": merged})
}
