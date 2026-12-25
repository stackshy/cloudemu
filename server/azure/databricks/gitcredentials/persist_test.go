package gitcredentials_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	databricks "github.com/databricks/databricks-sdk-go"
	"github.com/databricks/databricks-sdk-go/config"
	"github.com/databricks/databricks-sdk-go/service/workspace"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/azure/databricks/gitcredentials"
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

// TestHandlerStateRoundTrip checks that git credentials and their id
// counter survive ExportState and ImportState into a fresh handler: the
// real SDK reads the same answers back.
func TestHandlerStateRoundTrip(t *testing.T) {
	ctx := context.Background()
	src := gitcredentials.New()
	w := clientFor(t, src)

	c, err := w.GitCredentials.Create(ctx, workspace.CreateCredentialsRequest{
		GitProvider: "gitHub", GitUsername: "octocat", PersonalAccessToken: "ghp_x",
	})
	mustDo(t, err)

	reads := func(w *databricks.WorkspaceClient) []func() (any, error) {
		return []func() (any, error){
			func() (any, error) { return w.GitCredentials.GetByCredentialId(ctx, c.CredentialId) },
			func() (any, error) { return w.GitCredentials.ListAll(ctx, workspace.ListCredentialsRequest{}) },
		}
	}

	before := readAll(t, reads(w))

	raw, err := src.ExportState(true)
	if err != nil {
		t.Fatalf("export: %v", err)
	}

	dst := gitcredentials.New()
	if err := dst.ImportState(raw); err != nil {
		t.Fatalf("import: %v", err)
	}

	r := clientFor(t, dst)

	for i, got := range readAll(t, reads(r)) {
		if got != before[i] {
			t.Errorf("read %d after import = %s, want %s", i, got, before[i])
		}
	}

	next, err := r.GitCredentials.Create(ctx, workspace.CreateCredentialsRequest{GitProvider: "gitLab", GitUsername: "next"})
	mustDo(t, err)

	if next.CredentialId == c.CredentialId {
		t.Fatalf("a credential after import reused id %d", next.CredentialId)
	}
}

// TestImportStateErrors checks a broken blob is an error and an empty one
// leaves a working handler.
func TestImportStateErrors(t *testing.T) {
	if err := gitcredentials.New().ImportState([]byte(`{`)); err == nil {
		t.Fatal("import of a broken blob succeeded, want an error")
	}

	h := gitcredentials.New()
	mustDo(t, h.ImportState([]byte(`{}`)))

	_, err := clientFor(t, h).GitCredentials.Create(context.Background(), workspace.CreateCredentialsRequest{GitProvider: "gitHub", GitUsername: "u"})
	mustDo(t, err)
}

// TestExportStateConcurrent exports while requests write, as the persist
// flusher does; run with -race.
func TestExportStateConcurrent(t *testing.T) {
	ctx := context.Background()
	h := gitcredentials.New()
	w := clientFor(t, h)

	var wg sync.WaitGroup

	for i := range 4 {
		wg.Go(func() {
			n := strconv.Itoa(i)
			if _, err := w.GitCredentials.Create(ctx, workspace.CreateCredentialsRequest{GitProvider: "gitHub", GitUsername: "u" + n}); err != nil {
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

// TestExportStateHoldsNoToken checks the write-only personal access token
// stays out of the snapshot.
func TestExportStateHoldsNoToken(t *testing.T) {
	h := gitcredentials.New()

	_, err := clientFor(t, h).GitCredentials.Create(context.Background(), workspace.CreateCredentialsRequest{
		GitProvider: "gitHub", GitUsername: "octocat", PersonalAccessToken: "ghp_never_saved",
	})
	mustDo(t, err)

	raw, err := h.ExportState(true)
	mustDo(t, err)

	if strings.Contains(string(raw), "ghp_never_saved") {
		t.Fatal("the snapshot holds the personal access token")
	}
}
