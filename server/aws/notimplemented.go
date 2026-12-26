package aws

import (
	"encoding/xml"
	"io"
	"net/http"
	"strings"

	"github.com/fxamacker/cbor/v2"

	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
)

const (
	codeUnknownOperation = "UnknownOperationException"
	codeInvalidAction    = "InvalidAction"
	codeNotImplemented   = "NotImplemented"

	smithyProtocolHeader = "Smithy-Protocol"
	smithyProtocolCBOR   = "rpc-v2-cbor"
)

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
//   - restJson (JSON content type or accept): 404 UnknownOperationException as JSON.
//   - restXml (anything else): 501 NotImplemented as XML.
//
// There is no published service error for the REST cases; those choices follow
// the Azure and GCP SetNotImplemented precedent of a structured 4xx/5xx body.
func writeUnknownOperation(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Header.Get("X-Amz-Target") != "":
		awsjson.WriteError(w, http.StatusBadRequest, codeUnknownOperation,
			"cloudemu does not implement operation "+r.Header.Get("X-Amz-Target")+".")
	case r.Header.Get(smithyProtocolHeader) == smithyProtocolCBOR:
		writeUnknownOperationCBOR(w)
	case r.FormValue("Action") != "":
		awsquery.WriteRequestError(w, r, http.StatusBadRequest, codeInvalidAction,
			"The action "+r.FormValue("Action")+" is not valid for this web service.")
	case wantsJSON(r):
		awsjson.WriteError(w, http.StatusNotFound, codeUnknownOperation,
			"cloudemu does not implement "+r.Method+" "+r.URL.Path+".")
	default:
		writeRestXMLNotImplemented(w, r)
	}
}

// writeRestXMLNotImplemented writes the restXml error body (<Error> at the
// root, as S3, Route 53 and CloudFront send), which the SDK restxml error
// deserializers read.
func writeRestXMLNotImplemented(w http.ResponseWriter, r *http.Request) {
	var msg strings.Builder

	_ = xml.EscapeText(&msg, []byte("cloudemu does not implement "+r.Method+" "+r.URL.Path+"."))

	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(http.StatusNotImplemented)
	_, _ = io.WriteString(w, xml.Header+"<Error><Code>"+codeNotImplemented+"</Code><Message>"+msg.String()+
		"</Message><RequestId>"+awsquery.RequestID+"</RequestId></Error>")
}

func writeUnknownOperationCBOR(w http.ResponseWriter) {
	body, _ := cbor.Marshal(map[string]any{
		"__type":  codeUnknownOperation,
		"message": "cloudemu does not implement this operation.",
	})

	w.Header().Set(smithyProtocolHeader, smithyProtocolCBOR)
	w.Header().Set("Content-Type", "application/cbor")
	w.WriteHeader(http.StatusBadRequest)
	_, _ = w.Write(body)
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
