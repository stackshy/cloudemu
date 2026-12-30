package gcp_test

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"golang.org/x/oauth2/google"
	"google.golang.org/api/cloudasset/v1"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	logdriver "github.com/stackshy/cloudemu/v2/services/logging/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// TestAuditEntriesAreNoCallOfTheUser: the interceptors do not see the audit
// entry of a request, and an injected Cloud Logging fault does not lose it.
func TestAuditEntriesAreNoCallOfTheUser(t *testing.T) {
	spy := &drivertest.Spy{}
	spy.Fail("WriteEntries", cerrors.New(cerrors.Unavailable, "injected"))

	p := cloudemu.NewGCP(config.WithInterceptors(spy))
	ts := httptest.NewServer(gcpserver.New(gcpserver.DriversFrom(p)))
	t.Cleanup(ts.Close)

	if code, body := do(t, ts, http.MethodPut, "/v1/projects/mock-project/topics/spied", `{}`); code != http.StatusOK {
		t.Fatalf("create topic: %d %s", code, body)
	}

	if calls := spy.Take(); slices.Contains(calls, "WriteEntries") || len(calls) == 0 {
		t.Errorf("the interceptors saw %v, want the topic calls and no WriteEntries", calls)
	}

	events, err := p.CloudLogging.Mock.GetLogEvents(scope.WithProject(t.Context(), "mock-project"), &logdriver.LogQueryInput{LogGroup: auditLogName})
	if err != nil {
		t.Fatal(err)
	}

	if len(events) != 1 || !strings.Contains(events[0].Message, "topics/spied") {
		t.Errorf("audit log = %+v, want the entry of the topic", events)
	}
}

// TestSelfSignedJWTIgnoresInjectedIAMFaults: the auth gate looks a key up
// below the interceptors, so a fault injected on the IAM API does not refuse
// every other API.
func TestSelfSignedJWTIgnoresInjectedIAMFaults(t *testing.T) {
	spy := &drivertest.Spy{}
	cloud := cloudemu.NewGCP(config.WithProjectID(authProject), config.WithEnforceAuth(), config.WithInterceptors(spy))
	env := &authEnv{t: t, cloud: cloud}
	env.ts = httptest.NewServer(env.newHandler())
	t.Cleanup(env.ts.Close)

	keyJSON, _ := env.createKeyFile()

	src, err := google.JWTAccessTokenSourceFromJSON(keyJSON, "https://pubsub.googleapis.com/")
	if err != nil {
		t.Fatal(err)
	}

	tok, err := src.Token()
	if err != nil {
		t.Fatal(err)
	}

	spy.Fail("GetUser", cerrors.New(cerrors.Unavailable, "injected"))
	spy.Fail("ListAccessKeys", cerrors.New(cerrors.Unavailable, "injected"))
	spy.Take()

	env.mustOK(http.MethodGet, "/v1/projects/proj/topics", tok.AccessToken, "")

	if calls := spy.Take(); slices.Contains(calls, "GetUser") || slices.Contains(calls, "ListAccessKeys") {
		t.Errorf("the interceptors saw %v: the key lookup of the auth gate is no call of the user", calls)
	}
}

// TestInterceptorsSeeAssetSearch: a search of all resources is one inventory
// call, and an injected fault reaches the client as a Google API error.
func TestInterceptorsSeeAssetSearch(t *testing.T) {
	spy := &drivertest.Spy{}
	ts := httptest.NewServer(gcpserver.New(gcpserver.DriversFrom(cloudemu.NewGCP(config.WithInterceptors(spy)))))
	t.Cleanup(ts.Close)

	svc, err := cloudasset.NewService(t.Context(), option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	search := svc.V1.SearchAllResources("projects/mock-project")
	if _, err := search.Do(); err != nil {
		t.Fatal(err)
	}

	if calls := spy.Take(); len(calls) != 1 || calls[0] != "List" {
		t.Errorf("the interceptors saw %v, want one List", calls)
	}

	spy.Fail("List", cerrors.New(cerrors.PermissionDenied, "injected"))

	_, err = search.Do()
	if gerr, ok := err.(*googleapi.Error); !ok || gerr.Code != http.StatusForbidden { //nolint:errorlint // the SDK returns it bare
		t.Errorf("search with an injected fault = %v, want 403", err)
	}
}
