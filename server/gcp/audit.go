package gcp

import (
	"cmp"
	"context"
	"net/http"

	"github.com/stackshy/cloudemu/v2/server"
	logdriver "github.com/stackshy/cloudemu/v2/services/logging/driver"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

const (
	// defaultAuditPrincipal is the caller recorded when a request carries no
	// identity the emulator can attribute: auth is off, or the admin token.
	defaultAuditPrincipal = "cloudemu@localhost"

	keyCode    = "code"
	keyMessage = "message"
)

// auditor writes Cloud Audit Log Admin Activity entries for served requests.
type auditor struct {
	logs           logdriver.GCPAuditSink
	defaultProject string
	// bucketProject resolves the project of a Cloud Storage bucket; nil when the
	// storage backend cannot.
	bucketProject func(ctx context.Context, bucket string) (string, error)
}

// newAuditor returns the audit stage over d's Cloud Logging, or one that
// records nothing when d has none.
func newAuditor(d *Drivers) *auditor {
	a := &auditor{defaultProject: d.ProjectID}
	a.logs, _ = d.CloudLogging.(logdriver.GCPAuditSink)

	if buckets, ok := d.Storage.(storagedriver.GCSBucketOwner); ok {
		a.bucketProject = buckets.BucketProject
	}

	return a
}

// Records implements server.AuditSink.
func (a *auditor) Records(s server.Stage) bool { return a.logs != nil && s == server.StageHandler }

// Begin implements server.AuditSink. The call is described before the handler
// runs, while a resource it deletes exists.
func (a *auditor) Begin(r *http.Request, c *server.Call) func(server.Result) {
	call, ok := a.describe(c.Handler, r)
	if !ok {
		return func(server.Result) {}
	}

	// The entry belongs to the request, so a limit counts it with the request.
	// A client that hung up does not lose it.
	ctx := context.WithoutCancel(r.Context())
	principal := cmp.Or(c.Caller.ID, defaultAuditPrincipal)

	return func(res server.Result) { a.record(ctx, &call, principal, &res) }
}

// record writes the entry without a timestamp: Cloud Logging stamps it from its
// own clock, like every entry it receives.
func (a *auditor) record(ctx context.Context, call *auditCall, principal string, res *server.Result) {
	project := call.project
	if project == "" {
		project = a.defaultProject
	}

	serviceName := call.service + ".googleapis.com"
	payload := map[string]any{
		"@type":              "type.googleapis.com/google.cloud.audit.AuditLog",
		"serviceName":        serviceName,
		"methodName":         call.method,
		"resourceName":       call.resource,
		"authenticationInfo": map[string]any{"principalEmail": principal},
	}

	severity := "NOTICE"
	if res.Status >= http.StatusBadRequest {
		severity, payload["status"] = "ERROR", rpcStatus(res)
	}

	call.labels[labelProject] = project

	_ = a.logs.RecordAuditEntry(ctx, &logdriver.GCPLogEntry{
		LogName:      auditLogName(project),
		Severity:     severity,
		Resource:     &logdriver.MonitoredResource{Type: call.resourceType, Labels: call.labels},
		ProtoPayload: payload,
	})
}

// rpcStatus is the google.rpc.Status of a failed response. A handler that did
// not note its error leaves the message empty and the code follows the HTTP
// status.
func rpcStatus(res *server.Result) map[string]any {
	return map[string]any{keyCode: rpcCode(res.Status, res.ErrorCode), keyMessage: res.ErrorMessage}
}

// rpcCode is the google.rpc.Code of a failure, preferring the canonical name
// the body carries over the HTTP status.
func rpcCode(httpStatus int, name string) int {
	const (
		invalidArgument, notFound, alreadyExists, permissionDenied = 3, 5, 6, 7
		resourceExhausted, failedPrecondition, aborted             = 8, 9, 10
		unimplemented, internal, unavailable, unauthenticated      = 12, 13, 14, 16
	)

	byName := map[string]int{
		"INVALID_ARGUMENT": invalidArgument, "NOT_FOUND": notFound, "ALREADY_EXISTS": alreadyExists,
		"PERMISSION_DENIED": permissionDenied, "FAILED_PRECONDITION": failedPrecondition, "ABORTED": aborted,
	}
	if code, ok := byName[name]; ok {
		return code
	}

	byStatus := map[int]int{
		http.StatusBadRequest: invalidArgument, http.StatusUnauthorized: unauthenticated,
		http.StatusForbidden: permissionDenied, http.StatusNotFound: notFound,
		http.StatusConflict: alreadyExists, http.StatusPreconditionFailed: failedPrecondition,
		http.StatusTooManyRequests: resourceExhausted, http.StatusNotImplemented: unimplemented,
		http.StatusServiceUnavailable: unavailable,
	}
	if code, ok := byStatus[httpStatus]; ok {
		return code
	}

	return internal
}
