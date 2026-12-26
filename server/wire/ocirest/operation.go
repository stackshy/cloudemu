package ocirest

import (
	"net/http"
	"time"

	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// Terminal work request states.
const (
	workRequestSucceeded = "SUCCEEDED"
	workRequestFailed    = "FAILED"
	workRequestCanceled  = "CANCELED"
	// workRequestCompleted is Object Storage's success state; its
	// WorkRequestStatusEnum has no SUCCEEDED.
	workRequestCompleted = "COMPLETED"
)

// serviceObjectStorage is the Service of Object Storage's records.
const serviceObjectStorage = "objectstorage"

// WorkRequestBody is OCI's work request document.
type WorkRequestBody struct {
	ID              string                `json:"id"`
	OperationType   string                `json:"operationType"`
	Status          string                `json:"status"`
	CompartmentID   string                `json:"compartmentId"`
	Resources       []WorkRequestResource `json:"resources"`
	PercentComplete float32               `json:"percentComplete"`
	TimeAccepted    string                `json:"timeAccepted"`
	TimeStarted     string                `json:"timeStarted,omitempty"`
	TimeFinished    string                `json:"timeFinished,omitempty"`
}

// WorkRequestResource is a resource a work request affected.
type WorkRequestResource struct {
	EntityType string `json:"entityType"`
	ActionType string `json:"actionType"`
	Identifier string `json:"identifier"`
	EntityURI  string `json:"entityUri,omitempty"`
}

// WorkRequest renders op as an OCI work request.
func WorkRequest(op *opdriver.Operation) WorkRequestBody {
	resources := make([]WorkRequestResource, 0, len(op.Resources))
	for _, r := range op.Resources {
		resources = append(resources, WorkRequestResource{
			EntityType: r.Type, ActionType: r.Action, Identifier: r.ID, EntityURI: r.URL,
		})
	}

	return WorkRequestBody{
		ID:              op.Name,
		OperationType:   op.Type,
		Status:          workRequestStatus(op),
		CompartmentID:   op.Parent,
		Resources:       resources,
		PercentComplete: float32(op.Progress),
		TimeAccepted:    op.Created.UTC().Format(time.RFC3339),
		TimeStarted:     op.Started.UTC().Format(time.RFC3339),
		TimeFinished:    op.Ended.UTC().Format(time.RFC3339),
	}
}

func workRequestStatus(op *opdriver.Operation) string {
	switch {
	case op.Canceled:
		return workRequestCanceled
	case op.Err != nil:
		return workRequestFailed
	case op.Service == serviceObjectStorage:
		return workRequestCompleted
	default:
		return workRequestSucceeded
	}
}

// AcceptWorkRequest stamps the opc-work-request-id of the work request that
// r's driver call started. A call that started none leaves the reply as it is.
func AcceptWorkRequest(w http.ResponseWriter, r *http.Request) {
	if op, ok := opdriver.SlotFrom(r.Context()).Operation(); ok {
		SetWorkRequestID(w, op.Name)
	}
}
