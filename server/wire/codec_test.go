package wire_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/awscbor"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	"github.com/stackshy/cloudemu/v2/server/wire/awsrestxml"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/server/wire/azurestorage"
	"github.com/stackshy/cloudemu/v2/server/wire/distribution"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	"github.com/stackshy/cloudemu/v2/server/wire/gcsxml"
	"github.com/stackshy/cloudemu/v2/server/wire/k8sstatus"
	"github.com/stackshy/cloudemu/v2/server/wire/oauth2"
	"github.com/stackshy/cloudemu/v2/server/wire/ocirest"
	"github.com/stackshy/cloudemu/v2/server/wire/ocmrest"
	"github.com/stackshy/cloudemu/v2/server/wire/sigv4"
)

// TestAWSCodecAuthAnswers: each AWS protocol answers a refused signature, and an
// IAM denial, with the status and code its API reference documents.
func TestAWSCodecAuthAnswers(t *testing.T) {
	reasons := []string{
		sigv4.ReasonMissingToken, sigv4.ReasonUnknownKey, sigv4.ReasonBadSignature, sigv4.ReasonIncomplete,
		sigv4.ReasonExpiredToken, sigv4.ReasonRequestExpired, sigv4.ReasonTimeSkewed, sigv4.ReasonAccessDenied,
	}
	jsonCodes := []string{
		"MissingAuthenticationTokenException", "UnrecognizedClientException", "InvalidSignatureException", "IncompleteSignatureException",
		"ExpiredTokenException", "InvalidSignatureException", "InvalidSignatureException", "AccessDeniedException",
	}
	ec2Codes := append(append([]string{}, reasons[:7]...), "UnauthorizedOperation")

	for _, tt := range []struct {
		name  string
		codec server.Codec
		// status of each reason; one value stands for all.
		status []int
		codes  []string
		// around the code in the body
		before, after string
	}{
		{"awsjson.RPC", awsjson.RPC(awsjson.Errors()), []int{400}, jsonCodes, `"__type":"`, `"`},
		{"awsjson.REST", awsjson.REST(awsjson.RESTErrors()), []int{403}, jsonCodes, "", ""},
		{"awscbor.RPCv2", awscbor.RPCv2(awscbor.Errors()), []int{403}, jsonCodes, "", ""},
		{"awsquery.Query", awsquery.Query("ns", awsquery.QueryErrors()), []int{403}, reasons, `<ErrorResponse xmlns="ns"><Error><Type>Sender</Type><Code>`, `</Code>`},
		{"awsquery.EC2", awsquery.EC2(awsquery.EC2Errors()), []int{403}, ec2Codes, `<Response><Errors><Error><Code>`, `</Code>`},
		{
			"awsrestxml.ErrorResponse", awsrestxml.ErrorResponse("ns", awsrestxml.ErrorResponseErrors()), []int{403}, reasons,
			`<ErrorResponse xmlns="ns"><Error><Type>Sender</Type><Code>`, `</Code>`,
		},
		{
			"awsrestxml.S3", awsrestxml.S3(awsrestxml.S3Errors()), []int{403, 403, 403, 400, 400, 403, 403, 403},
			[]string{
				"AccessDenied", "InvalidAccessKeyId", "SignatureDoesNotMatch", "AuthorizationHeaderMalformed",
				"ExpiredToken", "AccessDenied", "RequestTimeTooSkewed", "AccessDenied",
			},
			`<Error><Code>`, `</Code>`,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			for i, reason := range reasons {
				code := cerrors.Unauthenticated
				if reason == sigv4.ReasonAccessDenied {
					code = cerrors.PermissionDenied
				}

				rec := httptest.NewRecorder()
				tt.codec.WriteError(rec, httptest.NewRequest(http.MethodGet, "/", http.NoBody), cerrors.NewReason(code, reason, "why"))

				status := tt.status[min(i, len(tt.status)-1)]
				answer := rec.Header().Get("X-Amzn-Errortype") + rec.Body.String()

				if rec.Code != status || !strings.Contains(answer, tt.before+tt.codes[i]+tt.after) || !strings.Contains(answer, "why") {
					t.Errorf("%s = %d %s, want %d %s", reason, rec.Code, answer, status, tt.codes[i])
				}
			}
		})
	}
}

