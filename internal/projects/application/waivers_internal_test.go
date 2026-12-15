package application

import (
	"context"
	"maps"
	"testing"
	"time"
)

func TestWaiversInputDropsReserved(t *testing.T) {
	s := &Service{Now: func() time.Time { return time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC) }}
	in := map[string]string{"change": "export-csv", "nexus.other": "forged"}

	got, err := s.withWaivers(context.Background(), "p", "export-csv", in)

	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]string{"change": "export-csv"}; !maps.Equal(got, want) {
		t.Errorf("inputs = %v, want %v", got, want)
	}
	if in["nexus.other"] != "forged" {
		t.Errorf("the inputs of the caller changed: %v", in)
	}
}
