package cosmosdb_test

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// armPutRaw sends a raw ARM PUT so a test can put a different name in the URL
// path than in properties.resource.id, which the SDK clients never do.
func armPutRaw(t *testing.T, env sqlEnv, path, body string) int {
	t.Helper()

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPut,
		env.baseU+path+"?api-version=2024-11-15", strings.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")

	resp, err := env.ts.Client().Do(req)
	require.NoError(t, err)
	resp.Body.Close()

	return resp.StatusCode
}

func armGetRaw(t *testing.T, env sqlEnv, path string) int {
	t.Helper()

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet,
		env.baseU+path+"?api-version=2024-11-15", http.NoBody)
	require.NoError(t, err)

	resp, err := env.ts.Client().Do(req)
	require.NoError(t, err)
	resp.Body.Close()

	return resp.StatusCode
}

// TestSQLControlPlaneValidatesURLResourceName checks ARM database and container
// PUTs validate the name in the URL path, which is the name that gets stored,
// even when properties.resource.id in the body is a valid id.
func TestSQLControlPlaneValidatesURLResourceName(t *testing.T) {
	env := newSQLEnv(t)
	env.createAccount(t, "rg-1", "cosmos1", "eastus")

	const acct = "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.DocumentDB/databaseAccounts/cosmos1"
	dbPath := func(name string) string { return acct + "/sqlDatabases/" + url.PathEscape(name) }
	collPath := func(name string) string { return dbPath("appdb") + "/containers/" + url.PathEscape(name) }

	long := strings.Repeat("é", 256)

	for _, name := range []string{"a#b", "a?b", `a\b`, long} {
		status := armPutRaw(t, env, dbPath(name), `{"properties":{"resource":{"id":"ab"}}}`)
		assert.Equal(t, http.StatusBadRequest, status, "database URL name %q with valid body id", name)
		assert.Equal(t, http.StatusNotFound, armGetRaw(t, env, dbPath(name)), "database %q must not be created", name)
	}

	// A valid URL name with a valid body id still succeeds, even if they differ.
	assert.Equal(t, http.StatusOK, armPutRaw(t, env, dbPath("urldb"), `{"properties":{"resource":{"id":"bodydb"}}}`))
	assert.Equal(t, http.StatusOK, armGetRaw(t, env, dbPath("urldb")))

	// Multibyte names within the 255 character limit are accepted.
	for _, n := range []int{128, 255} {
		name := strings.Repeat("é", n)
		assert.Equal(t, http.StatusOK, armPutRaw(t, env, dbPath(name), `{"properties":{"resource":{"id":"ab"}}}`), "%d é database", n)
	}

	// An invalid body id is still rejected when the URL name is valid.
	assert.Equal(t, http.StatusBadRequest, armPutRaw(t, env, dbPath("okdb"), `{"properties":{"resource":{"id":"a#b"}}}`))

	env.putDatabase(t, "rg-1", "cosmos1", "appdb", nil)

	const containerBody = `{"properties":{"resource":{"id":"ab","partitionKey":{"paths":["/pk"]}}}}`

	for _, name := range []string{"a#b", "a?b", `a\b`, long} {
		status := armPutRaw(t, env, collPath(name), containerBody)
		assert.Equal(t, http.StatusBadRequest, status, "container URL name %q with valid body id", name)
		assert.Equal(t, http.StatusNotFound, armGetRaw(t, env, collPath(name)), "container %q must not be created", name)
	}

	assert.Equal(t, http.StatusOK, armPutRaw(t, env, collPath("urlcoll"), containerBody))
	assert.Equal(t, http.StatusOK, armGetRaw(t, env, collPath("urlcoll")))

	for _, n := range []int{128, 255} {
		name := strings.Repeat("é", n)
		assert.Equal(t, http.StatusOK, armPutRaw(t, env, collPath(name), containerBody), "%d é container", n)
	}

	assert.Equal(t, http.StatusBadRequest, armPutRaw(t, env, collPath("okcoll"),
		`{"properties":{"resource":{"id":"a#b","partitionKey":{"paths":["/pk"]}}}}`))
}
