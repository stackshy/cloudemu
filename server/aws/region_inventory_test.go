package aws_test

import (
	"context"
	"sort"
	"testing"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	awsprovider "github.com/stackshy/cloudemu/v2/providers/aws"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
)

// TestAggregatingInventoryListsQueuesInEveryRegion: a caller in one region sees
// the queues of every live region, not only its own.
func TestAggregatingInventoryListsQueuesInEveryRegion(t *testing.T) {
	ctx := context.Background()
	base := cloudemu.NewAWS()
	other := awsprovider.NewRegional(base.Globals(), config.WithRegion("eu-west-1"))

	if _, err := base.SQS.CreateQueue(ctx, mqdriver.QueueConfig{Name: "home"}); err != nil {
		t.Fatalf("CreateQueue home: %v", err)
	}

	if _, err := other.SQS.CreateQueue(ctx, mqdriver.QueueConfig{Name: "away"}); err != nil {
		t.Fatalf("CreateQueue away: %v", err)
	}

	inv := awsserver.NewAggregatingInventory(func() []*resourcediscovery.Engine {
		return []*resourcediscovery.Engine{base.ResourceDiscovery, other.ResourceDiscovery}
	})

	all, err := inv.ListAll(ctx)
	if err != nil {
		t.Fatalf("ListAll: %v", err)
	}

	listed, err := inv.List(ctx, resourcediscovery.Query{})
	if err != nil {
		t.Fatalf("List: %v", err)
	}

	for name, rs := range map[string][]resourcediscovery.Resource{"ListAll": all, "List": listed} {
		if got := queueNames(rs); len(got) != 2 || got[0] != "away" || got[1] != "home" {
			t.Errorf("%s queues = %v, want [away home]", name, got)
		}
	}
}

func queueNames(rs []resourcediscovery.Resource) []string {
	var names []string

	for i := range rs {
		if rs[i].Type == resourcediscovery.TypeQueue {
			names = append(names, rs[i].ID)
		}
	}

	sort.Strings(names)

	return names
}
