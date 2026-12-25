package ucstorage_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"

	databricks "github.com/databricks/databricks-sdk-go"
	"github.com/databricks/databricks-sdk-go/config"
	"github.com/databricks/databricks-sdk-go/service/catalog"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/azure/databricks/ucstorage"
)

// clientFor serves h and returns a real Databricks SDK client for it.
func clientFor(t *testing.T, h server.Handler) *databricks.WorkspaceClient {
	t.Helper()

	ts := httptest.NewServer(server.MustNew(server.Gates{Cloud: "azure"}, h))
	t.Cleanup(ts.Close)

	w, err := databricks.NewWorkspaceClient(&databricks.Config{Host: ts.URL, Token: "x", Credentials: config.PatCredentials{}})
	if err != nil {
		t.Fatalf("new workspace client: %v", err)
	}

	return w
}

// readAll runs every read and returns each answer as JSON.
func readAll(t *testing.T, reads []func() (any, error)) []string {
	t.Helper()

	out := make([]string, 0, len(reads))

	for i, rd := range reads {
		v, err := rd()
		if err != nil {
			t.Fatalf("read %d: %v", i, err)
		}

		b, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("encode read %d: %v", i, err)
		}

		out = append(out, string(b))
	}

	return out
}

// mustDo fails the test on err.
func mustDo(t *testing.T, err error) {
	t.Helper()

	if err != nil {
		t.Fatal(err)
	}
}

// TestHandlerStateRoundTrip checks that metastores, storage credentials,
// external locations and volumes survive ExportState and ImportState into
// a fresh handler: the real SDK reads the same answers back.
func TestHandlerStateRoundTrip(t *testing.T) {
	ctx := context.Background()
	src := ucstorage.New()
	w := clientFor(t, src)

	ms, err := w.Metastores.Create(ctx, catalog.CreateMetastore{Name: "m", Region: "westus", StorageRoot: "abfss://root@acct.dfs.core.windows.net/"})
	mustDo(t, err)

	_, err = w.StorageCredentials.Create(ctx, catalog.CreateStorageCredential{
		Name: "cred", Comment: "kept",
		AzureManagedIdentity: &catalog.AzureManagedIdentityRequest{
			AccessConnectorId: "/subscriptions/x/resourceGroups/rg/providers/Microsoft.Databricks/accessConnectors/ac",
		},
	})
	mustDo(t, err)

	_, err = w.ExternalLocations.Create(ctx, catalog.CreateExternalLocation{
		Name: "loc", Url: "abfss://data@acct.dfs.core.windows.net/dir", CredentialName: "cred",
	})
	mustDo(t, err)

	_, err = w.Volumes.Create(ctx, catalog.CreateVolumeRequestContent{
		CatalogName: "c", SchemaName: "s", Name: "v", VolumeType: catalog.VolumeTypeManaged, Comment: "kept",
	})
	mustDo(t, err)

	reads := func(w *databricks.WorkspaceClient) []func() (any, error) {
		return []func() (any, error){
			func() (any, error) { return w.Metastores.GetById(ctx, ms.MetastoreId) },
			func() (any, error) { return w.StorageCredentials.GetByName(ctx, "cred") },
			func() (any, error) { return w.ExternalLocations.GetByName(ctx, "loc") },
			func() (any, error) { return w.Volumes.ReadByName(ctx, "c.s.v") },
		}
	}

	before := readAll(t, reads(w))

	raw, err := src.ExportState(true)
	if err != nil {
		t.Fatalf("export: %v", err)
	}

	dst := ucstorage.New()
	if err := dst.ImportState(raw); err != nil {
		t.Fatalf("import: %v", err)
	}

	r := clientFor(t, dst)

	for i, got := range readAll(t, reads(r)) {
		if got != before[i] {
			t.Errorf("read %d after import = %s, want %s", i, got, before[i])
		}
	}
}

// TestImportStateErrors checks a broken blob is an error and an empty one
// leaves a working handler.
func TestImportStateErrors(t *testing.T) {
	if err := ucstorage.New().ImportState([]byte(`{`)); err == nil {
		t.Fatal("import of a broken blob succeeded, want an error")
	}

	h := ucstorage.New()
	mustDo(t, h.ImportState([]byte(`{}`)))

	_, err := clientFor(t, h).Metastores.Create(context.Background(), catalog.CreateMetastore{Name: "new"})
	mustDo(t, err)
}

// TestExportStateConcurrent exports while requests write, as the persist
// flusher does; run with -race.
func TestExportStateConcurrent(t *testing.T) {
	ctx := context.Background()
	h := ucstorage.New()
	w := clientFor(t, h)

	var wg sync.WaitGroup

	for i := range 4 {
		wg.Go(func() {
			n := strconv.Itoa(i)
			if _, err := w.Metastores.Create(ctx, catalog.CreateMetastore{Name: "m" + n}); err != nil {
				t.Error(err)
			}
		})

		wg.Go(func() {
			if _, err := h.ExportState(true); err != nil {
				t.Error(err)
			}
		})
	}

	wg.Wait()
}
