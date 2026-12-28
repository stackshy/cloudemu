package azure

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/data/azcosmos"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
)

const (
	cosmosTestPath = "/providers/Microsoft.DocumentDB/databaseAccounts/keyedcosmos"
	cosmosTestAPI  = "2024-05-15"
)

// setHeaders is a pipeline policy that sends a header the SDK would not.
type setHeaders map[string]string

func (h setHeaders) Do(req *policy.Request) (*http.Response, error) {
	for name, value := range h {
		req.Raw().Header.Set(name, value)
	}

	return req.Next()
}

func (e *dataPlaneAuthEnv) cosmosAccount(properties string) (primary, readOnly string) {
	e.t.Helper()

	e.arm(http.MethodPut, cosmosTestPath, cosmosTestAPI, `{"location":"eastus","properties":{"databaseAccountOfferType":"Standard",`+
		`"locations":[{"locationName":"eastus"}]`+properties+`}}`)
	keys := e.arm(http.MethodPost, cosmosTestPath+"/listKeys", cosmosTestAPI, "")

	primary, _ = keys["primaryMasterKey"].(string)
	readOnly, _ = keys["primaryReadonlyMasterKey"].(string)

	return primary, readOnly
}

func (e *dataPlaneAuthEnv) cosmosOptions(header setHeaders) *azcosmos.ClientOptions {
	opts := sdkconfig.AzureClientOptions(e.srv.URL, e.srv.Client()).ClientOptions
	opts.Retry = policy.RetryOptions{MaxRetries: -1}
	opts.PerRetryPolicies = []policy.Policy{header}

	return &azcosmos.ClientOptions{ClientOptions: opts}
}

func (e *dataPlaneAuthEnv) cosmos(key string, header setHeaders) *azcosmos.Client {
	e.t.Helper()

	cred, err := azcosmos.NewKeyCredential(key)
	if err != nil {
		e.t.Fatal(err)
	}

	c, err := azcosmos.NewClientWithKey(e.srv.URL+"/keyedcosmos/", cred, e.cosmosOptions(header))
	if err != nil {
		e.t.Fatal(err)
	}

	return c
}

func cosmosItems(t *testing.T, c *azcosmos.Client) *azcosmos.ContainerClient {
	t.Helper()

	items, err := c.NewContainer("db", "items")
	if err != nil {
		t.Fatal(err)
	}

	return items
}

// cosmosFixture creates database db with container items and item a.
func cosmosFixture(t *testing.T, c *azcosmos.Client) {
	t.Helper()

	ctx := context.Background()

	if _, err := c.CreateDatabase(ctx, azcosmos.DatabaseProperties{ID: "db"}, nil); err != nil {
		t.Fatalf("CreateDatabase: %v", err)
	}

	db, err := c.NewDatabase("db")
	if err != nil {
		t.Fatal(err)
	}

	if _, err := db.CreateContainer(ctx, cosmosContainer("items"), nil); err != nil {
		t.Fatalf("CreateContainer: %v", err)
	}

	if _, err := cosmosItems(t, c).CreateItem(ctx, azcosmos.NewPartitionKeyString("p"), []byte(`{"id":"a","pk":"p"}`), nil); err != nil {
		t.Fatalf("CreateItem: %v", err)
	}
}

func cosmosContainer(id string) azcosmos.ContainerProperties {
	return azcosmos.ContainerProperties{ID: id, PartitionKeyDefinition: azcosmos.PartitionKeyDefinition{Paths: []string{"/pk"}}}
}

// TestCosmosReadOnlyKeyOnlyReads: no header turns a write into a read, and the
// queries of the SDK are reads.
func TestCosmosReadOnlyKeyOnlyReads(t *testing.T) {
	ctx := context.Background()
	e := newDataPlaneAuthEnv(t, true)
	primary, readOnly := e.cosmosAccount("")
	cosmosFixture(t, e.cosmos(primary, nil))

	pk := azcosmos.NewPartitionKeyString("p")
	createItem := func(c *azcosmos.Client) error {
		_, err := cosmosItems(t, c).CreateItem(ctx, pk, []byte(`{"id":"b","pk":"p"}`), nil)
		return err
	}
	deleteItem := func(c *azcosmos.Client) error {
		_, err := cosmosItems(t, c).DeleteItem(ctx, pk, "a", nil)
		return err
	}
	deleteDatabase := func(c *azcosmos.Client) error {
		db, err := c.NewDatabase("db")
		if err != nil {
			return err
		}

		_, err = db.Delete(ctx, nil)

		return err
	}

	const isQuery, contentType = "X-Ms-Documentdb-Isquery", "Content-Type"

	for _, tc := range []struct {
		name   string
		header setHeaders
		write  func(*azcosmos.Client) error
	}{
		{"create item", nil, createItem},
		{"create item, isquery False", setHeaders{isQuery: "False"}, createItem},
		{"delete item, isquery True", setHeaders{isQuery: "True"}, deleteItem},
		{"delete database, query content type", setHeaders{contentType: "application/query+json"}, deleteDatabase},
	} {
		if got := sdkStatus(tc.write(e.cosmos(readOnly, tc.header))); got != http.StatusForbidden {
			t.Errorf("%s: status = %d, want 403", tc.name, got)
		}
	}

	reader := e.cosmos(readOnly, nil)

	if _, err := cosmosItems(t, reader).ReadItem(ctx, pk, "a", nil); err != nil {
		t.Errorf("ReadItem: %v", err)
	}

	page, err := cosmosItems(t, reader).NewQueryItemsPager("SELECT * FROM c", pk, nil).NextPage(ctx)
	if err != nil || len(page.Items) != 1 {
		t.Errorf("query items = %d items, %v, want 1", len(page.Items), err)
	}

	databases, err := reader.NewQueryDatabasesPager("SELECT * FROM c", nil).NextPage(ctx)
	if err != nil || len(databases.Databases) != 1 {
		t.Errorf("query databases = %d databases, %v, want 1", len(databases.Databases), err)
	}
}

