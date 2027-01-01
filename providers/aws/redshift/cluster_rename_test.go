package redshift

import (
	"context"
	"testing"

	rdbdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

func TestRenameClusterUpdatesEventSourcesAndTags(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	if _, err := m.CreateCluster(ctx, rdbdriver.ClusterConfig{
		ID: "before", NodeType: "dc2.large", Tags: map[string]string{"k": "v"},
	}); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	if _, err := m.CreateEventSubscription(ctx, rdbdriver.RedshiftEventSubscriptionConfig{
		Name: "sub", SnsTopicARN: "arn:aws:sns:us-east-1:123456789012:t", SourceType: sourceCluster, SourceIDs: []string{"before"},
	}); err != nil {
		t.Fatalf("CreateEventSubscription: %v", err)
	}

	renamed, err := m.ModifyCluster(ctx, "before", rdbdriver.ModifyInstanceInput{NewClusterID: "after"})
	if err != nil {
		t.Fatalf("rename: %v", err)
	}

	if renamed.ID != "after" || renamed.Tags["k"] != "v" {
		t.Fatalf("renamed = %+v", renamed)
	}

	subs, err := m.DescribeEventSubscriptions(ctx, "sub")
	if err != nil || len(subs) != 1 || len(subs[0].SourceIDs) != 1 || subs[0].SourceIDs[0] != "after" {
		t.Fatalf("subscription sources = %+v, %v; want [after]", subs, err)
	}

	if _, ok := m.tagsByARN[clusterARN(m.opts.Region, m.opts.AccountID, "before")]; ok {
		t.Fatal("tags left under the old ARN")
	}
}
