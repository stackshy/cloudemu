package databricks_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"

	databricks "github.com/databricks/databricks-sdk-go"
	"github.com/databricks/databricks-sdk-go/config"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/persist"
	azureprovider "github.com/stackshy/cloudemu/v2/providers/azure"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
	dbxdriver "github.com/stackshy/cloudemu/v2/services/databricks/driver"
)

// workspaceReads reads objects of one kind with the real client.
type workspaceReads func(ctx context.Context, w *databricks.WorkspaceClient) ([]any, error)

// checkSurvivesRestore writes in one workspace and restores the provider's
// snapshot into a new one. The real client must read the same there, and
// nothing in a second workspace. It returns a client of the first workspace
// on the restored server and the snapshot.
func checkSurvivesRestore(
	t *testing.T, write func(ctx context.Context, w *databricks.WorkspaceClient) error, read workspaceReads,
) (*databricks.WorkspaceClient, []byte) {
	t.Helper()

	ctx := context.Background()
	src, dst := cloudemu.NewAzure(), cloudemu.NewAzure()

	var hosts [2]string

	for i, name := range []string{"one", "two"} {
		ws, err := src.Databricks.CreateWorkspace(ctx, dbxdriver.WorkspaceConfig{
			Name: name, ResourceGroup: "rg", Location: "eastus", ManagedResourceGroupID: "/subscriptions/s/resourceGroups/m",
		})
		require.NoError(t, err)

		hosts[i] = ws.WorkspaceURL
	}

	one, two := workspaceClient(t, src, hosts[0]), workspaceClient(t, src, hosts[1])
	require.NoError(t, write(ctx, one))

	want, err := read(ctx, one)
	require.NoError(t, err)

	// What an empty workspace answers: an error, or empty lists.
	none, noneErr := read(ctx, two)
	if noneErr == nil {
		require.NotEqual(t, want, none, "the other workspace has the objects")
	}

	saved := copyState(t, src, dst)
	restored := workspaceClient(t, dst, hosts[0])

	got, err := read(ctx, restored)
	require.NoError(t, err)
	require.Equal(t, want, got)

	other, err := read(ctx, workspaceClient(t, dst, hosts[1]))
	require.Equal(t, noneErr == nil, err == nil)
	require.Equal(t, none, other)

	return restored, saved
}

// copyState restores a snapshot of src into dst and returns its JSON.
func copyState(t *testing.T, src, dst *azureprovider.Provider) []byte {
	t.Helper()

	ctx := context.Background()

	from, err := src.SnapshotServices()
	require.NoError(t, err)

	snap, err := persist.Export(ctx, from, persist.Options{IncludeAssets: true})
	require.NoError(t, err)

	var saved bytes.Buffer

	require.NoError(t, json.NewEncoder(&saved).Encode(snap))

	to, err := dst.SnapshotServices()
	require.NoError(t, err)
	require.NoError(t, persist.Restore(ctx, to, &snap))

	return saved.Bytes()
}

func workspaceClient(t *testing.T, p *azureprovider.Provider, host string) *databricks.WorkspaceClient {
	t.Helper()

	ts := httptest.NewServer(azureserver.NewFromProvider(p))
	t.Cleanup(ts.Close)

	w, err := databricks.NewWorkspaceClient(&databricks.Config{
		Host: ts.URL, Token: "test-token", Credentials: config.PatCredentials{}, HTTPTransport: workspaceTransport{host: host},
	})
	require.NoError(t, err)

	return w
}
