package sharedpath_test

import (
	"net/http"
	"testing"

	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
)

// TestChooseGroups checks that the members of a group share their keys, which
// the router requires, and keep the service they are declared for.
func TestChooseGroups(t *testing.T) {
	for name, g := range map[string]sharedpath.Group{
		"gcp-shared-clusters":          sharedpath.Shared("clusters"),
		"gcp-shared-instances":         sharedpath.Shared("instances"),
		"gcp-shared-operations":        sharedpath.LocationOperations(),
		"gcp-shared-locations":         sharedpath.Locations(),
		"gcp-shared-collection-verbs":  sharedpath.CollectionVerbs(),
		"gcp-shared-root-operations":   sharedpath.RootOperations(),
		"gcp-shared-project-instances": sharedpath.ProjectInstances(),
	} {
		a := g.Choose("a", func(*http.Request) bool { return true })
		b := g.Choose("b", func(*http.Request) bool { return false })

		if a.Group != name || b.Group != name {
			t.Errorf("group = %q and %q, want %q", a.Group, b.Group, name)
		}

		if a.Match.Template == "" || a.Match.Template != b.Match.Template {
			t.Errorf("%s: templates %q and %q differ", name, a.Match.Template, b.Match.Template)
		}

		if a.Service != "a" || !a.Probe(nil) || b.Probe(nil) {
			t.Errorf("%s: route does not keep its service and claims", name)
		}
	}
}
