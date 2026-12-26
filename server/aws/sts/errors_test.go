package sts

import (
	"flag"
	"net/http"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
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

	pair("awsquery.WriteQueryError 400 InvalidAction", func(w http.ResponseWriter, r *http.Request) {
		awsquery.WriteQueryError(w, Namespace, 400, "InvalidAction", servetest.ErrorGoldenMessage)
	})
	pair("awsquery.WriteQueryError 403 AccessDenied", func(w http.ResponseWriter, r *http.Request) {
		awsquery.WriteQueryError(w, Namespace, 403, "AccessDenied", servetest.ErrorGoldenMessage)
	})
	pair("awsquery.WriteQueryError 500 InternalFailure", func(w http.ResponseWriter, r *http.Request) {
		awsquery.WriteQueryError(w, Namespace, 500, "InternalFailure", servetest.ErrorGoldenMessage)
	})

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
