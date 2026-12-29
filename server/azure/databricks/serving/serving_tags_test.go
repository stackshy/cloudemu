package serving_test

import (
	"context"
	"testing"

	dbserving "github.com/databricks/databricks-sdk-go/service/serving"
	"github.com/stretchr/testify/require"
)

// TestServingTagsAndNames patches the tags of an endpoint and reads the name
// Databricks gives a served entity without one.
func TestServingTagsAndNames(t *testing.T) {
	w := newServingClient(t)
	ctx := context.Background()

	made, err := w.ServingEndpoints.Create(ctx, dbserving.CreateServingEndpoint{
		Name: "churn", Tags: []dbserving.EndpointTag{{Key: "env", Value: "v1"}, {Key: "old", Value: "x"}},
		Config: &dbserving.EndpointCoreConfigInput{
			ServedEntities: []dbserving.ServedEntityInput{{EntityName: "models.churn", EntityVersion: "1", ScaleToZeroEnabled: true}},
		},
	})
	require.NoError(t, err)

	ep, err := made.Get()
	require.NoError(t, err)
	require.Equal(t, "models_churn-1", ep.Config.ServedEntities[0].Name)
	require.True(t, ep.Config.ServedEntities[0].ScaleToZeroEnabled)
	require.NotZero(t, ep.CreationTimestamp)

	tags, err := w.ServingEndpoints.Patch(ctx, dbserving.PatchServingEndpointTags{
		Name: "churn", AddTags: []dbserving.EndpointTag{{Key: "env", Value: "v2"}}, DeleteTags: []string{"old"},
	})
	require.NoError(t, err)
	require.Len(t, tags.Tags, 1)

	ep, err = w.ServingEndpoints.GetByName(ctx, "churn")
	require.NoError(t, err)
	require.Len(t, ep.Tags, 1)
	require.Equal(t, "v2", ep.Tags[0].Value)
}
