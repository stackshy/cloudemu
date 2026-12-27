package ocm_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	awsprovider "github.com/stackshy/cloudemu/v2/providers/aws"
	"github.com/stackshy/cloudemu/v2/providers/kubernetes"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
	"github.com/stackshy/cloudemu/v2/server/openshift"
)

// callLog keeps the OCM calls it sees and fails the operation named deny.
type callLog struct {
	mu    sync.Mutex
	calls []string
	deny  string
}

func (l *callLog) Intercept(ctx context.Context, c *config.Call, next func(context.Context) error) error {
	if c.Native != "ocm" {
		return next(ctx)
	}

	l.mu.Lock()
	l.calls = append(l.calls, c.Cloud+" "+c.Service+"."+c.Operation)
	deny := l.deny == c.Operation
	l.mu.Unlock()

	if deny {
		return cerrors.New(cerrors.NotFound, "injected")
	}

	return next(ctx)
}

func (l *callLog) setDeny(operation string) {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.deny = operation
}

func (l *callLog) take() []string {
	l.mu.Lock()
	defer l.mu.Unlock()

	out := l.calls
	l.calls = nil

	return out
}

// TestOCMInterceptorsAcrossRegions drives OCM through the AWS servers of two
// regions that share the global services, the way serve builds them. Each
// request reaches the interceptors once, as cloud openshift, whichever region
// served it, and an error an interceptor returns is what the client gets.
func TestOCMInterceptorsAcrossRegions(t *testing.T) {
	log := &callLog{}
	east := awsprovider.New(config.WithRegion("us-east-1"), config.WithInterceptors(log))
	west := awsprovider.NewRegional(east.Globals(), config.WithRegion("us-west-2"), config.WithInterceptors(log))

	k8s := kubernetes.NewAPIServer()
	k8s.SetBaseURL("https://127.0.0.1:4570")
	east.OCM.SetK8sAPI(k8s)

	serve := func(p *awsprovider.Provider) string {
		d := awsserver.DriversFrom(p)
		d.OCM = openshift.NewServer(p.OCM, p.Clock, openshift.Access{})

		ts := httptest.NewServer(awsserver.New(d))
		t.Cleanup(ts.Close)

		return ts.URL
	}

	clusters := "/api/clusters_mgmt/v1/clusters"
	eastURL, westURL := serve(east)+clusters, serve(west)+clusters

	wantCalls := func(step string, want ...string) {
		t.Helper()

		if got := log.take(); !slices.Equal(got, want) {
			t.Fatalf("%s: interceptor saw %q, want %q", step, got, want)
		}
	}

	created := do(t, http.MethodPost, eastURL, `{"name":"rosa-chain","region":{"id":"us-east-1"}}`)
	if created.status != http.StatusCreated {
		t.Fatalf("create in us-east-1: %d %s", created.status, created.body)
	}

	wantCalls("create", "openshift ocm.CreateCluster")

	var cluster struct {
		ID string `json:"id"`
	}

	mustJSON(t, created.body, &cluster)

	if got := do(t, http.MethodGet, westURL+"/"+cluster.ID, ""); got.status != http.StatusOK {
		t.Fatalf("describe through us-west-2: %d %s", got.status, got.body)
	}

	wantCalls("describe", "openshift ocm.GetCluster")

	if got := do(t, http.MethodGet, eastURL+"/"+cluster.ID+"/credentials", ""); got.status != http.StatusOK {
		t.Fatalf("credentials: %d %s", got.status, got.body)
	}

	wantCalls("credentials", "openshift ocm.Kubeconfig")

	log.setDeny("GetCluster")

	if got := do(t, http.MethodGet, westURL+"/"+cluster.ID, ""); got.status != http.StatusNotFound || !strings.Contains(got.body, "injected") {
		t.Fatalf("describe with an injected NotFound: %d %s", got.status, got.body)
	}

	wantCalls("denied describe", "openshift ocm.GetCluster")

	log.setDeny("Kubeconfig")

	got := do(t, http.MethodGet, westURL+"/"+cluster.ID+"/credentials", "")
	if got.status != http.StatusNotFound || !strings.Contains(got.body, "injected") {
		t.Fatalf("credentials with an injected NotFound: %d %s", got.status, got.body)
	}

	wantCalls("denied credentials", "openshift ocm.Kubeconfig")
}
