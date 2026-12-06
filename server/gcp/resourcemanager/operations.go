package resourcemanager

import (
	"encoding/json"
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

const (
	kindV1Create = "pc"
	kindCreate   = "cp"
	kindUpdate   = "up"
	kindDelete   = "dp"
	kindUndelete = "ud"
	kindMove     = "mp"

	keyType      = "@type"
	keyName      = "name"
	keyID        = "id"
	keyTypeField = "type"

	keyResourceID = "resourceId"

	v1ProjectType  = "type.googleapis.com/google.cloudresourcemanager.v1.Project"
	v1CreationType = "type.googleapis.com/google.cloudresourcemanager.v1.ProjectCreationStatus"
	v3ProjectType  = "type.googleapis.com/google.cloudresourcemanager.v3.Project"
	v3MetaPrefix   = "type.googleapis.com/google.cloudresourcemanager.v3."
)

// v3MetaTypes names the metadata message of each v3 operation kind.
var v3MetaTypes = map[string]string{ //nolint:gochecknoglobals // read-only lookup table
	kindCreate:   "CreateProjectMetadata",
	kindUpdate:   "UpdateProjectMetadata",
	kindDelete:   "DeleteProjectMetadata",
	kindUndelete: "UndeleteProjectMetadata",
	kindMove:     "MoveProjectMetadata",
}

// operationJSON renders a completed (done) operation. Every project mutation
// finishes synchronously, so a poll always sees done=true with the project.
func operationJSON(name string, rec opRecord) map[string]any {
	op := map[string]any{keyName: name, "done": true}
	p := rec.project

	if rec.kind == kindV1Create {
		op["metadata"] = map[string]any{
			keyType: v1CreationType, "createTime": gcprest.FormatTime(p.Created), "gettable": true, "ready": true,
		}
		op["response"] = withType(toV1(p), v1ProjectType)

		return op
	}

	meta := map[string]any{keyType: v3MetaPrefix + v3MetaTypes[rec.kind]}
	if rec.kind == kindCreate {
		meta["createTime"] = gcprest.FormatTime(p.Created)
		meta["gettable"] = true
		meta["ready"] = true
	}

	op["metadata"] = meta
	op["response"] = withType(toV3(p), v3ProjectType)

	return op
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

func (h *Handler) getOperation(w http.ResponseWriter, rt route) {
	name := rt.id2()

	rec, ok := h.st.operation(name)
	if !ok {
		gcprest.WriteError(w, http.StatusNotFound, "notFound", "operation "+name+" not found")
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, operationJSON(name, rec))
}
