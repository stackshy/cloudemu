package eventarc

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	eaprov "github.com/stackshy/cloudemu/v2/providers/gcp/eventarc"
	crdriver "github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
	sdrv "github.com/stackshy/cloudemu/v2/services/serverless/driver"
	wfdriver "github.com/stackshy/cloudemu/v2/services/workflows/driver"
)

// eventTypeAuditLogWritten is the one Eventarc direct-event type this mock
// special-cases: a Cloud Audit Log trigger must additionally carry
// "serviceName" and "methodName" filters pinning it to one API method. Real
// Eventarc's event-type catalog is otherwise open-ended: Pub/Sub, Storage,
// Firestore, Firebase, and (for channels) arbitrary third-party-provider
// strings with no fixed Google list. So validateEventFilters does not gate
// acceptance on the "type" value beyond requiring one be present.
const eventTypeAuditLogWritten = "google.cloud.audit.log.v1.written"

// eventFilter attribute names validateEventFilters looks for.
const (
	filterAttrType        = "type"
	filterAttrServiceName = "serviceName"
	filterAttrMethodName  = "methodName"
	filterAttrBucket      = "bucket"
)

// storageEventPrefix starts every Cloud Storage object event type.
const storageEventPrefix = "google.cloud.storage.object.v1."

// validateTrigger checks the eventFilters and retryPolicy of a trigger,
// returning the first INVALID_ARGUMENT message or "".
func validateTrigger(t *triggerJSON) string {
	if msg := validateEventFilters(t.EventFilters); msg != "" {
		return msg
	}

	return validateRetryPolicy(t.RetryPolicy)
}

// validatePatched is validateTrigger for the fields an update mask touches.
func validatePatched(t *triggerJSON, mask []string) string {
	if touches(mask, "eventFilters") {
		if msg := validateEventFilters(t.EventFilters); msg != "" {
			return msg
		}
	}

	if touches(mask, "retryPolicy") {
		return validateRetryPolicy(t.RetryPolicy)
	}

	return ""
}

// validateRetryPolicy checks a trigger's retryPolicy: maxAttempts, when set,
// can only be 1.
func validateRetryPolicy(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}

	var p struct {
		MaxAttempts *int `json:"maxAttempts"`
	}

	if json.Unmarshal(raw, &p) != nil {
		return "invalid retryPolicy"
	}

	if p.MaxAttempts != nil && *p.MaxAttempts != 1 {
		return "retryPolicy.maxAttempts: the only valid value is 1"
	}

	return ""
}

// validateEventFilters checks a trigger's eventFilters against Eventarc's own
// admission-time rules: a required "type" filter (real Eventarc always
// requires one), and, for the audit-log event type, required "serviceName"
// and "methodName" filters pinning the trigger to one API method (real
// Eventarc refuses to create an unscoped audit-log trigger). The "type"
// value itself is not checked against a catalog: Eventarc's event-type space
// is open-ended (Firebase events, future Google-added types, and arbitrary
// third-party strings on a channel trigger), so rejecting an uncataloged but
// well-formed type would false-reject valid real-world configs. Returns ""
// when the filters are valid, or the INVALID_ARGUMENT message otherwise.
func validateEventFilters(filters []eventFilterJSON) string {
	for i := range filters {
		switch op := filters[i].Operator; {
		case op == "":
		case op != eaprov.OperatorMatchPathPattern:
			return "eventFilters[" + strconv.Itoa(i) + "].operator must be empty or '" + eaprov.OperatorMatchPathPattern + "'"
		case filters[i].Attribute == filterAttrType:
			return "the 'type' filter does not support the '" + eaprov.OperatorMatchPathPattern + "' operator"
		}
	}

	typeValue, hasType := filterValue(filters, filterAttrType)
	if !hasType {
		return "eventFilters must include a non-empty 'type' filter"
	}

	if strings.HasPrefix(typeValue, storageEventPrefix) {
		if _, ok := filterValue(filters, filterAttrBucket); !ok {
			return "a Cloud Storage trigger requires a non-empty 'bucket' filter"
		}
	}

	if typeValue != eventTypeAuditLogWritten {
		return ""
	}

	if _, ok := filterValue(filters, filterAttrServiceName); !ok {
		return "an audit-log trigger requires a non-empty 'serviceName' filter"
	}

	if _, ok := filterValue(filters, filterAttrMethodName); !ok {
		return "an audit-log trigger requires a non-empty 'methodName' filter"
	}

	return ""
}

// filterValue returns the value of the first filter with the given attribute
// and whether one was present with a non-empty value.
func filterValue(filters []eventFilterJSON, attr string) (string, bool) {
	for i := range filters {
		if filters[i].Attribute == attr && filters[i].Value != "" {
			return filters[i].Value, true
		}
	}

	return "", false
}

