package scim_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	databricks "github.com/databricks/databricks-sdk-go"
	"github.com/databricks/databricks-sdk-go/config"
	"github.com/databricks/databricks-sdk-go/service/iam"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
	dbxdriver "github.com/stackshy/cloudemu/v2/services/databricks/driver"
)

const mePath = "/api/2.0/preview/scim/v2/Me"

// meGap: the SCIM handler serves no current user.
func meGap() *servetest.Gap {
	return &servetest.Gap{Issues: []string{"def-databricks-scim-me"}, Symptom: `unknown resource: Me`}
}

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

	servetest.Expect(t, meGap(), "me", func() error {
		me, err := w.CurrentUser.Me(ctx, iam.MeRequest{})
		if err != nil {
			return err
		}

		if me.Id == "" || me.UserName == "" || !me.Active || len(me.Emails) != 1 || len(me.Groups) != 1 {
			return fmt.Errorf("the current user is %+v", me)
		}

		return nil
	})

	servetest.Expect(t, meGap(), "workspace id", func() error {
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

func TestMeExcludedAttributes(t *testing.T) {
	url, ws := newAzure(t)
	w := workspaceClient(t, url, ws.WorkspaceURL)
	ctx := context.Background()

	servetest.Expect(t, meGap(), "excluded", func() error {
		me, err := w.CurrentUser.Me(ctx, iam.MeRequest{ExcludedAttributes: "entitlements,Groups"})
		if err != nil {
			return err
		}

		if len(me.Entitlements) != 0 || len(me.Groups) != 0 || me.UserName == "" {
			return fmt.Errorf("the current user without entitlements and groups is %+v", me)
		}

		return nil
	})

	servetest.Expect(t, meGap(), "selected", func() error {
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

	servetest.Expect(t, meGap(), "post", func() error {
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
