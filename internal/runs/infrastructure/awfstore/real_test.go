package awfstore_test

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"testing"

	"github.com/gplanchat/susan/internal/runs/domain"
	"github.com/gplanchat/susan/internal/runs/infrastructure/awfstore"
)

// AWF_STATES_DIR=<folder> go test ./internal/runs/infrastructure/awfstore -run Real -v
// checks that every run of a real AWF folder opens as a valid Run. It only reads, and only counts.
func TestRealFolderOpensAsRuns(t *testing.T) {
	dir := os.Getenv("AWF_STATES_DIR")
	if dir == "" {
		t.Skip("AWF_STATES_DIR is not set")
	}
	var logs bytes.Buffer
	list, err := awfstore.New(dir, slog.New(slog.NewTextHandler(&logs, nil))).Snapshots(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	refused := 0
	for _, s := range list {
		if _, err := domain.Open(s); err != nil {
			refused++
			t.Logf("refused: %T", err)
		}
	}
	t.Logf("snapshots=%d refused=%d skipped-files=%d", len(list), refused, bytes.Count(logs.Bytes(), []byte("skipped")))
	if refused > 0 {
		t.Fail()
	}
}
