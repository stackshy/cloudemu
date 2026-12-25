package providers_test

import (
	"io"
	"reflect"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
)

// TestGuardProvidersCloseWorkers: every service of the AWS, Azure, GCP and
// OCI providers that holds a lifecycle Group or Pool implements io.Closer and
// is closed by its provider's Close (lifecycle.Discover finds it), so no
// background work outlives a reset, a restore or shutdown. Closing a provider
// twice is safe.
func TestGuardProvidersCloseWorkers(t *testing.T) {
	providers := map[string]interface {
		Close() error
	}{
		"aws": cloudemu.NewAWS(), "azure": cloudemu.NewAzure(), "gcp": cloudemu.NewGCP(), "oci": cloudemu.NewOCI(),
	}

	for name, p := range providers {
		t.Run(name, func(t *testing.T) {
			closed := map[any]bool{}
			for _, c := range lifecycle.Discover(p) {
				closed[c] = true
			}

			v := reflect.ValueOf(p).Elem()

			for i := range v.NumField() {
				f := v.Type().Field(i)
				if !f.IsExported() || !holdsWorkers(v.Field(i)) {
					continue
				}

				svc := v.Field(i).Interface()
				if _, ok := svc.(io.Closer); !ok || !closed[svc] {
					t.Errorf("%s.%s runs background work but its provider's Close does not close it", name, f.Name)
				}
			}

			if err := p.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}

			if err := p.Close(); err != nil {
				t.Fatalf("second Close: %v", err)
			}
		})
	}
}

// holdsWorkers reports whether the service in fv has a field that is a
// lifecycle Group or Pool.
func holdsWorkers(fv reflect.Value) bool {
	for fv.Kind() == reflect.Interface || fv.Kind() == reflect.Pointer {
		if fv.IsNil() {
			return false
		}

		fv = fv.Elem()
	}

	if fv.Kind() != reflect.Struct {
		return false
	}

	group, pool := reflect.TypeFor[*lifecycle.Group](), reflect.TypeFor[*lifecycle.Pool]()

	for i := range fv.NumField() {
		if ft := fv.Type().Field(i).Type; ft == group || ft == pool {
			return true
		}
	}

	return false
}
