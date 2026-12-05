package kube

import (
	"context"
	"errors"
	"regexp"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

// SecretStore is the cluster's Secrets, one namespace each. Apply creates or replaces; Get returns a
// *SecretNotFoundError when the Secret does not exist; Delete succeeds when it does not exist.
type SecretStore interface {
	Apply(ctx context.Context, namespace, name string, data map[string]string) error
	Get(ctx context.Context, namespace, name string) (map[string]string, error)
	Delete(ctx context.Context, namespace, name string) error
}

// Vault keeps the input values of a run in one Secret, in the namespace of the run's project, where the pod mounts it.
type Vault struct{ secrets SecretStore }

func NewVault(secrets SecretStore) *Vault { return &Vault{secrets: secrets} }

// SecretName is the name of the Secret that holds the inputs of a run.
func SecretName(id domain.RunID) string { return "nexus-inputs-" + string(id) }

// secretKey is what Kubernetes accepts as a key of a Secret.
var secretKey = regexp.MustCompile(`^[-._a-zA-Z0-9]{1,253}$`)

func (v *Vault) Put(ctx context.Context, project domain.ProjectID, id domain.RunID, inputs domain.Inputs) error {
	data := make(map[string]string)
	for _, name := range inputs.Names() {
		if !secretKey.MatchString(name) || name == "." || name == ".." {
			return &application.InvalidInputError{Name: name, Err: &InvalidInputNameError{Name: name}}
		}
		data[name], _ = inputs.Value(name)
	}
	if err := v.secrets.Apply(ctx, string(project), SecretName(id), data); err != nil {
		return &VaultError{Op: "put", Err: err}
	}
	return nil
}

func (v *Vault) Get(ctx context.Context, project domain.ProjectID, id domain.RunID) (domain.Inputs, error) {
	data, err := v.secrets.Get(ctx, string(project), SecretName(id))
	var absent *SecretNotFoundError
	if errors.As(err, &absent) {
		return domain.Inputs{}, &application.InputsNotFoundError{Run: id, Err: err}
	}
	if err != nil {
		return domain.Inputs{}, &VaultError{Op: "get", Err: err}
	}
	return domain.NewInputs(data), nil
}

func (v *Vault) Delete(ctx context.Context, project domain.ProjectID, id domain.RunID) error {
	if err := v.secrets.Delete(ctx, string(project), SecretName(id)); err != nil {
		return &VaultError{Op: "delete", Err: err}
	}
	return nil
}
