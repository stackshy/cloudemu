package ec2_test

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	awsec2 "github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/persist/persisttest"
	awsprovider "github.com/stackshy/cloudemu/v2/providers/aws"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

func ec2ClientFor(t *testing.T, p *awsprovider.Provider) *awsec2.Client {
	t.Helper()

	ts := httptest.NewServer(awsserver.New(awsserver.DriversFrom(p)))
	t.Cleanup(ts.Close)

	cfg, err := awsconfig.LoadDefaultConfig(context.Background(),
		awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test", "")),
	)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}

	cfg.BaseEndpoint = aws.String(ts.URL)

	return awsec2.NewFromConfig(cfg)
}

// TestReservedInstanceSurvivesProviderRestore purchases and modifies a
// reservation, restores the provider into a fresh one the way a --persist
// restart does, and reads both the reservation and the modification back.
func TestReservedInstanceSurvivesProviderRestore(t *testing.T) {
	ctx := context.Background()
	src := cloudemu.NewAWS()
	c := ec2ClientFor(t, src)

	bought, err := c.PurchaseReservedInstancesOffering(ctx, &awsec2.PurchaseReservedInstancesOfferingInput{
		ReservedInstancesOfferingId: aws.String("649fd0c8-1yr-std-noupfront"), InstanceCount: aws.Int32(2),
	})
	if err != nil {
		t.Fatalf("purchase: %v", err)
	}

	sourceID := aws.ToString(bought.ReservedInstancesId)

	mod, err := c.ModifyReservedInstances(ctx, &awsec2.ModifyReservedInstancesInput{
		ReservedInstancesIds: []string{sourceID}, ClientToken: aws.String("rt-mod"),
		TargetConfigurations: []ec2types.ReservedInstancesConfiguration{{InstanceCount: aws.Int32(2), InstanceType: ec2types.InstanceTypeT3Large}},
	})
	if err != nil {
		t.Fatalf("modify: %v", err)
	}

	srcServices, err := src.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	snap, err := persisttest.Save(ctx, srcServices, persist.Options{})
	if err != nil {
		t.Fatalf("export: %v", err)
	}

	dst := cloudemu.NewAWS()
	dstServices, err := dst.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	if err := persisttest.Load(ctx, dstServices, snap); err != nil {
		t.Fatalf("restore: %v", err)
	}

	r := ec2ClientFor(t, dst)

	desc, err := r.DescribeReservedInstances(ctx, &awsec2.DescribeReservedInstancesInput{ReservedInstancesIds: []string{sourceID}})
	if err != nil || len(desc.ReservedInstances) != 1 || desc.ReservedInstances[0].State != ec2types.ReservedInstanceStateRetired {
		t.Fatalf("source reservation after restore = %+v, err %v, want one retired", desc, err)
	}

	mods, err := r.DescribeReservedInstancesModifications(ctx, &awsec2.DescribeReservedInstancesModificationsInput{
		ReservedInstancesModificationIds: []string{aws.ToString(mod.ReservedInstancesModificationId)},
	})
	if err != nil || len(mods.ReservedInstancesModifications) != 1 {
		t.Fatalf("modification after restore = %+v, err %v", mods, err)
	}

	again, err := r.ModifyReservedInstances(ctx, &awsec2.ModifyReservedInstancesInput{
		ReservedInstancesIds: []string{sourceID}, ClientToken: aws.String("rt-mod"),
		TargetConfigurations: []ec2types.ReservedInstancesConfiguration{{InstanceCount: aws.Int32(2)}},
	})
	if err != nil || aws.ToString(again.ReservedInstancesModificationId) != aws.ToString(mod.ReservedInstancesModificationId) {
		t.Fatalf("repeated client token after restore = %v, err %v", aws.ToString(again.ReservedInstancesModificationId), err)
	}
}
