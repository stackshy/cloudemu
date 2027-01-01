package postgresflex_test

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	pgv4 "github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/postgresql/armpostgresqlflexibleservers/v4"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
)

const adminOID = "11111111-2222-3333-4444-555555555555"

func newV4Factory(t *testing.T) *pgv4.ClientFactory {
	t.Helper()

	cf, err := pgv4.NewClientFactory(subID, sdkconfig.AzureCredential(), newClientOpts(t))
	if err != nil {
		t.Fatal(err)
	}

	return cf
}

// done waits for a long-running operation.
func done[T any](t *testing.T, p *runtime.Poller[T], err error) T {
	t.Helper()

	if err != nil {
		t.Fatal(err)
	}

	out, err := p.PollUntilDone(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}

	return out
}

func wantARMError(t *testing.T, what string, err error, status int, code string) {
	t.Helper()

	var re *azcore.ResponseError
	if !errors.As(err, &re) || re.StatusCode != status || re.ErrorCode != code {
		t.Errorf("%s = %v, want %d %s", what, err, status, code)
	}
}

func putServer(t *testing.T, cf *pgv4.ClientFactory, rg, name string) {
	t.Helper()

	p, err := cf.NewServersClient().BeginCreate(context.Background(), rg, name, pgv4.Server{
		Location: to.Ptr("eastus"),
		SKU:      &pgv4.SKU{Name: to.Ptr("Standard_D4ds_v5"), Tier: to.Ptr(pgv4.SKUTierGeneralPurpose)},
		Properties: &pgv4.ServerProperties{
			Version: to.Ptr(pgv4.ServerVersionSixteen), AdministratorLogin: to.Ptr("pgadmin"),
		},
	}, nil)
	done(t, p, err)
}

func TestSDKAdministrators(t *testing.T) {
	ctx := context.Background()
	cf := newV4Factory(t)
	putServer(t, cf, "rg-team-a", "srv")

	admins := cf.NewAdministratorsClient()
	body := pgv4.ActiveDirectoryAdministratorAdd{Properties: &pgv4.AdministratorPropertiesForAdd{
		PrincipalName: to.Ptr("dba"), PrincipalType: to.Ptr(pgv4.PrincipalTypeGroup), TenantID: to.Ptr("t-1"),
	}}

	p, err := admins.BeginCreate(ctx, "rg-team-a", "srv", adminOID, body, nil)
	done(t, p, err)

	got, err := admins.Get(ctx, "rg-team-a", "srv", adminOID, nil)
	if err != nil {
		t.Fatal(err)
	}

	pr := got.Properties
	if *got.Name != "dba" || *pr.ObjectID != adminOID || *pr.PrincipalType != pgv4.PrincipalTypeGroup || *pr.TenantID != "t-1" {
		t.Errorf("administrator = %+v, %+v", *got.Name, pr)
	}

	page, err := admins.NewListByServerPager("rg-team-a", "srv", nil).NextPage(ctx)
	if err != nil || len(page.Value) != 1 {
		t.Errorf("list = %d items, %v", len(page.Value), err)
	}

	_, err = admins.Get(ctx, "rg-team-b", "srv", adminOID, nil)
	wantARMError(t, "get from another group", err, http.StatusNotFound, "ResourceNotFound")

	_, err = admins.BeginCreate(ctx, "rg-team-a", "srv", adminOID, pgv4.ActiveDirectoryAdministratorAdd{
		Properties: &pgv4.AdministratorPropertiesForAdd{}}, nil)
	wantARMError(t, "no principal name", err, http.StatusBadRequest, "InvalidParameterValue")

	for range 2 { // the second one answers 204
		d, err := admins.BeginDelete(ctx, "rg-team-a", "srv", adminOID, nil)
		done(t, d, err)
	}

	_, err = admins.Get(ctx, "rg-team-a", "srv", adminOID, nil)
	wantARMError(t, "get after delete", err, http.StatusNotFound, "ResourceNotFound")
}

