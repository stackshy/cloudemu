package vertexai_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	aiplatform "google.golang.org/api/aiplatform/v1"
	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// operationCall is one call that answers with an operation. A path that starts
// with "." is below the name of the resource the last create made.
type operationCall struct {
	name, method, path string
	body               any
	message            string // of the response, "" for google.protobuf.Empty
}

func operationCalls() []operationCall {
	const post, del = http.MethodPost, http.MethodDelete

	named := map[string]any{"displayName": "d"}

	return []operationCall{
		{"model", post, "/models:upload", map[string]any{"model": named}, "Model"},
		{"model delete", del, ".", nil, ""},
		{"dataset", post, "/datasets", named, "Dataset"},
		{"dataset delete", del, ".", nil, ""},
		{"endpoint", post, "/endpoints?endpointId=1234", named, "Endpoint"},
		{"endpoint deploy", post, ".:deployModel", map[string]any{"deployedModel": map[string]any{"id": "77"}}, "DeployModelResponse"},
		{"endpoint undeploy", post, ".:undeployModel", map[string]any{"deployedModelId": "77"}, "UndeployModelResponse"},
		{"feature group", post, "/featureGroups?featureGroupId=g1", map[string]any{}, "FeatureGroup"},
		{"feature", post, "./features?featureId=f1", map[string]any{}, "Feature"},
		{"feature named like a setting", post, "/featureGroups/g1/features?featureId=cacheConfig", map[string]any{}, "Feature"},
		{"online store", post, "/featureOnlineStores?featureOnlineStoreId=o1", map[string]any{}, "FeatureOnlineStore"},
		{"feature view", post, "./featureViews?featureViewId=v1", map[string]any{}, "FeatureView"},
		{"featurestore", post, "/featurestores?featurestoreId=s1", map[string]any{}, "Featurestore"},
		{"featurestore patch", http.MethodPatch, ".?updateMask=labels", map[string]any{"labels": map[string]any{"a": "b"}}, "Featurestore"},
		{"entity type", post, "./entityTypes?entityTypeId=e1", map[string]any{}, "EntityType"},
		{"index", post, "/indexes", named, "Index"},
		{"index endpoint", post, "/indexEndpoints", named, "IndexEndpoint"},
		{"index deploy", post, ".:deployIndex", map[string]any{"deployedIndex": map[string]any{"id": "d1", "index": "i"}}, "DeployIndexResponse"},
		{"index undeploy", post, ".:undeployIndex", map[string]any{"deployedIndexId": "d1"}, "UndeployIndexResponse"},
		{"metadata store", post, "/metadataStores?metadataStoreId=m1", map[string]any{}, "MetadataStore"},
		{"tensorboard", post, "/tensorboards", named, "Tensorboard"},
		{"runtime template", post, "/notebookRuntimeTemplates", named, "NotebookRuntimeTemplate"},
		{"runtime", post, "/notebookRuntimes:assign", map[string]any{"notebookRuntime": named}, "NotebookRuntime"},
		{"runtime stop", post, ".:stop", map[string]any{}, "StopNotebookRuntimeResponse"},
		{"runtime start", post, ".:start", map[string]any{}, "StartNotebookRuntimeResponse"},
	}
}

// TestOperationPollAnswersTheCall polls the operation of every kind of call with
// the SDK. The poll has the message the call answered with, and it stays that
// way when the resource changes later.
func TestOperationPollAnswersTheCall(t *testing.T) {
	ts := httptest.NewServer(gcpserver.New(gcpserver.DriversFrom(cloudemu.NewGCP())))
	t.Cleanup(ts.Close)

	svc, err := aiplatform.NewService(t.Context(), option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	require.NoError(t, err)

	last := ""

	for _, c := range operationCalls() {
		url := ts.URL + base + c.path
		if c.path[0] == '.' {
			url = ts.URL + "/v1/" + last + c.path[1:]
		}

		op := do(t, c.method, url, c.body)

		got, err := svc.Projects.Locations.Operations.Get(op["name"].(string)).Do()
		require.NoError(t, err, c.name)
		assert.True(t, got.Done, c.name)

		var response, metadata map[string]any

		require.NoError(t, json.Unmarshal(got.Response, &response), c.name)
		require.NoError(t, json.Unmarshal(got.Metadata, &metadata), c.name)
		assert.Equal(t, op["metadata"], metadata, c.name)

		if c.message == "" {
			assert.Equal(t, map[string]any{"@type": "type.googleapis.com/google.protobuf.Empty"}, response, c.name)
			continue
		}

		assert.Equal(t, "type.googleapis.com/google.cloud.aiplatform.v1."+c.message, response["@type"], c.name)

		if answered := op["response"].(map[string]any); answered["@type"] != nil {
			assert.Equal(t, answered, response, c.name)
		}

		if name, ok := response["name"].(string); ok {
			last = name
		}
	}
}
