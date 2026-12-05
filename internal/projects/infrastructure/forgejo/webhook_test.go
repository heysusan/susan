package forgejo_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"testing"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/infrastructure/forgejo"
)

const secret = "s3cr3t"

func signed(event, body string) application.Webhook {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(body))
	return application.Webhook{Event: event, Delivery: "d-1", Signature: hex.EncodeToString(mac.Sum(nil)), Body: []byte(body)}
}

func webhookForge() *forgejo.Forge { return &forgejo.Forge{WebhookSecret: secret} }

const mergedBody = `{"action":"closed","number":7,"pull_request":{"number":7,"state":"closed","merged":true,"head":{"ref":"feature/add-auth","sha":"abc"}},"repository":{"full_name":"o/r"}}`

func TestAnAuthenticMergeWebhookReportsTheMergedPullRequest(t *testing.T) {
	n, ok, err := webhookForge().Decode(signed("pull_request", mergedBody))

	if err != nil || !ok || n.Repository != "o/r" || n.PullRequest == nil {
		t.Fatalf("avis %+v, ok %v, erreur %v", n, ok, err)
	}
	want := application.PullRequest{Repository: "o/r", Number: 7, Branch: "feature/add-auth", Open: false, Merged: true, CI: application.CIUnknown}
	if *n.PullRequest != want {
		t.Errorf("PR %+v", *n.PullRequest)
	}
}

func TestAnOpenedPullRequestWebhookReportsAnOpenPullRequest(t *testing.T) {
	body := `{"action":"opened","number":8,"pull_request":{"number":8,"state":"open","merged":false,"head":{"ref":"b"}},"repository":{"full_name":"o/r"}}`

	n, ok, err := webhookForge().Decode(signed("pull_request", body))

	if err != nil || !ok || !n.PullRequest.Open || n.PullRequest.Merged {
		t.Fatalf("avis %+v, ok %v, erreur %v", n, ok, err)
	}
}

func TestAStatusWebhookOnlySaysThatTheChecksOfTheRepositoryChanged(t *testing.T) {
	n, ok, err := webhookForge().Decode(signed("status", `{"sha":"abc","state":"success","context":"ci/build","repository":{"full_name":"o/r"}}`))

	if err != nil || !ok || n.Repository != "o/r" || n.PullRequest != nil {
		t.Fatalf("avis %+v, ok %v, erreur %v", n, ok, err)
	}
}

func TestOtherEventsAreIgnoredAfterTheirSignatureIsChecked(t *testing.T) {
	_, ok, err := webhookForge().Decode(signed("push", `{"ref":"refs/heads/main"}`))

	if ok || err != nil {
		t.Fatalf("ok %v, erreur %v", ok, err)
	}
}

func TestAWebhookWithoutAValidSignatureIsRefusedAndNeverRead(t *testing.T) {
	good := signed("pull_request", mergedBody)
	for name, w := range map[string]application.Webhook{
		"sans signature":      {Event: good.Event, Delivery: "d-1", Body: good.Body},
		"signature fausse":    {Event: good.Event, Delivery: "d-1", Body: good.Body, Signature: hex.EncodeToString(make([]byte, 32))},
		"signature non hexa":  {Event: good.Event, Delivery: "d-1", Body: good.Body, Signature: "zz"},
		"corps modifié":       {Event: good.Event, Delivery: "d-1", Body: append([]byte(" "), good.Body...), Signature: good.Signature},
		"corps vide":          {Event: good.Event, Delivery: "d-1", Signature: good.Signature},
		"événement non signé": {Event: "status", Delivery: "d-1", Body: []byte(`{"repository":{"full_name":"o/r"}}`), Signature: "00"},
	} {
		n, ok, err := webhookForge().Decode(w)

		var invalid *application.InvalidWebhookError
		if !errors.As(err, &invalid) || invalid.Delivery != "d-1" || ok || n.PullRequest != nil {
			t.Errorf("%s : avis %+v, ok %v, erreur %v", name, n, ok, err)
		}
	}
}

func TestWithoutASecretNoWebhookIsAuthentic(t *testing.T) {
	_, _, err := (&forgejo.Forge{}).Decode(signed("pull_request", mergedBody))

	var invalid *application.InvalidWebhookError
	if !errors.As(err, &invalid) {
		t.Fatalf("erreur : %v", err)
	}
}

func TestAnAuthenticButUnreadableBodyIsARequestError(t *testing.T) {
	_, ok, err := webhookForge().Decode(signed("pull_request", `{not json`))

	var request *forgejo.RequestError
	if ok || !errors.As(err, &request) || request.Unwrap() == nil {
		t.Fatalf("ok %v, erreur %v", ok, err)
	}
}

func TestForgejoActionsResultsAskForAnotherReadOfTheRepository(t *testing.T) {
	for _, event := range []string{"action_run_success", "action_run_failure"} {
		n, ok, err := webhookForge().Decode(signed(event, `{"repository":{"full_name":"o/r"}}`))

		if err != nil || !ok || n.Repository != "o/r" || n.PullRequest != nil {
			t.Errorf("%s : avis %+v, ok %v, erreur %v", event, n, ok, err)
		}
	}
}

func TestTheAdapterIsBuiltFromTheEnvironmentOfThePodAndRefusesAnIncompleteOne(t *testing.T) {
	env := map[string]string{"FORGEJO_URL": "https://forge.example", "FORGEJO_TOKEN": "tk", "FORGEJO_WEBHOOK_SECRET": "ws"}
	get := func(k string) string { return env[k] }

	f, err := forgejo.FromEnv(get)
	if err != nil || f.BaseURL != "https://forge.example" || f.Token != "tk" || f.WebhookSecret != "ws" {
		t.Fatalf("adaptateur %+v, erreur %v", f, err)
	}
	for _, name := range []string{"FORGEJO_URL", "FORGEJO_TOKEN", "FORGEJO_WEBHOOK_SECRET"} {
		saved := env[name]
		env[name] = ""
		_, err := forgejo.FromEnv(get)
		var missing *forgejo.MissingSettingError
		if !errors.As(err, &missing) || missing.Variable != name {
			t.Errorf("%s : %v", name, err)
		}
		env[name] = saved
	}
}
