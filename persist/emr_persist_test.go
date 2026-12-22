package persist_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	awsemr "github.com/aws/aws-sdk-go-v2/service/emr"
	emrtypes "github.com/aws/aws-sdk-go-v2/service/emr/types"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/persist"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

func emrSDKClient(t *testing.T, url string) *awsemr.Client {
	t.Helper()

	cfg, err := awsconfig.LoadDefaultConfig(context.Background(),
		awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test", "")),
	)
	if err != nil {
		t.Fatalf("aws config: %v", err)
	}

	return awsemr.NewFromConfig(cfg, func(o *awsemr.Options) {
		o.BaseEndpoint = aws.String(url)
	})
}

func TestEMRStateSurvivesPersist(t *testing.T) {
	ctx := context.Background()

	src := cloudemu.NewAWS()
	if _, ok := src.SnapshotServices()["emr"]; !ok {
		t.Fatal("src.SnapshotServices() missing key \"emr\"")
	}

	srcTS := httptest.NewServer(awsserver.NewFromProvider(src))
	t.Cleanup(srcTS.Close)
	srcClient := emrSDKClient(t, srcTS.URL)

	if _, err := srcClient.CreateSecurityConfiguration(ctx, &awsemr.CreateSecurityConfigurationInput{
		Name:                  aws.String("persist-sec"),
		SecurityConfiguration: aws.String(`{"EncryptionConfiguration":{}}`),
	}); err != nil {
		t.Fatalf("CreateSecurityConfiguration: %v", err)
	}

	runOut, err := srcClient.RunJobFlow(ctx, &awsemr.RunJobFlowInput{
		Name:                  aws.String("persist-cluster"),
		ReleaseLabel:          aws.String("emr-6.15.0"),
		SecurityConfiguration: aws.String("persist-sec"),
		AutoTerminationPolicy: &emrtypes.AutoTerminationPolicy{IdleTimeout: aws.Int64(900)},
		Instances: &emrtypes.JobFlowInstancesConfig{
			InstanceCount:               aws.Int32(2),
			MasterInstanceType:          aws.String("m5.xlarge"),
			KeepJobFlowAliveWhenNoSteps: aws.Bool(true),
		},
		Tags: []emrtypes.Tag{{Key: aws.String("team"), Value: aws.String("data")}},
		Steps: []emrtypes.StepConfig{{
			Name: aws.String("step-1"),
			HadoopJarStep: &emrtypes.HadoopJarStepConfig{
				Jar: aws.String("command-runner.jar"),
			},
		}},
	})
	if err != nil {
		t.Fatalf("RunJobFlow: %v", err)
	}

	clusterID := aws.ToString(runOut.JobFlowId)

	snap, err := persist.ExportAll(ctx, map[string]persist.Services{"aws": src.SnapshotServices()}, persist.Options{})
	if err != nil {
		t.Fatalf("ExportAll: %v", err)
	}

	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}

	var decoded persist.Snapshot
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal snapshot: %v", err)
	}

	dst := cloudemu.NewAWS()
	if err := persist.RestoreAll(ctx, &decoded, map[string]persist.Services{"aws": dst.SnapshotServices()}); err != nil {
		t.Fatalf("RestoreAll: %v", err)
	}

	dstTS := httptest.NewServer(awsserver.NewFromProvider(dst))
	t.Cleanup(dstTS.Close)
	dstClient := emrSDKClient(t, dstTS.URL)

	desc, err := dstClient.DescribeCluster(ctx, &awsemr.DescribeClusterInput{ClusterId: aws.String(clusterID)})
	if err != nil {
		t.Fatalf("DescribeCluster after restore: %v", err)
	}
	if aws.ToString(desc.Cluster.Name) != "persist-cluster" || len(desc.Cluster.Tags) != 1 || aws.ToString(desc.Cluster.Tags[0].Value) != "data" {
		t.Fatalf("restored cluster = %+v", desc.Cluster)
	}

	steps, err := dstClient.ListSteps(ctx, &awsemr.ListStepsInput{ClusterId: aws.String(clusterID)})
	if err != nil || len(steps.Steps) != 1 || aws.ToString(steps.Steps[0].Name) != "step-1" {
		t.Fatalf("restored steps = %+v, err %v", steps, err)
	}

	policy, err := dstClient.GetAutoTerminationPolicy(ctx, &awsemr.GetAutoTerminationPolicyInput{ClusterId: aws.String(clusterID)})
	if err != nil || policy.AutoTerminationPolicy == nil || aws.ToInt64(policy.AutoTerminationPolicy.IdleTimeout) != 900 {
		t.Fatalf("restored auto-termination = %+v, err %v", policy, err)
	}

	sec, err := dstClient.DescribeSecurityConfiguration(ctx, &awsemr.DescribeSecurityConfigurationInput{Name: aws.String("persist-sec")})
	if err != nil || aws.ToString(sec.SecurityConfiguration) != `{"EncryptionConfiguration":{}}` {
		t.Fatalf("restored security configuration = %+v, err %v", sec, err)
	}
}
