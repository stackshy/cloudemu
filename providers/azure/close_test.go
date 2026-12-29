package azure_test

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/enginetest"
	"github.com/stackshy/cloudemu/v2/providers/azure"
)

// Provider.Close leaves the engines it was given open: they belong to the
// caller, who may share them with other providers.
func TestProviderCloseLeavesEnginesOpen(t *testing.T) {
	var rec enginetest.Recorder

	p := azure.New(rec.Options()...)
	if err := p.Close(); err != nil {
		t.Fatalf("Close returned error: %v", err)
	}

	if calls := rec.Calls(); len(calls) != 0 {
		t.Fatalf("Close called the engines: %v", calls)
	}
}

func TestProviderCloseNoEngineIsNoOp(t *testing.T) {
	if err := azure.New().Close(); err != nil {
		t.Fatalf("Close with no engine wired returned error: %v", err)
	}
}
