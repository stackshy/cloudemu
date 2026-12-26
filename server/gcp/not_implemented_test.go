package gcp_test

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	dns "google.golang.org/api/dns/v1"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// TestUnknownAPINotImplemented sends the Cloud DNS client to a resource path no
// Google API of cloudemu serves: the client must read a 501 UNIMPLEMENTED, not
// the 404 of another service.
func TestUnknownAPINotImplemented(t *testing.T) {
	ts := httptest.NewServer(goldenServer())
	defer ts.Close()

	svc, err := dns.NewService(t.Context(), option.WithEndpoint(ts.URL+"/v1/projects/demo/frobs/x/"),
		option.WithoutAuthentication(), option.WithHTTPClient(ts.Client()))
	if err != nil {
		t.Fatal(err)
	}

	gap := &servetest.Gap{Issues: []string{"E1"}, Symptom: "404"}

	servetest.Expect(t, gap, "unknown API", func() error {
		_, err := svc.ManagedZones.List("demo").Context(t.Context()).Do()

		var gerr *googleapi.Error
		if !errors.As(err, &gerr) {
			return fmt.Errorf("list zones: %w, want a googleapi.Error", err)
		}

		if gerr.Code != http.StatusNotImplemented || len(gerr.Errors) != 1 || gerr.Errors[0].Reason != "notImplemented" {
			return fmt.Errorf("list zones: %d %+v, want 501 notImplemented", gerr.Code, gerr.Errors)
		}

		return nil
	})
}
