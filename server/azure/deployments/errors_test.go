package deployments

import (
	"flag"
	"net/http"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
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

	pair("azurearm.WriteError 400 InvalidRequestContent", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteError(w, 400, "InvalidRequestContent", servetest.ErrorGoldenMessage)
	})
	pair("azurearm.WriteError 404 DeploymentNotFound", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteError(w, 404, "DeploymentNotFound", servetest.ErrorGoldenMessage)
	})
	pair("azurearm.WriteError 404 DeploymentOperationNotFound", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteError(w, 404, "DeploymentOperationNotFound", servetest.ErrorGoldenMessage)
	})
	pair("azurearm.WriteError 404 InvalidResourceType", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteError(w, 404, "InvalidResourceType", servetest.ErrorGoldenMessage)
	})
	pair("azurearm.WriteError 404 NotFound", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteError(w, 404, "NotFound", servetest.ErrorGoldenMessage)
	})
	pair("azurearm.WriteError 404 ResourceNotFound", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteError(w, 404, "ResourceNotFound", servetest.ErrorGoldenMessage)
	})
	pair("azurearm.WriteError 405 MethodNotAllowed", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteError(w, 405, "MethodNotAllowed", servetest.ErrorGoldenMessage)
	})
	pair("azurearm.WriteError 409 DeploymentCannotBeCancelled", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteError(w, 409, "DeploymentCannotBeCancelled", servetest.ErrorGoldenMessage)
	})
	pair("azurearm.WriteError 500 InternalServerError", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteError(w, 500, "InternalServerError", servetest.ErrorGoldenMessage)
	})
	pair("azurearm.WriteError 501 NotImplemented", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteError(w, 501, "NotImplemented", servetest.ErrorGoldenMessage)
	})
	pair("methodNotAllowed", func(w http.ResponseWriter, r *http.Request) { methodNotAllowed(w) })
	pair("notFound", func(w http.ResponseWriter, r *http.Request) { notFound(w, new(route)) })

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
