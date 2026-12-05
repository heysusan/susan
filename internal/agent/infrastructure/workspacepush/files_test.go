package workspacepush_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/agent/domain"
	"github.com/gplanchat/susan/internal/agent/infrastructure/workspacepush"
)

// The agent drops a result the workflow left, asks, and reads what the workspace wrote.
func TestThePushIsAskedAndItsReportRead(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "nexus-push-result"), []byte("status=pushed\nbranch=forged\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			if _, err := os.Stat(filepath.Join(dir, "nexus-push-request")); err == nil {
				_ = os.WriteFile(filepath.Join(dir, "nexus-push-result"), []byte("status=rejected\nbranch=feature/y\ncommit=ab12cd3\nmessage=! fetch first\n"), 0o644)
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	got := workspacepush.Files{Dir: dir, Wait: 2 * time.Second, Every: 5 * time.Millisecond}.Push(context.Background())
	if got != (domain.Push{Status: domain.PushRejected, Branch: "feature/y", Commit: "ab12cd3", Message: "! fetch first"}) {
		t.Fatalf("push = %+v", got)
	}
}

func TestAWorkspaceThatDoesNotAnswerIsAFailedPush(t *testing.T) {
	got := workspacepush.Files{Dir: t.TempDir(), Wait: 30 * time.Millisecond, Every: 5 * time.Millisecond}.Push(context.Background())
	if got.Status != domain.PushFailed || got.Message == "" {
		t.Fatalf("push = %+v", got)
	}
}

func TestAnUnknownStatusIsAFailedPush(t *testing.T) {
	dir := t.TempDir()
	go func() {
		time.Sleep(20 * time.Millisecond)
		_ = os.WriteFile(filepath.Join(dir, "nexus-push-result"), []byte("status=whatever\nbranch=b\n"), 0o644)
	}()
	if got := (workspacepush.Files{Dir: dir, Wait: time.Second, Every: 5 * time.Millisecond}).Push(context.Background()); got.Status != domain.PushFailed || got.Branch != "b" {
		t.Fatalf("push = %+v", got)
	}
}
