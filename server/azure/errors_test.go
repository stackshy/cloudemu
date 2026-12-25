package azure

import (
	"net/http"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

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

	pair("azurearm.WriteError 400 InvalidApiVersionParameter", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteError(w, 400, "InvalidApiVersionParameter", servetest.ErrorGoldenMessage)
	})
	pair("azurearm.WriteError 400 MissingApiVersionParameter", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteError(w, 400, "MissingApiVersionParameter", servetest.ErrorGoldenMessage)
	})
	pair("azurearm.WriteError 401 InvalidAuthenticationToken", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteError(w, 401, "InvalidAuthenticationToken", servetest.ErrorGoldenMessage)
	})
	pair("azurearm.WriteError 404 NotFound", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteError(w, 404, "NotFound", servetest.ErrorGoldenMessage)
	})
	pair("azurearm.WriteError 404 ResourceGroupNotFound", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteError(w, 404, "ResourceGroupNotFound", servetest.ErrorGoldenMessage)
	})
	pair("azurearm.WriteError 409 MissingSubscriptionRegistration", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteError(w, 409, "MissingSubscriptionRegistration", servetest.ErrorGoldenMessage)
	})
	pair("azurearm.WriteError 409 ScopeLocked", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteError(w, 409, "ScopeLocked", servetest.ErrorGoldenMessage)
	})
	pair("azurearm.WriteError 501 NotImplemented", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteError(w, 501, "NotImplemented", servetest.ErrorGoldenMessage)
	})
	pair("writeAuthError", func(w http.ResponseWriter, r *http.Request) { writeAuthError(w, servetest.ErrorGoldenMessage) })

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateRoutingGolden, cases)
}
