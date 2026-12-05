package kube

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

// StackSecretName is the name of the Secret that holds the stack of a run.
func StackSecretName(id domain.RunID) string { return "nexus-stack-" + string(id) }

const stackKey = "stack.json"

// StackVault keeps the stack of a run in a Secret of its project, apart from the inputs: no pod mounts it, the operator
// reads it when it starts the run. The Secret goes with the run.
type StackVault struct{ secrets SecretStore }

func NewStackVault(secrets SecretStore) *StackVault { return &StackVault{secrets: secrets} }

func (v *StackVault) Put(ctx context.Context, project domain.ProjectID, id domain.RunID, record application.StackRecord) error {
	raw, err := json.Marshal(record)
	if err != nil {
		return &VaultError{Op: "put-stack", Err: err}
	}
	if err := v.secrets.Apply(ctx, string(project), StackSecretName(id), map[string]string{stackKey: string(raw)}); err != nil {
		return &VaultError{Op: "put-stack", Err: err}
	}
	return nil
}

func (v *StackVault) Get(ctx context.Context, project domain.ProjectID, id domain.RunID) (application.StackRecord, error) {
	data, err := v.secrets.Get(ctx, string(project), StackSecretName(id))
	var absent *SecretNotFoundError
	if errors.As(err, &absent) {
		return application.StackRecord{}, &application.StackNotFoundError{Run: id, Err: err}
	}
	if err != nil {
		return application.StackRecord{}, &VaultError{Op: "get-stack", Err: err}
	}
	var record application.StackRecord
	if err := json.Unmarshal([]byte(data[stackKey]), &record); err != nil {
		return application.StackRecord{}, &VaultError{Op: "get-stack", Err: err}
	}
	return record, nil
}

func (v *StackVault) Delete(ctx context.Context, project domain.ProjectID, id domain.RunID) error {
	if err := v.secrets.Delete(ctx, string(project), StackSecretName(id)); err != nil {
		return &VaultError{Op: "delete-stack", Err: err}
	}
	return nil
}
