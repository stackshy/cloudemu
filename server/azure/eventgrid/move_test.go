package eventgrid

import (
	"net/http/httptest"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	mtAcct   = "/subscriptions/s1/resourceGroups/src/providers/Microsoft.Storage/storageAccounts/a1"
	mtNested = mtAcct + "/blobServices/default"
	mtOther  = "/subscriptions/s1/resourceGroups/src/providers/Microsoft.Storage/storageAccounts/a10"
	mtGroup  = "/subscriptions/s1/resourceGroups/src"
)

func mtHandler(scopes ...string) *Handler {
	h := New(nil)

	for _, sc := range scopes {
		sub, rg := scopeContainers(sc)
		h.scopedSubs[scopedSubKey(sc, "es")] = &scopedSubRecord{scope: sc, name: "es", subscription: sub, resourceGroup: rg}
	}

	return h
}

// TestMoveTreeReRootsScopedSubscriptions: the moved resource and anything
// nested under it re-root into the new group, with their containers updated;
// a sibling whose name shares a prefix and the group itself stay put.
func TestMoveTreeReRootsScopedSubscriptions(t *testing.T) {
	h := mtHandler(mtAcct, mtNested, mtOther, mtGroup)

	h.MoveTree(scope.Move{
		// The request spelled the id in another casing.
		ResourceID: "/SUBSCRIPTIONS/S1/resourcegroups/SRC/providers/microsoft.storage/storageaccounts/A1",
		OldRoot:    "/subscriptions/S1/resourceGroups/SRC",
		NewRoot:    "/subscriptions/s2/resourceGroups/Dst",
	})

	want := map[string][2]string{
		"/subscriptions/s2/resourceGroups/Dst/providers/Microsoft.Storage/storageAccounts/a1":                      {"s2", "Dst"},
		"/subscriptions/s2/resourceGroups/Dst/providers/Microsoft.Storage/storageAccounts/a1/blobServices/default": {"s2", "Dst"},
		mtOther: {"s1", "src"},
		mtGroup: {"s1", "src"},
	}

	if len(h.scopedSubs) != len(want) {
		t.Fatalf("got %d subscriptions, want %d", len(h.scopedSubs), len(want))
	}

	for sc, containers := range want {
		rec, ok := h.scopedSubs[scopedSubKey(sc, "es")]
		if !ok {
			t.Errorf("no subscription at %s", sc)
			continue
		}

		if rec.scope != sc || rec.subscription != containers[0] || rec.resourceGroup != containers[1] {
			t.Errorf("%s: scope=%s sub=%s rg=%s", sc, rec.scope, rec.subscription, rec.resourceGroup)
		}
	}
}

// TestMoveTreeIgnoresOtherResources: a move of another resource changes
// nothing.
func TestMoveTreeIgnoresOtherResources(t *testing.T) {
	h := mtHandler(mtAcct)

	h.MoveTree(scope.Move{
		ResourceID: mtOther,
		OldRoot:    mtGroup,
		NewRoot:    "/subscriptions/s1/resourceGroups/dst",
	})

	if _, ok := h.scopedSubs[scopedSubKey(mtAcct, "es")]; !ok || len(h.scopedSubs) != 1 {
		t.Fatalf("subscriptions changed: %v", h.scopedSubs)
	}
}

// TestMoveTreeRacesReads: moves run back and forth while the subscription is
// read and listed at both ids; under -race this proves a move never writes a
// record a reader may still hold.
func TestMoveTreeRacesReads(t *testing.T) {
	const (
		dst    = "/subscriptions/s1/resourceGroups/dst"
		dstAcc = dst + "/providers/Microsoft.Storage/storageAccounts/a1"
		esPath = "/providers/Microsoft.EventGrid/eventSubscriptions"
	)

	h := mtHandler(mtAcct)
	there := scope.Move{ResourceID: mtAcct, OldRoot: mtGroup, NewRoot: dst}
	back := scope.Move{ResourceID: dstAcc, OldRoot: dst, NewRoot: mtGroup}

	done := make(chan struct{})

	go func() {
		defer close(done)

		for range 300 {
			for _, acc := range []string{mtAcct, dstAcc} {
				sp, _ := parseScopedEventSubscription(acc + esPath + "/es")
				h.getScopedEventSubscription(httptest.NewRecorder(), &sp)

				sp.name = ""
				h.listScopedEventSubscriptions(httptest.NewRecorder(), &sp)
			}
		}
	}()

	for range 300 {
		h.MoveTree(there)
		h.MoveTree(back)
	}

	<-done

	if _, ok := h.scopedSubs[scopedSubKey(mtAcct, "es")]; !ok || len(h.scopedSubs) != 1 {
		t.Fatalf("subscription lost: %v", h.scopedSubs)
	}
}
