package memorystore

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCamelNamesPreservesMapKeys(t *testing.T) {
	for _, name := range []string{"labels", "redis_configs", "tags"} {
		body := []byte(`{"` + name + `":{"displayName":"a","display_name":"b"}}`)
		out, ok := camelNames(body)
		require.True(t, ok)

		var got map[string]map[string]string
		require.NoError(t, json.Unmarshal(out, &got))
		require.Equal(t, map[string]string{"displayName": "a", "display_name": "b"}, got[jsonFieldName(name)])
	}
}
