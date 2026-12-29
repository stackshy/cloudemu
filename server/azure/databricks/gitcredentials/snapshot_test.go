package gitcredentials_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"

	databricks "github.com/databricks/databricks-sdk-go"
	"github.com/databricks/databricks-sdk-go/config"
	"github.com/databricks/databricks-sdk-go/service/workspace"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/azure/databricks/gitcredentials"
)

// TestExportStateHoldsNoToken checks the write-only personal access token
// stays out of the snapshot, the one of an update too.
func TestExportStateHoldsNoToken(t *testing.T) {
	ctx := context.Background()
	az := cloudemu.NewAzure()

	ts := httptest.NewServer(server.MustNew(servetest.OpenGates("azure"), gitcredentials.New(az.Databricks)))
	defer ts.Close()

	w, err := databricks.NewWorkspaceClient(&databricks.Config{Host: ts.URL, Token: "x", Credentials: config.PatCredentials{}})
	if err != nil {
		t.Fatal(err)
	}

	made, err := w.GitCredentials.Create(ctx, workspace.CreateCredentialsRequest{
		GitProvider: "gitHub", GitUsername: "octocat", PersonalAccessToken: "ghp_never_saved",
	})
	if err != nil {
		t.Fatal(err)
	}

	check := func(tokens ...string) {
		t.Helper()

		for _, opts := range []snapshot.Options{{}, {IncludeBodies: true}} {
			seg, err := snapshottest.Take(ctx, az.Databricks, opts)
			if err != nil {
				t.Fatal(err)
			}

			raw, err := json.Marshal(seg)
			if err != nil {
				t.Fatal(err)
			}

			if !bytes.Contains(raw, []byte("octocat")) {
				t.Fatalf("the snapshot %+v does not hold the credential", opts)
			}

			for _, token := range tokens {
				if bytes.Contains(raw, []byte(token)) {
					t.Fatalf("the snapshot %+v holds the personal access token", opts)
				}
			}
		}
	}

	check("ghp_never_saved")

	if err := w.GitCredentials.Update(ctx, workspace.UpdateCredentialsRequest{
		CredentialId: made.CredentialId, GitProvider: "gitHub", GitUsername: "octocat", PersonalAccessToken: "ghp_second_token",
	}); err != nil {
		t.Fatal(err)
	}

	check("ghp_never_saved", "ghp_second_token")
}
