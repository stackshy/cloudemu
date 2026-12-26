package scim_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	databricks "github.com/databricks/databricks-sdk-go"
	"github.com/databricks/databricks-sdk-go/apierr"
	"github.com/databricks/databricks-sdk-go/config"
	"github.com/databricks/databricks-sdk-go/service/iam"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/authctx"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
	"github.com/stackshy/cloudemu/v2/server/azure/databricks/scim"
	dbxdriver "github.com/stackshy/cloudemu/v2/services/databricks/driver"
)

const mePath = "/api/2.0/preview/scim/v2/Me"

// hostTransport sends every request with the Host header of a workspace.
type hostTransport struct{ host string }

func (h hostTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Host = h.host

	return http.DefaultTransport.RoundTrip(r)
}

// newAzure starts an Azure server with one Databricks workspace and returns
// its URL and the workspace.
func newAzure(t *testing.T) (string, *dbxdriver.Workspace) {
	t.Helper()

	cloud := cloudemu.NewAzure()

	ws, err := cloud.Databricks.CreateWorkspace(context.Background(), dbxdriver.WorkspaceConfig{
		Name: "ws", ResourceGroup: "rg", Location: "eastus",
		ManagedResourceGroupID: "/subscriptions/s/resourceGroups/rg-managed",
	})
	require.NoError(t, err)

	ts := httptest.NewServer(azureserver.New(azureserver.Drivers{DatabricksDataPlane: cloud.Databricks}))
	t.Cleanup(ts.Close)

	return ts.URL, ws
}

func workspaceClient(t *testing.T, url, host string) *databricks.WorkspaceClient {
	t.Helper()

	w, err := databricks.NewWorkspaceClient(&databricks.Config{
		Host: url, Token: "test-token", Credentials: config.PatCredentials{}, HTTPTransport: hostTransport{host},
	})
	require.NoError(t, err)

	return w
}

// TestMeAnswersOrgID asks who the caller is and which workspace it talks to,
// as the Terraform provider does before it applies anything.
func TestMeAnswersOrgID(t *testing.T) {
	url, ws := newAzure(t)
	w := workspaceClient(t, url, ws.WorkspaceURL)
	ctx := context.Background()

	servetest.Expect(t, nil, "me", func() error {
		me, err := w.CurrentUser.Me(ctx, iam.MeRequest{})
		if err != nil {
			return err
		}

		if me.Id == "" || me.UserName == "" || !me.Active || len(me.Emails) != 1 || len(me.Groups) != 1 {
			return fmt.Errorf("the current user is %+v", me)
		}

		return nil
	})

	servetest.Expect(t, nil, "workspace id", func() error {
		id, err := w.CurrentWorkspaceID(ctx)
		if err != nil {
			return err
		}

		if got := strconv.FormatInt(id, 10); got != ws.WorkspaceID {
			return fmt.Errorf("the workspace id is %s, want %s", got, ws.WorkspaceID)
		}

		return nil
	})
}

// TestMeOfUnknownWorkspace asks at a workspace host no workspace has.
func TestMeOfUnknownWorkspace(t *testing.T) {
	url, _ := newAzure(t)

	_, err := workspaceClient(t, url, "adb-1.1.azuredatabricks.net").CurrentWorkspaceID(context.Background())
	require.ErrorIs(t, err, apierr.ErrNotFound)
}

// TestHostMetadataNamesTheSameWorkspace reads the discovery document the SDK
// config takes its workspace id from.
func TestHostMetadataNamesTheSameWorkspace(t *testing.T) {
	url, ws := newAzure(t)

	w := workspaceClient(t, url, ws.WorkspaceURL)
	require.NoError(t, w.Config.EnsureResolved())
	require.Equal(t, ws.WorkspaceID, w.Config.WorkspaceID)
}

// TestMeIsTheAuthenticatedCaller proves /Me names the caller of a checked
// token and not the admin of an open server.
func TestMeIsTheAuthenticatedCaller(t *testing.T) {
	db := cloudemu.NewAzure().Databricks
	callers, ok := any(db).(dbxdriver.CurrentUsers)
	require.True(t, ok)

	req := httptest.NewRequest(http.MethodGet, mePath, http.NoBody)
	req = req.WithContext(authctx.WithAzurePrincipal(req.Context(), authctx.AzurePrincipal{ObjectID: "oid-1", AppID: "app-1"}))
	rec := httptest.NewRecorder()

	scim.New(callers).ServeHTTP(rec, req)

	var me iam.User
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &me))
	require.Equal(t, "app-1", me.UserName)
	require.Empty(t, me.Emails)
}

func TestMeExcludedAttributes(t *testing.T) {
	url, ws := newAzure(t)
	w := workspaceClient(t, url, ws.WorkspaceURL)
	ctx := context.Background()

	servetest.Expect(t, nil, "excluded", func() error {
		me, err := w.CurrentUser.Me(ctx, iam.MeRequest{ExcludedAttributes: "entitlements,Groups"})
		if err != nil {
			return err
		}

		if len(me.Entitlements) != 0 || len(me.Groups) != 0 || me.UserName == "" {
			return fmt.Errorf("the current user without entitlements and groups is %+v", me)
		}

		return nil
	})

	servetest.Expect(t, nil, "selected", func() error {
		me, err := w.CurrentUser.Me(ctx, iam.MeRequest{Attributes: "userName"})
		if err != nil {
			return err
		}

		if me.Id == "" || me.UserName == "" || me.DisplayName != "" || len(me.Groups) != 0 {
			return fmt.Errorf("the current user with only userName is %+v", me)
		}

		return nil
	})
}

func TestMeWrongMethod(t *testing.T) {
	url, _ := newAzure(t)

	servetest.Expect(t, nil, "post", func() error {
		status, body, err := send(http.MethodPost, url+mePath)
		if err != nil {
			return err
		}

		if status != http.StatusMethodNotAllowed || !strings.Contains(body, `"error_code"`) {
			return fmt.Errorf("POST /Me answered %d %s", status, body)
		}

		return nil
	})
}

func send(method, url string) (status int, body string, err error) {
	req, err := http.NewRequestWithContext(context.Background(), method, url, http.NoBody)
	if err != nil {
		return 0, "", err
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()

	b, err := io.ReadAll(resp.Body)

	return resp.StatusCode, string(b), err
}
