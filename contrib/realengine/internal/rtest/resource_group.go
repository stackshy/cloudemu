package rtest

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// CreateResourceGroup creates an Azure resource group on ts. Like Azure, the
// server refuses a resource in a group that does not exist.
func CreateResourceGroup(t *testing.T, ts *httptest.Server, subscription, name string) {
	t.Helper()

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPut,
		ts.URL+"/subscriptions/"+subscription+"/resourcegroups/"+name+"?api-version=2021-04-01",
		strings.NewReader(`{"location":"eastus"}`))
	if err != nil {
		t.Fatal(err)
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		t.Fatalf("create resource group %s: status %d", name, resp.StatusCode)
	}
}
