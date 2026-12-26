package scim_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"

	databricks "github.com/databricks/databricks-sdk-go"
	"github.com/databricks/databricks-sdk-go/config"
	"github.com/databricks/databricks-sdk-go/service/iam"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/azure/databricks/scim"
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

// TestHandlerStateRoundTrip checks that users, groups and service
// principals with their id counter survive ExportState and ImportState
// into a fresh handler: the real SDK reads the same answers back.
func TestHandlerStateRoundTrip(t *testing.T) {
	ctx := context.Background()
	src := scim.New(nil)
	w := clientFor(t, src)

	u, err := w.Users.Create(ctx, iam.User{UserName: "alice@example.com", DisplayName: "Alice", Active: true})
	mustDo(t, err)

	g, err := w.Groups.Create(ctx, iam.Group{DisplayName: "eng", Members: []iam.ComplexValue{{Value: u.Id}}})
	mustDo(t, err)

	sp, err := w.ServicePrincipals.Create(ctx, iam.ServicePrincipal{DisplayName: "ci", Active: true})
	mustDo(t, err)

	reads := func(w *databricks.WorkspaceClient) []func() (any, error) {
		return []func() (any, error){
			func() (any, error) { return w.Users.GetById(ctx, u.Id) },
			func() (any, error) { return w.Groups.GetById(ctx, g.Id) },
			func() (any, error) { return w.ServicePrincipals.GetById(ctx, sp.Id) },
		}
	}

	before := readAll(t, reads(w))

	raw, err := src.ExportState(true)
	if err != nil {
		t.Fatalf("export: %v", err)
	}

	dst := scim.New(nil)
	if err := dst.ImportState(raw); err != nil {
		t.Fatalf("import: %v", err)
	}

	r := clientFor(t, dst)

	for i, got := range readAll(t, reads(r)) {
		if got != before[i] {
			t.Errorf("read %d after import = %s, want %s", i, got, before[i])
		}
	}

	next, err := r.Users.Create(ctx, iam.User{UserName: "bob@example.com"})
	mustDo(t, err)

	if next.Id == u.Id || next.Id == g.Id || next.Id == sp.Id {
		t.Fatalf("a user after import reused id %s", next.Id)
	}
}

// TestImportStateErrors checks a broken blob is an error and an empty one
// leaves a working handler.
func TestImportStateErrors(t *testing.T) {
	if err := scim.New(nil).ImportState([]byte(`{`)); err == nil {
		t.Fatal("import of a broken blob succeeded, want an error")
	}

	h := scim.New(nil)
	mustDo(t, h.ImportState([]byte(`{}`)))

	_, err := clientFor(t, h).Users.Create(context.Background(), iam.User{UserName: "new@example.com"})
	mustDo(t, err)
}

// TestExportStateConcurrent exports while requests write, as the persist
// flusher does; run with -race.
func TestExportStateConcurrent(t *testing.T) {
	ctx := context.Background()
	h := scim.New(nil)
	w := clientFor(t, h)

	var wg sync.WaitGroup

	for i := range 4 {
		wg.Go(func() {
			n := strconv.Itoa(i)
			if _, err := w.Users.Create(ctx, iam.User{UserName: "u" + n + "@example.com"}); err != nil {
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
