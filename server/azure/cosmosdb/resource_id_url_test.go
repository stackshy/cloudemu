package cosmosdb_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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

	return armPutRawTo(t, env.ts, path, body)
}

func armGetRaw(t *testing.T, env sqlEnv, path string) int {
	t.Helper()

	return armGetRawFrom(t, env.ts, path)
}

// armPutRawTo and armGetRawFrom are the server-level helpers shared by the SQL
// and Mongo control-plane tests.
func armPutRawTo(t *testing.T, ts *httptest.Server, path, body string) int {
	t.Helper()

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPut,
		ts.URL+path+"?api-version=2024-11-15", strings.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")

	resp, err := ts.Client().Do(req)
	require.NoError(t, err)
	resp.Body.Close()

	return resp.StatusCode
}

func armGetRawFrom(t *testing.T, ts *httptest.Server, path string) int {
	t.Helper()

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet,
		ts.URL+path+"?api-version=2024-11-15", http.NoBody)
	require.NoError(t, err)

	resp, err := ts.Client().Do(req)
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

	for _, name := range []string{"a#b", "a?b", `a\b`, "trail ", "a\tb", "a\rb", "a\nb", long} {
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

	for _, name := range []string{"a#b", "a?b", `a\b`, "trail ", "a\tb", "a\rb", "a\nb", long} {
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

// TestMongoControlPlaneValidatesURLResourceName checks ARM Mongo database and
// collection PUTs validate the name in the URL path, which is the name that gets
// stored, even when properties.resource.id in the body is a valid id.
func TestMongoControlPlaneValidatesURLResourceName(t *testing.T) {
	env := newMongoEnv(t)
	env.createAccount(t, "rg-1", "mongo1", "eastus")

	const acct = "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.DocumentDB/databaseAccounts/mongo1"
	dbPath := func(name string) string { return acct + "/mongodbDatabases/" + url.PathEscape(name) }
	collPath := func(name string) string { return dbPath("appdb") + "/collections/" + url.PathEscape(name) }
	put := func(path, body string) int { return armPutRawTo(t, env.ts, path, body) }
	get := func(path string) int { return armGetRawFrom(t, env.ts, path) }

	long := strings.Repeat("é", 256)

	for _, name := range []string{"a#b", "a?b", `a\b`, "trail ", "a\tb", "a\rb", "a\nb", long} {
		status := put(dbPath(name), `{"properties":{"resource":{"id":"ab"}}}`)
		assert.Equal(t, http.StatusBadRequest, status, "mongo database URL name %q with valid body id", name)
		assert.Equal(t, http.StatusNotFound, get(dbPath(name)), "mongo database %q must not be created", name)
	}

	assert.Equal(t, http.StatusOK, put(dbPath("urldb"), `{"properties":{"resource":{"id":"bodydb"}}}`))
	assert.Equal(t, http.StatusOK, get(dbPath("urldb")))

	env.putDatabase(t, "rg-1", "mongo1", "appdb", nil)

	const collectionBody = `{"properties":{"resource":{"id":"ab"}}}`

	for _, name := range []string{"a#b", "a?b", `a\b`, "trail ", "a\tb", "a\rb", "a\nb", long} {
		status := put(collPath(name), collectionBody)
		assert.Equal(t, http.StatusBadRequest, status, "collection URL name %q with valid body id", name)
		assert.Equal(t, http.StatusNotFound, get(collPath(name)), "collection %q must not be created", name)
	}

	// A valid URL name with a valid body id still succeeds, even if they differ.
	assert.Equal(t, http.StatusOK, put(collPath("urlcoll"), collectionBody))
	assert.Equal(t, http.StatusOK, get(collPath("urlcoll")))

	// Multibyte names within the 255 character limit are accepted.
	for _, n := range []int{128, 255} {
		name := strings.Repeat("é", n)
		assert.Equal(t, http.StatusOK, put(collPath(name), collectionBody), "%d é collection", n)
	}

	// An invalid body id is rejected when the URL name is valid.
	for _, id := range []string{"a#b", "a?b", `a\b`, "a/b", long} {
		encoded, err := json.Marshal(map[string]any{"properties": map[string]any{"resource": map[string]any{"id": id}}})
		require.NoError(t, err)
		body := string(encoded)
		assert.Equal(t, http.StatusBadRequest, put(collPath("okcoll"), body), "collection body id %q", id)
	}

	// An empty or missing body id keeps the existing required-id error.
	for _, body := range []string{`{"properties":{"resource":{"id":""}}}`, `{"properties":null}`, `{}`} {
		assert.Equal(t, http.StatusBadRequest, put(collPath("okcoll"), body), "collection body %s", body)
	}
}
