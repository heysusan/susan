package main

import (
	"log/slog"
	"testing"

	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/infrastructure/kube"
)

func TestTheListOfProjectsIsWiredWithoutAdministration(t *testing.T) {
	called := false
	preparer := func() (*application.Preparer, error) {
		called = true
		return &application.Preparer{}, nil
	}

	opts, err := apiOptions(Config{}, fake.NewClientBuilder().Build(), &kube.ClusterModelCredential{}, preparer, slog.New(slog.DiscardHandler))

	if err != nil {
		t.Fatalf("apiOptions: %v", err)
	}
	if opts.ProjectList == nil {
		t.Error("ProjectList is nil: the list of the projects must answer with the administration off")
	}
	if opts.Projects != nil || opts.Admin != nil || opts.ModelCredential != nil {
		t.Errorf("Projects %v, Admin %v and ModelCredential %v must be nil with the administration off", opts.Projects, opts.Admin, opts.ModelCredential)
	}
	if called {
		t.Error("the preparer was called with the administration off")
	}
}

func TestThePreparationIsWiredWithAdministration(t *testing.T) {
	cfg := Config{Admin: AdminSettings{Token: []byte("admin-token")}}
	preparer := func() (*application.Preparer, error) { return &application.Preparer{}, nil }

	opts, err := apiOptions(cfg, fake.NewClientBuilder().Build(), &kube.ClusterModelCredential{}, preparer, slog.New(slog.DiscardHandler))

	if err != nil {
		t.Fatalf("apiOptions: %v", err)
	}
	if opts.ProjectList == nil {
		t.Error("ProjectList is nil with the administration on")
	}
	if opts.Projects == nil {
		t.Error("Projects is nil with the administration on")
	}
	if opts.Admin == nil {
		t.Error("Admin is nil with the administration on")
	}
	if opts.ModelCredential == nil {
		t.Error("ModelCredential is nil with the administration on: nexusadm model-key set would find its routes off")
	}
}
