package configservice

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/services/configservice/driver"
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
	reason("writeErr APIError{Err=NotFound Exception=NoSuchConfigRuleException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage), Exception: "NoSuchConfigRuleException"})
	})
	reason("writeErr APIError{Err=NotFound Exception=NoSuchConfigurationAggregatorException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage), Exception: "NoSuchConfigurationAggregatorException"})
	})
	reason("writeErr APIError{Err=NotFound Exception=NoSuchConfigurationRecorderException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage), Exception: "NoSuchConfigurationRecorderException"})
	})
	reason("writeErr APIError{Err=NotFound Exception=NoSuchConformancePackException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage), Exception: "NoSuchConformancePackException"})
	})
	reason("writeErr APIError{Err=NotFound Exception=NoSuchDeliveryChannelException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage), Exception: "NoSuchDeliveryChannelException"})
	})
	reason("writeErr APIError{Err=NotFound Exception=NoSuchOrganizationConfigRuleException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage), Exception: "NoSuchOrganizationConfigRuleException"})
	})
	reason("writeErr APIError{Err=NotFound Exception=NoSuchOrganizationConformancePackException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage), Exception: "NoSuchOrganizationConformancePackException"})
	})
	reason("writeErr APIError{Err=NotFound Exception=NoSuchRemediationConfigurationException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage), Exception: "NoSuchRemediationConfigurationException"})
	})
	reason("writeErr APIError{Err=NotFound Exception=NoSuchRetentionConfigurationException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage), Exception: "NoSuchRetentionConfigurationException"})
	})
	reason("writeErr APIError{Err=NotFound Exception=ResourceNotDiscoveredException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage), Exception: "ResourceNotDiscoveredException"})
	})
	reason("writeErr APIError{Err=NotFound Exception=ResourceNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage), Exception: "ResourceNotFoundException"})
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=InvalidExpressionException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage), Exception: "InvalidExpressionException"})
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=InvalidNextTokenException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage), Exception: "InvalidNextTokenException"})
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=InvalidParameterValueException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage), Exception: "InvalidParameterValueException"})
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=InvalidResultTokenException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage), Exception: "InvalidResultTokenException"})
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=NoSuchBucketException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage), Exception: "NoSuchBucketException"})
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=TooManyTagsException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage), Exception: "TooManyTagsException"})
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=ValidationException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage), Exception: "ValidationException"})
	})
	reason("writeErr APIError{Err=FailedPrecondition Exception=LastDeliveryChannelDeleteFailedException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.FailedPrecondition, servetest.ErrorGoldenMessage), Exception: "LastDeliveryChannelDeleteFailedException"})
	})
	reason("writeErr APIError{Err=FailedPrecondition Exception=MaxNumberOfConfigRulesExceededException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.FailedPrecondition, servetest.ErrorGoldenMessage), Exception: "MaxNumberOfConfigRulesExceededException"})
	})
	reason("writeErr APIError{Err=FailedPrecondition Exception=MaxNumberOfConfigurationRecordersExceededException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.FailedPrecondition, servetest.ErrorGoldenMessage), Exception: "MaxNumberOfConfigurationRecordersExceededException"})
	})
	reason("writeErr APIError{Err=FailedPrecondition Exception=MaxNumberOfConformancePacksExceededException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.FailedPrecondition, servetest.ErrorGoldenMessage), Exception: "MaxNumberOfConformancePacksExceededException"})
	})
	reason("writeErr APIError{Err=FailedPrecondition Exception=MaxNumberOfDeliveryChannelsExceededException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.FailedPrecondition, servetest.ErrorGoldenMessage), Exception: "MaxNumberOfDeliveryChannelsExceededException"})
	})
	reason("writeErr APIError{Err=FailedPrecondition Exception=NoAvailableConfigurationRecorderException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.FailedPrecondition, servetest.ErrorGoldenMessage), Exception: "NoAvailableConfigurationRecorderException"})
	})
	reason("writeErr APIError{Err=FailedPrecondition Exception=NoAvailableDeliveryChannelException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.FailedPrecondition, servetest.ErrorGoldenMessage), Exception: "NoAvailableDeliveryChannelException"})
	})
	reason("writeErr APIError{Err=FailedPrecondition Exception=ResourceInUseException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.FailedPrecondition, servetest.ErrorGoldenMessage), Exception: "ResourceInUseException"})
	})
	pair("awsjson.WriteError 400 ResourceInUseException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "ResourceInUseException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 400 ResourceNotFoundException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "ResourceNotFoundException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 400 UnknownOperationException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "UnknownOperationException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 400 ValidationException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "ValidationException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 500 InternalFailure", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 500, "InternalFailure", servetest.ErrorGoldenMessage)
	})

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
