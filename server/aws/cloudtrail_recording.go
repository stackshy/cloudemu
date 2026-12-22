package aws

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/server"
	codeartifactsrv "github.com/stackshy/cloudemu/v2/server/aws/codeartifact"
	vpclatticesrv "github.com/stackshy/cloudemu/v2/server/aws/vpclattice"
	"github.com/stackshy/cloudemu/v2/server/wire/awsauthz"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	cloudtraildriver "github.com/stackshy/cloudemu/v2/services/cloudtrail/driver"
)

// recordManagementEvent derives a CloudTrail management event from a served
// request and records it. It runs as the server's post-dispatch observer, so
// LookupEvents reflects real API activity. Requests whose operation cannot be
// determined (e.g. an unrecognized shape) are skipped rather than logged blank.
func recordManagementEvent(rec cloudtraildriver.EventRecorder, h server.Handler, r *http.Request) {
	auth := r.Header.Get("Authorization")
	svc := awsquery.CredentialScopeService(auth)

	name := eventName(h, r, svc)
	if name == "" {
		return
	}

	readOnly := isReadOnlyEvent(name)

	// Don't record CloudTrail's own read-only operations (LookupEvents polling,
	// ListTrails, ...). Otherwise a client polling LookupEvents would fill and
	// evict the bounded log with its own reads, crowding out the API activity it
	// is trying to observe.
	if svc == "cloudtrail" && readOnly {
		return
	}

	source := eventSource(h, svc)

	rec.RecordEvent(&cloudtraildriver.Event{
		EventName:   name,
		EventSource: source,
		AccessKeyID: credentialAccessKeyID(auth),
		ReadOnly:    strconv.FormatBool(readOnly),
	})
}

// eventName resolves the operation of a request. Query and JSON-RPC requests
// carry it in the request; VPC Lattice and the other REST handlers derive it
// from the method and path. A REST handler returns "" for data events (S3
// object operations, Lambda Invoke), which management event history excludes.
func eventName(h server.Handler, r *http.Request, svc string) string {
	if name := requestEventName(r); name != "" {
		return name
	}

	if svc == vpclatticesrv.SigningName {
		return vpclatticesrv.OperationName(r.Method, r.URL.Path)
	}

	// CodeArtifact is REST-JSON too, routed on method and path.
	if svc == codeartifactsrv.SigningName {
		return codeartifactsrv.OperationName(r.Method, r.URL.Path)
	}

	if namer, ok := h.(awsauthz.OperationNamer); ok {
		return namer.OperationName(r)
	}

	return ""
}

// eventSource returns the CloudTrail eventSource for a request: the service the
// caller signed for, else the IAM service of the handler that served it.
func eventSource(h server.Handler, svc string) string {
	if svc == "" {
		if sn, ok := h.(awsauthz.ServiceNamer); ok {
			svc = sn.IAMService()
		}
	}

	if svc == "" {
		return ""
	}

	return svc + ".amazonaws.com"
}

// requestEventName extracts the API operation name (the CloudTrail EventName)
// from a request: the operation after the prefix in an X-Amz-Target JSON-RPC
// header, else the Action parameter of a query-protocol request.
func requestEventName(r *http.Request) string {
	if target := r.Header.Get("X-Amz-Target"); target != "" {
		if i := strings.LastIndex(target, "."); i >= 0 && i+1 < len(target) {
			return target[i+1:]
		}

		return target
	}

	if a := r.Form.Get("Action"); a != "" {
		return a
	}

	return r.URL.Query().Get("Action")
}

// credentialAccessKeyID extracts the access-key id from a SigV4 Authorization
// header's credential scope (Credential=AKID/DATE/REGION/SERVICE/aws4_request).
func credentialAccessKeyID(auth string) string {
	i := strings.Index(auth, "Credential=")
	if i < 0 {
		return ""
	}

	rest := auth[i+len("Credential="):]
	if j := strings.IndexByte(rest, '/'); j >= 0 {
		return rest[:j]
	}

	return ""
}

// isReadOnlyEvent classifies an operation as read-only by its verb prefix, the
// same heuristic CloudTrail's readOnly flag reflects for management events.
func isReadOnlyEvent(name string) bool {
	for _, prefix := range []string{"Describe", "List", "Get", "Lookup", "Search", "BatchGet", "BatchCheck", "Query", "Scan", "Head"} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}

	return false
}
