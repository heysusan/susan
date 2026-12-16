package application_test

import (
	"testing"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

func TestParsePushReport(t *testing.T) {
	t.Run("a pushed line gives pushed at its commit on its branch", func(t *testing.T) {
		got := application.ParsePushReport("pushed\tchange/export-csv\tm1\t")

		want := domain.Push{Status: domain.PushPushed, Branch: "change/export-csv", Commit: "m1"}
		if got == nil || *got != want {
			t.Fatalf("attendu %+v, reçu %+v", want, got)
		}
	})

	t.Run("an unchanged line keeps its commit", func(t *testing.T) {
		got := application.ParsePushReport("unchanged\tchange/export-csv\tm1\t")

		if got == nil || got.Status != domain.PushUnchanged || got.Commit != "m1" {
			t.Fatalf("reçu %+v", got)
		}
	})

	t.Run("a failed line keeps its message", func(t *testing.T) {
		got := application.ParsePushReport("failed\tchange/export-csv\t\ttree_mismatch: x")

		if got == nil || got.Status != domain.PushFailed || got.Commit != "" || got.Message != "tree_mismatch: x" {
			t.Fatalf("reçu %+v", got)
		}
	})

	for name, line := range map[string]string{
		"an empty line gives nil":     "",
		"three fields give nil":       "pushed\tchange/export-csv\tm1",
		"the status merged gives nil": "merged\tchange/export-csv\tm1\t",
	} {
		t.Run(name, func(t *testing.T) {
			if got := application.ParsePushReport(line); got != nil {
				t.Fatalf("attendu nil, reçu %+v", got)
			}
		})
	}
}
