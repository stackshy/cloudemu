package cosmospostgresql

import (
	"context"
	"flag"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	cpgprovider "github.com/stackshy/cloudemu/v2/providers/azure/cosmospostgresql"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	cpgdriver "github.com/stackshy/cloudemu/v2/services/cosmospostgresql/driver"
)

var updateErrorsGolden = flag.Bool("update", false, "rewrite testdata/errors.golden from what today's error writers answer")

// TestErrorsGolden pins what this package's error writers answer today:
// every cerrors code through each writer that takes an error, every reason,
// exception, sentinel or message keyword a writer tells apart, and every
// explicit (status, code) pair a handler passes to a writer. An F1 commit may
// change only the codes it names; an m-commit changes nothing.
func TestErrorsGolden(t *testing.T) {
	var cases []servetest.ErrorCase

	add := func(section, name string, write func(w http.ResponseWriter, r *http.Request)) {
		cases = append(cases, servetest.ErrorCase{Section: section, Name: name, Write: write})
	}
	pair := func(name string, write func(w http.ResponseWriter, r *http.Request)) {
		add(servetest.ErrorSectionPairs, name, write)
	}

	pair("azurearm.WriteError 400 InvalidPath", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidPath, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 404 NotFound", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.NotFound, azurearm.ReasonNotFound, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 405 MethodNotAllowed", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, servetest.ErrorGoldenMessage))
	})
	pair("writeMethodNotAllowed", func(w http.ResponseWriter, r *http.Request) { writeMethodNotAllowed(w) })

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}

// TestDeleteMissingResourcesReturnNoContent pins Azure's idempotent delete
// behavior: deleting a cluster, role, or firewall rule that is already gone
// answers 204, so cleanup scripts can safely retry. That includes deleting
// a role or firewall rule whose parent cluster is gone too: Azure's delete
// pages list only 204 for a missing resource, with no separate answer for a
// missing parent.
func TestDeleteMissingResourcesReturnNoContent(t *testing.T) {
	opts := config.NewOptions(config.WithRegion("eastus"), config.WithAccountID("sub-123"))
	db := cpgprovider.New(opts)

	if _, _, err := db.CreateOrUpdateCluster(context.Background(), cpgdriver.CreateClusterConfig{
		Name:          "cpg1",
		ResourceGroup: "rg1",
		Location:      "eastus",
		NodeCount:     2,
	}); err != nil {
		t.Fatalf("CreateOrUpdateCluster: %v", err)
	}

	handler := New(db)
	base := "/subscriptions/sub-123/resourceGroups/rg1/providers/Microsoft.DBforPostgreSQL/serverGroupsv2"

	for _, path := range []string{
		base + "/nosuch?api-version=2022-11-08",
		base + "/cpg1/roles/nosuch?api-version=2022-11-08",
		base + "/cpg1/firewallRules/nosuch?api-version=2022-11-08",
		base + "/nosuch/roles/nosuch?api-version=2022-11-08",
		base + "/nosuch/firewallRules/nosuch?api-version=2022-11-08",
	} {
		req := httptest.NewRequest(http.MethodDelete, path, http.NoBody)
		rec := httptest.NewRecorder()

		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusNoContent {
			t.Errorf("DELETE %s: status = %d, want %d; body = %s", path, rec.Code, http.StatusNoContent, rec.Body.String())
		}

		if rec.Body.Len() != 0 {
			t.Errorf("DELETE %s: body = %q, want empty", path, rec.Body.String())
		}
	}
}
