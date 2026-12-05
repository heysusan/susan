package domain_test

import (
	"bytes"
	"crypto/rand"
	"errors"
	"regexp"
	"strings"
	"testing"

	"github.com/gplanchat/susan/internal/operator/domain"
)

var attributedForm = regexp.MustCompile(`^prj-[0-9a-z]{8}$`)

// An attributed id is prj- and 8 lowercase base36 characters, drawn from the given randomness.
func TestAnAttributedProjectIDIsPrjAndEightBase36Characters(t *testing.T) {
	for range 200 {
		id, err := domain.NewProjectID(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		if !attributedForm.MatchString(string(id)) {
			t.Fatalf("NewProjectID() = %q, want prj- and 8 base36 characters", id)
		}
		if _, err := domain.NewProjectName(string(id)); err != nil {
			t.Fatalf("NewProjectName(%q) = %v: an attributed id is a valid namespace name", id, err)
		}
		if !domain.IsAttributedProjectID(string(id)) {
			t.Fatalf("IsAttributedProjectID(%q) = false", id)
		}
	}
}

// The injected randomness decides the id; a byte of 252 or more is drawn again, so that no character is more likely.
func TestAnAttributedProjectIDComesFromTheInjectedRandomness(t *testing.T) {
	random := bytes.NewReader([]byte{0, 35, 36, 252, 255, 71, 1, 10, 200, 251})
	id, err := domain.NewProjectID(random)
	if err != nil {
		t.Fatal(err)
	}
	// 0→0, 35→z, 36→0, 252 and 255 drawn again, 71→z, 1→1, 10→a, 200→k (200 mod 36 = 20), 251→z (251 mod 36 = 35)
	if id != "prj-0z0z1akz" {
		t.Errorf("NewProjectID() = %q, want prj-0z0z1akz", id)
	}
}

func TestAnAttributedProjectIDFailsWithItsCauseWhenTheRandomnessFails(t *testing.T) {
	_, err := domain.NewProjectID(bytes.NewReader([]byte{1, 2}))
	var failed *domain.ProjectIDUnavailableError
	if !errors.As(err, &failed) || failed.Unwrap() == nil {
		t.Errorf("NewProjectID() = %v, want *ProjectIDUnavailableError with its cause", err)
	}
}

func TestOnlyTheAttributedFormIsAnAttributedProjectID(t *testing.T) {
	for _, name := range []string{"park", "prj-", "prj-1234567", "prj-123456789", "prj-ABCDEFGH", "prj-abc_efgh", "xprj-abcdefgh"} {
		if domain.IsAttributedProjectID(name) {
			t.Errorf("IsAttributedProjectID(%q) = true", name)
		}
	}
	if !domain.HasAttributedPrefix("prj-park") || domain.HasAttributedPrefix("park") || !strings.HasPrefix(domain.AttributedPrefix, "prj") {
		t.Error("HasAttributedPrefix tells the prj- prefix")
	}
}
