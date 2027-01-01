package s3

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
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

	codes("writeCompleteMultipartErr", func(w http.ResponseWriter, r *http.Request, err error) { writeCompleteMultipartErr(w, err) })
	codes("writeCopyErr", func(w http.ResponseWriter, r *http.Request, err error) { writeCopyErr(w, err) })
	codes("writeDeleteMarker", func(w http.ResponseWriter, r *http.Request, err error) { writeDeleteMarker(w, err, "versionID") })
	codes("writeErr", func(w http.ResponseWriter, r *http.Request, err error) { writeErr(w, err) })
	codes("writeInvalidObjectState", func(w http.ResponseWriter, r *http.Request, err error) { writeInvalidObjectState(w, err) })
	codes("writeMultipartErr", func(w http.ResponseWriter, r *http.Request, err error) { writeMultipartErr(w, err) })
	codes("writeObjectLockErr", func(w http.ResponseWriter, r *http.Request, err error) { writeObjectLockErr(w, err) })
	codes("writeRestoreErr", func(w http.ResponseWriter, r *http.Request, err error) { writeRestoreErr(w, err, "versionID") })
	reason("writeCompleteMultipartErr InvalidObjectStateError{}", func(w http.ResponseWriter, r *http.Request) {
		writeCompleteMultipartErr(w, driver.ErrInvalidObjectState.WithDetails(driver.ObjectStateDetail{}))
	})
	reason("writeCompleteMultipartErr TagError{Code=BadRequest}", func(w http.ResponseWriter, r *http.Request) {
		writeCompleteMultipartErr(w, cerrors.NewReason(cerrors.InvalidArgument, driver.S3ReasonTooManyTags, servetest.ErrorGoldenMessage))
	})
	reason("writeCompleteMultipartErr TagError{Code=InvalidTag}", func(w http.ResponseWriter, r *http.Request) {
		writeCompleteMultipartErr(w, cerrors.NewReason(cerrors.InvalidArgument, driver.S3ReasonInvalidTag, servetest.ErrorGoldenMessage))
	})
	reason("writeCompleteMultipartErr driver.ErrInvalidObjectState", func(w http.ResponseWriter, r *http.Request) {
		writeCompleteMultipartErr(w, driver.ErrInvalidObjectState)
	})
	reason("writeCopyErr InvalidObjectStateError{}", func(w http.ResponseWriter, r *http.Request) {
		writeCopyErr(w, driver.ErrInvalidObjectState.WithDetails(driver.ObjectStateDetail{}))
	})
	reason("writeCopyErr TagError{Code=BadRequest}", func(w http.ResponseWriter, r *http.Request) {
		writeCopyErr(w, cerrors.NewReason(cerrors.InvalidArgument, driver.S3ReasonTooManyTags, servetest.ErrorGoldenMessage))
	})
	reason("writeCopyErr TagError{Code=InvalidTag}", func(w http.ResponseWriter, r *http.Request) {
		writeCopyErr(w, cerrors.NewReason(cerrors.InvalidArgument, driver.S3ReasonInvalidTag, servetest.ErrorGoldenMessage))
	})
	reason("writeCopyErr driver.ErrInvalidObjectState", func(w http.ResponseWriter, r *http.Request) { writeCopyErr(w, driver.ErrInvalidObjectState) })
	reason("writeCopyErr NotFound \"bucket \"", func(w http.ResponseWriter, r *http.Request) {
		writeCopyErr(w, cerrors.New(cerrors.NotFound, "bucket "))
	})
	reason("writeDeleteMarker DeleteMarkerError{}", func(w http.ResponseWriter, r *http.Request) {
		writeDeleteMarker(w, driver.ErrDeleteMarker.WithDetails(driver.DeleteMarkerDetail{}), "versionID")
	})
	reason("writeDeleteMarker driver.ErrDeleteMarker", func(w http.ResponseWriter, r *http.Request) {
		writeDeleteMarker(w, driver.ErrDeleteMarker, "versionID")
	})
	reason("writeErr InvalidObjectStateError{}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, driver.ErrInvalidObjectState.WithDetails(driver.ObjectStateDetail{}))
	})
	reason("writeErr TagError{Code=BadRequest}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, driver.S3ReasonTooManyTags, servetest.ErrorGoldenMessage))
	})
	reason("writeErr TagError{Code=InvalidTag}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, driver.S3ReasonInvalidTag, servetest.ErrorGoldenMessage))
	})
	reason("writeErr driver.ErrInvalidObjectState", func(w http.ResponseWriter, r *http.Request) { writeErr(w, driver.ErrInvalidObjectState) })
	reason("writeErr NotFound \"bucket \"", func(w http.ResponseWriter, r *http.Request) { writeErr(w, cerrors.New(cerrors.NotFound, "bucket ")) })
	reason("writeInvalidObjectState InvalidObjectStateError{}", func(w http.ResponseWriter, r *http.Request) {
		writeInvalidObjectState(w, driver.ErrInvalidObjectState.WithDetails(driver.ObjectStateDetail{}))
	})
	reason("writeInvalidObjectState driver.ErrInvalidObjectState", func(w http.ResponseWriter, r *http.Request) { writeInvalidObjectState(w, driver.ErrInvalidObjectState) })
	reason("writeMultipartErr InvalidObjectStateError{}", func(w http.ResponseWriter, r *http.Request) {
		writeMultipartErr(w, driver.ErrInvalidObjectState.WithDetails(driver.ObjectStateDetail{}))
	})
	reason("writeMultipartErr TagError{Code=BadRequest}", func(w http.ResponseWriter, r *http.Request) {
		writeMultipartErr(w, cerrors.NewReason(cerrors.InvalidArgument, driver.S3ReasonTooManyTags, servetest.ErrorGoldenMessage))
	})
	reason("writeMultipartErr TagError{Code=InvalidTag}", func(w http.ResponseWriter, r *http.Request) {
		writeMultipartErr(w, cerrors.NewReason(cerrors.InvalidArgument, driver.S3ReasonInvalidTag, servetest.ErrorGoldenMessage))
	})
	reason("writeMultipartErr driver.ErrInvalidObjectState", func(w http.ResponseWriter, r *http.Request) { writeMultipartErr(w, driver.ErrInvalidObjectState) })
	reason("writeObjectLockErr InvalidObjectStateError{}", func(w http.ResponseWriter, r *http.Request) {
		writeObjectLockErr(w, driver.ErrInvalidObjectState.WithDetails(driver.ObjectStateDetail{}))
	})
	reason("writeObjectLockErr TagError{Code=BadRequest}", func(w http.ResponseWriter, r *http.Request) {
		writeObjectLockErr(w, cerrors.NewReason(cerrors.InvalidArgument, driver.S3ReasonTooManyTags, servetest.ErrorGoldenMessage))
	})
	reason("writeObjectLockErr TagError{Code=InvalidTag}", func(w http.ResponseWriter, r *http.Request) {
		writeObjectLockErr(w, cerrors.NewReason(cerrors.InvalidArgument, driver.S3ReasonInvalidTag, servetest.ErrorGoldenMessage))
	})
	reason("writeObjectLockErr driver.ErrInvalidObjectState", func(w http.ResponseWriter, r *http.Request) { writeObjectLockErr(w, driver.ErrInvalidObjectState) })
	reason("writeObjectLockErr NotFound \"bucket \"", func(w http.ResponseWriter, r *http.Request) {
		writeObjectLockErr(w, cerrors.New(cerrors.NotFound, "bucket "))
	})
	reason("writeRestoreErr DeleteMarkerError{}", func(w http.ResponseWriter, r *http.Request) {
		writeRestoreErr(w, driver.ErrDeleteMarker.WithDetails(driver.DeleteMarkerDetail{}), "versionID")
	})
	reason("writeRestoreErr InvalidObjectStateError{}", func(w http.ResponseWriter, r *http.Request) {
		writeRestoreErr(w, driver.ErrInvalidObjectState.WithDetails(driver.ObjectStateDetail{}), "versionID")
	})
	reason("writeRestoreErr TagError{Code=BadRequest}", func(w http.ResponseWriter, r *http.Request) {
		writeRestoreErr(w, cerrors.NewReason(cerrors.InvalidArgument, driver.S3ReasonTooManyTags, servetest.ErrorGoldenMessage), "versionID")
	})
	reason("writeRestoreErr TagError{Code=InvalidTag}", func(w http.ResponseWriter, r *http.Request) {
		writeRestoreErr(w, cerrors.NewReason(cerrors.InvalidArgument, driver.S3ReasonInvalidTag, servetest.ErrorGoldenMessage), "versionID")
	})
	reason("writeRestoreErr driver.ErrDeleteMarker", func(w http.ResponseWriter, r *http.Request) { writeRestoreErr(w, driver.ErrDeleteMarker, "versionID") })
	reason("writeRestoreErr driver.ErrInvalidObjectState", func(w http.ResponseWriter, r *http.Request) {
		writeRestoreErr(w, driver.ErrInvalidObjectState, "versionID")
	})
	reason("writeRestoreErr driver.ErrObjectAlreadyInActiveTier", func(w http.ResponseWriter, r *http.Request) {
		writeRestoreErr(w, driver.ErrObjectAlreadyInActiveTier, "versionID")
	})
	reason("writeRestoreErr driver.ErrRestoreAlreadyInProgress", func(w http.ResponseWriter, r *http.Request) {
		writeRestoreErr(w, driver.ErrRestoreAlreadyInProgress, "versionID")
	})
	reason("writeRestoreErr driver.ErrRestoreDaysRequired", func(w http.ResponseWriter, r *http.Request) {
		writeRestoreErr(w, driver.ErrRestoreDaysRequired, "versionID")
	})
	reason("writeRestoreErr NotFound \"bucket \"", func(w http.ResponseWriter, r *http.Request) {
		writeRestoreErr(w, cerrors.New(cerrors.NotFound, "bucket "), "versionID")
	})
	pair("writeError 400 BadDigest", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "BadDigest", servetest.ErrorGoldenMessage))
	})
	pair("writeError 400 IllegalVersioningConfigurationException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "IllegalVersioningConfigurationException", servetest.ErrorGoldenMessage))
	})
	pair("writeError 400 IncompleteBody", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "IncompleteBody", servetest.ErrorGoldenMessage))
	})
	pair("writeError 400 InvalidArgument", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage))
	})
	pair("writeError 400 InvalidBucketName", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidBucketName", servetest.ErrorGoldenMessage))
	})
	pair("writeError 400 InvalidDigest", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidDigest", servetest.ErrorGoldenMessage))
	})
	pair("writeError 400 InvalidPart", func(w http.ResponseWriter, r *http.Request) {
		writeCompleteMultipartErr(w, cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage))
	})
	pair("writeError 400 InvalidRequest", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidRequest", servetest.ErrorGoldenMessage))
	})
	pair("writeError 400 MalformedPolicy", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "MalformedPolicy", servetest.ErrorGoldenMessage))
	})
	pair("writeError 400 MalformedXML", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "MalformedXML", servetest.ErrorGoldenMessage))
	})
	pair("writeError 403 AccessDenied", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.PermissionDenied, servetest.ErrorGoldenMessage))
	})
	pair("writeError 403 ObjectAlreadyInActiveTierError", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.PermissionDenied, "ObjectAlreadyInActiveTierError", servetest.ErrorGoldenMessage))
	})
	pair("writeError 404 NoSuchBucket", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "NoSuchBucket", servetest.ErrorGoldenMessage))
	})
	pair("writeError 404 NoSuchKey", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage))
	})
	pair("writeError 404 NoSuchObjectLockConfiguration", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "NoSuchObjectLockConfiguration", servetest.ErrorGoldenMessage))
	})
	pair("writeError 404 NoSuchTagSet", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "NoSuchTagSet", servetest.ErrorGoldenMessage))
	})
	pair("writeError 404 NoSuchUpload", func(w http.ResponseWriter, r *http.Request) {
		writeMultipartErr(w, cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage))
	})
	pair("writeError 404 ObjectLockConfigurationNotFoundError", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "ObjectLockConfigurationNotFoundError", servetest.ErrorGoldenMessage))
	})
	pair("writeError 405 MethodNotAllowed", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.Unimplemented, "MethodNotAllowed", servetest.ErrorGoldenMessage))
	})
	pair("writeError 409 BucketAlreadyOwnedByYou", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.AlreadyExists, servetest.ErrorGoldenMessage))
	})
	pair("writeError 409 BucketNotEmpty", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.FailedPrecondition, servetest.ErrorGoldenMessage))
	})
	pair("writeError 409 InvalidBucketState", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "InvalidBucketState", servetest.ErrorGoldenMessage))
	})
	pair("writeError 409 RestoreAlreadyInProgress", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "RestoreAlreadyInProgress", servetest.ErrorGoldenMessage))
	})
	pair("writeError 412 PreconditionFailed", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "PreconditionFailed", servetest.ErrorGoldenMessage))
	})
	pair("writeError 416 InvalidRange", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidRange", servetest.ErrorGoldenMessage))
	})
	pair("writeError 500 InternalError", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.Internal, servetest.ErrorGoldenMessage))
	})
	pair("writeError 501 NotImplemented", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.Unimplemented, servetest.ErrorGoldenMessage))
	})

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
