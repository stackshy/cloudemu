package operations_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/compute/armcompute/v5"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/cosmos/armcosmos/v3"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/persist/persisttest"
	azureprovider "github.com/stackshy/cloudemu/v2/providers/azure"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
	"github.com/stackshy/cloudemu/v2/server/azure/operations"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

const sub = "00000000-0000-0000-0000-000000000000"

// restartable serves an Azure provider that restart replaces by a new one
// holding the restored snapshot of the old, behind the same URL.
type restartable struct {
	t       *testing.T
	cur     *azureprovider.Provider
	handler atomic.Pointer[http.Handler]
	opts    *arm.ClientOptions
}

func newRestartable(t *testing.T) *restartable {
	t.Helper()

	s := &restartable{t: t}
	s.use(azureprovider.New(config.WithAzureSubscriptions(sub, "s")))

	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { (*s.handler.Load()).ServeHTTP(w, r) }))
	t.Cleanup(ts.Close)

	s.opts = &arm.ClientOptions{ClientOptions: azcore.ClientOptions{
		Transport: ts.Client(),
		Retry:     policy.RetryOptions{MaxRetries: -1},
		Cloud: cloud.Configuration{
			ActiveDirectoryAuthorityHost: "https://login.microsoftonline.com/",
			Services: map[cloud.ServiceName]cloud.ServiceConfiguration{
				cloud.ResourceManager: {Audience: "https://management.azure.com", Endpoint: ts.URL},
			},
		},
	}}

	return s
}

func (s *restartable) use(p *azureprovider.Provider) {
	h := azureserver.NewFromProvider(p)
	s.cur = p
	s.handler.Store(&h)
}

func (s *restartable) restart() {
	s.t.Helper()

	next := azureprovider.New(config.WithAzureSubscriptions(sub, "s"))

	src, err := s.cur.SnapshotServices()
	if err != nil {
		s.t.Fatal(err)
	}

	dst, err := next.SnapshotServices()
	if err != nil {
		s.t.Fatal(err)
	}

	snap, err := persisttest.Export(s.t.Context(), map[string]persist.Services{"azure": src}, persist.Options{})
	if err != nil {
		s.t.Fatal(err)
	}

	if err := persisttest.Restore(s.t.Context(), snap, map[string]persist.Services{"azure": dst}); err != nil {
		s.t.Fatal(err)
	}

	s.use(next)
}

// token returns the resume token of a poller a Begin call returned.
func token[T any](t *testing.T, p *runtime.Poller[T], err error) string {
	t.Helper()

	if err != nil {
		t.Fatal(err)
	}

	tok, err := p.ResumeToken()
	if err != nil {
		t.Fatal(err)
	}

	return tok
}

func done[T any](t *testing.T, p *runtime.Poller[T], err error) T {
	t.Helper()

	if err != nil {
		t.Fatal(err)
	}

	out, err := p.PollUntilDone(t.Context(), &runtime.PollUntilDoneOptions{Frequency: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}

	return out
}

// TestPollersResumeAfterRestore: a poller resumed from its token after the
// provider was restored from a snapshot still reads the operation.
func TestPollersResumeAfterRestore(t *testing.T) {
	s := newRestartable(t)
	ctx := t.Context()

	groups, err := armresources.NewResourceGroupsClient(sub, sdkconfig.AzureCredential(), s.opts)
	if err != nil {
		t.Fatal(err)
	}

	for _, rg := range []string{"rg", "gone"} {
		if _, err := groups.CreateOrUpdate(ctx, rg, armresources.ResourceGroup{Location: to.Ptr("eastus")}, nil); err != nil {
			t.Fatal(err)
		}
	}

	disks, err := armcompute.NewDisksClient(sub, sdkconfig.AzureCredential(), s.opts)
	if err != nil {
		t.Fatal(err)
	}

	clusters, err := armcosmos.NewCassandraClustersClient(sub, sdkconfig.AzureCredential(), s.opts)
	if err != nil {
		t.Fatal(err)
	}

	disk, err := disks.BeginCreateOrUpdate(ctx, "rg", "d", armcompute.Disk{
		Location: to.Ptr("eastus"),
		Properties: &armcompute.DiskProperties{
			CreationData: &armcompute.CreationData{CreateOption: to.Ptr(armcompute.DiskCreateOptionEmpty)}, DiskSizeGB: to.Ptr[int32](8),
		},
	}, nil)
	done(t, disk, err)

	cluster, err := clusters.BeginCreateUpdate(ctx, "rg", "c", armcosmos.ClusterResource{
		Location: to.Ptr("eastus"),
		Properties: &armcosmos.ClusterResourceProperties{
			CassandraVersion: to.Ptr("4.0"), InitialCassandraAdminPassword: to.Ptr("Passw0rd!x"),
			DelegatedManagementSubnetID: to.Ptr("/subscriptions/" + sub +
				"/resourceGroups/rg/providers/Microsoft.Network/virtualNetworks/v/subnets/s"),
		},
	}, nil)
	done(t, cluster, err)

	diskDelete, err := disks.BeginDelete(ctx, "rg", "d", nil)
	diskToken := token(t, diskDelete, err)

	groupDelete, err := groups.BeginDelete(ctx, "gone", nil)
	groupToken := token(t, groupDelete, err)

	invoke, err := clusters.BeginInvokeCommand(ctx, "rg", "c", armcosmos.CommandPostBody{
		Command: to.Ptr("nodetool status"), Host: to.Ptr("10.0.0.4"),
	}, nil)
	invokeToken := token(t, invoke, err)

	s.restart()

	diskDelete, err = disks.BeginDelete(ctx, "", "", &armcompute.DisksClientBeginDeleteOptions{ResumeToken: diskToken})
	done(t, diskDelete, err)

	groupDelete, err = groups.BeginDelete(ctx, "", &armresources.ResourceGroupsClientBeginDeleteOptions{ResumeToken: groupToken})
	done(t, groupDelete, err)

	invoke, err = clusters.BeginInvokeCommand(ctx, "", "", armcosmos.CommandPostBody{},
		&armcosmos.CassandraClustersClientBeginInvokeCommandOptions{ResumeToken: invokeToken})

	if out := done(t, invoke, err); out.CommandOutput.CommandOutput == nil ||
		!strings.Contains(*out.CommandOutput.CommandOutput, "nodetool status") {
		t.Errorf("command output = %v, want the output of nodetool status", out.CommandOutput.CommandOutput)
	}
}

// records is a registry holding the operations of the test by name.
type records map[string]opdriver.Operation

func (m records) GetOperation(_ context.Context, name string) (*opdriver.Operation, error) {
	op, ok := m[name]
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "operation %q not found", name)
	}

	return &op, nil
}

