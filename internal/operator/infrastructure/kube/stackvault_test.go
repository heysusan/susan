package kube_test

import (
	"context"
	"errors"
	"testing"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/infrastructure/kube"
)

func TestTheStackOfARunLivesInASecretOfItsOwn(t *testing.T) {
	secrets := newSecrets()
	vault := kube.NewStackVault(secrets)
	record := application.StackRecord{
		Repository:  domain.Repository{URL: "https://forge.test/p.git", Ref: "ab12cd3"},
		Environment: environment(),
	}
	mustDo(t, vault.Put(context.Background(), "proj", "run-1", record))
	if _, ok := secrets.data[secretKey{"proj", "nexus-stack-run-1"}]; !ok || len(secrets.data) != 1 {
		t.Fatalf("secrets = %v, want one named nexus-stack-run-1 in proj", secrets.data)
	}
	got, err := vault.Get(context.Background(), "proj", "run-1")
	mustDo(t, err)
	if got.Repository != record.Repository || len(got.Environment.Containers) != len(record.Environment.Containers) {
		t.Errorf("got %+v", got)
	}
	if got.Environment.Containers[0].Health == nil && record.Environment.Containers[0].Health != nil {
		t.Error("the healthcheck did not survive the round trip")
	}
	mustDo(t, vault.Delete(context.Background(), "proj", "run-1"))
	_, err = vault.Get(context.Background(), "proj", "run-1")
	var none *application.StackNotFoundError
	if !errors.As(err, &none) {
		t.Fatalf("err = %v, want StackNotFoundError once deleted", err)
	}
}
