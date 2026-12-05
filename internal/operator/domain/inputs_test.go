package domain_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"testing"

	"github.com/gplanchat/susan/internal/operator/domain"
)

const secret = "valeur-tres-secrete"

func inputs() domain.Inputs {
	return domain.NewInputs(map[string]string{"change": secret, "token": secret})
}

func TestInputsExposeTheirNamesSortedAndTheirValuesOnDemand(t *testing.T) {
	in := inputs()

	if got := in.Names(); !reflect.DeepEqual(got, []string{"change", "token"}) {
		t.Fatalf("noms : %v", got)
	}
	if v, ok := in.Value("change"); !ok || v != secret {
		t.Fatalf("valeur : %q %v", v, ok)
	}
	if _, ok := in.Value("absent"); ok {
		t.Fatal("une entrée absente n'a pas de valeur")
	}
}

func TestNoFormattingOfInputsRevealsAValue(t *testing.T) {
	in := inputs()
	var logs bytes.Buffer
	slog.New(slog.NewJSONHandler(&logs, nil)).Info("demande", "inputs", in)
	slog.New(slog.NewTextHandler(&logs, nil)).Info("demande", "inputs", in)
	encoded, err := json.Marshal(struct{ Inputs domain.Inputs }{in})
	if err != nil {
		t.Fatal(err)
	}

	for name, text := range map[string]string{
		"%v": fmt.Sprintf("%v", in), "%+v": fmt.Sprintf("%+v", in), "%#v": fmt.Sprintf("%#v", in), "%s": fmt.Sprintf("%s", in),
		"pointeur": fmt.Sprintf("%+v", &in), "slog": logs.String(), "json": string(encoded),
	} {
		if strings.Contains(text, secret) {
			t.Fatalf("%s révèle une valeur d'entrée : %s", name, text)
		}
	}
	if !strings.Contains(fmt.Sprintf("%v", in), "change") {
		t.Fatal("les noms restent visibles")
	}
}

func TestARunNeverHoldsInputValues(t *testing.T) {
	run, err := domain.Request("r1", "p", "w", inputs().Names(), t0)
	if err != nil {
		t.Fatal(err)
	}

	if text := fmt.Sprintf("%+v %#v", run, run); strings.Contains(text, secret) {
		t.Fatalf("le run contient une valeur : %s", text)
	}
}
