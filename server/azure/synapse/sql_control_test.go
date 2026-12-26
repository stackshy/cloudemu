package synapse_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/synapse/armsynapse"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

const sqlControlSettingsPath = "/subscriptions/" + subID + "/resourceGroups/" + rgName +
	"/providers/Microsoft.Synapse/workspaces/" + wsName + "/managedIdentitySqlControlSettings"

// TestManagedIdentitySQLControlSettings drives the setting that lets a
// workspace's managed identity control its SQL pools with the real armsynapse
// client: disabled on a new workspace, written, read back, and gone with the
// workspace.
func TestManagedIdentitySQLControlSettings(t *testing.T) {
	ts := newServer(t)
	ctx := context.Background()

	f, err := armsynapse.NewClientFactory(subID, fakeCred{}, clientOpts(ts))
	if err != nil {
		t.Fatal(err)
	}

	createWorkspace(t, ctx, f.NewWorkspacesClient())

	gap := &servetest.Gap{Issues: []string{"def-synapse-msi-sql-control"}, Symptom: `InvalidResourceType`}

	servetest.Expect(t, gap, "lifecycle", func() error { return sqlControlLifecycle(ctx, f) })
	servetest.Expect(t, gap, "refusals", func() error { return sqlControlRefusals(ctx, f, ts) })
	servetest.Expect(t, gap, "new workspace of the same name", func() error {
		deleteWorkspace(t, ctx, f.NewWorkspacesClient())
		createWorkspace(t, ctx, f.NewWorkspacesClient())

		return wantSQLControl(ctx, f, armsynapse.DesiredStateDisabled)
	})
}

func sqlControlLifecycle(ctx context.Context, f *armsynapse.ClientFactory) error {
	if err := wantSQLControl(ctx, f, armsynapse.DesiredStateDisabled); err != nil {
		return fmt.Errorf("new workspace: %w", err)
	}

	for _, state := range []armsynapse.DesiredState{
		armsynapse.DesiredStateEnabled, armsynapse.DesiredStateDisabled, armsynapse.DesiredStateEnabled,
	} {
		got, err := putSQLControl(ctx, f, wsName, state)
		if err != nil {
			return err
		}

		if err := checkSQLControl(got, state); err != nil {
			return fmt.Errorf("PUT %s: %w", state, err)
		}

		if err := wantSQLControl(ctx, f, state); err != nil {
			return fmt.Errorf("after PUT %s: %w", state, err)
		}
	}

	return nil
}

// sqlControlRefusals checks the requests the setting does not take, and that
// none of them changes it.
func sqlControlRefusals(ctx context.Context, f *armsynapse.ClientFactory, ts *httptest.Server) error {
	c := f.NewWorkspaceManagedIdentitySQLControlSettingsClient()

	before, err := c.Get(ctx, rgName, wsName, nil)
	if err != nil {
		return err
	}

	_, badState := putSQLControl(ctx, f, wsName, "Paused")
	_, putNoWorkspace := putSQLControl(ctx, f, "no-such-ws", armsynapse.DesiredStateEnabled)
	_, getNoWorkspace := c.Get(ctx, rgName, "no-such-ws", nil)

	if err := errors.Join(
		wantARMError("PUT of an unknown state", badState, http.StatusBadRequest, "InvalidParameter"),
		wantARMError("PUT under a missing workspace", putNoWorkspace, http.StatusNotFound, "ParentResourceNotFound"),
		wantARMError("GET under a missing workspace", getNoWorkspace, http.StatusNotFound, "ParentResourceNotFound"),
		wantStatus(ctx, ts, http.MethodGet, sqlControlSettingsPath+"/other", http.StatusNotFound),
		wantStatus(ctx, ts, http.MethodPut, sqlControlSettingsPath+"/other", http.StatusNotFound),
		wantStatus(ctx, ts, http.MethodGet, sqlControlSettingsPath, http.StatusNotFound),
		wantStatus(ctx, ts, http.MethodDelete, sqlControlSettingsPath+"/default", http.StatusMethodNotAllowed),
	); err != nil {
		return err
	}

	return wantSQLControl(ctx, f, *before.Properties.GrantSQLControlToManagedIdentity.DesiredState)
}

func putSQLControl(
	ctx context.Context, f *armsynapse.ClientFactory, workspace string, state armsynapse.DesiredState,
) (armsynapse.ManagedIdentitySQLControlSettingsModel, error) {
	var none armsynapse.ManagedIdentitySQLControlSettingsModel

	p, err := f.NewWorkspaceManagedIdentitySQLControlSettingsClient().BeginCreateOrUpdate(ctx, rgName, workspace,
		armsynapse.ManagedIdentitySQLControlSettingsModel{
			Properties: &armsynapse.ManagedIdentitySQLControlSettingsModelProperties{
				GrantSQLControlToManagedIdentity: &armsynapse.ManagedIdentitySQLControlSettingsModelPropertiesGrantSQLControlToManagedIdentity{
					DesiredState: to.Ptr(state),
				},
			},
		}, nil)
	if err != nil {
		return none, err
	}

	res, err := p.PollUntilDone(ctx, nil)

	return res.ManagedIdentitySQLControlSettingsModel, err
}

func wantSQLControl(ctx context.Context, f *armsynapse.ClientFactory, state armsynapse.DesiredState) error {
	got, err := f.NewWorkspaceManagedIdentitySQLControlSettingsClient().Get(ctx, rgName, wsName, nil)
	if err != nil {
		return err
	}

	return checkSQLControl(got.ManagedIdentitySQLControlSettingsModel, state)
}

// checkSQLControl checks the whole setting: its name, type and id, and both
// states, which are always the same.
func checkSQLControl(got armsynapse.ManagedIdentitySQLControlSettingsModel, state armsynapse.DesiredState) error {
	if got.ID == nil || got.Name == nil || got.Type == nil || got.Properties == nil ||
		got.Properties.GrantSQLControlToManagedIdentity == nil {
		return fmt.Errorf("incomplete setting %+v", got)
	}

	grant := got.Properties.GrantSQLControlToManagedIdentity
	if grant.DesiredState == nil || grant.ActualState == nil {
		return fmt.Errorf("setting without a state: %+v", grant)
	}

	if *got.ID != sqlControlSettingsPath+"/default" || *got.Name != "default" ||
		*got.Type != "Microsoft.Synapse/workspaces/managedIdentitySqlControlSettings" {
		return fmt.Errorf("setting is %s %s %s", *got.ID, *got.Name, *got.Type)
	}

	if *grant.DesiredState != state || string(*grant.ActualState) != string(state) {
		return fmt.Errorf("desired %s, actual %s, want both %s", *grant.DesiredState, *grant.ActualState, state)
	}

	return nil
}

func wantARMError(what string, err error, status int, code string) error {
	var re *azcore.ResponseError
	if !errors.As(err, &re) || re.StatusCode != status || re.ErrorCode != code {
		return fmt.Errorf("%s: %w, want %d %s", what, err, status, code)
	}

	return nil
}

func wantStatus(ctx context.Context, ts *httptest.Server, method, path string, status int) error {
	req, err := http.NewRequestWithContext(ctx, method, ts.URL+path+"?api-version=2021-06-01", http.NoBody)
	if err != nil {
		return err
	}

	resp, err := ts.Client().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}

	if resp.StatusCode != status {
		return fmt.Errorf("%s %s: %d %s, want %d", method, path, resp.StatusCode, body, status)
	}

	return nil
}
