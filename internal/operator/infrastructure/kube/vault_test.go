package kube_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/infrastructure/kube"
)

var _ application.InputVault = (*kube.Vault)(nil)

type secretKey struct{ namespace, name string }

// memSecrets stands in for the cluster's Secrets. Delete of an absent Secret succeeds, as the SecretStore port says.
type memSecrets struct {
	data                        map[secretKey]map[string]string
	applyErr, getErr, deleteErr error
}

func newSecrets() *memSecrets { return &memSecrets{data: map[secretKey]map[string]string{}} }

func (m *memSecrets) Apply(_ context.Context, namespace, name string, data map[string]string) error {
	if m.applyErr != nil {
		return m.applyErr
	}
	m.data[secretKey{namespace, name}] = data
	return nil
}

func (m *memSecrets) Get(_ context.Context, namespace, name string) (map[string]string, error) {
	if m.getErr != nil {
		return nil, m.getErr
	}
	data, ok := m.data[secretKey{namespace, name}]
	if !ok {
		return nil, &kube.SecretNotFoundError{}
	}
	return data, nil
}

func (m *memSecrets) Delete(_ context.Context, namespace, name string) error {
	if m.deleteErr != nil {
		return m.deleteErr
	}
	delete(m.data, secretKey{namespace, name})
	return nil
}

func inputs() domain.Inputs {
	return domain.NewInputs(map[string]string{"issue": "42", "token": "s3cret-value"})
}

func TestPutKeepsOneSecretPerRunInTheNamespaceOfTheProject(t *testing.T) {
	secrets := newSecrets()
	vault := kube.NewVault(secrets)

	if err := vault.Put(context.Background(), "proj-a", "run-1", inputs()); err != nil {
		t.Fatal(err)
	}

	got, ok := secrets.data[secretKey{"proj-a", "nexus-inputs-run-1"}]
	if !ok || len(secrets.data) != 1 {
		t.Fatalf("got Secrets %v, want only proj-a/nexus-inputs-run-1", secrets.data)
	}
	if got["issue"] != "42" || got["token"] != "s3cret-value" || len(got) != 2 {
		t.Errorf("the Secret holds %v, want the two inputs", got)
	}
}

func TestSecretNameDerivesFromTheRunID(t *testing.T) {
	if got := kube.SecretName("run-1"); got != "nexus-inputs-run-1" {
		t.Errorf("got %q", got)
	}
}

func TestGetReturnsTheInputsPutForTheRun(t *testing.T) {
	vault := kube.NewVault(newSecrets())
	if err := vault.Put(context.Background(), "proj-a", "run-1", inputs()); err != nil {
		t.Fatal(err)
	}

	got, err := vault.Get(context.Background(), "proj-a", "run-1")
	if err != nil {
		t.Fatal(err)
	}

	if v, _ := got.Value("token"); v != "s3cret-value" || strings.Join(got.Names(), ",") != "issue,token" {
		t.Errorf("got inputs %v", got.Names())
	}
}

func TestGetOfARunOfAnotherProjectFindsNoInputs(t *testing.T) {
	vault := kube.NewVault(newSecrets())
	if err := vault.Put(context.Background(), "proj-a", "run-1", inputs()); err != nil {
		t.Fatal(err)
	}

	_, err := vault.Get(context.Background(), "proj-b", "run-1")

	var missing *application.InputsNotFoundError
	if !errors.As(err, &missing) || missing.Run != "run-1" {
		t.Fatalf("got %v, want an InputsNotFoundError for run-1", err)
	}
	var cause *kube.SecretNotFoundError
	if !errors.As(err, &cause) {
		t.Errorf("the store's error is lost: %v", err)
	}
}

func TestDeleteRemovesTheSecretAndAcceptsAnAbsentOne(t *testing.T) {
	secrets := newSecrets()
	vault := kube.NewVault(secrets)
	if err := vault.Put(context.Background(), "proj-a", "run-1", inputs()); err != nil {
		t.Fatal(err)
	}

	if err := vault.Delete(context.Background(), "proj-a", "run-1"); err != nil {
		t.Fatal(err)
	}
	if err := vault.Delete(context.Background(), "proj-a", "run-1"); err != nil {
		t.Errorf("deleting twice failed: %v", err)
	}

	if len(secrets.data) != 0 {
		t.Errorf("the Secret is still there: %v", secrets.data)
	}
}

func TestPutRefusesANameAKubernetesSecretCannotHold(t *testing.T) {
	long := strings.Repeat("a", 254)
	for _, name := range []string{"", "bad name", "a/b", ".", "..", long} {
		t.Run(name, func(t *testing.T) {
			secrets := newSecrets()
			vault := kube.NewVault(secrets)

			err := vault.Put(context.Background(), "proj-a", "run-1", domain.NewInputs(map[string]string{name: "s3cret-value"}))

			var invalid *kube.InvalidInputNameError
			if !errors.As(err, &invalid) || invalid.Name != name {
				t.Fatalf("got %v, want an InvalidInputNameError", err)
			}
			var refused *application.InvalidInputError
			if !errors.As(err, &refused) || refused.Name != name {
				t.Errorf("got %v, want an application.InvalidInputError that the callers of the port can tell from an outage", err)
			}
			if len(secrets.data) != 0 {
				t.Errorf("a Secret was written for a refused name: %v", secrets.data)
			}
			if strings.Contains(err.Error(), "s3cret-value") {
				t.Errorf("the error message shows an input value: %q", err)
			}
		})
	}
}

func TestAStoreFailureIsWrappedWithItsCauseAndNoValue(t *testing.T) {
	boom := errors.New("api unavailable")
	for op, run := range map[string]func(*kube.Vault) error{
		"put":    func(v *kube.Vault) error { return v.Put(context.Background(), "proj-a", "run-1", inputs()) },
		"get":    func(v *kube.Vault) error { _, err := v.Get(context.Background(), "proj-a", "run-1"); return err },
		"delete": func(v *kube.Vault) error { return v.Delete(context.Background(), "proj-a", "run-1") },
	} {
		t.Run(op, func(t *testing.T) {
			secrets := newSecrets()
			secrets.applyErr, secrets.getErr, secrets.deleteErr = boom, boom, boom

			err := run(kube.NewVault(secrets))

			var failure *kube.VaultError
			if !errors.As(err, &failure) || failure.Op != op {
				t.Fatalf("got %v, want a VaultError on %s", err, op)
			}
			if !errors.Is(err, boom) {
				t.Errorf("the cause is lost: %v", err)
			}
			if strings.Contains(err.Error(), "s3cret-value") {
				t.Errorf("the error message shows an input value: %q", err)
			}
		})
	}
}
