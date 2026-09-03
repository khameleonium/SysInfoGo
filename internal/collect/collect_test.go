package collect

import (
	"context"
	"testing"
)

// Names and registry must stay in sync — every displayed section must be
// collectable and vice versa.
func TestNamesMatchRegistry(t *testing.T) {
	if len(Names) != len(registry) {
		t.Fatalf("Names has %d entries, registry has %d", len(Names), len(registry))
	}
	for _, n := range Names {
		if !Known(n) {
			t.Errorf("Names lists %q but registry has no collector for it", n)
		}
	}
}

func TestRunSkipsUnknownSections(t *testing.T) {
	got, _ := Run(context.Background(), []string{"cpu", "does-not-exist"})
	if _, ok := got["does-not-exist"]; ok {
		t.Error("Run returned an entry for an unregistered section")
	}
}

// Run must never store a nil section (a typed-nil would slip past the
// formatters' interface checks and panic).
func TestRunNeverStoresNil(t *testing.T) {
	got, _ := Run(context.Background(), Names)
	for name, v := range got {
		if v == nil {
			t.Errorf("section %q stored as nil", name)
		}
	}
}
