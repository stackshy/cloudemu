package cosmosdb_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// containerSettingsPayload is the data-plane container create body from the
// issue: every container property the SDK sends must round-trip on create and
// on a later read.
const containerSettingsPayload = `{
	"id":"p",
	"partitionKey":{"paths":["/pk"],"kind":"Hash"},
	"conflictResolutionPolicy":{"mode":"LastWriterWins","conflictResolutionPath":"/_ts"},
	"computedProperties":[{"name":"cp","query":"SELECT VALUE LOWER(c.name) FROM c"}],
	"geospatialConfig":{"type":"Geometry"},
	"analyticalStorageTtl":-1,
	"vectorEmbeddingPolicy":{"vectorEmbeddings":[{"path":"/v","dataType":"float32","dimensions":3,"distanceFunction":"cosine"}]},
	"fullTextPolicy":{"defaultLanguage":"en-US","fullTextPaths":[{"path":"/t","language":"en-US"}]}
}`

var containerSettingsKeys = []string{
	"conflictResolutionPolicy",
	"computedProperties",
	"vectorEmbeddingPolicy",
	"fullTextPolicy",
	"geospatialConfig",
	"analyticalStorageTtl",
}

// TestContainerSettingsRoundTrip asserts a container created with the six
// Azure container properties answers with them on create and on GET, as sent.
func TestContainerSettingsRoundTrip(t *testing.T) {
	c := newRawCosmos(t)

	code, _ := c.do(t, http.MethodPost, "/dbs", `{"id":"db1"}`, nil)
	require.Equal(t, http.StatusCreated, code)

	code, created := c.do(t, http.MethodPost, "/dbs/db1/colls", containerSettingsPayload, nil)
	require.Equal(t, http.StatusCreated, code)

	code, got := c.do(t, http.MethodGet, "/dbs/db1/colls/p", "", nil)
	require.Equal(t, http.StatusOK, code)

	var want map[string]any
	require.NoError(t, json.Unmarshal([]byte(containerSettingsPayload), &want))

	for _, key := range containerSettingsKeys {
		assert.Contains(t, want, key, "test payload key")
		assert.Equal(t, want[key], created[key], "create response %s", key)
		assert.Equal(t, want[key], got[key], "GET response %s", key)
	}
}

// TestContainerSettingsListed asserts the container list carries the same
// settings as a point read.
func TestContainerSettingsListed(t *testing.T) {
	c := newRawCosmos(t)

	code, _ := c.do(t, http.MethodPost, "/dbs", `{"id":"db1"}`, nil)
	require.Equal(t, http.StatusCreated, code)

	code, _ = c.do(t, http.MethodPost, "/dbs/db1/colls", containerSettingsPayload, nil)
	require.Equal(t, http.StatusCreated, code)

	code, list := c.do(t, http.MethodGet, "/dbs/db1/colls", "", nil)
	require.Equal(t, http.StatusOK, code)

	colls, ok := list["DocumentCollections"].([]any)
	require.True(t, ok, "list body %v", list)
	require.Len(t, colls, 1)

	entry, ok := colls[0].(map[string]any)
	require.True(t, ok, "list entry %v", colls[0])

	var want map[string]any
	require.NoError(t, json.Unmarshal([]byte(containerSettingsPayload), &want))

	for _, key := range containerSettingsKeys {
		assert.Equal(t, want[key], entry[key], "list response %s", key)
	}
}

// TestContainerSettingsOmitted asserts a container created without these
// properties reads back without them.
func TestContainerSettingsOmitted(t *testing.T) {
	c := newRawCosmos(t)

	code, _ := c.do(t, http.MethodPost, "/dbs", `{"id":"db1"}`, nil)
	require.Equal(t, http.StatusCreated, code)

	code, _ = c.do(t, http.MethodPost, "/dbs/db1/colls",
		`{"id":"c1","partitionKey":{"paths":["/pk"],"kind":"Hash"}}`, nil)
	require.Equal(t, http.StatusCreated, code)

	code, got := c.do(t, http.MethodGet, "/dbs/db1/colls/c1", "", nil)
	require.Equal(t, http.StatusOK, code)

	for _, key := range containerSettingsKeys {
		_, present := got[key]
		assert.False(t, present, "GET response unexpectedly has %s", key)
	}
}