func (records) ListOperations(context.Context, string, opdriver.Filter) ([]opdriver.Operation, error) {
	return nil, nil
}

func (records) FirstOperation(context.Context, string, string, string) (*opdriver.Operation, error) {
	return nil, nil
}

func (records) CancelOperation(context.Context, string) (*opdriver.Operation, error) { return nil, nil }

func (records) DeleteOperation(context.Context, string) error { return nil }

func poll(h http.Handler, method, path string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(method, path, http.NoBody))

	return w
}

func TestPollAnswers(t *testing.T) {
	const (
		compute = "/subscriptions/s/providers/microsoft.compute/locations/eastus/"
		move    = "/subscriptions/s/operationresults/move-1"
		group   = "/subscriptions/s/operationresults/rg"
	)

	at := time.Date(2030, 5, 6, 7, 8, 9, 0, time.UTC)
	status := func(name, resultPath string, err *opdriver.Error) opdriver.Operation {
		return opdriver.Operation{
			Name: name, ResultPath: resultPath, Service: "Microsoft.Resources", Err: err, Done: true, Started: at, Ended: at,
		}
	}

	moved := status(move, move, nil)
	moved.Type = "move"

	h := operations.New(records{
		compute + "operationstatuses/a": status(compute+"operationstatuses/a", compute+"operationresults/a", nil),
		move:                            moved,
		group:                           status(group, group, &opdriver.Error{Code: cerrors.FailedPrecondition, Reason: "Blocked", Message: "m"}),
	}, nil)

	for _, tc := range []struct {
		name, method, path string
		code               int
		body               string // a substring, "" for an empty body
	}{
		{"status", http.MethodGet, compute + "operationStatuses/A", http.StatusOK, `"startTime":"2030-05-06T07:08:09Z"`},
		{"repeated slash", http.MethodGet, "/" + compute + "operationStatuses/a/", http.StatusOK, `"status":"Succeeded"`},
		{"result URL of a status", http.MethodGet, compute + "operationresults/a", http.StatusOK, ""},
		{"finished move", http.MethodGet, move, http.StatusNoContent, ""},
		{"failed delete", http.MethodGet, group, http.StatusConflict, `"code":"Blocked"`},
		{"unknown status", http.MethodGet, compute + "operationStatuses/b", http.StatusNotFound, `"code":"NotFound"`},
		{"unknown result", http.MethodGet, compute + "operationresults/b", http.StatusNotFound, `"code":"NotFound"`},
		{"other method", http.MethodDelete, group, http.StatusMethodNotAllowed, "MethodNotAllowed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := poll(h, tc.method, tc.path)
			if w.Code != tc.code || !strings.Contains(w.Body.String(), tc.body) || (tc.body == "" && w.Body.Len() != 0) {
				t.Errorf("%s %s = %d %q, want %d with %q", tc.method, tc.path, w.Code, w.Body.String(), tc.code, tc.body)
			}
		})
	}
}

// TestPollWithoutRecords: a server wired without the provider's records
// answers every poll, as it cannot tell which operations there were.
func TestPollWithoutRecords(t *testing.T) {
	w := poll(operations.New(nil, nil), http.MethodGet, "/subscriptions/s/operationresults/rg")

	var body struct{ Name, Status string }
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || w.Code != http.StatusOK || body.Status != "Succeeded" || body.Name != "rg" {
		t.Errorf("poll = %d %s (%v), want 200 Succeeded", w.Code, w.Body, err)
	}
}

func TestIsPollPath(t *testing.T) {
	for path, want := range map[string]bool{
		"/subscriptions/s/operationresults/rg":                                                               true,
		"//subscriptions/s/providers/Microsoft.Compute/locations/l/operationStatuses/x":                      true,
		"/subscriptions/s/providers/Microsoft.DBforPostgreSQL/locations/l/azureAsyncOperation/x":             true,
		"/subscriptions/s/resourcegroups/rg/providers/Microsoft.Resources/deployments/d/operationStatuses/x": true,
		"/subscriptions/s/resourcegroups/rg/providers/Microsoft.Resources/deployments/d/operations/x":        false,
		"/subscriptions/s/resourcegroups/rg":                                                                 false,
		"/container/operationresults/blob":                                                                   false,
	} {
		if got := operations.IsPollPath(path); got != want {
			t.Errorf("IsPollPath(%q) = %v, want %v", path, got, want)
		}
	}
}
