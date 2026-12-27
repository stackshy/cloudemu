package aws

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/awscbor"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	"github.com/stackshy/cloudemu/v2/server/wire/awsrestxml"
)

const codeUnknownOperation = "UnknownOperationException"

// writeUnknownOperation answers a request no registered handler claimed with
// the error envelope of the protocol the caller spoke, so SDKs and the CLI
// surface a typed "unknown operation" error instead of a plain-text 501.
//
// The protocol is inferred from the request shape, since no service matched:
//
//   - awsJson (X-Amz-Target present): 400 UnknownOperationException as JSON.
//     DynamoDB and the other awsJson services answer an unknown target this way;
//     the SDK reads the code from X-Amzn-Errortype / __type (for example
//     dynamodb deserializers.go awsAwsjson10_deserializeOpError*).
//   - rpc-v2-cbor (Smithy-Protocol header): 400 UnknownOperationException as CBOR.
//   - awsQuery / ec2Query (an Action parameter): 400 InvalidAction as XML, the
//     documented common error for an unrecognized action
//     (https://docs.aws.amazon.com/AWSEC2/latest/APIReference/errors-overview.html);
//     the SDK reads it through ec2query/awsquery GetErrorResponseComponents
//     (ec2 deserializers.go awsEc2query_deserializeOpError*).
//   - a query form that did not parse: 400 InvalidRequest as XML with the reason;
//     one posted to / without an Action: 400 MissingAction.
//   - restJson (JSON content type or accept): 404 UnknownOperationException as JSON.
//   - restXml (anything else): 501 NotImplemented as XML.
//
// There is no published service error for the REST cases; those choices follow
// the Azure and GCP SetNotImplemented precedent of a structured 4xx/5xx body.
func writeUnknownOperation(w http.ResponseWriter, r *http.Request) {
	switch {
	case QueryFormError(r) != nil:
		awsquery.WriteRequestCErr(w, r,
			cerrors.NewReason(cerrors.InvalidArgument, awsquery.ReasonInvalidRequest, QueryFormError(r).Error()))
	case r.Header.Get("X-Amz-Target") != "":
		awsjson.WriteError(w, http.StatusBadRequest, codeUnknownOperation,
			"cloudemu does not implement operation "+r.Header.Get("X-Amz-Target")+".")
	case r.Header.Get(awscbor.ProtocolHeader) == awscbor.Protocol:
		awscbor.WriteCErr(w, awscbor.Errors(), cerrors.New(cerrors.Unimplemented, "cloudemu does not implement this operation."))
	case r.FormValue("Action") != "":
		awsquery.WriteRequestCErr(w, r,
			cerrors.New(cerrors.Unimplemented, "The action "+r.FormValue("Action")+" is not valid for this web service."))
	case r.URL.Path == "/" && awsquery.IsFormPost(r):
		awsquery.WriteRequestCErr(w, r, cerrors.NewReason(cerrors.InvalidArgument, awsquery.ReasonMissingAction,
			"The request must contain the parameter Action."))
	case wantsJSON(r):
		awsjson.WriteError(w, http.StatusNotFound, codeUnknownOperation,
			"cloudemu does not implement "+r.Method+" "+r.URL.Path+".")
	default:
		awsrestxml.WriteNotImplemented(w, "cloudemu does not implement "+r.Method+" "+r.URL.Path+".")
	}
}

// restJSONServices are the SigV4 credential-scope names of REST services that
// speak restJson, so a bodiless unknown route (GET, no JSON headers) is still
// answered in JSON.
var restJSONServices = map[string]struct{}{ //nolint:gochecknoglobals // static lookup table
	"lambda": {}, "apigateway": {}, "eks": {}, "elasticfilesystem": {}, "batch": {}, "appsync": {},
	"kafka": {}, "sesv2": {}, "ses": {}, "mwaa": {}, "scheduler": {}, "bedrock": {},
	"wisdom": {}, "location": {}, "grafana": {}, "aps": {},
}

func wantsJSON(r *http.Request) bool {
	if strings.Contains(r.Header.Get("Content-Type"), "json") || strings.Contains(r.Header.Get("Accept"), "json") {
		return true
	}

	_, ok := restJSONServices[awsquery.CredentialScopeService(r.Header.Get("Authorization"))]

	return ok
}
