package elbv2

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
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

	codes("writeErr", func(w http.ResponseWriter, r *http.Request, err error) { writeErr(w, err) })
	reason("writeErr CodedError{Code=AssociationNotFound}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, driver.ELBReasonAssociationNotFound, servetest.ErrorGoldenMessage))
	})
	reason("writeErr CodedError{Code=CaCertificatesBundleNotFound}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, driver.ELBReasonCaBundleNotFound, servetest.ErrorGoldenMessage))
	})
	reason("writeErr CodedError{Code=CapacityDecreaseRequestLimitExceeded}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.ResourceExhausted, driver.ELBReasonCapacityDecreaseLimitExceeded, servetest.ErrorGoldenMessage))
	})
	reason("writeErr CodedError{Code=CapacityReservationPending}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, driver.ELBReasonCapacityReservationPending, servetest.ErrorGoldenMessage))
	})
	reason("writeErr CodedError{Code=CapacityUnitsLimitExceeded}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.ResourceExhausted, driver.ELBReasonCapacityUnitsLimitExceeded, servetest.ErrorGoldenMessage))
	})
	reason("writeErr CodedError{Code=DeleteAssociationSameAccount}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, driver.ELBReasonDeleteAssociationSameAccount, servetest.ErrorGoldenMessage))
	})
	reason("writeErr CodedError{Code=DuplicateTrustStoreName}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.AlreadyExists, driver.ELBReasonDuplicateTrustStoreName, servetest.ErrorGoldenMessage))
	})
	reason("writeErr CodedError{Code=InvalidCaCertificatesBundle}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, driver.ELBReasonInvalidCaBundle, servetest.ErrorGoldenMessage))
	})
	reason("writeErr CodedError{Code=InvalidConfigurationRequest}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, driver.ELBReasonInvalidConfigurationRequest, servetest.ErrorGoldenMessage))
	})
	reason("writeErr CodedError{Code=InvalidRevocationContent}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, driver.ELBReasonInvalidRevocationContent, servetest.ErrorGoldenMessage))
	})
	reason("writeErr CodedError{Code=InvalidTarget}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, driver.ELBReasonInvalidTarget, servetest.ErrorGoldenMessage))
	})
	reason("writeErr CodedError{Code=LoadBalancerNotFound}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, driver.ELBReasonLoadBalancerNotFound, servetest.ErrorGoldenMessage))
	})
	reason("writeErr CodedError{Code=ResourceNotFound}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, driver.ELBReasonResourceNotFound, servetest.ErrorGoldenMessage))
	})
	reason("writeErr CodedError{Code=RevocationContentNotFound}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, driver.ELBReasonRevocationContentNotFound, servetest.ErrorGoldenMessage))
	})
	reason("writeErr CodedError{Code=RevocationIdNotFound}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, driver.ELBReasonRevocationIDNotFound, servetest.ErrorGoldenMessage))
	})
	reason("writeErr CodedError{Code=SSLPolicyNotFound}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, driver.ELBReasonSSLPolicyNotFound, servetest.ErrorGoldenMessage))
	})
	reason("writeErr CodedError{Code=TooManyTargets}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.ResourceExhausted, driver.ELBReasonTooManyTargets, servetest.ErrorGoldenMessage))
	})
	reason("writeErr CodedError{Code=TooManyTrustStoreRevocationEntries}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.ResourceExhausted, driver.ELBReasonTooManyRevocationEntries, servetest.ErrorGoldenMessage))
	})
	reason("writeErr CodedError{Code=TooManyTrustStores}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.ResourceExhausted, driver.ELBReasonTooManyTrustStores, servetest.ErrorGoldenMessage))
	})
	reason("writeErr CodedError{Code=TrustStoreInUse}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, driver.ELBReasonTrustStoreInUse, servetest.ErrorGoldenMessage))
	})
	reason("writeErr CodedError{Code=TrustStoreNotFound}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, driver.ELBReasonTrustStoreNotFound, servetest.ErrorGoldenMessage))
	})
	reason("writeErr CodedError{Code=TrustStoreNotReady}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, driver.ELBReasonTrustStoreNotReady, servetest.ErrorGoldenMessage))
	})
	reason("writeErr FailedPrecondition \"IpAddressType\"", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.FailedPrecondition, "IpAddressType"))
	})
	reason("writeErr FailedPrecondition \"default certificate\"", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.FailedPrecondition, "default certificate"))
	})
	reason("writeErr FailedPrecondition \"deletion protection\"", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.FailedPrecondition, "deletion protection"))
	})
	reason("writeErr NotFound \"listener\"", func(w http.ResponseWriter, r *http.Request) { writeErr(w, cerrors.New(cerrors.NotFound, "listener")) })
	reason("writeErr NotFound \"load balancer\"", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.NotFound, "load balancer"))
	})
	reason("writeErr FailedPrecondition \"priority\"", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.FailedPrecondition, "priority"))
	})
	reason("writeErr NotFound \"rule\"", func(w http.ResponseWriter, r *http.Request) { writeErr(w, cerrors.New(cerrors.NotFound, "rule")) })
	reason("writeErr NotFound \"target\"", func(w http.ResponseWriter, r *http.Request) { writeErr(w, cerrors.New(cerrors.NotFound, "target")) })
	reason("writeErr NotFound \"target group\"", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.NotFound, "target group"))
	})
	reason("writeErr AlreadyExists \"target group\"", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.AlreadyExists, "target group"))
	})
	pair("awsquery.WriteQueryError 400 InvalidAction", func(w http.ResponseWriter, r *http.Request) {
		awsquery.WriteQueryError(w, Namespace, 400, "InvalidAction", servetest.ErrorGoldenMessage)
	})
	pair("awsquery.WriteQueryError 400 TooManyCertificates", func(w http.ResponseWriter, r *http.Request) {
		awsquery.WriteQueryError(w, Namespace, 400, "TooManyCertificates", servetest.ErrorGoldenMessage)
	})
	pair("awsquery.WriteQueryError 400 UnsupportedProtocol", func(w http.ResponseWriter, r *http.Request) {
		awsquery.WriteQueryError(w, Namespace, 400, "UnsupportedProtocol", servetest.ErrorGoldenMessage)
	})
	pair("awsquery.WriteQueryError 400 ValidationError", func(w http.ResponseWriter, r *http.Request) {
		awsquery.WriteQueryError(w, Namespace, 400, "ValidationError", servetest.ErrorGoldenMessage)
	})
	pair("awsquery.WriteQueryError 500 InternalFailure", func(w http.ResponseWriter, r *http.Request) {
		awsquery.WriteQueryError(w, Namespace, 500, "InternalFailure", servetest.ErrorGoldenMessage)
	})
	pair("writeUnsupported", func(w http.ResponseWriter, r *http.Request) { writeUnsupported(w, "op") })

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
