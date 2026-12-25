package secrets_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"

	databricks "github.com/databricks/databricks-sdk-go"
	"github.com/databricks/databricks-sdk-go/config"
	"github.com/databricks/databricks-sdk-go/service/workspace"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/azure/databricks/secrets"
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

// TestHandlerStateRoundTrip checks that secret scopes with their secrets
// and ACLs survive ExportState and ImportState into a fresh handler: the
// real SDK reads the same answers back.
func TestHandlerStateRoundTrip(t *testing.T) {
	ctx := context.Background()
	src := secrets.New()
	w := clientFor(t, src)

	mustDo(t, w.Secrets.CreateScope(ctx, workspace.CreateScope{Scope: "s"}))
	mustDo(t, w.Secrets.PutSecret(ctx, workspace.PutSecret{Scope: "s", Key: "k", StringValue: "v"}))
	mustDo(t, w.Secrets.PutAcl(ctx, workspace.PutAcl{Scope: "s", Principal: "p", Permission: workspace.AclPermissionRead}))

	reads := func(w *databricks.WorkspaceClient) []func() (any, error) {
		return []func() (any, error){
			func() (any, error) { return w.Secrets.ListScopesAll(ctx) },
			func() (any, error) { return w.Secrets.GetSecret(ctx, workspace.GetSecretRequest{Scope: "s", Key: "k"}) },
			func() (any, error) { return w.Secrets.ListSecretsAll(ctx, workspace.ListSecretsRequest{Scope: "s"}) },
			func() (any, error) { return w.Secrets.ListAclsAll(ctx, workspace.ListAclsRequest{Scope: "s"}) },
		}
	}

	before := readAll(t, reads(w))

	raw, err := src.ExportState(true)
	if err != nil {
		t.Fatalf("export: %v", err)
	}

	dst := secrets.New()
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
	if err := secrets.New().ImportState([]byte(`{`)); err == nil {
		t.Fatal("import of a broken blob succeeded, want an error")
	}

	h := secrets.New()
	mustDo(t, h.ImportState([]byte(`{"scopes":{"old":{"BackendType":"DATABRICKS"}}}`)))

	ctx := context.Background()
	w := clientFor(t, h)
	mustDo(t, w.Secrets.PutSecret(ctx, workspace.PutSecret{Scope: "old", Key: "k", StringValue: "v"}))
	mustDo(t, w.Secrets.PutAcl(ctx, workspace.PutAcl{Scope: "old", Principal: "p", Permission: workspace.AclPermissionRead}))
	mustDo(t, h.ImportState([]byte(`{}`)))
	mustDo(t, w.Secrets.CreateScope(ctx, workspace.CreateScope{Scope: "new"}))
}

// TestExportStateConcurrent exports while requests write, as the persist
// flusher does; run with -race.
func TestExportStateConcurrent(t *testing.T) {
	ctx := context.Background()
	h := secrets.New()
	w := clientFor(t, h)

	var wg sync.WaitGroup

	for i := range 4 {
		wg.Go(func() {
			n := strconv.Itoa(i)
			if err := w.Secrets.CreateScope(ctx, workspace.CreateScope{Scope: "s" + n}); err != nil {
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
