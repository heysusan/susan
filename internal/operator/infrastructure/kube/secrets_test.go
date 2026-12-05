package kube_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/gplanchat/susan/internal/operator/infrastructure/kube"
)

var _ kube.SecretStore = (*kube.Secrets)(nil)

func secretsOn(funcs interceptor.Funcs, held ...client.Object) (*kube.Secrets, client.Client) {
	c := fake.NewClientBuilder().WithObjects(held...).WithInterceptorFuncs(funcs).Build()
	return kube.NewSecrets(c, c), c
}

func TestApplyCreatesAnOpaqueSecretInTheNamespaceWithTheValues(t *testing.T) {
	secrets, c := secretsOn(interceptor.Funcs{})

	mustDo(t, secrets.Apply(context.Background(), "proj-a", "nexus-inputs-run-1", map[string]string{"change": "add-login", "branch": "main"}))

	var got corev1.Secret
	mustDo(t, c.Get(context.Background(), client.ObjectKey{Namespace: "proj-a", Name: "nexus-inputs-run-1"}, &got))
	want := map[string][]byte{"change": []byte("add-login"), "branch": []byte("main")}
	if !reflect.DeepEqual(got.Data, want) || got.Type != corev1.SecretTypeOpaque {
		t.Errorf("got type %q data %v", got.Type, got.Data)
	}
}

func TestApplyReplacesTheValuesOfAnExistingSecret(t *testing.T) {
	secrets, _ := secretsOn(interceptor.Funcs{})
	mustDo(t, secrets.Apply(context.Background(), "proj-a", "s", map[string]string{"change": "old", "branch": "main"}))

	mustDo(t, secrets.Apply(context.Background(), "proj-a", "s", map[string]string{"change": "new"}))
	got, err := secrets.Get(context.Background(), "proj-a", "s")

	mustDo(t, err)
	if !reflect.DeepEqual(got, map[string]string{"change": "new"}) {
		t.Errorf("got %v, want only the new values", got)
	}
}

func TestAGetReturnsTheValuesOfTheSecretInTheNamespace(t *testing.T) {
	secrets, _ := secretsOn(interceptor.Funcs{})
	mustDo(t, secrets.Apply(context.Background(), "proj-a", "s", map[string]string{"change": "a"}))
	mustDo(t, secrets.Apply(context.Background(), "proj-b", "s", map[string]string{"change": "b"}))

	got, err := secrets.Get(context.Background(), "proj-b", "s")

	mustDo(t, err)
	if got["change"] != "b" {
		t.Errorf("got %v, want the Secret of proj-b", got)
	}
}

func TestASecretWithoutValuesExistsAndIsEmpty(t *testing.T) {
	secrets, _ := secretsOn(interceptor.Funcs{})
	mustDo(t, secrets.Apply(context.Background(), "proj-a", "s", nil))

	got, err := secrets.Get(context.Background(), "proj-a", "s")

	mustDo(t, err)
	if len(got) != 0 {
		t.Errorf("got %v, want no value", got)
	}
}

func TestGetOfAMissingSecretIsASecretNotFoundError(t *testing.T) {
	secrets, _ := secretsOn(interceptor.Funcs{})

	_, err := secrets.Get(context.Background(), "proj-a", "missing")

	var absent *kube.SecretNotFoundError
	if !errors.As(err, &absent) {
		t.Errorf("got %v, want a SecretNotFoundError", err)
	}
}

func TestDeleteRemovesTheSecretAndSucceedsWhenItIsAlreadyGone(t *testing.T) {
	secrets, _ := secretsOn(interceptor.Funcs{})
	mustDo(t, secrets.Apply(context.Background(), "proj-a", "s", map[string]string{"change": "a"}))

	mustDo(t, secrets.Delete(context.Background(), "proj-a", "s"))
	mustDo(t, secrets.Delete(context.Background(), "proj-a", "s"))
	_, err := secrets.Get(context.Background(), "proj-a", "s")

	var absent *kube.SecretNotFoundError
	if !errors.As(err, &absent) {
		t.Errorf("got %v, want a SecretNotFoundError", err)
	}
}

func TestAClusterThatCannotAnswerGivesTheCauseAndNeverAMissingSecret(t *testing.T) {
	down := errors.New("connection refused")
	secrets, _ := secretsOn(interceptor.Funcs{
		Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
			return down
		},
		Create: func(context.Context, client.WithWatch, client.Object, ...client.CreateOption) error { return down },
		Delete: func(context.Context, client.WithWatch, client.Object, ...client.DeleteOption) error { return down },
	})

	_, getErr := secrets.Get(context.Background(), "proj-a", "s")
	applyErr := secrets.Apply(context.Background(), "proj-a", "s", map[string]string{"change": "secret-value"})
	deleteErr := secrets.Delete(context.Background(), "proj-a", "s")

	var absent *kube.SecretNotFoundError
	for op, err := range map[string]error{"get": getErr, "apply": applyErr, "delete": deleteErr} {
		if !errors.Is(err, down) || errors.As(err, &absent) {
			t.Errorf("%s: got %v, want the cause and not a SecretNotFoundError", op, err)
		}
	}
	if applyErr != nil && strings.Contains(applyErr.Error(), "secret-value") {
		t.Errorf("the error carries an input value: %v", applyErr)
	}
}

// The writer is the client of the manager, which reads from a cache that lags behind and watches every Secret of
// the cluster. The operator reads Secrets through the reader only.
func TestSecretsAreReadThroughTheReaderOnly(t *testing.T) {
	api := fake.NewClientBuilder().Build()
	writer := interceptor.NewClient(api.(client.WithWatch), interceptor.Funcs{
		Get: func(_ context.Context, _ client.WithWatch, key client.ObjectKey, _ client.Object, _ ...client.GetOption) error {
			t.Errorf("a read of %s went through the writer", key)
			return nil
		},
		List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error {
			t.Error("a list went through the writer")
			return nil
		},
	})
	secrets := kube.NewSecrets(api, writer)

	mustDo(t, secrets.Apply(context.Background(), "proj-a", "s", map[string]string{"change": "a"}))
	mustDo(t, secrets.Apply(context.Background(), "proj-a", "s", map[string]string{"change": "b"}))
	got, err := secrets.Get(context.Background(), "proj-a", "s")
	mustDo(t, err)
	mustDo(t, secrets.Delete(context.Background(), "proj-a", "s"))

	if got["change"] != "b" {
		t.Errorf("got %v", got)
	}
}

func TestEverySecretOfTheOperatorCarriesTheInputsLabel(t *testing.T) {
	secrets, c := secretsOn(interceptor.Funcs{})
	mustDo(t, secrets.Apply(context.Background(), "proj-a", "s", map[string]string{"change": "a"}))
	mustDo(t, secrets.Apply(context.Background(), "proj-a", "s", map[string]string{"change": "b"}))

	var got corev1.Secret
	mustDo(t, c.Get(context.Background(), client.ObjectKey{Namespace: "proj-a", Name: "s"}, &got))

	if got.Labels["nexus.dashboard/inputs"] != "true" {
		t.Errorf("got labels %v", got.Labels)
	}
}
