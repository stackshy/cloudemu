package cosmosdb_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/data/azcosmos"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/cosmos/armcosmos/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

func requireStatus(t *testing.T, err error, want int) {
	t.Helper()

	var respErr *azcore.ResponseError

	if !errors.As(err, &respErr) {
		t.Errorf("want a ResponseError with status %d, got %v", want, err)
		return
	}

	assert.Equal(t, want, respErr.StatusCode)
}

// TestDataPlaneRejectsInvalidResourceIDs checks database and container create
// on the data plane refuse ids containing /, \, ? or #, tab, CR or LF, ending
// in a space, or longer than 255 characters.
func TestDataPlaneRejectsInvalidResourceIDs(t *testing.T) {
	cloudP := cloudemu.NewAzure()
	ts := httptest.NewTLSServer(azureserver.New(azureserver.Drivers{CosmosDB: cloudP.CosmosDB}))
	t.Cleanup(ts.Close)

	cred, err := azcosmos.NewKeyCredential(fakeKey)
	require.NoError(t, err)

	client, err := azcosmos.NewClientWithKey(ts.URL, cred, &azcosmos.ClientOptions{
		ClientOptions: azcore.ClientOptions{Transport: ts.Client(), Retry: policy.RetryOptions{MaxRetries: -1}},
	})
	require.NoError(t, err)

	ctx := context.Background()
	// The SDK writes ids into its JSON without escaping, so a backslash id is
	// covered with raw requests below instead.
	bad := []string{"a/b", "a?b", "a#b", strings.Repeat("x", 256)}

	for _, id := range bad {
		_, err := client.CreateDatabase(ctx, azcosmos.DatabaseProperties{ID: id}, nil)
		requireStatus(t, err, http.StatusBadRequest)
	}

	_, err = client.CreateDatabase(ctx, azcosmos.DatabaseProperties{ID: "appdb"}, nil)
	require.NoError(t, err)

	// An internal space is fine; only a trailing one is rejected.
	_, err = client.CreateDatabase(ctx, azcosmos.DatabaseProperties{ID: "my db"}, nil)
	require.NoError(t, err)

	db, err := client.NewDatabase("appdb")
	require.NoError(t, err)

	pk := azcosmos.PartitionKeyDefinition{Paths: []string{"/pk"}}

	for _, id := range bad {
		_, err := db.CreateContainer(ctx, azcosmos.ContainerProperties{ID: id, PartitionKeyDefinition: pk}, nil)
		requireStatus(t, err, http.StatusBadRequest)
	}

	_, err = db.CreateContainer(ctx, azcosmos.ContainerProperties{ID: strings.Repeat("x", 255), PartitionKeyDefinition: pk}, nil)
	require.NoError(t, err)

	// The whitespace ids are covered with raw requests too: they are what a
	// raw REST caller (who never sees the SDKs' client-side checks) sends.
	bodies := []string{
		`{"id":"a\\b","partitionKey":{"paths":["/pk"]}}`,
		`{"id":"trail ","partitionKey":{"paths":["/pk"]}}`,
		`{"id":"a\tb","partitionKey":{"paths":["/pk"]}}`,
		`{"id":"a\rb","partitionKey":{"paths":["/pk"]}}`,
		`{"id":"a\nb","partitionKey":{"paths":["/pk"]}}`,
	}

	for _, path := range []string{"/dbs", "/dbs/appdb/colls"} {
		for _, body := range bodies {
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL+path, strings.NewReader(body))
			require.NoError(t, err)
			req.Header.Set("Content-Type", "application/json")

			resp, err := ts.Client().Do(req)
			require.NoError(t, err)
			resp.Body.Close()
			assert.Equal(t, http.StatusBadRequest, resp.StatusCode, path+" "+body)
		}
	}
}

