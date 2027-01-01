package compute_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	compute "google.golang.org/api/compute/v1"
	"google.golang.org/api/googleapi"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/inject"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

var errInjectedShape = errors.New("wrong answer to an injected error")

// TestErrorsInjected: each error code a provider call returns reaches the SDK
// as the status and reason of
// https://cloud.google.com/compute/docs/troubleshooting/troubleshooting-api-errors.
func TestErrorsInjected(t *testing.T) {
	for _, tt := range []struct {
		code   cerrors.Code
		status int
		want   string
	}{
		{cerrors.Throttled, http.StatusTooManyRequests, "rateLimitExceeded"},
		{cerrors.PermissionDenied, http.StatusForbidden, "forbidden"},
		{cerrors.Unauthenticated, http.StatusUnauthorized, "authError"},
		{cerrors.Unavailable, http.StatusServiceUnavailable, "backendError"},
		{cerrors.NotFound, http.StatusNotFound, "notFound"},
	} {
		t.Run(tt.code.String(), func(t *testing.T) {
			if err := injectedInstancesList(t, tt.code, tt.status, tt.want); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// injectedInstancesList lists the instances while every Compute call fails with
// code, and compares what the SDK parsed. Compute sends no google.rpc status.
func injectedInstancesList(t *testing.T, code cerrors.Code, status int, want string) error {
	t.Helper()

	inj := inject.NewInjector()
	inj.Set(inject.Rule{Service: "compute"}, cerrors.New(code, "injected fault"), inject.Always{})

	cloud := cloudemu.NewGCP(config.WithGCPProjects("p1"), config.WithInterceptors(inj))
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{Compute: cloud.GCE}))
	t.Cleanup(ts.Close)

	svc, err := compute.NewService(t.Context(), sdkconfig.GCP(ts.URL+"/compute/v1/", ts.Client(), "")...)
	if err != nil {
		return err
	}

	_, err = svc.Instances.List("p1", "us-central1-a").Context(t.Context()).Do()

	var ge *googleapi.Error
	if !errors.As(err, &ge) || len(ge.Errors) != 1 {
		return fmt.Errorf("%w: %w, want a googleapi.Error with one entry", errInjectedShape, err)
	}

	if ge.Code != status || ge.Errors[0].Reason != want {
		return fmt.Errorf("%w: status %d %s, want %d %s", errInjectedShape, ge.Code, ge.Errors[0].Reason, status, want)
	}

	var body struct {
		Error struct{ Status string }
	}

	if err := json.Unmarshal([]byte(ge.Body), &body); err != nil {
		return err
	}

	if body.Error.Status != "" {
		return fmt.Errorf("%w: the body has status %s", errInjectedShape, body.Error.Status)
	}

	return nil
}
