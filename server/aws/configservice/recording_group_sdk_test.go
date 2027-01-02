package configservice_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	cfgsdk "github.com/aws/aws-sdk-go-v2/service/configservice"
	cfgtypes "github.com/aws/aws-sdk-go-v2/service/configservice/types"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"
)

func (w *world) putGroup(g *cfgtypes.RecordingGroup) error {
	_, err := w.config.PutConfigurationRecorder(context.Background(), &cfgsdk.PutConfigurationRecorderInput{
		ConfigurationRecorder: &cfgtypes.ConfigurationRecorder{
			Name: aws.String("default"), RoleARN: aws.String("arn:aws:iam::123456789012:role/config"), RecordingGroup: g,
		},
	})

	return err
}

func (w *world) volumes(t *testing.T, deleted bool) []cfgtypes.ResourceIdentifier {
	t.Helper()

	return must(w.config.ListDiscoveredResources(context.Background(), &cfgsdk.ListDiscoveredResourcesInput{
		ResourceType: cfgtypes.ResourceTypeVolume, IncludeDeletedResources: deleted,
	}))(t).ResourceIdentifiers
}

func TestSDKDeletionAfterNarrowingTheGroup(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	w.record(t, nil)

	id := must(w.ec2.CreateVolume(ctx, &ec2.CreateVolumeInput{
		AvailabilityZone: aws.String("us-east-1a"), Size: aws.Int32(1),
	}))(t).VolumeId

	if err := w.putGroup(&cfgtypes.RecordingGroup{
		ResourceTypes: []cfgtypes.ResourceType{cfgtypes.ResourceTypeBucket},
	}); err != nil {
		t.Fatal(err)
	}

	if got := w.volumes(t, false); len(got) != 1 {
		t.Fatalf("existing volume: %+v", got)
	}

	must(w.ec2.DeleteVolume(ctx, &ec2.DeleteVolumeInput{VolumeId: id}))(t)

	if got := w.volumes(t, false); len(got) != 0 {
		t.Fatalf("the deleted volume is listed: %+v", got)
	}

	got := w.volumes(t, true)
	if len(got) != 1 || *got[0].ResourceId != *id || got[0].ResourceDeletionTime == nil {
		t.Fatalf("with deleted resources: %+v", got)
	}

	past := must(w.config.GetResourceConfigHistory(ctx, &cfgsdk.GetResourceConfigHistoryInput{
		ResourceType: cfgtypes.ResourceTypeVolume, ResourceId: id,
	}))(t).ConfigurationItems
	if past[0].ConfigurationItemStatus != cfgtypes.ConfigurationItemStatusResourceDeletedNotRecorded {
		t.Fatalf("status %s", past[0].ConfigurationItemStatus)
	}

	must(w.config.PutConfigRule(ctx, managedRule("inuse", "EC2_VOLUME_INUSE_CHECK")))(t)

	if c := w.compliance(t, "inuse"); c != cfgtypes.ComplianceTypeInsufficientData {
		t.Fatalf("the deleted volume is evaluated: %s", c)
	}
}

func TestSDKInvalidRecordingGroups(t *testing.T) {
	w := newWorld(t)
	bucket := []cfgtypes.ResourceType{cfgtypes.ResourceTypeBucket}

	for _, g := range []*cfgtypes.RecordingGroup{
		{AllSupported: true, ResourceTypes: bucket},
		{
			RecordingStrategy:        &cfgtypes.RecordingStrategy{UseOnly: cfgtypes.RecordingStrategyTypeInclusionByResourceTypes},
			ExclusionByResourceTypes: &cfgtypes.ExclusionByResourceTypes{ResourceTypes: bucket},
		},
		{RecordingStrategy: &cfgtypes.RecordingStrategy{UseOnly: "BOGUS"}, ResourceTypes: bucket},
	} {
		var want *cfgtypes.InvalidRecordingGroupException
		if err := w.putGroup(g); !errors.As(err, &want) || strings.Contains(want.ErrorMessage(), "InvalidArgument") {
			t.Errorf("%+v: %v", g, err)
		}
	}

	// What Describe returns can be put back.
	for _, g := range []*cfgtypes.RecordingGroup{
		{AllSupported: true, IncludeGlobalResourceTypes: true},
		{ResourceTypes: bucket},
		{
			RecordingStrategy:        &cfgtypes.RecordingStrategy{UseOnly: cfgtypes.RecordingStrategyTypeExclusionByResourceTypes},
			ExclusionByResourceTypes: &cfgtypes.ExclusionByResourceTypes{ResourceTypes: bucket},
		},
	} {
		if err := w.putGroup(g); err != nil {
			t.Fatal(err)
		}

		recs := must(w.config.DescribeConfigurationRecorders(context.Background(),
			&cfgsdk.DescribeConfigurationRecordersInput{}))(t).ConfigurationRecorders
		if err := w.putGroup(recs[0].RecordingGroup); err != nil {
			t.Errorf("putting back %+v: %v", recs[0].RecordingGroup, err)
		}
	}
}

func TestSDKPackStatusAfterDelete(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)

	out, err := w.config.DescribeConformancePackStatus(ctx, &cfgsdk.DescribeConformancePackStatusInput{
		ConformancePackNames: []string{"gone"},
	})
	if err != nil || len(out.ConformancePackStatusDetails) != 0 {
		t.Errorf("status of an unknown pack: %+v %v", out, err)
	}

	_, err = w.config.DescribeConformancePacks(ctx, &cfgsdk.DescribeConformancePacksInput{
		ConformancePackNames: []string{"gone"},
	})
	wantCode(t, err, "NoSuchConformancePackException")
}

func TestSDKMissingBucket(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	w.record(t, nil)

	_, err := w.config.PutDeliveryChannel(ctx, &cfgsdk.PutDeliveryChannelInput{DeliveryChannel: &cfgtypes.DeliveryChannel{
		Name: aws.String("default"), S3BucketName: aws.String("nowhere"),
	}})
	wantCode(t, err, "NoSuchBucketException")

	must(w.s3.DeleteBucket(ctx, &s3.DeleteBucketInput{Bucket: aws.String("cfg-logs")}))(t)
	must(w.config.DeliverConfigSnapshot(ctx, &cfgsdk.DeliverConfigSnapshotInput{DeliveryChannelName: aws.String("default")}))(t)

	st := must(w.config.DescribeDeliveryChannelStatus(ctx, &cfgsdk.DescribeDeliveryChannelStatusInput{}))(t)
	if d := st.DeliveryChannelsStatus[0].ConfigSnapshotDeliveryInfo; aws.ToString(d.LastErrorCode) != "NoSuchBucket" {
		t.Errorf("error code %s", aws.ToString(d.LastErrorCode))
	}
}

func TestSDKTemplateErrorHasNoInternalCode(t *testing.T) {
	_, err := newWorld(t).config.PutConformancePack(context.Background(), &cfgsdk.PutConformancePackInput{
		ConformancePackName: aws.String("p"), TemplateBody: aws.String(`{"Resources": {"R": {"Properties": {}}}}`),
	})

	var apiErr smithy.APIError
	if !errors.As(err, &apiErr) || apiErr.ErrorCode() != "ConformancePackTemplateValidationException" ||
		strings.Contains(apiErr.ErrorMessage(), "InvalidArgument") {
		t.Fatalf("%v", err)
	}
}
