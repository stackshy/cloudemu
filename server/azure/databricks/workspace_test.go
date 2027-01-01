package databricks_test

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	databricks "github.com/databricks/databricks-sdk-go"
	"github.com/databricks/databricks-sdk-go/apierr"
	"github.com/databricks/databricks-sdk-go/config"
	"github.com/databricks/databricks-sdk-go/service/compute"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
	dbxdriver "github.com/stackshy/cloudemu/v2/services/databricks/driver"
)

const workspaceHeader = "X-Databricks-Azure-Workspace-Resource-Id"

// workspaceTransport sends every request with the Host of a workspace, or on
// the listener's own host with the workspace header.
type workspaceTransport struct{ host, header string }

func (w workspaceTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Host = w.host

	if w.header != "" {
		r.Header.Set(workspaceHeader, w.header)
	}

	return http.DefaultTransport.RoundTrip(r)
}

// TestClustersPerWorkspace makes a cluster in one workspace and looks for it
// through each way a request can name a workspace.
func TestClustersPerWorkspace(t *testing.T) {
	ctx := context.Background()
	cloud := cloudemu.NewAzure()
	ts := httptest.NewServer(azureserver.New(azureserver.Drivers{DatabricksDataPlane: cloud.Databricks}))
	t.Cleanup(ts.Close)

	client := func(tr workspaceTransport) *databricks.WorkspaceClient {
		w, err := databricks.NewWorkspaceClient(&databricks.Config{
			Host: ts.URL, Token: "test-token", Credentials: config.PatCredentials{}, HTTPTransport: tr,
		})
		require.NoError(t, err)

		return w
	}
	workspace := func(name string) *dbxdriver.Workspace {
		ws, err := cloud.Databricks.CreateWorkspace(ctx, dbxdriver.WorkspaceConfig{
			Name: name, ResourceGroup: "rg", Location: "eastus", ManagedResourceGroupID: "/subscriptions/s/resourceGroups/m",
		})
		require.NoError(t, err)

		return ws
	}

	one, two := workspace("one"), workspace("two")
	made, err := client(workspaceTransport{host: one.WorkspaceURL}).Clusters.Create(ctx,
		compute.CreateCluster{SparkVersion: "15.4.x-scala2.12", NodeTypeId: "Standard_DS3_v2", NumWorkers: 1})
	require.NoError(t, err)

	tests := []struct {
		name  string
		via   workspaceTransport
		found bool
	}{
		{"host", workspaceTransport{host: one.WorkspaceURL}, true},
		{"header", workspaceTransport{header: one.ID}, true},
		{"host before header", workspaceTransport{host: one.WorkspaceURL, header: two.ID}, true},
		{"other host", workspaceTransport{host: two.WorkspaceURL}, false},
		{"other header", workspaceTransport{header: two.ID}, false},
		{"default workspace", workspaceTransport{}, false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w := client(tc.via)

			list, err := w.Clusters.ListAll(ctx, compute.ListClustersRequest{})
			require.NoError(t, err)

			_, err = w.Clusters.GetByClusterId(ctx, made.ClusterId)

			if tc.found {
				require.NoError(t, err)
				require.Len(t, list, 1)

				return
			}

			require.ErrorIs(t, err, apierr.ErrNotFound)
			require.Empty(t, list)
		})
	}

	for name, via := range map[string]workspaceTransport{
		"unknown host":   {host: "adb-1.1.azuredatabricks.net"},
		"unknown header": {header: one.ID + "x"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := client(via).Clusters.ListAll(ctx, compute.ListClustersRequest{})
			require.ErrorIs(t, err, apierr.ErrNotFound)

			var apiErr *apierr.APIError

			require.ErrorAs(t, err, &apiErr)
			require.Equal(t, "RESOURCE_DOES_NOT_EXIST", apiErr.ErrorCode)
		})
	}
}

// TestGuardDatabricksRoutesUseWorkspace keeps the workspace on the whole
// Databricks data plane: every route literal under this directory declares
// DataPlane DataPlaneDatabricks, and every call of the DataPlane driver passes
// scope.DataPlaneID as its workspace.
func TestGuardDatabricksRoutesUseWorkspace(t *testing.T) {
	fset := token.NewFileSet()
	routes, calls := 0, 0

	require.NoError(t, filepath.WalkDir(".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return err
		}

		f, err := parser.ParseFile(fset, p, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}

		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.CompositeLit:
				for _, route := range routeLiterals(x) {
					routes++

					if selected(fieldOf(route, "DataPlane")) != "DataPlaneDatabricks" {
						t.Errorf("%s: the route does not declare DataPlane: scope.DataPlaneDatabricks", fset.Position(route.Pos()))
					}
				}
			case *ast.CallExpr:
				sel, ok := x.Fun.(*ast.SelectorExpr)
				if !ok || selected(sel.X) != "dp" {
					return true
				}

				calls++

				if len(x.Args) < 2 || !isDataPlaneID(x.Args[1]) {
					t.Errorf("%s: %s does not take the workspace from scope.DataPlaneID", fset.Position(x.Pos()), sel.Sel.Name)
				}
			}

			return true
		})

		return nil
	}))

	if routes == 0 || calls == 0 {
		t.Fatalf("found %d routes and %d driver calls: the guard checks nothing", routes, calls)
	}
}

// routeLiterals returns lit when it is a server.Route, or the elements of a
// []server.Route.
func routeLiterals(lit *ast.CompositeLit) []*ast.CompositeLit {
	if selected(lit.Type) == "Route" {
		return []*ast.CompositeLit{lit}
	}

	arr, ok := lit.Type.(*ast.ArrayType)
	if !ok || selected(arr.Elt) != "Route" {
		return nil
	}

	var out []*ast.CompositeLit

	for _, e := range lit.Elts {
		// An element with its own type is visited by itself.
		if r, ok := e.(*ast.CompositeLit); ok && r.Type == nil {
			out = append(out, r)
		}
	}

	return out
}

func fieldOf(lit *ast.CompositeLit, name string) ast.Expr {
	for _, e := range lit.Elts {
		if kv, ok := e.(*ast.KeyValueExpr); ok {
			if id, ok := kv.Key.(*ast.Ident); ok && id.Name == name {
				return kv.Value
			}
		}
	}

	return nil
}

// selected returns b of the expression a.b, or "".
func selected(e ast.Expr) string {
	if sel, ok := e.(*ast.SelectorExpr); ok {
		return sel.Sel.Name
	}

	return ""
}

func isDataPlaneID(e ast.Expr) bool {
	call, ok := e.(*ast.CallExpr)

	return ok && selected(call.Fun) == "DataPlaneID"
}
