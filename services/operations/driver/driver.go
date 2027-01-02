// Package driver is the contract for long-running operation records. A cloud
// answers a slow call with an operation the client polls: a
// google.longrunning.Operation, a compute#operation, an Azure
// Azure-AsyncOperation URL, an OCI work request. The provider keeps one
// neutral record per operation (providers/operations), and the codec of each
// cloud renders it in that cloud's shape.
//
// Records are written through Recorder and read through Operations. A handler
// only reads: the record of the call it just made reaches it through the Slot
// in its request context.
package driver

import (
	"context"
	"encoding/json"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// Operation is the record of one long-running operation. Work finishes inside
// the call that starts it. A simulated delay can keep Done false until it settles.
type Operation struct {
	// Name is what the client polls: the full GCP name, the ARM poll path
	// (lower case, no query), the OCID of an OCI work request.
	Name string `json:"name"`
	// Kind is the codec family that renders it, one of Kinds.
	Kind string `json:"kind"`
	// Service owns the operation: "run", "redis", "Microsoft.Compute".
	Service string `json:"service,omitempty"`
	// Parent is the scope it is listed and capped in: "projects/p/locations/l",
	// "projects/p/zones/z", an Azure subscription id, a compartment OCID.
	Parent string `json:"parent,omitempty"`
	// Type is the verb or operation type: "create", "insert", "CREATE_VCN".
	Type string `json:"type,omitempty"`
	// Target is the resource it works on: a resource name, ARM id or OCID.
	Target string `json:"target,omitempty"`
	// TargetID is the target's numeric or short id where the API has one.
	TargetID string `json:"targetId,omitempty"`
	// RequestID is the request id a client chose to make a retry safe,
	// where the API has one.
	RequestID string `json:"requestId,omitempty"`
	// ResultPath is the ARM Location (result) path, empty when the resource
	// provider sends none, and equal to Name when Location is the only URL it
	// sends (a resource group delete).
	ResultPath string `json:"resultPath,omitempty"`

	Done     bool `json:"done,omitempty"`
	Canceled bool `json:"canceled,omitempty"`
	// Err is why the operation failed, nil when it succeeded.
	Err *Error `json:"err,omitempty"`
	// Progress is the percentage done.
	Progress int `json:"progress,omitempty"`
	// Resources are the resources an OCI work request affected.
	Resources []Resource `json:"resources,omitempty"`

	// Result is the JSON of a provider or services/*/driver type, only what
	// the poll returns. It is never wire JSON: the codec renders it.
	Result json.RawMessage `json:"result,omitempty"`
	// Detail holds request detail the poll reports (Spanner DDL, a Cloud SQL
	// export spec), under the same rule as Result.
	Detail json.RawMessage `json:"detail,omitempty"`

	// Seq orders records by creation.
	Seq     uint64    `json:"seq"`
	Created time.Time `json:"created"`
	Started time.Time `json:"started"`
	Ended   time.Time `json:"ended"`
}

// Error is the failure of an operation. Reason is the provider's optional
// reason, as in cerrors.NewReason.
type Error struct {
	Code    cerrors.Code `json:"code"`
	Reason  string       `json:"reason,omitempty"`
	Message string       `json:"message,omitempty"`
}

// Resource is one resource an operation affected.
type Resource struct {
	Type   string `json:"type,omitempty"`
	ID     string `json:"id,omitempty"`
	Action string `json:"action,omitempty"`
	URL    string `json:"url,omitempty"`
}

// Start describes a finished operation to the Recorder. The fields are those
// of Operation; a Progress of 0 is recorded as 100.
type Start struct {
	Name       string
	Kind       string
	Service    string
	Parent     string
	Type       string
	Target     string
	TargetID   string
	RequestID  string
	ResultPath string
	Err        *Error
	Progress   int
	Resources  []Resource
	Result     json.RawMessage
	Detail     json.RawMessage
	// PendingUntil keeps the operation in flight until the provider clock
	// reaches this time. A zero value means immediate completion.
	PendingUntil time.Time
}

// Filter narrows ListOperations. An empty field matches everything.
type Filter struct {
	Service string
	Type    string
	Target  string
	Kind    string
	// ParentPrefix also matches records whose parent is under parent + "/", so
	// "projects/p" covers "projects/p/zones/z" but not "projects/p2".
	ParentPrefix bool
	// OmitSucceeded leaves out the operations that finished without an error
	// and were not canceled.
	OmitSucceeded bool
}

// Operations is the read side, the only one a handler holds.
//
//cloudemu:primary
type Operations interface {
	// GetOperation returns the record named name, or a NotFound error.
	GetOperation(ctx context.Context, name string) (*Operation, error)
	// ListOperations returns the records of parent in creation order.
	ListOperations(ctx context.Context, parent string, f Filter) ([]Operation, error)
	// FirstOperation returns the first record of the request the client gave
	// requestID, or a NotFound error. A requestID that is no UUID, or the zero
	// one, is an InvalidArgument error. A target that ends in "/" is a collection
	// and matches every resource in it: a create may not name its resource.
	FirstOperation(ctx context.Context, requestID, opType, target string) (*Operation, error)
	// CancelOperation cancels pending work, preserves a finished result, or returns NotFound.
	CancelOperation(ctx context.Context, name string) (*Operation, error)
	// DeleteOperation removes the record, or returns a NotFound error.
	DeleteOperation(ctx context.Context, name string) error
}

// MutationScope limits a cancel or delete to the services addressed by the
// request. A shared endpoint can exclude owners that lack the method.
type MutationScope struct {
	Owner       string
	Unsupported []string
}

type mutationScopeKey struct{}

// WithMutationScope lets the store check the owner under the mutation lock.
func WithMutationScope(ctx context.Context, scope MutationScope) context.Context {
	return context.WithValue(ctx, mutationScopeKey{}, scope)
}

// MutationScopeFrom returns the request's scope. The zero value allows all owners.
func MutationScopeFrom(ctx context.Context) MutationScope {
	scope, _ := ctx.Value(mutationScopeKey{}).(MutationScope)

	return scope
}

// ServiceOperation returns the record named name when service owns it. A record
// of another service is NotFound: an API polls only its own operations.
func ServiceOperation(ctx context.Context, ops Operations, service, name string) (*Operation, error) {
	op, err := ops.GetOperation(ctx, name)
	if err != nil {
		return nil, err
	}

	if op.Service != service {
		return nil, cerrors.Newf(cerrors.NotFound, "operation %s not found", name)
	}

	return op, nil
}

// WorkRequest returns the OCI work request named id. A record of another kind
// is NotFound.
func WorkRequest(ctx context.Context, ops Operations, id string) (*Operation, error) {
	op, err := ops.GetOperation(ctx, id)
	if cerrors.IsNotFound(err) || (err == nil && op.Kind != KindWorkRequest) {
		return nil, cerrors.Newf(cerrors.NotFound, "work request %s not found", id)
	}

	return op, err
}

// Recorder is the write side. The operation stage of the interceptor chain
// and providers whose driver returns an operation itself hold it, never a
// handler. It calls no other service, so a provider may call it under its own
// lock.
type Recorder interface {
	// Record stores the operation s describes and returns the record. A record
	// of the same name is replaced. An empty Name or a Kind not in Kinds is an
	// InvalidArgument error.
	Record(s Start) (Operation, error)
}

// Store is both sides of the registry. A provider whose driver calls return
// their operation takes one: it records the operation itself and answers the
// driver's GetOperation from the same records.
type Store interface {
	Recorder
	Operations
}
