package clouddns_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	dns "google.golang.org/api/dns/v1"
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
// as the HTTP status and google.rpc status name of
// https://cloud.google.com/apis/design/errors.
func TestErrorsInjected(t *testing.T) {
	gap := &servetest.Gap{Issues: []string{"F1"}, Symptom: `status 500 INTERNAL`}

	for _, tt := range []struct {
		code   cerrors.Code
		status int
		want   string
	}{
		{cerrors.Unavailable, http.StatusServiceUnavailable, "UNAVAILABLE"},
		{cerrors.Throttled, http.StatusTooManyRequests, "RESOURCE_EXHAUSTED"},
		{cerrors.PermissionDenied, http.StatusForbidden, "PERMISSION_DENIED"},
		{cerrors.Unauthenticated, http.StatusUnauthorized, "UNAUTHENTICATED"},
		{cerrors.Unimplemented, http.StatusNotImplemented, "UNIMPLEMENTED"},
		{cerrors.Aborted, http.StatusConflict, "ABORTED"},
	} {
		t.Run(tt.code.String(), func(t *testing.T) {
			servetest.Expect(t, gap, tt.code.String(), func() error {
				return injectedZonesList(t, tt.code, tt.status, tt.want)
			})
		})
	}
}

// injectedZonesList lists the managed zones while every Cloud DNS call fails
// with code, and compares what the SDK parsed.
func injectedZonesList(t *testing.T, code cerrors.Code, status int, want string) error {
	t.Helper()

	inj := inject.NewInjector()
	inj.Set(inject.Rule{Native: "clouddns"}, cerrors.New(code, "injected fault"), inject.Always{})

	cloud := cloudemu.NewGCP(config.WithInterceptors(inj))
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{CloudDNS: cloud.CloudDNS}))
	t.Cleanup(ts.Close)

	svc, err := dns.NewService(t.Context(), sdkconfig.GCP(ts.URL, ts.Client(), "")...)
	if err != nil {
		return err
	}

	_, err = svc.ManagedZones.List(testProject).Context(t.Context()).Do()

	var ge *googleapi.Error
	if !errors.As(err, &ge) {
		return fmt.Errorf("%w: %w, want a googleapi.Error", errInjectedShape, err)
	}

	var body struct {
		Error struct{ Status string }
	}

	if err := json.Unmarshal([]byte(ge.Body), &body); err != nil {
		return err
	}

	if ge.Code != status || body.Error.Status != want {
		return fmt.Errorf("%w: status %d %s, want %d %s", errInjectedShape, ge.Code, body.Error.Status, status, want)
	}

	return nil
}