// FunctionResolver checks whether a Cloud Function destination exists, so
// Create/Patch can reject a trigger before it is stored as a dead route.
// sdrv.Serverless satisfies this via GetFunction.
type FunctionResolver interface {
	GetFunction(ctx context.Context, name string) (*sdrv.FunctionInfo, error)
}

// CloudRunResolver is the Cloud Run analog of FunctionResolver.
// crdriver.CloudRun satisfies this via GetService.
type CloudRunResolver interface {
	GetService(ctx context.Context, name string) (*crdriver.Service, error)
}

// WorkflowResolver checks whether a Workflows destination exists.
// wfdriver.Workflows satisfies this via GetWorkflow.
type WorkflowResolver interface {
	GetWorkflow(ctx context.Context, project, location, id string) (*wfdriver.Resource, error)
}

// workflowNameParts is projects/{p}/locations/{l}/workflows/{id}.
const workflowNameParts = 6

// validateDestination checks that dest of a trigger in project names an
// existing Cloud Run service, Cloud Function or workflow, as Eventarc does when
// a trigger is created or updated. A resolver left unwired (a standalone package
// server without the peer service) skips its half of the check.
func (h *Handler) validateDestination(ctx context.Context, project string, dest *destinationJSON) error {
	if err := validateDestinationShape(dest); err != nil {
		return err
	}

	switch {
	case dest.CloudFunction != "":
		if h.functions == nil {
			return nil
		}

		name := lastSegment(dest.CloudFunction)

		if _, err := h.functions.GetFunction(ctx, name); err != nil {
			return cerrors.Newf(cerrors.NotFound, "destination cloud function %q not found", dest.CloudFunction)
		}
	case dest.CloudRun != nil && dest.CloudRun.Service != "":
		if h.cloudRun == nil {
			return nil
		}

		if _, err := h.cloudRun.GetService(ctx, eaprov.CloudRunServiceName(project, dest.CloudRun.Region, dest.CloudRun.Service)); err != nil {
			return cerrors.Newf(cerrors.NotFound, "destination cloud run service %q not found", dest.CloudRun.Service)
		}
	case dest.Workflow != "":
		return h.validateWorkflow(ctx, dest.Workflow)
	}

	return nil
}

func (h *Handler) validateWorkflow(ctx context.Context, name string) error {
	parts := strings.Split(name, "/")
	if len(parts) != workflowNameParts || parts[0] != projectsSeg || parts[2] != locationsSeg || parts[4] != "workflows" {
		return cerrors.Newf(cerrors.InvalidArgument,
			"destination.workflow must be projects/{project}/locations/{location}/workflows/{workflow}, got %q", name)
	}

	if h.workflows == nil {
		return nil
	}

	if _, err := h.workflows.GetWorkflow(ctx, parts[1], parts[3], parts[5]); err != nil {
		return cerrors.Newf(cerrors.NotFound, "destination workflow %q not found", name)
	}

	return nil
}

// validateDestinationShape checks that exactly one destination kind is set and
// that it carries its required fields.
func validateDestinationShape(dest *destinationJSON) error {
	if destinationKinds(dest) != 1 {
		return cerrors.New(cerrors.InvalidArgument, "destination must set exactly one destination type")
	}

	if g := dest.GKE; g != nil && (g.Cluster == "" || g.Location == "" || g.Namespace == "" || g.Service == "") {
		return cerrors.New(cerrors.InvalidArgument, "a gke destination needs cluster, location, namespace and service")
	}

	if h := dest.HTTPEndpoint; h != nil && !strings.HasPrefix(h.URI, "http://") && !strings.HasPrefix(h.URI, "https://") {
		return cerrors.New(cerrors.InvalidArgument, "destination.httpEndpoint.uri must be an http or https URI")
	}

	return nil
}

func destinationKinds(dest *destinationJSON) int {
	kinds := 0

	for _, set := range []bool{
		dest.CloudRun != nil, dest.CloudFunction != "", dest.Workflow != "", dest.GKE != nil, dest.HTTPEndpoint != nil,
	} {
		if set {
			kinds++
		}
	}

	return kinds
}

// lastSegment returns the trailing path segment of a resource name (or the
// input itself when it has no "/"). Mirrors providers/gcp/eventarc's helper
// of the same name. The two packages can't share it (provider must not
// import server).
func lastSegment(name string) string {
	trimmed := strings.TrimRight(name, "/")
	if i := strings.LastIndex(trimmed, "/"); i >= 0 {
		return trimmed[i+1:]
	}

	return trimmed
}
