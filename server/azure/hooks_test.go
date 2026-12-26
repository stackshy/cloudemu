package azure

import (
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	azureprovider "github.com/stackshy/cloudemu/v2/providers/azure"
	"github.com/stackshy/cloudemu/v2/providers/kubernetes"
	"github.com/stackshy/cloudemu/v2/server"
)

const modPath = "github.com/stackshy/cloudemu/v2/"

// driversWithEverything returns a Drivers bundle with every driver field set,
// so every handler New can register is registered.
func driversWithEverything(t *testing.T) Drivers {
	t.Helper()

	d := DriversFrom(azureprovider.New())
	d.K8sAPI = kubernetes.NewAPIServer()

	v := reflect.ValueOf(d)
	for i := range v.NumField() {
		f := v.Field(i)
		switch f.Kind() { //nolint:exhaustive // only nillable kinds can hide a handler
		case reflect.Interface, reflect.Pointer:
			if f.IsNil() {
				t.Fatalf("Drivers.%s is nil: driversWithEverything must set it so its handler is guarded",
					v.Type().Field(i).Name)
			}
		}
	}

	return d
}

// assembledServer returns the dispatcher New wraps in the property overlay
// and the handlers New lists for d, in dispatch order. The list is built
// apart from the server, so compare its handlers by type.
func assembledServer(t *testing.T, d Drivers) (*server.Server, []server.Handler) {
	t.Helper()

	hs, _ := handlers(d)

	return dispatcherOf(t, New(d)), hs
}

// dispatcherOf returns the dispatcher inside a handler New returned.
func dispatcherOf(t *testing.T, h http.Handler) *server.Server {
	t.Helper()

	oh, ok := h.(*overlayHandler)
	if !ok {
		t.Fatal("New no longer returns the overlay handler")
	}

	srv, ok := oh.next.(*server.Server)
	if !ok {
		t.Fatalf("overlay wraps %T, want *server.Server", oh.next)
	}

	return srv
}

func handlerKey(h server.Handler) string {
	ty := reflect.TypeOf(h)
	if ty.Kind() == reflect.Pointer {
		ty = ty.Elem()
	}

	return strings.TrimPrefix(ty.PkgPath(), modPath) + "." + ty.Name()
}

// TestEveryHookHandlerIsWired fails when a listed handler implements a
// cross-handler hook without having joined it in handlers, joined twice, or
// joined out of list order. The list may be searched here because a test is
// not a handler.
func TestEveryHookHandlerIsWired(t *testing.T) {
	listed, wired := handlers(driversWithEverything(t))

	checkJoined(t, listed, wired.movers)
	checkJoined(t, listed, wired.rekeyers)
	checkJoined(t, listed, wired.evicters)
	checkJoined(t, listed, wired.observers)
}

func checkJoined[T any](t *testing.T, listed []server.Handler, joined []T) {
	t.Helper()

	hook := reflect.TypeFor[T]().Name()

	var want, got []string

	for _, h := range listed {
		if _, ok := h.(T); ok {
			want = append(want, handlerKey(h))
		}
	}

	for _, j := range joined {
		h, ok := any(j).(server.Handler)
		if !ok {
			t.Fatalf("%T joined %s and is not a handler", j, hook)
		}

		got = append(got, handlerKey(h))
	}

	if len(want) == 0 || !slices.Equal(got, want) {
		t.Errorf("%s: joined in handlers:\n%s\nhandlers that implement it, in list order:\n%s", hook,
			strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
