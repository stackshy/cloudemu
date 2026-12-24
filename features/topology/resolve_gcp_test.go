package topology_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/features/topology"
	dnsdriver "github.com/stackshy/cloudemu/v2/services/dns/driver"
)

func TestResolveCloudDNSZoneByDNSName(t *testing.T) {
	ctx := context.Background()
	gcp := cloudemu.NewGCP()

	zone, err := gcp.CloudDNS.CreateZone(ctx, dnsdriver.ZoneConfig{Name: "prod-zone", DNSName: "ex.com."})
	require.NoError(t, err)

	_, err = gcp.CloudDNS.CreateRecord(ctx, dnsdriver.RecordConfig{
		ZoneID: zone.ID, Name: "a.ex.com.", Type: "A", RoutingPolicy: &dnsdriver.RoutingPolicy{
			WRR: &dnsdriver.WRRPolicy{Items: []dnsdriver.WRRItem{{Weight: 1, Rrdatas: []string{"1.1.1.1"}}}},
		},
	})
	require.NoError(t, err)

	got, err := topology.New(gcp.GCE, gcp.VPC, gcp.CloudDNS).Resolve(ctx, "a.ex.com")
	require.NoError(t, err)
	assert.Equal(t, []string{"1.1.1.1"}, got)
}
