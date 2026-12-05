package kube

import (
	"context"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// InputsLabel marks the Secrets that hold the inputs of a run, to find the orphans of a run that is gone.
const InputsLabel = "nexus.dashboard/inputs"

// Secrets is the SecretStore over the Secrets of the cluster. Every read goes through the reader, which must read
// from the API server (the manager's GetAPIReader): a caching client would watch every Secret of the cluster and
// could answer "absent" for a Secret just created. The writer only writes.
type Secrets struct {
	r client.Reader
	w client.Writer
}

func NewSecrets(r client.Reader, w client.Writer) *Secrets { return &Secrets{r: r, w: w} }

// Apply creates the Secret, or replaces all the values of the existing one.
func (s *Secrets) Apply(ctx context.Context, namespace, name string, data map[string]string) error {
	bytes := make(map[string][]byte, len(data))
	for key, value := range data {
		bytes[key] = []byte(value)
	}
	var secret corev1.Secret
	err := s.r.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &secret)
	if apierrors.IsNotFound(err) {
		return s.w.Create(ctx, &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name, Labels: map[string]string{InputsLabel: "true"}},
			Type:       corev1.SecretTypeOpaque,
			Data:       bytes,
		})
	}
	if err != nil {
		return err
	}
	secret.Data = bytes
	if secret.Labels == nil {
		secret.Labels = map[string]string{}
	}
	secret.Labels[InputsLabel] = "true"
	return s.w.Update(ctx, &secret)
}

func (s *Secrets) Get(ctx context.Context, namespace, name string) (map[string]string, error) {
	var secret corev1.Secret
	if err := s.r.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &secret); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, &SecretNotFoundError{}
		}
		return nil, err
	}
	data := make(map[string]string, len(secret.Data))
	for key, value := range secret.Data {
		data[key] = string(value)
	}
	return data, nil
}

func (s *Secrets) Delete(ctx context.Context, namespace, name string) error {
	err := s.w.Delete(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}})
	if apierrors.IsNotFound(err) {
		return nil
	}
	return err
}
