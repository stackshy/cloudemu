package providers_test

import (
	"io"
	"reflect"
	"slices"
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

	// The services known to run background work. The guard sees through the
	// generated APIs only while it finds them.
	want := map[string][]string{"aws": {"CloudWatchLogs", "EventBridge", "Lambda", "SFN", "SNS"}, "azure": {"EventGrid"}, "gcp": {"PubSub"}}

	for name, p := range providers {
		t.Run(name, func(t *testing.T) {
			closed := map[any]bool{}
			for _, c := range lifecycle.Discover(p).Closers {
				closed[c] = true
			}

			v := reflect.ValueOf(p).Elem()

			var found []string

			for i := range v.NumField() {
				f := v.Type().Field(i)
				if !f.IsExported() || !holdsWorkers(v.Field(i).Type(), "", map[reflect.Type]bool{}) {
					continue
				}

				found = append(found, f.Name)

				svc := v.Field(i).Interface()
				if _, ok := svc.(io.Closer); !ok || !closed[svc] {
					t.Errorf("%s.%s runs background work but its provider's Close does not close it", name, f.Name)
				}
			}

			for _, svc := range want[name] {
				if !slices.Contains(found, svc) {
					t.Errorf("%s.%s is not seen as a service with background work; found %v", name, svc, found)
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

// holdsWorkers reports whether a service of type t owns a lifecycle Group or
// Pool, in a field of its own or of a struct of its package pkg that it holds,
// such as the Mock inside a generated API. pkg "" stands for t's own package.
func holdsWorkers(t reflect.Type, pkg string, seen map[reflect.Type]bool) bool {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}

	if t == reflect.TypeFor[lifecycle.Group]() || t == reflect.TypeFor[lifecycle.Pool]() {
		return true
	}

	if pkg == "" {
		pkg = t.PkgPath()
	}

	if t.Kind() != reflect.Struct || t.PkgPath() != pkg || seen[t] {
		return false
	}

	seen[t] = true

	for i := range t.NumField() {
		if holdsWorkers(t.Field(i).Type, pkg, seen) {
			return true
		}
	}

	return false
}
