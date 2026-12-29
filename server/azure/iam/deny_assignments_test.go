package iam_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
)

// TestSDKAzureIAMDenyAssignmentsListEmpty confirms that a subscription with no
// deny assignments returns a correctly enveloped, empty collection (not an
// error), matching a real subscription that has never had Blueprints or
// Managed Applications create one.
func TestSDKAzureIAMDenyAssignmentsListEmpty(t *testing.T) {
	cf, _ := newClientFactory(t)
	ctx := context.Background()

	pager := cf.NewDenyAssignmentsClient().NewListForScopePager(testScope, nil)

	var count int
	for pager.More() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			t.Fatalf("DenyAssignments ListForScope: %v", err)
		}
		count += len(page.Value)
	}

	if count != 0 {
		t.Fatalf("expected 0 deny assignments, got %d", count)
	}
}

// TestSDKAzureIAMDenyAssignmentGetNotFound confirms Get on an unknown deny
// assignment id returns a typed 404 rather than a malformed body.
func TestSDKAzureIAMDenyAssignmentGetNotFound(t *testing.T) {
	cf, _ := newClientFactory(t)
	ctx := context.Background()

	_, err := cf.NewDenyAssignmentsClient().Get(ctx, testScope, "missing-deny-id", nil)
	if err == nil {
		t.Fatalf("Get on missing deny assignment: expected error, got nil")
	}

	var respErr *azcore.ResponseError
	if !errors.As(err, &respErr) {
		t.Fatalf("expected *azcore.ResponseError, got %T: %v", err, err)
	}

	if respErr.StatusCode != 404 {
		t.Fatalf("got status %d, want 404", respErr.StatusCode)
	}
}

// TestDenyAssignmentsWireReadOnly pins the raw wire: List at any scope is the
// empty ARM envelope, Get is 404 DenyAssignmentNotFound, and writes are 405.
func TestDenyAssignmentsWireReadOnly(t *testing.T) {
	ts, _ := newEdgeServer(t)

	rg := testScope + "/resourceGroups/rg1"

	tests := []struct {
		name, method, path string
		status             int
		code, body         string
	}{
		{"list at subscription", http.MethodGet, testScope + edgeAuth + "denyAssignments" + edgeAPI, 200, "", `{"value":[]}`},
		{"list at resource group", http.MethodGet, rg + edgeAuth + "denyAssignments" + edgeAPI, 200, "", `{"value":[]}`},
		{"get", http.MethodGet, rg + edgeAuth + "denyAssignments/d1" + edgeAPI, 404, "DenyAssignmentNotFound", ""},
		{"delete", http.MethodDelete, rg + edgeAuth + "denyAssignments/d1" + edgeAPI, 405, "MethodNotAllowed", ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := edgeDo(t, ts, tc.method, tc.path, "")
			if got.status != tc.status || got.code != tc.code {
				t.Fatalf("got %d %q, want %d %q (%s)", got.status, got.code, tc.status, tc.code, got.body)
			}

			if tc.body != "" && strings.TrimSpace(got.body) != tc.body {
				t.Fatalf("body = %s, want %s", got.body, tc.body)
			}
		})
	}
}
