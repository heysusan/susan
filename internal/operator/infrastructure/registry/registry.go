// Package registry tells the operator whether an image is in the registry of the cluster, before a run that needs it starts.
package registry

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/gplanchat/susan/internal/operator/application"
)

// accepted are the manifest types a registry may store for one image. Without the right one in Accept, registry:2 answers
// 404 for an image that exists, as for the index that buildx pushes with its attestations.
var accepted = strings.Join([]string{
	"application/vnd.oci.image.index.v1+json",
	"application/vnd.oci.image.manifest.v1+json",
	"application/vnd.docker.distribution.manifest.list.v2+json",
	"application/vnd.docker.distribution.manifest.v2+json",
}, ", ")

// Images asks the registry of the cluster for the manifest of an image. Host is the registry as the nodes name it in image
// references (localhost:32000); URL is where the operator reaches it (http://registry.container-registry.svc:5000).
type Images struct {
	host, url string
	client    *http.Client
}

var _ application.Images = (*Images)(nil)

// New returns the check of the registry Host, reached at URL. A nil client waits 10 s at most.
func New(host, url string, client *http.Client) *Images {
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	return &Images{host: host, url: strings.TrimSuffix(url, "/"), client: client}
}

// Exists reads the manifest of ref with HEAD. 404 means the image is not there; any other answer than 200 is an error.
func (i *Images) Exists(ctx context.Context, ref string) (bool, error) {
	host, repository, reference := parse(ref)
	if host != i.host {
		return false, &application.ImageOutsideRegistryError{Image: ref, Registry: i.host}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, i.url+"/v2/"+repository+"/manifests/"+reference, nil)
	if err != nil {
		return false, &UnreachableError{Err: err}
	}
	req.Header.Set("Accept", accepted)
	resp, err := i.client.Do(req)
	if err != nil {
		return false, &UnreachableError{Err: err}
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
		return true, nil
	case http.StatusNotFound:
		return false, nil
	}
	return false, &AnswerError{Status: resp.StatusCode}
}

// parse splits an image reference the way Docker does: the first component is a host only when it holds a dot or a colon,
// or is localhost; the reference is the digest after @, else the tag after the last colon of the name, else latest.
func parse(ref string) (host, repository, reference string) {
	name := ref
	reference = "latest"
	if at := strings.Index(ref, "@"); at >= 0 {
		name, reference = ref[:at], ref[at+1:]
	} else if colon := strings.LastIndex(ref, ":"); colon > strings.LastIndex(ref, "/") {
		name, reference = ref[:colon], ref[colon+1:]
	}
	host, repository = "docker.io", name
	if first, rest, ok := strings.Cut(name, "/"); ok && (strings.ContainsAny(first, ".:") || first == "localhost") {
		host, repository = first, rest
	}
	return host, repository, reference
}

// UnreachableError: the registry did not answer.
type UnreachableError struct{ Err error }

func (*UnreachableError) Error() string   { return "The registry of the cluster cannot be reached." }
func (e *UnreachableError) Unwrap() error { return e.Err }

// AnswerError: the registry answered neither 200 nor 404.
type AnswerError struct{ Status int }

func (*AnswerError) Error() string { return "The registry of the cluster gave an unexpected answer." }
