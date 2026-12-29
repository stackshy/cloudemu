package notifications_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestDefinedTagsRoundTrip: create, get, list and update of a topic and a
// subscription answer the defined tags they were sent.
func TestDefinedTagsRoundTrip(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	gold := map[string]any{"ops": map[string]any{"tier": "gold"}}
	silver := map[string]any{"ops": map[string]any{"tier": "silver"}}

	created := f.do(http.MethodPost, "/20181201/topics", map[string]any{"name": "alpha", "compartmentId": compartment, "definedTags": gold})
	require.Equal(t, http.StatusCreated, created.Code, created.Body.String())

	topic := decode(t, created)
	assert.Equal(t, gold, topic["definedTags"])

	topicID, _ := topic["topicId"].(string)

	created = f.do(http.MethodPost, "/20181201/subscriptions", map[string]any{
		"topicId": topicID, "compartmentId": compartment, "protocol": "EMAIL", "endpoint": "ops@example.com", "definedTags": gold,
	})
	require.Equal(t, http.StatusCreated, created.Code, created.Body.String())

	sub := decode(t, created)
	assert.Equal(t, gold, sub["definedTags"])

	subID, _ := sub["id"].(string)

	for _, target := range []string{"/20181201/topics", "/20181201/subscriptions"} {
		list := f.do(http.MethodGet, target+"?compartmentId="+compartment, nil)
		require.Equal(t, http.StatusOK, list.Code, list.Body.String())
		assert.Contains(t, list.Body.String(), `"tier":"gold"`, target)
	}

	for _, target := range []string{"/20181201/topics/" + topicID, "/20181201/subscriptions/" + subID} {
		updated := f.do(http.MethodPut, target, map[string]any{"definedTags": silver})
		require.Equal(t, http.StatusOK, updated.Code, updated.Body.String())
		assert.Equal(t, silver, decode(t, updated)["definedTags"], target)
		assert.Equal(t, silver, decode(t, f.do(http.MethodGet, target, nil))["definedTags"], target)
	}
}
