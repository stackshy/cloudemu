package oauth_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"google.golang.org/api/googleapi"
	iamv1 "google.golang.org/api/iam/v1"
	"google.golang.org/api/iamcredentials/v1"
	"google.golang.org/api/storage/v1"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/persist/persisttest"
	gcpprovider "github.com/stackshy/cloudemu/v2/providers/gcp"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

const (
	adminToken = "admin-token"
	project    = "tok-proj"
)

// newAuthServer serves a new provider that enforces auth.
func newAuthServer(t *testing.T) (*gcpprovider.Provider, string) {
	t.Helper()

	p := cloudemu.NewGCP(config.WithGCPProjects(project), config.WithProjectID(project), config.WithEnforceAuth())
	d := gcpserver.DriversFrom(p)
	d.AdminToken = adminToken

	ts := httptest.NewServer(gcpserver.New(d))
	t.Cleanup(ts.Close)

	return p, ts.URL
}

// restoreInto copies the state of from into to, as a --persist restart does.
func restoreInto(t *testing.T, from, to *gcpprovider.Provider) {
	t.Helper()

	src, err := from.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	ps, err := persisttest.Save(t.Context(), src, persist.Options{})
	if err != nil {
		t.Fatal(err)
	}

	dst, err := to.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	if err := persisttest.Load(t.Context(), dst, ps); err != nil {
		t.Fatal(err)
	}
}

// listBuckets returns the HTTP status of a bucket list sent with token.
func listBuckets(ctx context.Context, t *testing.T, url, token string) int {
	t.Helper()

	svc, err := storage.NewService(ctx, sdkconfig.GCP(url+"/storage/v1/", nil, token)...)
	if err != nil {
		t.Fatal(err)
	}

	_, err = svc.Buckets.List(project).Context(ctx).Do()

	var apiErr *googleapi.Error
	if errors.As(err, &apiErr) {
		return apiErr.Code
	}

	if err != nil {
		t.Fatal(err)
	}

	return http.StatusOK
}

// TestAccessTokenAfterRestore: a token from generateAccessToken opens Cloud
// Storage before and after its provider state is restored into a new server,
// and stops once its account is deleted there.
func TestAccessTokenAfterRestore(t *testing.T) {
	ctx := t.Context()
	first, url := newAuthServer(t)

	accounts, err := iamv1.NewService(ctx, sdkconfig.GCP(url, nil, adminToken)...)
	if err != nil {
		t.Fatal(err)
	}

	sa, err := accounts.Projects.ServiceAccounts.Create("projects/"+project, &iamv1.CreateServiceAccountRequest{AccountId: "tok-app"}).
		Context(ctx).Do()
	if err != nil {
		t.Fatal(err)
	}

	creds, err := iamcredentials.NewService(ctx, sdkconfig.GCP(url, nil, adminToken)...)
	if err != nil {
		t.Fatal(err)
	}

	tok, err := creds.Projects.ServiceAccounts.GenerateAccessToken("projects/-/serviceAccounts/"+sa.Email,
		&iamcredentials.GenerateAccessTokenRequest{Scope: []string{storage.DevstorageReadOnlyScope}}).Context(ctx).Do()
	if err != nil {
		t.Fatal(err)
	}

	second, restored := newAuthServer(t)

	if got := listBuckets(ctx, t, url, tok.AccessToken); got != http.StatusOK {
		t.Fatalf("list before the restore = %d", got)
	}

	if got := listBuckets(ctx, t, restored, tok.AccessToken); got != http.StatusUnauthorized {
		t.Fatalf("list on a server that never issued the token = %d, want 401", got)
	}

	restoreInto(t, first, second)

	if got := listBuckets(ctx, t, restored, tok.AccessToken); got != http.StatusOK {
		t.Fatalf("list after the restore = %d, want 200", got)
	}

	accounts, err = iamv1.NewService(ctx, sdkconfig.GCP(restored, nil, tok.AccessToken)...)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := accounts.Projects.ServiceAccounts.Delete(sa.Name).Context(ctx).Do(); err != nil {
		t.Fatal(err)
	}

	if got := listBuckets(ctx, t, restored, tok.AccessToken); got != http.StatusUnauthorized {
		t.Fatalf("list after the account was deleted = %d, want 401", got)
	}
}
