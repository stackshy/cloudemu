package resourcemanager

import (
	"encoding/json"
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	"github.com/stackshy/cloudemu/v2/services/resourcemanager/driver"
)

const (
	keyType = "@type"
	keyName = "name"

	keyResourceID = "resourceId"

	v1ProjectType  = "type.googleapis.com/google.cloudresourcemanager.v1.Project"
	v1CreationType = "type.googleapis.com/google.cloudresourcemanager.v1.ProjectCreationStatus"
	v3ProjectType  = "type.googleapis.com/google.cloudresourcemanager.v3.Project"
	v3MetaPrefix   = "type.googleapis.com/google.cloudresourcemanager.v3."
)

// v3MetaTypes names the metadata message of each v3 operation kind.
var v3MetaTypes = map[string]string{ //nolint:gochecknoglobals // read-only lookup table
	driver.OperationCreate:   "CreateProjectMetadata",
	driver.OperationUpdate:   "UpdateProjectMetadata",
	driver.OperationDelete:   "DeleteProjectMetadata",
	driver.OperationUndelete: "UndeleteProjectMetadata",
	driver.OperationMove:     "MoveProjectMetadata",
}

// operationJSON renders a completed (done) operation. Every project mutation
// finishes synchronously, so a poll always sees done=true with the project.
func operationJSON(name string, rec driver.Operation) map[string]any {
	op := map[string]any{keyName: name, "done": true}
	p := rec.Project

	if rec.Kind == driver.OperationV1Create {
		op["metadata"] = map[string]any{
			keyType: v1CreationType, "createTime": gcprest.FormatTime(p.Created), "gettable": true, "ready": true,
		}
		op["response"] = withType(toV1(p), v1ProjectType)

		return op
	}

	meta := map[string]any{keyType: v3MetaPrefix + v3MetaTypes[rec.Kind]}
	if rec.Kind == driver.OperationCreate {
		meta["createTime"] = gcprest.FormatTime(p.Created)
		meta["gettable"] = true
		meta["ready"] = true
	}

	op["metadata"] = meta
	op["response"] = withType(toV3(p), v3ProjectType)

	return op
}

// writeOp answers a finished change with the operation it recorded.
func writeOp(w http.ResponseWriter, r *http.Request, kind string, p *driver.Project) {
	rec, _ := opdriver.SlotFrom(r.Context()).Operation()

	gcprest.WriteJSON(w, http.StatusOK, operationJSON(rec.Name, driver.Operation{Kind: kind, Project: p}))
}

// withType adds the proto Any "@type" to a JSON-encodable message.
func withType(v any, typeURL string) map[string]any {
	out := map[string]any{}

	if raw, err := json.Marshal(v); err == nil {
		_ = json.Unmarshal(raw, &out)
	}

	out[keyType] = typeURL

	return out
}

func (h *Handler) getOperation(w http.ResponseWriter, r *http.Request, rt route) {
	name := rt.id2()

	rec, err := h.crm.GetOperation(r.Context(), name)
	if err != nil {
		writeCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, operationJSON(name, rec))
}
