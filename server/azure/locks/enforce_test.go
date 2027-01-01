package locks

import (
	"net/http"
	"testing"

	"github.com/stackshy/cloudemu/v2/providers/azure/managementlocks"
	"github.com/stackshy/cloudemu/v2/services/managementlocks/driver"
)

// seedLock stores a lock directly in the handler's store, bypassing the wire
// layer, so Enforce can be unit-tested without a server.
func seedLock(t *testing.T, h *Handler, scope, name, level string) {
	t.Helper()

	if _, _, err := h.store.CreateOrUpdateLock(t.Context(), driver.Lock{Scope: scope, Name: name, Level: level}); err != nil {
		t.Fatal(err)
	}
}

const (
	sub   = "/subscriptions/S1"
	rg    = "/subscriptions/S1/resourceGroups/rg1"
	vm    = "/subscriptions/S1/resourceGroups/rg1/providers/Microsoft.Compute/virtualMachines/vm1"
	vm2   = "/subscriptions/S1/resourceGroups/rg1/providers/Microsoft.Compute/virtualMachines/vm2"
	vmB   = "/subscriptions/S1/resourceGroups/rg2/providers/Microsoft.Compute/virtualMachines/vmb"
	sub10 = "/subscriptions/S10/resourceGroups/rg1"
)

func TestEnforceLevelsAndMethods(t *testing.T) {
	tests := []struct {
		name        string
		lockScope   string
		lockLevel   string
		reqPath     string
		method      string
		wantBlocked bool
	}{
		// CanNotDelete: blocks DELETE only.
		{"cannotdelete blocks delete", rg, driver.LevelCanNotDelete, vm, http.MethodDelete, true},
		{"cannotdelete allows put", rg, driver.LevelCanNotDelete, vm, http.MethodPut, false},
		{"cannotdelete allows patch", rg, driver.LevelCanNotDelete, vm, http.MethodPatch, false},
		{"cannotdelete allows post", rg, driver.LevelCanNotDelete, vm, http.MethodPost, false},
		{"cannotdelete allows get", rg, driver.LevelCanNotDelete, vm, http.MethodGet, false},

		// ReadOnly: blocks DELETE + PUT + PATCH + POST.
		{"readonly blocks delete", rg, driver.LevelReadOnly, vm, http.MethodDelete, true},
		{"readonly blocks put", rg, driver.LevelReadOnly, vm, http.MethodPut, true},
		{"readonly blocks patch", rg, driver.LevelReadOnly, vm, http.MethodPatch, true},
		{"readonly blocks post", rg, driver.LevelReadOnly, vm, http.MethodPost, true},
		{"readonly allows get", rg, driver.LevelReadOnly, vm, http.MethodGet, false},
		{"readonly allows head", rg, driver.LevelReadOnly, vm, http.MethodHead, false},

		// Case-insensitive level matching.
		{"lowercase level blocks", rg, "readonly", vm, http.MethodPut, true},

		// Inheritance: subscription lock covers a resource beneath it.
		{"subscription lock covers resource delete", sub, driver.LevelCanNotDelete, vm, http.MethodDelete, true},
		{"subscription readonly covers resource write", sub, driver.LevelReadOnly, vm, http.MethodPut, true},

		// Lock at resource scope covers the resource itself and its extensions.
		{"resource lock blocks own delete", vm, driver.LevelCanNotDelete, vm, http.MethodDelete, true},
		{"resource lock blocks extension write", vm, driver.LevelReadOnly,
			vm + "/providers/microsoft.insights/diagnosticSettings/ds1", http.MethodPut, true},

		// Sibling isolation: a lock on vm1 does not affect vm2.
		{"sibling resource unaffected", vm, driver.LevelReadOnly, vm2, http.MethodPut, false},
		{"sibling rg unaffected", rg, driver.LevelReadOnly, vmB, http.MethodDelete, false},

		// Segment-boundary: /subscriptions/S1 must NOT match /subscriptions/S10.
		{"S1 lock does not match S10", sub, driver.LevelCanNotDelete, sub10, http.MethodDelete, false},

		// No lock at all.
		{"no lock allows delete", "", "", vm, http.MethodDelete, false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := New(managementlocks.New())
			if tc.lockScope != "" {
				seedLock(t, h, tc.lockScope, "lk", tc.lockLevel)
			}

			_, _, blocked := h.Enforce(tc.reqPath, tc.method)
			if blocked != tc.wantBlocked {
				t.Fatalf("Enforce(%q, %s) blocked = %v, want %v", tc.reqPath, tc.method, blocked, tc.wantBlocked)
			}
		})
	}
}

// TestEnforceDeleteBlockedByDescendantLock proves that deleting a container
// (resource group) is blocked when a lock sits on a resource inside it, even
// though no lock covers the RG scope itself: the RG-delete-with-locked-child
// asymmetry.
func TestEnforceDeleteBlockedByDescendantLock(t *testing.T) {
	h := New(managementlocks.New())
	seedLock(t, h, vm, "child-lock", driver.LevelCanNotDelete)

	lockedScope, _, blocked := h.Enforce(rg, http.MethodDelete)
	if !blocked {
		t.Fatal("RG delete with a locked child: want blocked, got allowed")
	}

	if lockedScope != vm {
		t.Fatalf("blocking scope = %q, want the child %q", lockedScope, vm)
	}

	// A write to the RG is NOT blocked by a CanNotDelete child lock.
	if _, _, b := h.Enforce(rg, http.MethodPut); b {
		t.Fatal("RG write with a CanNotDelete child lock: want allowed, got blocked")
	}
}

// TestEnforceMostRestrictiveWins proves that when both a CanNotDelete and a
// ReadOnly lock cover a path, a write still finds the ReadOnly and blocks.
func TestEnforceMostRestrictiveWins(t *testing.T) {
	h := New(managementlocks.New())
	seedLock(t, h, rg, "nodel", driver.LevelCanNotDelete)
	seedLock(t, h, sub, "ro", driver.LevelReadOnly)

	if _, _, blocked := h.Enforce(vm, http.MethodPut); !blocked {
		t.Fatal("write covered by CanNotDelete + ReadOnly: want blocked (ReadOnly wins), got allowed")
	}
}

// TestEnforceMessageNamesMostSpecificLock proves the tightest (longest-scope)
// covering lock is reported for the error message.
func TestEnforceMessageNamesMostSpecificLock(t *testing.T) {
	h := New(managementlocks.New())
	seedLock(t, h, sub, "sub-lock", driver.LevelReadOnly)
	seedLock(t, h, rg, "rg-lock", driver.LevelReadOnly)

	lockedScope, _, blocked := h.Enforce(vm, http.MethodPatch)
	if !blocked {
		t.Fatal("want blocked")
	}

	if lockedScope != rg {
		t.Fatalf("reported scope = %q, want the more specific %q", lockedScope, rg)
	}
}
