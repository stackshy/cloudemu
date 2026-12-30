package vpc

import (
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

func TestSystemRoutes(t *testing.T) {
	ctx := t.Context()
	m := newTestMock()
	namedNetwork(t, m, "net", "10.1.0.0/24")

	project := m.opts.ProjectID

	routes, err := m.SystemRoutesGCP(ctx, project)
	requireNoError(t, err)

	byRange := map[string]driver.GCPSystemRoute{}
	for _, r := range routes {
		byRange[r.DestRange] = r
	}

	internet, local := byRange["0.0.0.0/0"], byRange["10.1.0.0/24"]
	if len(routes) != 2 || !internet.Internet || local.Internet || local.Network != "net" {
		t.Fatalf("routes = %+v", routes)
	}

	err = m.DeleteSystemRouteGCP(ctx, project, local.Name)
	if want := "Invalid value for field 'route': '" + local.Name + "'. The local route cannot be deleted."; !cerrors.IsInvalidArgument(err) ||
		cerrors.Message(err) != want {
		t.Fatalf("delete the local route = %v", err)
	}

	requireNoError(t, m.DeleteSystemRouteGCP(ctx, project, internet.Name))
	wantCode(t, "delete it again", m.DeleteSystemRouteGCP(ctx, project, internet.Name), cerrors.NotFound)

	if routes, err = m.SystemRoutesGCP(ctx, project); err != nil || len(routes) != 1 {
		t.Fatalf("after the delete: %+v, %v", routes, err)
	}
}