// TestCodecNotImplemented: each codec answers an operation cloudemu does not
// have with the protocol's own code.
func TestCodecNotImplemented(t *testing.T) {
	for _, tt := range []struct {
		name   string
		codec  server.Codec
		status int
		want   string
	}{
		{"awsjson.RPC", awsjson.RPC(awsjson.Errors()), http.StatusBadRequest, "operation Svc.Op."},
		{"awsjson.REST", awsjson.REST(awsjson.RESTErrors()), http.StatusNotFound, "message"},
		{"awscbor.RPCv2", awscbor.RPCv2(awscbor.Errors()), http.StatusBadRequest, "UnknownOperationException"},
		{"awsquery.Query", awsquery.Query("", awsquery.QueryErrors()), http.StatusBadRequest, "The action Op is not valid"},
		{"awsquery.EC2", awsquery.EC2(awsquery.EC2Errors()), http.StatusBadRequest, "The action Op is not valid"},
		{"awsrestxml.S3", awsrestxml.S3(awsrestxml.S3Errors()), http.StatusNotImplemented, "<Error><Code>NotImplemented"},
		{
			"awsrestxml.ErrorResponse", awsrestxml.ErrorResponse("", awsrestxml.ErrorResponseErrors()), http.StatusNotImplemented,
			"<ErrorResponse><Error>",
		},
		{"distribution", distribution.Codec{Errors: distribution.Errors()}, http.StatusMethodNotAllowed, "UNSUPPORTED"},
		{"azurearm.ARM", azurearm.ARM, http.StatusNotImplemented, `"NotImplemented"`},
		{"azurearm.DataPlane", azurearm.DataPlane(azurearm.DataPlaneErrors()), http.StatusNotImplemented, `"NotImplemented"`},
		{"azurearm.JSONDataPlane", azurearm.JSONDataPlane(azurearm.DatabricksErrors()), http.StatusNotImplemented, "NOT_IMPLEMENTED"},
		{"azurestorage.Storage", azurestorage.Storage(azurestorage.Errors()), http.StatusNotImplemented, "<Code>NotImplemented"},
		{"azurestorage.Table", azurestorage.Table(azurestorage.Errors()), http.StatusNotImplemented, "odata.error"},
		{"gcprest.OnePlatform", gcprest.OnePlatform, http.StatusNotImplemented, "UNIMPLEMENTED"},
		{"gcprest.LegacyAPI", gcprest.LegacyAPI, http.StatusNotImplemented, `"domain":"global"`},
		{"gcsxml", gcsxml.Codec{}, http.StatusNotImplemented, "<Error>"},
		{"oauth2", oauth2.Codec{}, http.StatusBadRequest, `"error":"unsupported_grant_type"`},
		{"ocirest.OCI", ocirest.OCI, http.StatusNotImplemented, "NotImplemented"},
		{"k8sstatus", k8sstatus.Codec{}, http.StatusNotImplemented, `"kind":"Status"`},
		{"ocmrest.OCM", ocmrest.OCM, http.StatusNotImplemented, `"kind":"Error"`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/x?Action=Op", http.NoBody)
			if strings.HasPrefix(tt.name, "awsjson.RPC") {
				r.Header.Set("X-Amz-Target", "Svc.Op")
			}

			rec := httptest.NewRecorder()
			tt.codec.WriteNotImplemented(rec, r)

			if rec.Code != tt.status || !strings.Contains(rec.Body.String(), tt.want) {
				t.Errorf("answer = %d %s, want %d with %q", rec.Code, rec.Body, tt.status, tt.want)
			}
		})
	}
}

// TestCodecChallenge: a 401 tells the client how to authenticate, and an answer
// that authentication cannot change does not.
func TestCodecChallenge(t *testing.T) {
	basic := distribution.Codec{Errors: distribution.Errors(), Challenge: func(r *http.Request) string { return "Basic " + r.Host }}
	storage := azurestorage.Storage(azurestorage.Errors())

	for _, tt := range []struct {
		name   string
		codec  server.Codec
		err    error
		status int
		want   string
	}{
		{"registry", basic, cerrors.New(cerrors.Unauthenticated, "x"), http.StatusUnauthorized, "Basic example.com"},
		{"registry denial", basic, cerrors.New(cerrors.PermissionDenied, "x"), http.StatusForbidden, ""},
		{"arm", azurearm.ARM, cerrors.New(cerrors.Unauthenticated, "x"), http.StatusUnauthorized, azurearm.Challenge},
		{"google", gcprest.OnePlatform, cerrors.New(cerrors.Unauthenticated, "x"), http.StatusUnauthorized, `Bearer realm="https://accounts.google.com/"`},
		{
			"storage without credentials", storage, cerrors.NewReason(cerrors.Unauthenticated, azurestorage.ReasonNoCredentials, "x"),
			http.StatusUnauthorized, azurearm.Challenge,
		},
		{"storage with a bad key", storage, cerrors.New(cerrors.Unauthenticated, "x"), http.StatusForbidden, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			tt.codec.WriteError(rec, httptest.NewRequest(http.MethodGet, "/", http.NoBody), tt.err)

			if got := rec.Header().Get("WWW-Authenticate"); rec.Code != tt.status || got != tt.want {
				t.Errorf("answer = %d with challenge %q, want %d with %q", rec.Code, got, tt.status, tt.want)
			}
		})
	}
}

// TestCodecWithMessage: an endpoint that hides its reason answers one message.
func TestCodecWithMessage(t *testing.T) {
	c := awsjson.REST(awsjson.RESTErrors()).WithMessage("Forbidden.")
	rec := httptest.NewRecorder()
	c.WriteError(rec, httptest.NewRequest(http.MethodGet, "/", http.NoBody),
		cerrors.NewReason(cerrors.PermissionDenied, sigv4.ReasonAccessDenied, "User: u is not authorized"))

	if rec.Code != http.StatusForbidden || strings.TrimSpace(rec.Body.String()) != `{"message":"Forbidden."}` {
		t.Errorf("answer = %d %s", rec.Code, rec.Body)
	}
}
