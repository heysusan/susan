package jsonfile_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/servers/application"
	"github.com/gplanchat/susan/internal/servers/domain"
	"github.com/gplanchat/susan/internal/servers/infrastructure/jsonfile"
)

var at = time.Date(2026, 10, 27, 9, 0, 0, 0, time.UTC)

func server(id, name, address string) domain.Server {
	n, _ := domain.NewName(name)
	a, _ := domain.NewAddress(address)
	return domain.NewServer(domain.ServerID(id), n, a, at)
}

func path(t *testing.T) string { return filepath.Join(t.TempDir(), "servers.json") }

func TestAMissingFileIsAnEmptyList(t *testing.T) {
	list, err := jsonfile.New(path(t)).List(context.Background())
	if err != nil || len(list) != 0 {
		t.Fatalf("list %v, err %v", list, err)
	}
}

func TestServersSurviveANewRegistryOnTheSameFile(t *testing.T) {
	p := path(t)
	first := jsonfile.New(p)
	for _, s := range []domain.Server{server("1", "park", "http://a:2511"), server("2", "shop", "http://b:2511")} {
		if err := first.Add(context.Background(), s); err != nil {
			t.Fatal(err)
		}
	}
	list, err := jsonfile.New(p).List(context.Background())
	if err != nil || len(list) != 2 || list[0].Name() != "park" || list[1].Address().String() != "http://b:2511" || !list[1].RegisteredAt().Equal(at) {
		t.Fatalf("list %v, err %v", list, err)
	}
}

func TestTheFileIsPrivateAndHoldsNoTemporaryLeftover(t *testing.T) {
	p := path(t)
	if err := jsonfile.New(p).Add(context.Background(), server("1", "park", "http://a")); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(p)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v, err %v", info.Mode(), err)
	}
	entries, _ := os.ReadDir(filepath.Dir(p))
	if len(entries) != 1 {
		t.Fatalf("files in the folder: %v", entries)
	}
}

func TestTheRulesOfTheRegistryApplyToTheFile(t *testing.T) {
	r := jsonfile.New(path(t))
	if err := r.Add(context.Background(), server("1", "Park", "http://a:2511")); err != nil {
		t.Fatal(err)
	}
	var name *application.NameTakenError
	if err := r.Add(context.Background(), server("2", "park", "http://b")); !errors.As(err, &name) {
		t.Fatalf("err = %v", err)
	}
	var address *application.AddressTakenError
	if err := r.Add(context.Background(), server("2", "shop", "http://a:2511")); !errors.As(err, &address) {
		t.Fatalf("err = %v", err)
	}
	if list, _ := r.List(context.Background()); len(list) != 1 {
		t.Fatalf("list = %v", list)
	}
}

func TestRemoveRewritesTheFileOrSaysTheServerIsUnknown(t *testing.T) {
	r := jsonfile.New(path(t))
	_ = r.Add(context.Background(), server("1", "park", "http://a"))
	_ = r.Add(context.Background(), server("2", "shop", "http://b"))
	if err := r.Remove(context.Background(), "1"); err != nil {
		t.Fatal(err)
	}
	list, _ := r.List(context.Background())
	if len(list) != 1 || list[0].ID() != "2" {
		t.Fatalf("list = %v", list)
	}
	var missing *application.ServerNotFoundError
	if err := r.Remove(context.Background(), "1"); !errors.As(err, &missing) {
		t.Fatalf("err = %v", err)
	}
}

func TestSimultaneousRegistrationsOfTheSameNameLetOneThrough(t *testing.T) {
	r := jsonfile.New(path(t))
	var wg sync.WaitGroup
	var accepted, refused int
	var mu sync.Mutex
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := r.Add(context.Background(), server("id"+string(rune('a'+i)), "park", "http://host"+string(rune('a'+i))))
			mu.Lock()
			defer mu.Unlock()
			var taken *application.NameTakenError
			switch {
			case err == nil:
				accepted++
			case errors.As(err, &taken):
				refused++
			default:
				t.Errorf("err = %v", err)
			}
		}()
	}
	wg.Wait()
	if accepted != 1 || refused != 7 {
		t.Fatalf("accepted %d, refused %d", accepted, refused)
	}
}

func TestACorruptFileIsReportedAndNeverOverwritten(t *testing.T) {
	cases := map[string]string{
		"not json":     "{nope",
		"invalid name": `{"servers":[{"id":"1","name":"","url":"http://a","registeredAt":"2026-10-27T09:00:00Z"}]}`,
		"invalid url":  `{"servers":[{"id":"1","name":"park","url":"ftp://a","registeredAt":"2026-10-27T09:00:00Z"}]}`,
	}
	for label, content := range cases {
		p := path(t)
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		r := jsonfile.New(p)
		var corrupt *jsonfile.CorruptFileError
		if _, err := r.List(context.Background()); !errors.As(err, &corrupt) || corrupt.Cause == nil {
			t.Errorf("%s: list err = %v", label, err)
		}
		if err := r.Add(context.Background(), server("2", "shop", "http://b")); !errors.As(err, &corrupt) {
			t.Errorf("%s: add err = %v", label, err)
		}
		if got, _ := os.ReadFile(p); string(got) != content {
			t.Errorf("%s: the file was overwritten: %s", label, got)
		}
	}
}

func TestAFileThatCannotBeWrittenIsReported(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := jsonfile.New(filepath.Join(blocker, "servers.json")) // le « dossier » est un fichier
	var unreadable *jsonfile.UnreadableFileError
	if err := r.Add(context.Background(), server("1", "park", "http://a")); !errors.As(err, &unreadable) || unreadable.Cause == nil {
		t.Fatalf("err = %v", err)
	}
}
