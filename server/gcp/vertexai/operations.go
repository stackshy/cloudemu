package vertexai

import (
	"encoding/json"
	"path"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	"github.com/stackshy/cloudemu/v2/services/vertexai/driver"
)

// JSON fields of the deploy calls and what they deploy.
const (
	idField            = "id"
	deployedModelField = "deployedModel"
	deployedIndexField = "deployedIndex"
)

// OperationRenderer renders the messages of a Vertex AI operation.
type OperationRenderer struct{}

// RenderOperationResult implements gcprest.ResultRenderer. The response is the
// message the call answered with: the resource of a create or patch, nothing of
// a delete, and the method's own message otherwise. The metadata names the
// target, as in the call's answer.
func (OperationRenderer) RenderOperationResult(op *opdriver.Operation) (response, metadata json.RawMessage, err error) {
	switch {
	case strings.HasPrefix(op.Type, "Delete"):
		response = gcprest.EmptyAny()
	case op.Type == "DeployModel":
		response, err = renderResult(op, op.Type+"Response", func(d *driver.DeployedModel) map[string]any {
			return map[string]any{deployedModelField: deployedModelJSON(d)}
		})
	case op.Type == "DeployIndex":
		response, err = renderResult(op, op.Type+"Response", func(d *driver.DeployedIndex) map[string]any {
			return map[string]any{deployedIndexField: deployedIndexJSON(d)}
		})
	case op.Result == nil:
		response, err = gcprest.TypedAny(struct{}{}, typeURLPrefix+op.Type+"Response")
	default:
		response, err = renderResource(op)
	}

	return response, op.Detail, err
}

// renderResource renders the resource of a create or patch. The collection in
// the target's name says which driver type the record's Result is.
func renderResource(op *opdriver.Operation) (json.RawMessage, error) {
	render, ok := map[string]func(*opdriver.Operation) (json.RawMessage, error){
		datasetsColl:         resource("Dataset", datasetJSON),
		endpointsColl:        resource("Endpoint", endpointJSON),
		modelsColl:           resource("Model", modelJSON),
		featureGroupsColl:    resource("FeatureGroup", featureGroupJSON),
		featuresColl:         resource("Feature", featureJSON),
		onlineStoresColl:     resource("FeatureOnlineStore", onlineStoreJSON),
		featureViewsColl:     resource("FeatureView", featureViewJSON),
		featurestoresColl:    resource("Featurestore", featurestoreJSON),
		entityTypesColl:      resource("EntityType", entityTypeJSON),
		indexesColl:          resource("Index", indexJSON),
		indexEndpointsColl:   resource("IndexEndpoint", indexEndpointJSON),
		metadataStoresColl:   resource("MetadataStore", metadataStoreJSON),
		tensorboardsColl:     resource("Tensorboard", tensorboardJSON),
		runtimesColl:         resource("NotebookRuntime", nbRuntimeJSON),
		runtimeTemplatesColl: resource("NotebookRuntimeTemplate", nbTemplateJSON),
	}[path.Base(path.Dir(op.Target))]

	// A setting is one per project or location, so its own name says which it is.
	// The segment count keeps a resource that shares the name out.
	const cacheTargetParts, ragTargetParts = 3, 5

	switch parts := strings.Split(op.Target, "/"); {
	case len(parts) == cacheTargetParts && parts[2] == cacheConfigSeg:
		render, ok = resource("CacheConfig", cacheConfigJSON), true
	case len(parts) == ragTargetParts && parts[4] == ragEngineConfigSeg:
		render, ok = resource("RagEngineConfig", ragEngineConfigJSON), true
	}

	if !ok {
		return nil, cerrors.Newf(cerrors.Internal, "operation %s: no message for %s of %s", op.Name, op.Type, op.Target)
	}

	return render(op)
}

func resource[D any](message string, conv func(*D) map[string]any) func(*opdriver.Operation) (json.RawMessage, error) {
	return func(op *opdriver.Operation) (json.RawMessage, error) { return renderResult(op, message, conv) }
}

func renderResult[D any](op *opdriver.Operation, message string, conv func(*D) map[string]any) (json.RawMessage, error) {
	var res D
	if err := json.Unmarshal(op.Result, &res); err != nil {
		return nil, err
	}

	return gcprest.TypedAny(conv(&res), typeURLPrefix+message)
}
