package docker

import (
	"context"
	"net/http"

	"github.com/gplanchat/susan/internal/operator/application"
)

var _ application.Images = (*Executor)(nil)

// Exists tells whether the engine holds the image ref. The engine creates no container from an image it lacks, and the
// executor pulls none: the image of a project is pulled or tagged on the workstation beforehand.
func (e *Executor) Exists(ctx context.Context, ref string) (bool, error) {
	status, body, err := e.call(ctx, "image", http.MethodGet, "/images/"+ref+"/json", nil, "", nil)
	switch {
	case err != nil:
		return false, err
	case status == http.StatusOK:
		return true, nil
	case status == http.StatusNotFound:
		return false, nil
	}
	return false, unexpected("image", status, body)
}