// TestSQLControlPlaneRejectsInvalidResourceIDs checks the ARM sqlDatabases and
// containers PUTs refuse ids with forbidden characters.
func TestSQLControlPlaneRejectsInvalidResourceIDs(t *testing.T) {
	ctx := context.Background()
	env := newSQLEnv(t)
	env.createAccount(t, "rg-1", "cosmos1", "eastus")

	for _, id := range []string{`a\b`, "a?b", "a#b"} {
		_, err := env.sql.BeginCreateUpdateSQLDatabase(ctx, "rg-1", "cosmos1", id,
			armcosmos.SQLDatabaseCreateUpdateParameters{
				Properties: &armcosmos.SQLDatabaseCreateUpdateProperties{
					Resource: &armcosmos.SQLDatabaseResource{ID: to.Ptr(id)},
				},
			}, nil)
		requireStatus(t, err, http.StatusBadRequest)
	}

	env.putDatabase(t, "rg-1", "cosmos1", "appdb", nil)

	for _, id := range []string{`a\b`, "a?b", "a#b"} {
		_, err := env.sql.BeginCreateUpdateSQLContainer(ctx, "rg-1", "cosmos1", "appdb", id,
			armcosmos.SQLContainerCreateUpdateParameters{
				Properties: &armcosmos.SQLContainerCreateUpdateProperties{
					Resource: &armcosmos.SQLContainerResource{
						ID:           to.Ptr(id),
						PartitionKey: &armcosmos.ContainerPartitionKey{Paths: []*string{to.Ptr("/pk")}},
					},
				},
			}, nil)
		requireStatus(t, err, http.StatusBadRequest)
	}
}

// TestDataPlaneMultibyteResourceIDLength checks the 255 character limit counts
// Unicode characters, not UTF-8 bytes, so multibyte ids such as 128 or 255 "é"
// (2 bytes each) are accepted and 256 "é" is rejected.
func TestDataPlaneMultibyteResourceIDLength(t *testing.T) {
	cloudP := cloudemu.NewAzure()
	ts := httptest.NewTLSServer(azureserver.New(azureserver.Drivers{CosmosDB: cloudP.CosmosDB}))
	t.Cleanup(ts.Close)

	cred, err := azcosmos.NewKeyCredential(fakeKey)
	require.NoError(t, err)

	client, err := azcosmos.NewClientWithKey(ts.URL, cred, &azcosmos.ClientOptions{
		ClientOptions: azcore.ClientOptions{Transport: ts.Client(), Retry: policy.RetryOptions{MaxRetries: -1}},
	})
	require.NoError(t, err)

	ctx := context.Background()
	pk := azcosmos.PartitionKeyDefinition{Paths: []string{"/pk"}}

	for _, n := range []int{128, 255} {
		id := strings.Repeat("é", n)
		require.Equal(t, n, utf8.RuneCountInString(id))
		require.Greater(t, len(id), 255, "id should be over 255 UTF-8 bytes")

		_, err := client.CreateDatabase(ctx, azcosmos.DatabaseProperties{ID: id}, nil)
		require.NoError(t, err, "%d é database", n)

		db, err := client.NewDatabase(id)
		require.NoError(t, err)

		_, err = db.CreateContainer(ctx, azcosmos.ContainerProperties{ID: id, PartitionKeyDefinition: pk}, nil)
		require.NoError(t, err, "%d é container", n)
	}

	long := strings.Repeat("é", 256)

	_, err = client.CreateDatabase(ctx, azcosmos.DatabaseProperties{ID: long}, nil)
	requireStatus(t, err, http.StatusBadRequest)

	_, err = client.CreateDatabase(ctx, azcosmos.DatabaseProperties{ID: "appdb"}, nil)
	require.NoError(t, err)

	db, err := client.NewDatabase("appdb")
	require.NoError(t, err)

	_, err = db.CreateContainer(ctx, azcosmos.ContainerProperties{ID: long, PartitionKeyDefinition: pk}, nil)
	requireStatus(t, err, http.StatusBadRequest)
}
