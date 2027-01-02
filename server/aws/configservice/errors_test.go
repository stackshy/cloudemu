package configservice

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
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
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "NoSuchConfigRuleException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=NotFound Exception=NoSuchConfigurationAggregatorException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "NoSuchConfigurationAggregatorException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=NotFound Exception=NoSuchConfigurationRecorderException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "NoSuchConfigurationRecorderException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=NotFound Exception=NoSuchConformancePackException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "NoSuchConformancePackException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=NotFound Exception=NoSuchDeliveryChannelException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "NoSuchDeliveryChannelException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=NotFound Exception=NoSuchOrganizationConfigRuleException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "NoSuchOrganizationConfigRuleException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=NotFound Exception=NoSuchOrganizationConformancePackException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "NoSuchOrganizationConformancePackException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=NotFound Exception=NoSuchRemediationConfigurationException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "NoSuchRemediationConfigurationException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=NotFound Exception=NoSuchRetentionConfigurationException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "NoSuchRetentionConfigurationException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=NotFound Exception=ResourceNotDiscoveredException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "ResourceNotDiscoveredException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=NotFound Exception=ResourceNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "ResourceNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=InvalidExpressionException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidExpressionException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=InvalidNextTokenException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidNextTokenException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=InvalidParameterValueException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidParameterValueException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=InvalidResultTokenException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidResultTokenException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=NoSuchBucketException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "NoSuchBucketException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=TooManyTagsException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "TooManyTagsException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=ValidationException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "ValidationException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=FailedPrecondition Exception=LastDeliveryChannelDeleteFailedException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "LastDeliveryChannelDeleteFailedException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=FailedPrecondition Exception=MaxNumberOfConfigRulesExceededException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "MaxNumberOfConfigRulesExceededException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=FailedPrecondition Exception=MaxNumberOfConfigurationRecordersExceededException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "MaxNumberOfConfigurationRecordersExceededException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=FailedPrecondition Exception=MaxNumberOfConformancePacksExceededException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "MaxNumberOfConformancePacksExceededException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=FailedPrecondition Exception=MaxNumberOfDeliveryChannelsExceededException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "MaxNumberOfDeliveryChannelsExceededException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=FailedPrecondition Exception=NoAvailableConfigurationRecorderException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "NoAvailableConfigurationRecorderException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=FailedPrecondition Exception=NoAvailableDeliveryChannelException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "NoAvailableDeliveryChannelException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=FailedPrecondition Exception=ResourceInUseException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "ResourceInUseException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=InvalidRecordingGroupException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidRecordingGroupException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=ConformancePackTemplateValidationException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "ConformancePackTemplateValidationException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=FailedPrecondition Exception=NoRunningConfigurationRecorderException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "NoRunningConfigurationRecorderException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=NotFound Exception=NoSuchBucketException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "NoSuchBucketException", servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 ResourceInUseException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.FailedPrecondition, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 ResourceNotFoundException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 UnknownOperationException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.Unimplemented, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 ValidationException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 500 InternalFailure", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.Internal, servetest.ErrorGoldenMessage))
	})

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
