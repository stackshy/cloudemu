package opensearch

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/services/opensearch/driver"
)

// A request that found a domain before it was deleted does not reach the new
// domain of the same name.
func TestClusterOfARecreatedDomain(t *testing.T) {
	m := New(config.NewOptions())
	ctx := context.Background()
	in := driver.CreateDomainInput{DomainName: "dom"}

	if _, err := m.CreateDomain(ctx, in); err != nil {
		t.Fatal(err)
	}

	old, err := m.getDomain("dom")
	if err != nil {
		t.Fatal(err)
	}

	if _, err := m.clusterOf(old); err != nil {
		t.Fatalf("cluster of a stored domain: %v", err)
	}

	if _, err := m.DeleteDomain(ctx, "dom"); err != nil {
		t.Fatal(err)
	}

	if _, err := m.CreateDomain(ctx, in); err != nil {
		t.Fatal(err)
	}

	if c, err := m.clusterOf(old); err == nil {
		t.Fatalf("the deleted domain got the cluster %+v of the new one", c)
	}
}
