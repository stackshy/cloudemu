package azure

import (
	"net/http"
	"reflect"
	"strings"
	"testing"

	azureprovider "github.com/stackshy/cloudemu/v2/providers/azure"
	"github.com/stackshy/cloudemu/v2/providers/kubernetes"
	"github.com/stackshy/cloudemu/v2/server"
	kubeserver "github.com/stackshy/cloudemu/v2/server/kubernetes"
)

const modPath = "github.com/stackshy/cloudemu/v2/"

// driversWithEverything returns a Drivers bundle with every driver field set,
// so every handler New can register is registered.
func driversWithEverything(t *testing.T) Drivers {
	t.Helper()

	d := DriversFrom(azureprovider.New())
	d.K8sAPI = kubernetes.NewAPIServer()
	d.K8sVerifiers = &kubeserver.Verifiers{}
	d.K8sServer = kubeserver.NewServer(d.K8sAPI, kubeserver.Access{Verifiers: d.K8sVerifiers})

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

// assembledServer returns the server New builds for d and the handlers New
// lists for it, in dispatch order. The list is built apart from the server, so
// compare its handlers by type.
func assembledServer(t *testing.T, d Drivers) (*server.Server, []server.Handler) {
	t.Helper()

	hs, _ := handlers(d)
	hs = append(hs, kubeserver.Mounted(d.K8sServer, d.K8sAPI, kubeserver.Access{})...)

	return serverOf(t, New(d)), hs
}

// serverOf returns the server New returned.
func serverOf(t *testing.T, h http.Handler) *server.Server {
	t.Helper()

	srv, ok := h.(*server.Server)
	if !ok {
		t.Fatalf("New returned %T, want *server.Server", h)
	}

	return srv
}

// handlerKey is the type of h, under the overlay New puts around it.
func handlerKey(h server.Handler) string {
	if oh, ok := h.(*overlayHandler); ok {
		h = oh.Handler
	}

	ty := reflect.TypeOf(h)
	if ty.Kind() == reflect.Pointer {
		ty = ty.Elem()
	}

	return strings.TrimPrefix(ty.PkgPath(), modPath) + "." + ty.Name()
}

// TestEveryHookHandlerIsWired fails for a handler with a method that used to
// join it to work on other handlers' resources: purging a resource group, moving
// or dropping what hangs off a resource, watching writes. The provider does all
// of it, so nothing in the server would call the method.
func TestEveryHookHandlerIsWired(t *testing.T) {
	listed, _ := handlers(driversWithEverything(t))

	for _, h := range listed {
		for _, hook := range []string{"PurgeResourceGroup", "MoveTree", "EvictTree", "ObserveResourceWrite"} {
			if _, ok := reflect.TypeOf(h).MethodByName(hook); ok {
				t.Errorf("%s has the hook %s, which nothing calls: do it in the provider", handlerKey(h), hook)
			}
		}
	}
}
