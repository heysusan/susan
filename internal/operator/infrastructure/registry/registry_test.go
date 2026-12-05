package registry_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/infrastructure/registry"
)

// fakeRegistry answers like registry:2: a manifest exists only when the client accepts its media type.
func fakeRegistry(t *testing.T, manifests map[string]string) (*httptest.Server, *[]string) {
	t.Helper()
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		media, ok := manifests[r.URL.Path]
		switch {
		case r.URL.Path == "/v2/broken/manifests/1":
			w.WriteHeader(http.StatusServiceUnavailable)
		case !ok || !strings.Contains(r.Header.Get("Accept"), media):
			w.WriteHeader(http.StatusNotFound)
		default:
			w.Header().Set("Content-Type", media)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &paths
}

const ociIndex = "application/vnd.oci.image.index.v1+json"

func TestAnImageOfTheClusterRegistryIsLookedUpByItsManifest(t *testing.T) {
	srv, paths := fakeRegistry(t, map[string]string{
		"/v2/nexus/runner-php/manifests/1":               ociIndex, // buildx pushes an index with its attestations
		"/v2/nexus/runner-php/manifests/latest":          "application/vnd.docker.distribution.manifest.v2+json",
		"/v2/nexus/runner-php/manifests/sha256:abc0123d": "application/vnd.oci.image.manifest.v1+json",
	})
	images := registry.New("localhost:32000", srv.URL, srv.Client())
	for _, ref := range []string{"localhost:32000/nexus/runner-php:1", "localhost:32000/nexus/runner-php", "localhost:32000/nexus/runner-php@sha256:abc0123d"} {
		found, err := images.Exists(context.Background(), ref)
		if err != nil || !found {
			t.Errorf("%s: found = %v, err = %v", ref, found, err)
		}
	}
	if (*paths)[0] != "HEAD /v2/nexus/runner-php/manifests/1" {
		t.Errorf("requests = %v", *paths)
	}
	found, err := images.Exists(context.Background(), "localhost:32000/nexus/runner-php:2")
	if err != nil || found {
		t.Errorf("a missing tag: found = %v, err = %v", found, err)
	}
}

func TestAnImageOfAnotherRegistryCannotBeChecked(t *testing.T) {
	srv, paths := fakeRegistry(t, nil)
	images := registry.New("localhost:32000", srv.URL, srv.Client())
	for _, ref := range []string{"php:8.4", "docker.io/library/php:8.4", "ghcr.io/p/runner:1", "localhost:5000/nexus/runner:1"} {
		_, err := images.Exists(context.Background(), ref)
		var outside *application.ImageOutsideRegistryError
		if !errors.As(err, &outside) || outside.Image != ref || outside.Registry != "localhost:32000" {
			t.Errorf("%s: err = %v", ref, err)
		}
	}
	if len(*paths) != 0 {
		t.Errorf("the registry was asked: %v", *paths)
	}
}

func TestARegistryThatFailsIsAnErrorNotAMissingImage(t *testing.T) {
	srv, _ := fakeRegistry(t, nil)
	images := registry.New("localhost:32000", srv.URL, srv.Client())
	if _, err := images.Exists(context.Background(), "localhost:32000/broken:1"); err == nil {
		t.Error("a 503 was taken for an answer")
	}
	down := registry.New("localhost:32000", "http://127.0.0.1:1", nil)
	if _, err := down.Exists(context.Background(), "localhost:32000/nexus/runner:1"); err == nil {
		t.Error("an unreachable registry was taken for an answer")
	}
}
