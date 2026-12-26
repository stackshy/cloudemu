package eventgrid

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	egprovider "github.com/stackshy/cloudemu/v2/providers/azure/eventgrid"
	"github.com/stackshy/cloudemu/v2/services/eventbus/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	mtAcct   = "/subscriptions/s1/resourceGroups/src/providers/Microsoft.Storage/storageAccounts/a1"
	mtNested = mtAcct + "/blobServices/default"
	mtOther  = "/subscriptions/s1/resourceGroups/src/providers/Microsoft.Storage/storageAccounts/a10"
	mtGroup  = "/subscriptions/s1/resourceGroups/src"
)

func mtHandler(t *testing.T, scopes ...string) *Handler {
	t.Helper()

	m := egprovider.New(config.NewOptions())
	t.Cleanup(func() { _ = m.Close() })

	for _, sc := range scopes {
		if _, err := m.PutScopedSubscription(context.Background(), sc, driver.EventGridSubscription{Name: "es"}); err != nil {
			t.Fatal(err)
		}
	}

	return New(m)
}

// mtMove re-roots the subscriptions as a resource move does.
func mtMove(t *testing.T, h *Handler, mv scope.Move) {
	t.Helper()

	if err := h.grid.MoveScopedSubscriptions(t.Context(), mv); err != nil {
		t.Fatal(err)
	}
}

// mtGet reads the subscription es at a scope.
func mtGet(h *Handler, sc string) (*driver.EventGridScopedSubscription, error) {
	return h.grid.GetScopedSubscription(context.Background(), sc, "es")
}

// TestMoveTreeReRootsScopedSubscriptions: the moved resource and anything
// nested under it re-root into the new group; a sibling whose name shares a
// prefix and the group itself stay put.
func TestMoveTreeReRootsScopedSubscriptions(t *testing.T) {
	h := mtHandler(t, mtAcct, mtNested, mtOther, mtGroup)

	mtMove(t, h, scope.Move{
		// The request spelled the id in another casing.
		ResourceID: "/SUBSCRIPTIONS/S1/resourcegroups/SRC/providers/microsoft.storage/storageaccounts/A1",
		OldRoot:    "/subscriptions/S1/resourceGroups/SRC",
		NewRoot:    "/subscriptions/s2/resourceGroups/Dst",
	})

	const moved = "/subscriptions/s2/resourceGroups/Dst/providers/Microsoft.Storage/storageAccounts/a1"

	for _, sc := range []string{moved, moved + "/blobServices/default", mtOther, mtGroup} {
		if sub, err := mtGet(h, sc); err != nil || sub.Scope != sc {
			t.Errorf("subscription at %s = %+v, %v", sc, sub, err)
		}
	}

	for _, sc := range []string{mtAcct, mtNested} {
		if _, err := mtGet(h, sc); err == nil {
			t.Errorf("a subscription is still at %s", sc)
		}
	}
}

// TestMoveTreeIgnoresOtherResources: a move of another resource changes
// nothing.
func TestMoveTreeIgnoresOtherResources(t *testing.T) {
	h := mtHandler(t, mtAcct)

	mtMove(t, h, scope.Move{ResourceID: mtOther, OldRoot: mtGroup, NewRoot: "/subscriptions/s1/resourceGroups/dst"})

	if _, err := mtGet(h, mtAcct); err != nil {
		t.Fatalf("subscription changed: %v", err)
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

	h := mtHandler(t, mtAcct)
	there := scope.Move{ResourceID: mtAcct, OldRoot: mtGroup, NewRoot: dst}
	back := scope.Move{ResourceID: dstAcc, OldRoot: dst, NewRoot: mtGroup}

	done := make(chan struct{})

	go func() {
		defer close(done)

		r := httptest.NewRequest(http.MethodGet, "/", http.NoBody)

		for range 300 {
			for _, acc := range []string{mtAcct, dstAcc} {
				sp, _ := parseScopedEventSubscription(acc + esPath + "/es")
				h.getScopedEventSubscription(httptest.NewRecorder(), r, &sp)

				sp.name = ""
				h.listScopedEventSubscriptions(httptest.NewRecorder(), r, &sp)
			}
		}
	}()

	for range 300 {
		mtMove(t, h, there)
		mtMove(t, h, back)
	}

	<-done

	if _, err := mtGet(h, mtAcct); err != nil {
		t.Fatalf("subscription lost: %v", err)
	}
}