func TestSDKVirtualEndpoints(t *testing.T) {
	ctx := context.Background()
	cf := newV4Factory(t)
	putServer(t, cf, "rg-team-a", "main")
	putReplica(t, cf, "rg-team-a", "replica", "rg-team-a", "main")

	eps := cf.NewVirtualEndpointsClient()
	props := &pgv4.VirtualEndpointResourceProperties{
		EndpointType: to.Ptr(pgv4.VirtualEndpointTypeReadWrite), Members: []*string{to.Ptr("replica")},
	}

	p, err := eps.BeginCreate(ctx, "rg-team-a", "main", "ve-1", pgv4.VirtualEndpointResource{Properties: props}, nil)
	done(t, p, err)

	got, err := eps.Get(ctx, "rg-team-a", "main", "ve-1", nil)
	if err != nil {
		t.Fatal(err)
	}

	members, hosts := deref(got.Properties.Members), deref(got.Properties.VirtualEndpoints)
	if !slices.Equal(members, []string{"main", "replica"}) {
		t.Errorf("members = %v, want the primary, then the replica", members)
	}

	if !slices.Equal(hosts, []string{"ve-1.reader.postgres.database.azure.com", "ve-1.writer.postgres.database.azure.com"}) {
		t.Errorf("virtualEndpoints = %v", hosts)
	}

	u, err := eps.BeginUpdate(ctx, "rg-team-a", "main", "ve-1", pgv4.VirtualEndpointResourceForPatch{
		Properties: &pgv4.VirtualEndpointResourceProperties{Members: []*string{to.Ptr("main")}}}, nil)
	done(t, u, err)

	page, err := eps.NewListByServerPager("rg-team-a", "main", nil).NextPage(ctx)
	if err != nil || len(page.Value) != 1 || !slices.Equal(deref(page.Value[0].Properties.Members), []string{"main"}) {
		t.Errorf("list after update = %+v, %v", page.Value, err)
	}

	props.Members = []*string{to.Ptr("nobody")}
	_, err = eps.BeginCreate(ctx, "rg-team-a", "main", "ve-1", pgv4.VirtualEndpointResource{Properties: props}, nil)
	wantARMError(t, "unknown member", err, http.StatusBadRequest, "InvalidParameterValue")

	d, err := eps.BeginDelete(ctx, "rg-team-a", "main", "ve-1", nil)
	done(t, d, err)

	_, err = eps.Get(ctx, "rg-team-a", "main", "ve-1", nil)
	wantARMError(t, "get after delete", err, http.StatusNotFound, "ResourceNotFound")
}

func deref(in []*string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		out = append(out, *s)
	}

	return out
}

func TestSDKConfigurationTypes(t *testing.T) {
	ctx := context.Background()
	cf := newV4Factory(t)
	putServer(t, cf, "rg-team-a", "srv")

	confs := cf.NewConfigurationsClient()

	set := func(name, value string) error {
		p, err := confs.BeginPut(ctx, "rg-team-a", "srv", name, pgv4.Configuration{
			Properties: &pgv4.ConfigurationProperties{Value: &value, Source: to.Ptr("user-override")}}, nil)
		if err != nil {
			return err
		}

		_, err = p.PollUntilDone(ctx, nil)

		return err
	}

	for name, value := range map[string]string{"max_connections": "abc", "autovacuum": "perhaps", "wal_level": "x", "ssl": "off"} {
		wantARMError(t, name, set(name, value), http.StatusBadRequest, "InvalidParameterValue")
	}

	if err := set("max_connections", "300"); err != nil {
		t.Fatal(err)
	}

	got, err := confs.Get(ctx, "rg-team-a", "srv", "max_connections", nil)
	if err != nil {
		t.Fatal(err)
	}

	p := got.Properties
	if *p.Value != "300" || *p.DefaultValue != "1718" || *p.AllowedValues != "25-5000" ||
		*p.DataType != pgv4.ConfigurationDataTypeInteger || *p.IsDynamicConfig || *p.IsReadOnly || !*p.IsConfigPendingRestart {
		t.Errorf("max_connections = %s", mustJSON(t, p))
	}

	r, err := cf.NewServersClient().BeginRestart(ctx, "rg-team-a", "srv", nil)
	done(t, r, err)

	if got, err = confs.Get(ctx, "rg-team-a", "srv", "max_connections", nil); err != nil || *got.Properties.IsConfigPendingRestart {
		t.Errorf("still pending after a restart: %v", err)
	}

	// azure.extensions is empty by default, and stays a value on the wire.
	if got, err = confs.Get(ctx, "rg-team-a", "srv", "azure.extensions", nil); err != nil || got.Properties.Value == nil {
		t.Errorf("azure.extensions = %+v, %v", got.Properties, err)
	}
}

func mustJSON(t *testing.T, p *pgv4.ConfigurationProperties) string {
	t.Helper()

	b, err := p.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}

	return string(b)
}

func TestSDKServerNameIsGlobal(t *testing.T) {
	ctx := context.Background()
	cf := newV4Factory(t)
	putServer(t, cf, "rg-team-a", "srv")

	_, err := cf.NewServersClient().BeginCreate(ctx, "rg-team-b", "srv", pgv4.Server{Location: to.Ptr("eastus")}, nil)
	wantARMError(t, "create in another group", err, http.StatusConflict, "ServerNameAlreadyExists")

	for name, want := range map[string]bool{"free": true, "srv": false, "Bad_Name": false} {
		req := pgv4.CheckNameAvailabilityRequest{Name: to.Ptr(name), Type: to.Ptr("Microsoft.DBforPostgreSQL/flexibleServers")}

		res, err := cf.NewCheckNameAvailabilityClient().Execute(ctx, req, nil)
		if err != nil || *res.NameAvailable != want {
			t.Errorf("%s: %+v, %v, want %v", name, res.NameAvailability, err, want)
		}

		loc, err := cf.NewCheckNameAvailabilityWithLocationClient().Execute(ctx, "eastus", req, nil)
		if err != nil || *loc.NameAvailable != want {
			t.Errorf("%s in eastus: %+v, %v, want %v", name, loc.NameAvailability, err, want)
		}
	}
}
