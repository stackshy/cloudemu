package resourcemanager

import (
	"encoding/json"
	"net/http"

	rm "github.com/stackshy/cloudemu/v2/providers/gcp/resourcemanager"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

const (
	keyName      = "name"
	keyID        = "id"
	keyTypeField = "type"

	keyResourceID = "resourceId"

	v1ProjectType  = "type.googleapis.com/google.cloudresourcemanager.v1.Project"
	v1CreationType = "type.googleapis.com/google.cloudresourcemanager.v1.ProjectCreationStatus"
	v3ProjectType  = "type.googleapis.com/google.cloudresourcemanager.v3.Project"
	v3MetaPrefix   = "type.googleapis.com/google.cloudresourcemanager.v3."
)

// v3MetaTypes names the metadata message of each v3 operation type.
var v3MetaTypes = map[string]string{ //nolint:gochecknoglobals // read-only lookup table
	rm.OperationCreate:   "CreateProjectMetadata",
	rm.OperationUpdate:   "UpdateProjectMetadata",
	rm.OperationDelete:   "DeleteProjectMetadata",
	rm.OperationUndelete: "UndeleteProjectMetadata",
	rm.OperationMove:     "MoveProjectMetadata",
}

// OperationRenderer renders the messages of a project operation: the project as
// it was left, in the API version of the call, and that call's metadata.
type OperationRenderer struct{}

// RenderOperationResult implements gcprest.ResultRenderer.
func (OperationRenderer) RenderOperationResult(op *opdriver.Operation) (response, metadata json.RawMessage, err error) {
	var p project
	if err := json.Unmarshal(op.Result, &p); err != nil {
		return nil, nil, err
	}

	if op.Type == rm.OperationV1Create {
		return typed(toV1(&p), v1ProjectType, creationStatus(&p), v1CreationType)
	}

	meta := map[string]any{}
	if op.Type == rm.OperationCreate {
		meta = creationStatus(&p)
	}

	return typed(toV3(&p), v3ProjectType, meta, v3MetaPrefix+v3MetaTypes[op.Type])
}

// creationStatus is the metadata of a finished project creation.
func creationStatus(p *project) map[string]any {
	return map[string]any{"createTime": gcprest.FormatTime(p.Created), "gettable": true, "ready": true}
}

func typed(res any, resType string, meta map[string]any, metaType string) (response, metadata json.RawMessage, err error) {
	if response, err = gcprest.TypedAny(res, resType); err != nil {
		return nil, nil, err
	}

	metadata, err = gcprest.TypedAny(meta, metaType)

	return response, metadata, err
}

// writeOperation answers with op. Every project mutation finishes inside its
// call, so the client sees done=true with the project.
func writeOperation(w http.ResponseWriter, op *opdriver.Operation) {
	response, metadata, err := OperationRenderer{}.RenderOperationResult(op)
	if err != nil {
		writeAPIError(w, wireErr(err))
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, gcprest.LongRunning(op, response, metadata))
}

func (h *Handler) getOperation(w http.ResponseWriter, r *http.Request, rt route) {
	name := rt.id2()

	if h.ops != nil {
		op, err := h.ops.GetOperation(r.Context(), name)
		if err == nil && op.Service == rm.OperationService {
			writeOperation(w, op)
			return
		}
	}

	gcprest.WriteError(w, http.StatusNotFound, "notFound", "operation "+name+" not found")
}
