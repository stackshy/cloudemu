package memorydb

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/services/memorydb/driver"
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
	codes := func(writer string, write func(w http.ResponseWriter, r *http.Request, err error)) {
		for _, code := range []cerrors.Code{
			cerrors.NotFound, cerrors.AlreadyExists, cerrors.InvalidArgument, cerrors.FailedPrecondition, cerrors.PermissionDenied,
			cerrors.Throttled, cerrors.Internal, cerrors.Unimplemented, cerrors.ResourceExhausted, cerrors.Unavailable,
			cerrors.Unauthenticated, cerrors.Aborted,
		} {
			add(servetest.ErrorSectionCodes, writer+" "+code.String(), func(w http.ResponseWriter, r *http.Request) {
				write(w, r, cerrors.New(code, servetest.ErrorGoldenMessage))
			})
		}
	}
	reason := func(name string, write func(w http.ResponseWriter, r *http.Request)) {
		add(servetest.ErrorSectionReasons, name, write)
	}
	pair := func(name string, write func(w http.ResponseWriter, r *http.Request)) {
		add(servetest.ErrorSectionPairs, name, write)
	}

	codes("writeErr(ACL)", func(w http.ResponseWriter, r *http.Request, err error) { writeErr(w, "ACL", err) })
	codes("writeErr(Cluster)", func(w http.ResponseWriter, r *http.Request, err error) { writeErr(w, "Cluster", err) })
	codes("writeErr(MultiRegionCluster)", func(w http.ResponseWriter, r *http.Request, err error) { writeErr(w, "MultiRegionCluster", err) })
	codes("writeErr(MultiRegionParameterGroup)", func(w http.ResponseWriter, r *http.Request, err error) { writeErr(w, "MultiRegionParameterGroup", err) })
	codes("writeErr(ParameterGroup)", func(w http.ResponseWriter, r *http.Request, err error) { writeErr(w, "ParameterGroup", err) })
	codes("writeErr(ReservedNode)", func(w http.ResponseWriter, r *http.Request, err error) { writeErr(w, "ReservedNode", err) })
	codes("writeErr(ReservedNodesOffering)", func(w http.ResponseWriter, r *http.Request, err error) { writeErr(w, "ReservedNodesOffering", err) })
	codes("writeErr(ServiceUpdate)", func(w http.ResponseWriter, r *http.Request, err error) { writeErr(w, "ServiceUpdate", err) })
	codes("writeErr(Snapshot)", func(w http.ResponseWriter, r *http.Request, err error) { writeErr(w, "Snapshot", err) })
	codes("writeErr(SubnetGroup)", func(w http.ResponseWriter, r *http.Request, err error) { writeErr(w, "SubnetGroup", err) })
	codes("writeErr(Tag)", func(w http.ResponseWriter, r *http.Request, err error) { writeErr(w, "Tag", err) })
	codes("writeErr(User)", func(w http.ResponseWriter, r *http.Request, err error) { writeErr(w, "User", err) })
	reason("writeErr APIError{Err=FailedPrecondition Fault=InvalidACLStateFault}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, "ACL", &driver.APIError{Err: cerrors.New(cerrors.FailedPrecondition, servetest.ErrorGoldenMessage), Fault: "InvalidACLStateFault"})
	})
	reason("writeErr APIError{Err=FailedPrecondition Fault=InvalidMultiRegionClusterStateFault}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, "ACL", &driver.APIError{Err: cerrors.New(cerrors.FailedPrecondition, servetest.ErrorGoldenMessage), Fault: "InvalidMultiRegionClusterStateFault"})
	})
	reason("writeErr APIError{Err=FailedPrecondition Fault=InvalidParameterGroupStateFault}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, "ACL", &driver.APIError{Err: cerrors.New(cerrors.FailedPrecondition, servetest.ErrorGoldenMessage), Fault: "InvalidParameterGroupStateFault"})
	})
	reason("writeErr APIError{Err=FailedPrecondition Fault=SubnetGroupInUseFault}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, "ACL", &driver.APIError{Err: cerrors.New(cerrors.FailedPrecondition, servetest.ErrorGoldenMessage), Fault: "SubnetGroupInUseFault"})
	})
	reason("writeErr NotFoundError{Kind=ACL}", func(w http.ResponseWriter, r *http.Request) { writeErr(w, "ACL", &driver.NotFoundError{Kind: "ACL"}) })
	reason("writeErr NotFoundError{Kind=Cluster}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, "ACL", &driver.NotFoundError{Kind: "Cluster"})
	})
	reason("writeErr NotFoundError{Kind=ParameterGroup}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, "ACL", &driver.NotFoundError{Kind: "ParameterGroup"})
	})
	reason("writeErr NotFoundError{Kind=Shard}", func(w http.ResponseWriter, r *http.Request) { writeErr(w, "ACL", &driver.NotFoundError{Kind: "Shard"}) })
	reason("writeErr NotFoundError{Kind=SubnetGroup Name=\"\"}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, "ACL", &driver.NotFoundError{Kind: "SubnetGroup", Name: ""})
	})
	reason("writeErr NotFoundError{Kind=User}", func(w http.ResponseWriter, r *http.Request) { writeErr(w, "ACL", &driver.NotFoundError{Kind: "User"}) })
	pair("awsjson.WriteError 400 InvalidParameterValueException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "InvalidParameterValueException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 500 InternalServerErrorException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 500, "InternalServerErrorException", servetest.ErrorGoldenMessage)
	})

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
