package databricks

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
)

// writers makes one more object of each kind that checkConcurrentObjects does
// not cover. The catalog "main" must exist.
func writers() map[string]func(ctx context.Context, m *Mock, ws string, n int) error {
	return map[string]func(ctx context.Context, m *Mock, ws string, n int) error{
		"metastore": func(ctx context.Context, m *Mock, ws string, n int) error {
			_, err := m.CreateMetastore(ctx, ws, driver.MetastoreConfig{Name: fmt.Sprintf("m%d", n), Region: fmt.Sprintf("region%d", n)})
			return err
		},
		"catalog": func(ctx context.Context, m *Mock, ws string, n int) error {
			_, err := m.CreateCatalog(ctx, ws, driver.CatalogConfig{Name: fmt.Sprintf("c%d", n)})
			return err
		},
		"schema": func(ctx context.Context, m *Mock, ws string, n int) error {
			_, err := m.CreateSchema(ctx, ws, driver.SchemaConfig{Name: fmt.Sprintf("s%d", n), CatalogName: "main"})
			return err
		},
		"table": func(ctx context.Context, m *Mock, ws string, n int) error {
			_, err := m.CreateTable(ctx, ws, driver.TableConfig{
				Name: fmt.Sprintf("t%d", n), CatalogName: "main", SchemaName: "default", TableType: "MANAGED", DataSourceFormat: "DELTA",
			})

			return err
		},
		"volume": func(ctx context.Context, m *Mock, ws string, n int) error {
			_, err := m.CreateVolume(ctx, ws, driver.VolumeConfig{
				Name: fmt.Sprintf("v%d", n), CatalogName: "main", SchemaName: "default", VolumeType: "MANAGED",
			})

			return err
		},
		"storage credential and external location": func(ctx context.Context, m *Mock, ws string, n int) error {
			cred := fmt.Sprintf("cred%d", n)
			if _, err := m.CreateStorageCredential(ctx, ws, driver.StorageCredentialConfig{
				Name: cred, AzureManagedIdentity: json.RawMessage(`{"access_connector_id":"ac"}`),
			}); err != nil {
				return err
			}

			_, err := m.CreateExternalLocation(ctx, ws, driver.ExternalLocationConfig{
				Name: fmt.Sprintf("l%d", n), URL: fmt.Sprintf("abfss://c%d@acct.dfs.core.windows.net/", n), CredentialName: cred,
			})

			return err
		},
		"principal": func(ctx context.Context, m *Mock, ws string, n int) error {
			_, err := m.CreatePrincipal(ctx, ws, driver.Principal{Kind: driver.PrincipalUser, UserName: fmt.Sprintf("u%d", n)})
			return err
		},
		"pipeline": func(ctx context.Context, m *Mock, ws string, n int) error {
			_, err := m.CreatePipeline(ctx, ws, driver.PipelineSpec{Name: fmt.Sprintf("p%d", n)})
			return err
		},
		"serving endpoint": func(ctx context.Context, m *Mock, ws string, n int) error {
			_, err := m.CreateServingEndpoint(ctx, ws, driver.ServingEndpointConfig{Name: fmt.Sprintf("e%d", n)})
			return err
		},
	}
}

func takeState(t *testing.T, m *Mock) snapshot.Segment {
	t.Helper()

	seg, err := snapshottest.Take(context.Background(), m, snapshot.Options{IncludeBodies: true})
	requireNoError(t, err)

	return seg
}

// TestSnapshotWhileWriting takes snapshots while requests write; run it with
// -race. The last snapshot holds every write.
func TestSnapshotWhileWriting(t *testing.T) {
	const writes = 20

	ctx := context.Background()

	for name, add := range writers() {
		t.Run(name, func(t *testing.T) {
			m := newTestMock()
			ws := newWorkspace(t, m, "ws-one").WorkspaceID
			_, err := m.CreateCatalog(ctx, ws, driver.CatalogConfig{Name: "main"})
			requireNoError(t, err)

			var wg sync.WaitGroup

			for n := range writes {
				wg.Go(func() {
					if err := add(ctx, m, ws, n); err != nil {
						t.Errorf("add %d: %v", n, err)
					}
				})

				wg.Go(func() {
					if _, err := snapshottest.Take(ctx, m, snapshot.Options{IncludeBodies: true}); err != nil {
						t.Errorf("snapshot: %v", err)
					}
				})
			}

			wg.Wait()

			want := takeState(t, m)
			restored := newTestMock()
			requireNoError(t, restored.Restore(ctx, want))
			assertEqual(t, string(want.State), string(takeState(t, restored).State))

			// Each object is there: making it again fails or adds a second one.
			for n := range writes {
				before := string(takeState(t, restored).State)
				if err := add(ctx, restored, ws, n); err == nil && len(takeState(t, restored).State) <= len(before) {
					t.Errorf("object %d was lost", n)
				}
			}
		})
	}
}

// TestRestoreBrokenSnapshot breaks one section of a snapshot at a time. The
// restore fails and the state before it stays, whichever sections came first.
func TestRestoreBrokenSnapshot(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	ws := newWorkspace(t, m, "ws-one").WorkspaceID
	_, err := m.CreateCatalog(ctx, ws, driver.CatalogConfig{Name: "main"})
	requireNoError(t, err)

	for _, add := range writers() {
		requireNoError(t, add(ctx, m, ws, 1))
	}

	for _, o := range []workspaceObjects{
		secretObjects(), tokenObjects(), gitCredentialObjects(), repoObjects(), workspaceFileObjects(), dbfsObjects(), warehouseObjects(),
	} {
		requireNoError(t, o.add(ctx, m, ws, 1))
	}

	want := string(takeState(t, m).State)

	other := newTestMock()
	newWorkspace(t, other, "ws-other")

	sections := map[string]json.RawMessage{}
	requireNoError(t, json.Unmarshal(takeState(t, other).State, &sections))

	for _, f := range reflect.VisibleFields(reflect.TypeFor[databricksSnapshot]()) {
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")

		t.Run(name, func(t *testing.T) {
			broken := maps.Clone(sections)
			broken[name] = json.RawMessage(`"broken"`)

			state, err := json.Marshal(broken)
			requireNoError(t, err)

			if err := m.Restore(ctx, snapshot.Segment{State: state}); err == nil {
				t.Error("the restore succeeded, want an error")
			}

			assertEqual(t, want, string(takeState(t, m).State))
		})
	}

	t.Run("missing file bytes", func(t *testing.T) {
		if err := m.Restore(ctx, snapshot.Segment{State: json.RawMessage(want)}); err == nil {
			t.Error("the restore succeeded without the bytes of its files, want an error")
		}

		assertEqual(t, want, string(takeState(t, m).State))
	})
}
