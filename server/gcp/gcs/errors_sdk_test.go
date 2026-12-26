package gcs_test

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"cloud.google.com/go/storage"
	"google.golang.org/api/googleapi"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/inject"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

var errInjectedShape = errors.New("wrong answer to an injected error")

// TestErrorsInjected: each error code a provider call returns reaches the SDK
// as the status and reason of
// https://cloud.google.com/storage/docs/json_api/v1/status-codes.
func TestErrorsInjected(t *testing.T) {
	gap := &servetest.Gap{Issues: []string{"F1"}, Symptom: `status 500 internalError`}

	for _, tt := range []struct {
		code   cerrors.Code
		status int
		want   string
		gap    *servetest.Gap
	}{
		{cerrors.Throttled, http.StatusTooManyRequests, "rateLimitExceeded", gap},
		{cerrors.PermissionDenied, http.StatusForbidden, "forbidden", gap},
		{cerrors.Unauthenticated, http.StatusUnauthorized, "authError", gap},
		{cerrors.Unavailable, http.StatusServiceUnavailable, "backendError", gap},
		{cerrors.NotFound, http.StatusNotFound, "notFound", nil},
	} {
		t.Run(tt.code.String(), func(t *testing.T) {
			servetest.Expect(t, tt.gap, tt.code.String(), func() error {
				return injectedAttrs(t, tt.code, tt.status, tt.want)
			})
		})
	}
}

// injectedAttrs reads an object's attributes while every Cloud Storage call
// fails with code, and compares what the SDK parsed.
func injectedAttrs(t *testing.T, code cerrors.Code, status int, want string) error {
	t.Helper()

	inj := inject.NewInjector()
	inj.Set(inject.Rule{Native: "gcs"}, cerrors.New(code, "injected fault"), inject.Always{})

	cloud := cloudemu.NewGCP(config.WithInterceptors(inj))
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{Storage: cloud.GCS}))
	t.Cleanup(ts.Close)

	client, err := storage.NewClient(t.Context(), sdkconfig.GCP(ts.URL+"/storage/v1/", ts.Client(), "")...)
	if err != nil {
		return err
	}

	t.Cleanup(func() { _ = client.Close() })
	client.SetRetry(storage.WithPolicy(storage.RetryNever))

	_, err = client.Bucket("b").Object("k").Attrs(t.Context())

	var ge *googleapi.Error
	if !errors.As(err, &ge) || len(ge.Errors) != 1 {
		return fmt.Errorf("%w: %w, want a googleapi.Error with one entry", errInjectedShape, err)
	}

	if ge.Code != status || ge.Errors[0].Reason != want {
		return fmt.Errorf("%w: status %d %s, want %d %s", errInjectedShape, ge.Code, ge.Errors[0].Reason, status, want)
	}

	return nil
}
