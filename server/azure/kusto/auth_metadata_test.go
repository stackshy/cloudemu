package kusto_test

import (
	"testing"

	"github.com/Azure/azure-kusto-go/kusto"
)

// TestSDKKustoAuthMetadata reads the sign-in settings the way the SDK does
// before it asks for a token.
func TestSDKKustoAuthMetadata(t *testing.T) {
	ts := newServer(t)

	got, err := kusto.GetMetadata(ts.URL, ts.Client())
	if err != nil {
		t.Fatalf("GetMetadata: %v", err)
	}

	if got.LoginEndpoint != ts.URL {
		t.Errorf("LoginEndpoint = %q, want the emulator %q", got.LoginEndpoint, ts.URL)
	}

	if got.KustoServiceResourceID != "https://kusto.kusto.windows.net" || got.KustoClientAppID == "" {
		t.Errorf("metadata = %+v", got)
	}
}
