package azure

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/providers/azure/managementlocks"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/azure/locks"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

// seedGateLock creates a lock in h by driving its own PUT handler, exactly as a
// caller would over the wire, so the gate reads the same store state.
func seedGateLock(t *testing.T, h *locks.Handler, scope, name, level string) {
	t.Helper()

	body := `{"properties":{"level":"` + level + `"}}`
	url := scope + "/providers/Microsoft.Authorization/locks/" + name
	req := httptest.NewRequest(http.MethodPut, url, strings.NewReader(body))
	rec := httptest.NewRecorder()

	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusCreated && rec.Code != http.StatusOK {
		t.Fatalf("seed lock %q: status %d", name, rec.Code)
	}
}

func TestIsControlPlane(t *testing.T) {
	tests := []struct {
		path string
		want bool
	}{
		{"/subscriptions/S1/resourceGroups/rg1", true},
		{"/SUBSCRIPTIONS/S1/resourceGroups/rg1", true},
		{"/mycontainer/blob.txt", false},
		{"/", false},
		{"", false},
	}

	for _, tc := range tests {
		if got := isControlPlane(tc.path); got != tc.want {
			t.Errorf("isControlPlane(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}
}

func TestARMOperation(t *testing.T) {
	const (
		vm    = "Microsoft.Compute/virtualMachines/"
		group = "Microsoft.Resources/subscriptions/resourceGroups/"
		vnet  = gateRG + "/providers/Microsoft.Network/virtualNetworks/net"
	)

	tests := []struct{ method, path, want string }{
		{http.MethodDelete, gateVM, vm + "delete"},
		{http.MethodPut, gateVM, vm + "write"},
		{http.MethodPatch, gateVM, vm + "write"},
		{http.MethodPost, gateVM + "/start", vm + "start/action"},
		{http.MethodGet, gateVM, vm + "read"},
		{http.MethodPut, gateRG, group + "write"},
		{http.MethodPost, gateRG + "/exportTemplate", group + "exportTemplate/action"},
		{http.MethodPut, "/subscriptions/S1/tagNames/env", "write"},
		{http.MethodPut, vnet + "/subnets/a", "Microsoft.Network/virtualNetworks/subnets/write"},
		{http.MethodPut, vnet + "/providers/Microsoft.Authorization/locks/l", "Microsoft.Authorization/locks/write"},
		{http.MethodPatch, vnet + "/providers/Microsoft.Resources/tags/default", "Microsoft.Resources/tags/write"},
		{http.MethodPut, "/subscriptions/S1/resourceGroups/providers/providers/Microsoft.Network/virtualNetworks/providers",
			"Microsoft.Network/virtualNetworks/write"},
		{http.MethodPost, "/subscriptions/S1/providers/Microsoft.Storage/checkNameAvailability",
			"Microsoft.Storage/checkNameAvailability/action"},
		{http.MethodDelete, dataURL, "delete"},
	}

	for _, tc := range tests {
		if got := armOperation(tc.method, tc.path); got != tc.want {
			t.Errorf("armOperation(%s, %s) = %q, want %q", tc.method, tc.path, got, tc.want)
		}
	}
}

// lockCheck runs the locks stage on a call of method on path, with route as
// the route that claimed it.
func lockCheck(h *locks.Handler, route server.Route, method, path string) error {
	return newLockChecker(h).Check(context.Background(), &server.Call{
		Route: &route, Operation: armOperation(method, path), Resource: path,
	})
}

const (
	gateRG  = "/subscriptions/S1/resourceGroups/rg1"
	gateVM  = "/subscriptions/S1/resourceGroups/rg1/providers/Microsoft.Compute/virtualMachines/vm1"
	dataURL = "/mycontainer/blob.txt"
)

func TestLockChecker(t *testing.T) {
	tests := []struct {
		name        string
		lockLevel   string // "" = no lock
		method      string
		path        string
		wantProceed bool
	}{
		{"no lock allows delete", "", http.MethodDelete, gateVM, true},
		{"cannotdelete blocks delete", "CanNotDelete", http.MethodDelete, gateVM, false},
		{"cannotdelete allows put", "CanNotDelete", http.MethodPut, gateVM, true},
		{"readonly blocks put", "ReadOnly", http.MethodPut, gateVM, false},
		{"readonly blocks post", "ReadOnly", http.MethodPost, gateVM, false},
		{"readonly allows get", "ReadOnly", http.MethodGet, gateVM, true},
		{"data plane exempt", "ReadOnly", http.MethodDelete, dataURL, true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := locks.New(managementlocks.New())
			if tc.lockLevel != "" {
				seedGateLock(t, h, gateRG, "lk", tc.lockLevel)
			}

			err := lockCheck(h, server.Route{}, tc.method, tc.path)
			if (err == nil) != tc.wantProceed {
				t.Fatalf("err = %v, want proceed %v", err, tc.wantProceed)
			}

			if !tc.wantProceed {
				rec := httptest.NewRecorder()
				azurearm.ARM.WriteError(rec, httptest.NewRequest(tc.method, tc.path, nil), err)

				if rec.Code != http.StatusConflict {
					t.Fatalf("status = %d, want 409", rec.Code)
				}

				if !strings.Contains(rec.Body.String(), "ScopeLocked") {
					t.Fatalf("body missing ScopeLocked: %s", rec.Body.String())
				}
			}
		})
	}
}

// TestLockCheckerSelfExemption proves the locks API is always allowed on a locked
// scope, so a caller can delete a lock to unlock, even a DELETE of a lock
// living under a ReadOnly-locked scope.
func TestLockCheckerSelfExemption(t *testing.T) {
	h := locks.New(managementlocks.New())
	seedGateLock(t, h, gateRG, "ro", "ReadOnly")

	lockPath := gateRG + "/providers/Microsoft.Authorization/locks/ro"
	if err := lockCheck(h, h.Routes()[0], http.MethodDelete, lockPath); err != nil {
		t.Fatalf("DELETE of a lock under a ReadOnly scope must be allowed (self-exemption): %v", err)
	}
}