// TestCosmosContainerQuery: a query of the containers lists them and creates
// none, also when its body looks like a container.
func TestCosmosContainerQuery(t *testing.T) {
	ctx := context.Background()
	e := newDataPlaneAuthEnv(t, true)
	primary, readOnly := e.cosmosAccount("")
	cosmosFixture(t, e.cosmos(primary, nil))

	containers := func(header setHeaders) *azcosmos.DatabaseClient {
		db, err := e.cosmos(readOnly, header).NewDatabase("db")
		if err != nil {
			t.Fatal(err)
		}

		return db
	}

	_, _ = containers(setHeaders{"X-Ms-Documentdb-Isquery": "True"}).CreateContainer(ctx, cosmosContainer("smuggled"), nil)

	page, err := containers(nil).NewQueryContainersPager("SELECT * FROM c", nil).NextPage(ctx)
	if err != nil {
		t.Fatalf("query containers: %v", err)
	}

	if len(page.Containers) != 1 || page.Containers[0].ID != "items" {
		t.Errorf("containers = %+v, want items only", page.Containers)
	}
}

// TestCosmosDisableLocalAuth: an account with disableLocalAuth refuses its keys
// and takes an Entra token, until the property is off again.
func TestCosmosDisableLocalAuth(t *testing.T) {
	ctx := context.Background()
	create := func(c *azcosmos.Client, id string) error {
		_, err := c.CreateDatabase(ctx, azcosmos.DatabaseProperties{ID: id}, nil)
		return err
	}

	e := newDataPlaneAuthEnv(t, true)
	primary, _ := e.cosmosAccount(`,"disableLocalAuth":true`)

	// azcosmos does not wrap the error of its first call.
	err := create(e.cosmos(primary, nil), "db")
	if err == nil || !strings.Contains(err.Error(), "RESPONSE 401") || !strings.Contains(err.Error(), "Local Authorization is disabled") {
		t.Errorf("key of an account without local auth: %v, want 401", err)
	}

	entra, err := azcosmos.NewClient(e.srv.URL+"/keyedcosmos/", sdkconfig.AzureTokenCredential(e.token(cosmosAudience)),
		e.cosmosOptions(nil))
	if err != nil {
		t.Fatal(err)
	}

	if err := create(entra, "db"); err != nil {
		t.Errorf("Entra token: %v", err)
	}

	e.arm(http.MethodPatch, cosmosTestPath, cosmosTestAPI, `{"tags":{"a":"b"}}`)

	if got := e.localAuthDisabled(cosmosTestPath, cosmosTestAPI); got != true {
		t.Errorf("disableLocalAuth after an unrelated PATCH = %v, want true", got)
	}

	e.arm(http.MethodPatch, cosmosTestPath, cosmosTestAPI, `{"properties":{"disableLocalAuth":false}}`)

	if err := create(e.cosmos(primary, nil), "db2"); err != nil {
		t.Errorf("key after local auth is back: %v", err)
	}

	open := newDataPlaneAuthEnv(t, false)
	primary, _ = open.cosmosAccount(`,"disableLocalAuth":true`)

	if err := create(open.cosmos(primary, nil), "db"); err != nil {
		t.Errorf("without EnforceAuth: %v", err)
	}
}

// localAuthDisabled reads properties.disableLocalAuth of the resource at path.
func (e *dataPlaneAuthEnv) localAuthDisabled(path, version string) any {
	e.t.Helper()

	props, _ := e.arm(http.MethodGet, path, version, "")["properties"].(map[string]any)

	return props["disableLocalAuth"]
}
