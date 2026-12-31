package kusto_test

import (
	"context"
	stderrors "errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Azure/azure-kusto-go/kusto"
	"github.com/Azure/azure-kusto-go/kusto/data/errors"
	"github.com/Azure/azure-kusto-go/kusto/kql"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/kusto/armkusto"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
)

// hostRewriter sends every request to the test server and keeps the host the
// client asked for in the Host header.
type hostRewriter struct {
	addr string
	next http.RoundTripper
}

func (h hostRewriter) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Host, r.URL.Host = r.URL.Host, h.addr

	return h.next.RoundTrip(r)
}

// clusterClient is a client of https://<host>.kusto.windows.net.
func clusterClient(t *testing.T, ts *httptest.Server, host string) *kusto.Client {
	t.Helper()

	u, err := url.Parse(ts.URL)
	if err != nil {
		t.Fatal(err)
	}

	client, err := kusto.New(
		kusto.NewConnectionStringBuilder("https://"+host+".kusto.windows.net").WitAadUserToken(testUserToken(t)),
		kusto.WithHttpClient(&http.Client{Transport: hostRewriter{addr: u.Host, next: ts.Client().Transport}}))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = client.Close() })

	return client
}

// armDatabase creates a cluster with the database dataDB.
func armDatabase(t *testing.T, ts *httptest.Server, rg, cluster, location string) {
	t.Helper()

	ctx := context.Background()
	ensureRG(t, ts, subID, rg)

	f, err := armkusto.NewClientFactory(subID, sdkconfig.AzureCredential(), clientOpts(ts))
	if err != nil {
		t.Fatal(err)
	}

	cp, err := f.NewClustersClient().BeginCreateOrUpdate(ctx, rg, cluster, armkusto.Cluster{
		Location: to.Ptr(location),
		SKU: &armkusto.AzureSKU{
			Name: to.Ptr(armkusto.AzureSKUNameStandardD11V2), Tier: to.Ptr(armkusto.AzureSKUTierStandard), Capacity: to.Ptr[int32](2),
		},
	}, nil)
	if err != nil {
		t.Fatalf("create cluster %s: %v", cluster, err)
	}

	if _, err := cp.PollUntilDone(ctx, nil); err != nil {
		t.Fatal(err)
	}

	dp, err := f.NewDatabasesClient().BeginCreateOrUpdate(ctx, rg, cluster, dataDB, &armkusto.ReadWriteDatabase{
		Kind: to.Ptr(armkusto.KindReadWrite), Location: to.Ptr(location),
	}, nil)
	if err != nil {
		t.Fatalf("create database: %v", err)
	}

	if _, err := dp.PollUntilDone(ctx, nil); err != nil {
		t.Fatal(err)
	}
}

func mgmt(c *kusto.Client, db, command string, options ...kusto.MgmtOption) error {
	_, err := c.Mgmt(context.Background(), db, kql.New("").AddUnsafe(command), options...)

	return err
}

func assertKustoError(t *testing.T, what string, err error, status int, code string) {
	t.Helper()

	var he *errors.HttpError
	if !stderrors.As(err, &he) || he.StatusCode != status || !strings.Contains(he.Error(), code) {
		t.Fatalf("%s: err = %v, want %d %s", what, err, status, code)
	}
}

// TestKustoTwoClusters uses two clusters at their query hosts: each has its
// own tables, an unknown database or cluster is refused, and deleting a
// cluster takes its tables along.
func TestKustoTwoClusters(t *testing.T) {
	ctx := context.Background()
	ts := newServer(t)

	armDatabase(t, ts, "rg-one", "one", "eastus")
	armDatabase(t, ts, "rg-two", "two", "West US")

	one, two := clusterClient(t, ts, "one.eastus"), clusterClient(t, ts, "two.westus")

	if err := mgmt(one, dataDB, ".create table Events (id:long)"); err != nil {
		t.Fatal(err)
	}

	assertTableListed(t, one, ctx, "Events")
	assertNoTables(t, two, ctx)

	const missing = "BadRequest_EntityNotFound"

	assertKustoError(t, "create in an unknown database", mgmt(one, "nodb", ".create table Events (id:long)"), http.StatusBadRequest, missing)

	_, err := one.Query(ctx, "nodb", kusto.NewStmt("Events"))
	assertKustoError(t, "query an unknown database", err, http.StatusBadRequest, missing)
	assertKustoError(t, "drop a missing table", mgmt(two, dataDB, ".drop table Events"), http.StatusBadRequest, missing)

	nobody := clusterClient(t, ts, "nobody.eastus")
	assertKustoError(t, "unknown cluster", mgmt(nobody, dataDB, ".show tables"), http.StatusNotFound, "EntityNotFound")

	f, err := armkusto.NewClustersClient(subID, sdkconfig.AzureCredential(), clientOpts(ts))
	if err != nil {
		t.Fatal(err)
	}

	p, err := f.BeginDelete(ctx, "rg-one", "one", nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := p.PollUntilDone(ctx, nil); err != nil {
		t.Fatal(err)
	}

	assertKustoError(t, "deleted cluster", mgmt(one, dataDB, ".show tables"), http.StatusNotFound, "EntityNotFound")
	armDatabase(t, ts, "rg-one", "one", "eastus")
	assertNoTables(t, one, ctx)
}

// TestDataPlaneSeparatesRegions checks that same-named clusters in two regions
// keep their own tables, and that the ingestion host of a cluster is that
// cluster.
func TestDataPlaneSeparatesRegions(t *testing.T) {
	ts := newServer(t)
	create := ".create table Events (id:string)"

	armDatabase(t, ts, "rg-east", "adx", "eastus")
	armDatabase(t, ts, "rg-west", "adx", "westus")

	east := clusterClient(t, ts, "adx.eastus")
	if err := mgmt(east, dataDB, create); err != nil {
		t.Fatalf("create in eastus: %v", err)
	}

	err := mgmt(east, dataDB, create, kusto.IngestionEndpoint())
	assertKustoError(t, "create again on the ingestion host", err, http.StatusConflict, "EntityAlreadyExists")

	if err := mgmt(clusterClient(t, ts, "adx.westus"), dataDB, create); err != nil {
		t.Fatalf("create in westus: %v, want a separate table set", err)
	}
}
