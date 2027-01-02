package azure

import (
	"context"
	"testing"

	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
)

func TestSQLDiscoveryPreservesDefaultCores(t *testing.T) {
	ctx := context.Background()
	p := New()

	if _, err := p.SQL.CreateCluster(ctx, rdsdriver.ClusterConfig{ID: "srv1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.SQL.CreateDatabase(ctx, rdsdriver.DatabaseConfig{Server: "srv1", Name: "app"}); err != nil {
		t.Fatal(err)
	}

	d := sqlDiscovery{sql: p.SQL.Mock, mysql: p.MySQLFlex.Mock, pg: p.PostgresFlex.Mock}
	resources, err := d.DiscoverDatabases(ctx)
	if err != nil {
		t.Fatal(err)
	}

	for _, r := range resources {
		if r.Type != resourcediscovery.TypeSQLDatabase || r.Name != "app" {
			continue
		}

		props := r.Attrs.Properties
		sku, _ := props["currentSku"].(map[string]any)
		if sku["name"] != "GP_Gen5" || sku["capacity"] != 2 || props["currentServiceObjectiveName"] != "GP_Gen5_2" {
			t.Errorf("unexpected SQL properties: %+v", props)
		}

		return
	}

	t.Fatal("missing app database")
}
