package aws

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	"github.com/stackshy/cloudemu/v2/server/wire/awsrestxml"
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

	pair("awsjson.WriteError 400 UnknownOperationException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "UnknownOperationException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 403 AccessDeniedException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 403, "AccessDeniedException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 404 UnknownOperationException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 404, "UnknownOperationException", servetest.ErrorGoldenMessage)
	})
	pair("awsquery.WriteRequestError 400 InvalidAction", func(w http.ResponseWriter, r *http.Request) {
		awsquery.WriteRequestCErr(w, r, cerrors.New(cerrors.Unimplemented, servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteRequestError 403 AccessDenied", func(w http.ResponseWriter, r *http.Request) {
		awsquery.WriteRequestCErr(w, r, cerrors.New(cerrors.PermissionDenied, servetest.ErrorGoldenMessage))
	})
	pair("writeAccessDenied", func(w http.ResponseWriter, r *http.Request) {
		writeAccessDenied(w, r, nil, servetest.ErrorGoldenMessage)
	})
	pair("awsrestxml.WriteNotImplemented", func(w http.ResponseWriter, r *http.Request) {
		awsrestxml.WriteNotImplemented(w, servetest.ErrorGoldenMessage)
	})

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
