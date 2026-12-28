//go:build unix

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/service/ecs"
	ecstypes "github.com/aws/aws-sdk-go-v2/service/ecs/types"
	"github.com/aws/aws-sdk-go-v2/service/eventbridge"
	ebtypes "github.com/aws/aws-sdk-go-v2/service/eventbridge/types"
	"github.com/aws/aws-sdk-go-v2/service/kafka"
	kafkatypes "github.com/aws/aws-sdk-go-v2/service/kafka/types"
	"github.com/aws/aws-sdk-go-v2/service/kinesis"
	kinesistypes "github.com/aws/aws-sdk-go-v2/service/kinesis/types"
	"github.com/aws/aws-sdk-go-v2/service/kinesisvideo"
	kvtypes "github.com/aws/aws-sdk-go-v2/service/kinesisvideo/types"
	"github.com/aws/aws-sdk-go-v2/service/mq"
	mqtypes "github.com/aws/aws-sdk-go-v2/service/mq/types"
	"github.com/aws/aws-sdk-go-v2/service/mwaa"
	mwaatypes "github.com/aws/aws-sdk-go-v2/service/mwaa/types"
	"github.com/aws/aws-sdk-go-v2/service/scheduler"
	schedtypes "github.com/aws/aws-sdk-go-v2/service/scheduler/types"
	"github.com/aws/aws-sdk-go-v2/service/sesv2"
	sestypes "github.com/aws/aws-sdk-go-v2/service/sesv2/types"
	"github.com/aws/aws-sdk-go-v2/service/sfn"
	sfntypes "github.com/aws/aws-sdk-go-v2/service/sfn/types"
	"github.com/aws/aws-sdk-go-v2/service/sns"
	snstypes "github.com/aws/aws-sdk-go-v2/service/sns/types"
	"github.com/aws/aws-sdk-go-v2/service/transfer"
	transfertypes "github.com/aws/aws-sdk-go-v2/service/transfer/types"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// awsMessagingRows are the round-trip rows of the AWS messaging, streaming and
// orchestration services. Each read keeps every field the SDK decoded, so a
// field a snapshot loses fails the row even when Want does not name it.
func awsMessagingRows() []servetest.Case {
	return []servetest.Case{
		{Name: "aws/kafka/cluster", Create: kafkaCreate, Read: kafkaRead, Want: kafkaWant()},
		{Name: "aws/kinesis/stream", Create: kinesisCreate, Read: kinesisRead, Check: kinesisCheckNextRecord, Want: kinesisWant()},
		{Name: "aws/kinesisvideo/stream", Create: kinesisVideoCreate, Read: kinesisVideoRead, Want: kinesisVideoWant()},
		{Name: "aws/mq/broker", Create: mqCreate, Read: mqRead, Want: mqWant()},
		{Name: "aws/sns/topic", Create: snsCreate, Read: snsRead, Want: snsWant()},
		{Name: "aws/sesv2/configuration-set", Create: sesCreate, Read: sesRead, Want: sesWant()},
		{Name: "aws/eventbridge/rule", Create: eventBridgeCreate, Read: eventBridgeRead, Want: eventBridgeWant()},
		{Name: "aws/scheduler/schedule", Create: awsSchedulerCreate, Read: awsSchedulerRead, Want: awsSchedulerWant()},
		{Name: "aws/sfn/state-machine", Create: sfnCreate, Read: sfnRead, Check: sfnCheckStart, Want: sfnWant()},
		{Name: "aws/mwaa/environment", Create: mwaaCreate, Read: mwaaRead, Want: mwaaWant()},
		{Name: "aws/transfer/server", Create: transferCreate, Read: transferRead, Want: transferWant()},
		{Name: "aws/ecs/service", Create: ecsCreate, Read: ecsRead, Want: ecsWant()},
	}
}

// awsGet calls one read operation and adds every leaf of its answer to obs
// under prefix. Leaves in skip change between two reads of the same resource.
// The SDK reads a null member as an absent one, so the null members of the
// JSON body are observed too: a round trip must not turn a member the service
// leaves out into a null.
func awsGet[In, Out, Opt any](
	ctx context.Context, obs servetest.Observed, prefix string,
	op func(context.Context, *In, ...func(*Opt)) (*Out, error), in *In, skip ...string,
) error {
	var body []byte

	out, err := op(context.WithValue(ctx, bodyKey{}, &body), in)
	if err != nil {
		return fmt.Errorf("%s: %w", prefix, notFound(err,
			"ResourceNotFoundException", "NotFoundException", "NotFound", "ResourceNotFound", "UserNotFoundException",
			"ClusterNotFoundException", "StateMachineDoesNotExist", "ParameterNotFound", "InvalidDocument"))
	}

	if paths, err := servetest.KeyPaths(body); err == nil {
		for _, p := range paths {
			if path, null := strings.CutSuffix(p, " null"); null {
				obs[prefix+".null"+path] = "null"
			}
		}
	}

	return observe(obs, prefix, out, append(skip, "ResultMetadata")...)
}

// rowConfig is the SDK config of the rows that read with awsGet.
func rowConfig(e *servetest.Env) aws.Config {
	cfg := awsConfig(e.Inst, awsRegion, fakeAWSKey)
	cfg.HTTPClient = bodyTap{awshttp.NewBuildableClient()}
	cfg.APIOptions = append(cfg.APIOptions, noHostPrefix)

	return cfg
}

// bodyKey is the context key of the *[]byte a bodyTap copies the answer into.
type bodyKey struct{}

// bodyTap is the SDK's HTTP client; it keeps the body of an answer for the
// call whose context asks for it.
type bodyTap struct{ aws.HTTPClient }

func (t bodyTap) Do(r *http.Request) (*http.Response, error) {
	resp, err := t.HTTPClient.Do(r)

	keep, ok := r.Context().Value(bodyKey{}).(*[]byte)
	if err != nil || !ok {
		return resp, err
	}

	defer resp.Body.Close()

	if *keep, err = io.ReadAll(resp.Body); err != nil {
		return nil, err
	}

	resp.Body = io.NopCloser(bytes.NewReader(*keep))

	return resp, nil
}

// quoted is s as a JSON string leaf of flatJSON.
func quoted(s string) string {
	b, _ := json.Marshal(s)

	return string(b)
}

const (
	rowAccount = "000000000000"
	rowRoleARN = "arn:aws:iam::" + rowAccount + ":role/rt-role"
	rowKMSARN  = "arn:aws:kms:" + awsRegion + ":" + rowAccount + ":key/11111111-2222-3333-4444-555555555555"
	rowQueue   = "arn:aws:sqs:" + awsRegion + ":" + rowAccount + ":rt-messaging-queue"
)

const (
	kafkaProps1 = "auto.create.topics.enable=true\n"
	kafkaProps2 = "auto.create.topics.enable=false\nlog.retention.hours=72\n"
)

func kafkaCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := kafka.NewFromConfig(rowConfig(e))

	cfg, err := c.CreateConfiguration(ctx, &kafka.CreateConfigurationInput{
		Name: aws.String("rt-kafka-config"), Description: aws.String("first"),
		KafkaVersions: []string{"3.6.0"}, ServerProperties: []byte(kafkaProps1),
	})
	if err != nil {
		return nil, err
	}

	if _, err = c.UpdateConfiguration(ctx, &kafka.UpdateConfigurationInput{
		Arn: cfg.Arn, Description: aws.String("second"), ServerProperties: []byte(kafkaProps2),
	}); err != nil {
		return nil, err
	}

	cl, err := c.CreateClusterV2(ctx, &kafka.CreateClusterV2Input{
		ClusterName: aws.String("rt-kafka"), Tags: map[string]string{"env": "prod"},
		Provisioned: &kafkatypes.ProvisionedRequest{
			KafkaVersion: aws.String("3.6.0"), NumberOfBrokerNodes: aws.Int32(3),
			EnhancedMonitoring: kafkatypes.EnhancedMonitoringPerBroker,
			BrokerNodeGroupInfo: &kafkatypes.BrokerNodeGroupInfo{
				ClientSubnets: []string{"subnet-aaa", "subnet-bbb", "subnet-ccc"}, InstanceType: aws.String("kafka.m5.large"),
				SecurityGroups: []string{"sg-aaa"},
				StorageInfo:    &kafkatypes.StorageInfo{EbsStorageInfo: &kafkatypes.EBSStorageInfo{VolumeSize: aws.Int32(250)}},
			},
			ConfigurationInfo:    &kafkatypes.ConfigurationInfo{Arn: cfg.Arn, Revision: aws.Int64(2)},
			ClientAuthentication: &kafkatypes.ClientAuthentication{Sasl: &kafkatypes.Sasl{Scram: &kafkatypes.Scram{Enabled: aws.Bool(true)}}},
		},
	})
	if err != nil {
		return nil, err
	}

	if _, err = c.BatchAssociateScramSecret(ctx, &kafka.BatchAssociateScramSecretInput{
		ClusterArn:    cl.ClusterArn,
		SecretArnList: []string{"arn:aws:secretsmanager:us-east-1:000000000000:secret:AmazonMSK_rt"},
	}); err != nil {
		return nil, err
	}

	if _, err = c.PutClusterPolicy(ctx, &kafka.PutClusterPolicyInput{
		ClusterArn: cl.ClusterArn, Policy: aws.String(`{"Version":"2012-10-17","Statement":[]}`),
	}); err != nil {
		return nil, err
	}

	op, err := c.UpdateBrokerStorage(ctx, &kafka.UpdateBrokerStorageInput{
		ClusterArn: cl.ClusterArn, CurrentVersion: kafkaVersion(ctx, c, cl.ClusterArn),
		TargetBrokerEBSVolumeInfo: []kafkatypes.BrokerEBSVolumeInfo{{KafkaBrokerNodeId: aws.String("ALL"), VolumeSizeGB: aws.Int32(300)}},
	})
	if err != nil {
		return nil, err
	}

	return servetest.Ref{
		"cluster": aws.ToString(cl.ClusterArn), "config": aws.ToString(cfg.Arn), "operation": aws.ToString(op.ClusterOperationArn),
	}, nil
}

// kafkaVersion is the cluster's current version, which an update names; an
// unknown cluster gives nil and the update reports it.
func kafkaVersion(ctx context.Context, c *kafka.Client, arn *string) *string {
	out, err := c.DescribeClusterV2(ctx, &kafka.DescribeClusterV2Input{ClusterArn: arn})
	if err != nil {
		return nil
	}

	return out.ClusterInfo.CurrentVersion
}

func kafkaWant() servetest.Observed {
	return servetest.Observed{
		"cluster.ClusterInfo.ClusterName": `"rt-kafka"`,
		"cluster.ClusterInfo.Provisioned.BrokerNodeGroupInfo.StorageInfo.EbsStorageInfo.VolumeSize": `300`,
		"cluster.ClusterInfo.Provisioned.BrokerNodeGroupInfo.ClientSubnets.2":                       `"subnet-ccc"`,
		"clusterV1.ClusterInfo.ClientAuthentication.Sasl.Scram.Enabled":                             `true`,
		"cluster.ClusterInfo.Provisioned.CurrentBrokerSoftwareInfo.ConfigurationRevision":           `2`,
		"cluster.ClusterInfo.Provisioned.EnhancedMonitoring":                                        `"PER_BROKER"`,
		"cluster.ClusterInfo.Provisioned.ClientAuthentication.Sasl.Scram.Enabled":                   `true`,
		"cluster.ClusterInfo.Provisioned.NumberOfBrokerNodes":                                       `3`,
		"cluster.ClusterInfo.Tags.env":                                                              `"prod"`,
		"config.LatestRevision.Description":                                                         `"second"`,
		"config.LatestRevision.Revision":                                                            `2`,
		"operation.ClusterOperationInfo.TargetClusterInfo.BrokerEBSVolumeInfo.0.VolumeSizeGB":       `300`,
		"policy.Policy":           `"{\"Version\":\"2012-10-17\",\"Statement\":[]}"`,
		"revision1.Description":   `"first"`,
		"secrets.SecretArnList.0": `"arn:aws:secretsmanager:us-east-1:000000000000:secret:AmazonMSK_rt"`,
	}
}

func kafkaRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := kafka.NewFromConfig(rowConfig(e))
	obs := servetest.Observed{}
	cluster, cfg := aws.String(r["cluster"]), aws.String(r["config"])

	return obs, errors.Join(
		awsGet(ctx, obs, "cluster", c.DescribeClusterV2, &kafka.DescribeClusterV2Input{ClusterArn: cluster}),
		awsGet(ctx, obs, "clusterV1", c.DescribeCluster, &kafka.DescribeClusterInput{ClusterArn: cluster}),
		awsGet(ctx, obs, "brokers", c.GetBootstrapBrokers, &kafka.GetBootstrapBrokersInput{ClusterArn: cluster}),
		awsGet(ctx, obs, "policy", c.GetClusterPolicy, &kafka.GetClusterPolicyInput{ClusterArn: cluster}),
		awsGet(ctx, obs, "secrets", c.ListScramSecrets, &kafka.ListScramSecretsInput{ClusterArn: cluster}),
		awsGet(ctx, obs, "operation", c.DescribeClusterOperation,
			&kafka.DescribeClusterOperationInput{ClusterOperationArn: aws.String(r["operation"])}),
		awsGet(ctx, obs, "config", c.DescribeConfiguration, &kafka.DescribeConfigurationInput{Arn: cfg}),
		awsGet(ctx, obs, "revision1", c.DescribeConfigurationRevision,
			&kafka.DescribeConfigurationRevisionInput{Arn: cfg, Revision: aws.Int64(1)}),
	)
}

const (
	kinesisRowStream = "rt-kinesis"
	kinesisRowARN    = "arn:aws:kinesis:" + awsRegion + ":" + rowAccount + ":stream/" + kinesisRowStream
	kinesisRowPolicy = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"AWS":"111122223333"},` +
		`"Action":"kinesis:GetRecords","Resource":"` + kinesisRowARN + `"}]}`
)

func kinesisClient(e *servetest.Env) *kinesis.Client {
	return kinesis.NewFromConfig(rowConfig(e))
}

func kinesisCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := kinesisClient(e)
	name, arn := aws.String(kinesisRowStream), aws.String(kinesisRowARN)

	if _, err := c.CreateStream(ctx, &kinesis.CreateStreamInput{
		StreamName: name, ShardCount: aws.Int32(1), Tags: map[string]string{"env": "prod"},
	}); err != nil {
		return nil, err
	}

	if err := kinesis.NewStreamExistsWaiter(c).Wait(ctx, &kinesis.DescribeStreamInput{StreamName: name}, time.Minute); err != nil {
		return nil, err
	}

	consumer, err := c.RegisterStreamConsumer(ctx, &kinesis.RegisterStreamConsumerInput{
		StreamARN: arn, ConsumerName: aws.String("rt-consumer"), Tags: map[string]string{"role": "reader"},
	})
	if err != nil {
		return nil, err
	}

	_, retention := c.IncreaseStreamRetentionPeriod(ctx, &kinesis.IncreaseStreamRetentionPeriodInput{
		StreamName: name, RetentionPeriodHours: aws.Int32(48),
	})
	_, monitoring := c.EnableEnhancedMonitoring(ctx, &kinesis.EnableEnhancedMonitoringInput{
		StreamName: name, ShardLevelMetrics: []kinesistypes.MetricsName{kinesistypes.MetricsNameIncomingBytes},
	})
	_, encryption := c.StartStreamEncryption(ctx, &kinesis.StartStreamEncryptionInput{
		StreamName: name, EncryptionType: kinesistypes.EncryptionTypeKms, KeyId: aws.String(rowKMSARN),
	})
	_, policy := c.PutResourcePolicy(ctx, &kinesis.PutResourcePolicyInput{ResourceARN: arn, Policy: aws.String(kinesisRowPolicy)})
	_, record := c.PutRecord(ctx, &kinesis.PutRecordInput{StreamName: name, PartitionKey: aws.String("pk-1"), Data: []byte("kept record")})

	return servetest.Ref{"consumer": aws.ToString(consumer.Consumer.ConsumerARN)},
		errors.Join(retention, monitoring, encryption, policy, record)
}

func kinesisWant() servetest.Observed {
	return servetest.Observed{
		"consumer.ConsumerDescription.ConsumerName":                                `"rt-consumer"`,
		"consumerTags.Tags.0.Value":                                                `"reader"`,
		"policy.Policy":                                                            quoted(kinesisRowPolicy),
		"records.Records.0.Data":                                                   `"a2VwdCByZWNvcmQ="`,
		"records.Records.0.PartitionKey":                                           `"pk-1"`,
		"stream.StreamDescriptionSummary.ConsumerCount":                            `1`,
		"stream.StreamDescriptionSummary.EncryptionType":                           `"KMS"`,
		"stream.StreamDescriptionSummary.EnhancedMonitoring.0.ShardLevelMetrics.0": `"IncomingBytes"`,
		"stream.StreamDescriptionSummary.KeyId":                                    quoted(rowKMSARN),
		"stream.StreamDescriptionSummary.OpenShardCount":                           `1`,
		"stream.StreamDescriptionSummary.RetentionPeriodHours":                     `48`,
		"streamTags.Tags.0.Value":                                                  `"prod"`,
	}
}

func kinesisRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := kinesisClient(e)
	obs := servetest.Observed{}
	name, arn, consumer := aws.String(kinesisRowStream), aws.String(kinesisRowARN), aws.String(r["consumer"])

	if err := errors.Join(
		awsGet(ctx, obs, "stream", c.DescribeStreamSummary, &kinesis.DescribeStreamSummaryInput{StreamName: name}),
		awsGet(ctx, obs, "shards", c.ListShards, &kinesis.ListShardsInput{StreamName: name}),
		awsGet(ctx, obs, "consumer", c.DescribeStreamConsumer, &kinesis.DescribeStreamConsumerInput{ConsumerARN: consumer}),
		awsGet(ctx, obs, "consumerTags", c.ListTagsForResource, &kinesis.ListTagsForResourceInput{ResourceARN: consumer}),
		awsGet(ctx, obs, "streamTags", c.ListTagsForStream, &kinesis.ListTagsForStreamInput{StreamName: name}),
		awsGet(ctx, obs, "policy", c.GetResourcePolicy, &kinesis.GetResourcePolicyInput{ResourceARN: arn}),
	); err != nil {
		return nil, err
	}

	recs, err := kinesisRecords(ctx, c)
	if err != nil {
		return nil, err
	}

	// The next iterator is a fresh token on every call.
	return obs, observe(obs, "records", recs, "ResultMetadata", "NextShardIterator", "MillisBehindLatest")
}

func kinesisRecords(ctx context.Context, c *kinesis.Client) (*kinesis.GetRecordsOutput, error) {
	name := aws.String(kinesisRowStream)

	shards, err := c.ListShards(ctx, &kinesis.ListShardsInput{StreamName: name})
	if err != nil {
		return nil, err
	}

	it, err := c.GetShardIterator(ctx, &kinesis.GetShardIteratorInput{
		StreamName: name, ShardId: shards.Shards[0].ShardId, ShardIteratorType: kinesistypes.ShardIteratorTypeTrimHorizon,
	})
	if err != nil {
		return nil, err
	}

	return c.GetRecords(ctx, &kinesis.GetRecordsInput{ShardIterator: it.ShardIterator})
}

// kinesisCheckNextRecord puts one more record: its sequence number must be
// after the one the snapshot carried, so a reader's checkpoint stays valid.
func kinesisCheckNextRecord(ctx context.Context, e *servetest.Env, _ servetest.Ref) error {
	c := kinesisClient(e)

	before, err := kinesisRecords(ctx, c)
	if err != nil {
		return err
	}

	out, err := c.PutRecord(ctx, &kinesis.PutRecordInput{
		StreamName: aws.String(kinesisRowStream), PartitionKey: aws.String("pk-2"), Data: []byte("later"),
	})
	if err != nil {
		return err
	}

	last := aws.ToString(before.Records[len(before.Records)-1].SequenceNumber)
	if next := aws.ToString(out.SequenceNumber); len(next) < len(last) || len(next) == len(last) && next <= last {
		return fmt.Errorf("%w: sequence number %s after the round trip is not after %s", errMismatch, next, last)
	}

	return nil
}

func kinesisVideoCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := kinesisvideo.NewFromConfig(rowConfig(e))

	st, err := c.CreateStream(ctx, &kinesisvideo.CreateStreamInput{
		StreamName: aws.String("rt-video"), DataRetentionInHours: aws.Int32(24), DeviceName: aws.String("camera-1"),
		MediaType: aws.String("video/h264"), KmsKeyId: aws.String(rowKMSARN), Tags: map[string]string{"env": "prod"},
	})
	if err != nil {
		return nil, err
	}

	ch, err := c.CreateSignalingChannel(ctx, &kinesisvideo.CreateSignalingChannelInput{
		ChannelName: aws.String("rt-channel"), ChannelType: kvtypes.ChannelTypeSingleMaster,
		SingleMasterConfiguration: &kvtypes.SingleMasterConfiguration{MessageTtlSeconds: aws.Int32(90)},
		Tags:                      []kvtypes.Tag{{Key: aws.String("team"), Value: aws.String("rtc")}},
	})
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"stream": aws.ToString(st.StreamARN), "channel": aws.ToString(ch.ChannelARN)}, nil
}

func kinesisVideoWant() servetest.Observed {
	return servetest.Observed{
		"channel.ChannelInfo.ChannelName":                                 `"rt-channel"`,
		"channel.ChannelInfo.SingleMasterConfiguration.MessageTtlSeconds": `90`,
		"channelTags.Tags.team":                                           `"rtc"`,
		"stream.StreamInfo.DataRetentionInHours":                          `24`,
		"stream.StreamInfo.DeviceName":                                    `"camera-1"`,
		"stream.StreamInfo.KmsKeyId":                                      quoted(rowKMSARN),
		"stream.StreamInfo.MediaType":                                     `"video/h264"`,
		"streamTags.Tags.env":                                             `"prod"`,
	}
}

func kinesisVideoRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := kinesisvideo.NewFromConfig(rowConfig(e))
	obs := servetest.Observed{}
	stream, channel := aws.String(r["stream"]), aws.String(r["channel"])

	return obs, errors.Join(
		awsGet(ctx, obs, "stream", c.DescribeStream, &kinesisvideo.DescribeStreamInput{StreamARN: stream}),
		awsGet(ctx, obs, "streamTags", c.ListTagsForStream, &kinesisvideo.ListTagsForStreamInput{StreamARN: stream}),
		awsGet(ctx, obs, "channel", c.DescribeSignalingChannel, &kinesisvideo.DescribeSignalingChannelInput{ChannelARN: channel}),
		awsGet(ctx, obs, "channelTags", c.ListTagsForResource, &kinesisvideo.ListTagsForResourceInput{ResourceARN: channel}),
	)
}

// mqRowConfig is the base64 of an ActiveMQ broker configuration.
const mqRowConfig = "PGJyb2tlciB4bWxucz0iaHR0cDovL2FjdGl2ZW1xLmFwYWNoZS5vcmcvc2NoZW1hL2NvcmUiLz4="

func mqCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := mq.NewFromConfig(rowConfig(e))

	cfg, err := c.CreateConfiguration(ctx, &mq.CreateConfigurationInput{
		Name: aws.String("rt-mq-config"), EngineType: mqtypes.EngineTypeActivemq, EngineVersion: aws.String("5.18"),
		Tags: map[string]string{"kind": "config"},
	})
	if err != nil {
		return nil, err
	}

	if _, err = c.UpdateConfiguration(ctx, &mq.UpdateConfigurationInput{
		ConfigurationId: cfg.Id, Data: aws.String(mqRowConfig), Description: aws.String("second revision"),
	}); err != nil {
		return nil, err
	}

	br, err := c.CreateBroker(ctx, &mq.CreateBrokerInput{
		BrokerName: aws.String("rt-broker"), DeploymentMode: mqtypes.DeploymentModeSingleInstance,
		EngineType: mqtypes.EngineTypeActivemq, EngineVersion: aws.String("5.18"), HostInstanceType: aws.String("mq.t3.micro"),
		PubliclyAccessible: aws.Bool(true), AutoMinorVersionUpgrade: aws.Bool(true),
		Configuration: &mqtypes.ConfigurationId{Id: cfg.Id, Revision: aws.Int32(2)},
		Logs:          &mqtypes.Logs{General: aws.Bool(true), Audit: aws.Bool(true)},
		MaintenanceWindowStartTime: &mqtypes.WeeklyStartTime{
			DayOfWeek: mqtypes.DayOfWeekSunday, TimeOfDay: aws.String("03:30"), TimeZone: aws.String("UTC"),
		},
		SecurityGroups: []string{"sg-mq"}, SubnetIds: []string{"subnet-mq"},
		Users: []mqtypes.User{{
			Username: aws.String("admin"), Password: aws.String("rt-password-1234"), ConsoleAccess: aws.Bool(true), Groups: []string{"ops"},
		}},
		Tags: map[string]string{"env": "prod"},
	})
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"broker": aws.ToString(br.BrokerId), "config": aws.ToString(cfg.Id)}, nil
}

func mqWant() servetest.Observed {
	return servetest.Observed{
		"broker.BrokerName":                           `"rt-broker"`,
		"broker.Configurations.Current.Revision":      `2`,
		"broker.Logs.Audit":                           `true`,
		"broker.MaintenanceWindowStartTime.DayOfWeek": `"SUNDAY"`,
		"broker.MaintenanceWindowStartTime.TimeOfDay": `"03:30"`,
		"broker.PubliclyAccessible":                   `true`,
		"broker.SecurityGroups.0":                     `"sg-mq"`,
		"broker.Tags.env":                             `"prod"`,
		"broker.Users.0.Username":                     `"admin"`,
		"config.LatestRevision.Description":           `"second revision"`,
		"config.LatestRevision.Revision":              `2`,
		"config.Tags.kind":                            `"config"`,
		"revision.Data":                               quoted(mqRowConfig),
		"user.ConsoleAccess":                          `true`,
		"user.Groups.0":                               `"ops"`,
	}
}

func mqRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := mq.NewFromConfig(rowConfig(e))
	obs := servetest.Observed{}
	broker, cfg := aws.String(r["broker"]), aws.String(r["config"])

	return obs, errors.Join(
		awsGet(ctx, obs, "broker", c.DescribeBroker, &mq.DescribeBrokerInput{BrokerId: broker}),
		awsGet(ctx, obs, "user", c.DescribeUser, &mq.DescribeUserInput{BrokerId: broker, Username: aws.String("admin")}),
		awsGet(ctx, obs, "config", c.DescribeConfiguration, &mq.DescribeConfigurationInput{ConfigurationId: cfg}),
		awsGet(ctx, obs, "revision", c.DescribeConfigurationRevision,
			&mq.DescribeConfigurationRevisionInput{ConfigurationId: cfg, ConfigurationRevision: aws.String("2")}),
	)
}

const (
	snsRowTopic  = "arn:aws:sns:" + awsRegion + ":" + rowAccount + ":rt-topic"
	snsRowPolicy = `{"Version":"2012-10-17","Statement":[{"Sid":"rt","Effect":"Allow","Principal":"*",` +
		`"Action":"sns:Publish","Resource":"` + snsRowTopic + `"}]}`
	snsRowFilter = `{"kind":["order"]}`
)

func snsCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := sns.NewFromConfig(rowConfig(e))

	topic, err := c.CreateTopic(ctx, &sns.CreateTopicInput{
		Name: aws.String("rt-topic"), Attributes: map[string]string{"DisplayName": "rt display", "KmsMasterKeyId": rowKMSARN},
		Tags: []snstypes.Tag{{Key: aws.String("env"), Value: aws.String("prod")}},
	})
	if err != nil {
		return nil, err
	}

	if _, err = c.SetTopicAttributes(ctx, &sns.SetTopicAttributesInput{
		TopicArn: topic.TopicArn, AttributeName: aws.String("Policy"), AttributeValue: aws.String(snsRowPolicy),
	}); err != nil {
		return nil, err
	}

	sub, err := c.Subscribe(ctx, &sns.SubscribeInput{
		TopicArn: topic.TopicArn, Protocol: aws.String("sqs"), Endpoint: aws.String(rowQueue), ReturnSubscriptionArn: true,
		Attributes: map[string]string{"FilterPolicy": snsRowFilter, "RawMessageDelivery": "true"},
	})
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"topic": aws.ToString(topic.TopicArn), "subscription": aws.ToString(sub.SubscriptionArn)}, nil
}

func snsWant() servetest.Observed {
	return servetest.Observed{
		"subscription.Attributes.FilterPolicy":       quoted(snsRowFilter),
		"subscription.Attributes.RawMessageDelivery": `"true"`,
		"subscriptions.Subscriptions.0.Endpoint":     quoted(rowQueue),
		"tags.Tags.0.Value":                          `"prod"`,
		"topic.Attributes.DisplayName":               `"rt display"`,
		"topic.Attributes.KmsMasterKeyId":            quoted(rowKMSARN),
		"topic.Attributes.Policy":                    quoted(snsRowPolicy),
	}
}

func snsRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := sns.NewFromConfig(rowConfig(e))
	obs := servetest.Observed{}
	topic := aws.String(r["topic"])

	return obs, errors.Join(
		awsGet(ctx, obs, "topic", c.GetTopicAttributes, &sns.GetTopicAttributesInput{TopicArn: topic}),
		awsGet(ctx, obs, "tags", c.ListTagsForResource, &sns.ListTagsForResourceInput{ResourceArn: topic}),
		awsGet(ctx, obs, "subscriptions", c.ListSubscriptionsByTopic, &sns.ListSubscriptionsByTopicInput{TopicArn: topic}),
		awsGet(ctx, obs, "subscription", c.GetSubscriptionAttributes,
			&sns.GetSubscriptionAttributesInput{SubscriptionArn: aws.String(r["subscription"])}),
	)
}

const (
	sesRowSet      = "rt-config-set"
	sesRowIdentity = "rt.example.com"
	sesRowTemplate = "rt-template"
	sesRowList     = "rt-contacts"
	sesRowContact  = "user@rt.example.com"
)

func sesClient(e *servetest.Env) *sesv2.Client {
	return sesv2.NewFromConfig(rowConfig(e))
}

func sesCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := sesClient(e)
	tags := []sestypes.Tag{{Key: aws.String("env"), Value: aws.String("prod")}}

	if _, err := c.CreateConfigurationSet(ctx, &sesv2.CreateConfigurationSetInput{
		ConfigurationSetName: aws.String(sesRowSet), Tags: tags,
		DeliveryOptions:    &sestypes.DeliveryOptions{TlsPolicy: sestypes.TlsPolicyRequire},
		SuppressionOptions: &sestypes.SuppressionOptions{SuppressedReasons: []sestypes.SuppressionListReason{sestypes.SuppressionListReasonBounce}},
		TrackingOptions:    &sestypes.TrackingOptions{CustomRedirectDomain: aws.String("track.rt.example.com")},
	}); err != nil {
		return nil, err
	}

	_, destination := c.CreateConfigurationSetEventDestination(ctx, &sesv2.CreateConfigurationSetEventDestinationInput{
		ConfigurationSetName: aws.String(sesRowSet), EventDestinationName: aws.String("rt-events"),
		EventDestination: &sestypes.EventDestinationDefinition{
			Enabled: true, MatchingEventTypes: []sestypes.EventType{sestypes.EventTypeSend, sestypes.EventTypeBounce},
			SnsDestination: &sestypes.SnsDestination{TopicArn: aws.String(snsRowTopic)},
		},
	})
	_, identity := c.CreateEmailIdentity(ctx, &sesv2.CreateEmailIdentityInput{
		EmailIdentity: aws.String(sesRowIdentity), ConfigurationSetName: aws.String(sesRowSet), Tags: tags,
	})
	_, mailFrom := c.PutEmailIdentityMailFromAttributes(ctx, &sesv2.PutEmailIdentityMailFromAttributesInput{
		EmailIdentity: aws.String(sesRowIdentity), MailFromDomain: aws.String("mail.rt.example.com"),
		BehaviorOnMxFailure: sestypes.BehaviorOnMxFailureRejectMessage,
	})
	_, template := c.CreateEmailTemplate(ctx, &sesv2.CreateEmailTemplateInput{
		TemplateName: aws.String(sesRowTemplate), TemplateContent: &sestypes.EmailTemplateContent{
			Subject: aws.String("Hello {{name}}"), Text: aws.String("text {{name}}"), Html: aws.String("<b>{{name}}</b>"),
		},
	})
	_, list := c.CreateContactList(ctx, &sesv2.CreateContactListInput{
		ContactListName: aws.String(sesRowList), Description: aws.String("rt list"),
		Topics: []sestypes.Topic{{
			TopicName: aws.String("news"), DisplayName: aws.String("News"), DefaultSubscriptionStatus: sestypes.SubscriptionStatusOptOut,
		}},
	})
	_, contact := c.CreateContact(ctx, &sesv2.CreateContactInput{
		ContactListName: aws.String(sesRowList), EmailAddress: aws.String(sesRowContact), AttributesData: aws.String(`{"tier":"gold"}`),
		TopicPreferences: []sestypes.TopicPreference{{TopicName: aws.String("news"), SubscriptionStatus: sestypes.SubscriptionStatusOptIn}},
	})
	_, suppressed := c.PutSuppressedDestination(ctx, &sesv2.PutSuppressedDestinationInput{
		EmailAddress: aws.String("bounce@rt.example.com"), Reason: sestypes.SuppressionListReasonBounce,
	})

	return servetest.Ref{}, errors.Join(destination, identity, mailFrom, template, list, contact, suppressed)
}

func sesWant() servetest.Observed {
	return servetest.Observed{
		"contact.AttributesData":                                   quoted(`{"tier":"gold"}`),
		"contact.TopicPreferences.0.SubscriptionStatus":            `"OPT_IN"`,
		"destinations.EventDestinations.0.MatchingEventTypes.1":    `"BOUNCE"`,
		"destinations.EventDestinations.0.SnsDestination.TopicArn": quoted(snsRowTopic),
		"identity.ConfigurationSetName":                            quoted(sesRowSet),
		"identity.MailFromAttributes.BehaviorOnMxFailure":          `"REJECT_MESSAGE"`,
		"identity.MailFromAttributes.MailFromDomain":               `"mail.rt.example.com"`,
		"identity.Tags.0.Value":                                    `"prod"`,
		"list.Topics.0.DefaultSubscriptionStatus":                  `"OPT_OUT"`,
		"set.DeliveryOptions.TlsPolicy":                            `"REQUIRE"`,
		"set.SuppressionOptions.SuppressedReasons.0":               `"BOUNCE"`,
		"set.Tags.0.Value":                                         `"prod"`,
		"set.TrackingOptions.CustomRedirectDomain":                 `"track.rt.example.com"`,
		"suppressed.SuppressedDestination.Reason":                  `"BOUNCE"`,
		"template.TemplateContent.Subject":                         `"Hello {{name}}"`,
	}
}

func sesRead(ctx context.Context, e *servetest.Env, _ servetest.Ref) (servetest.Observed, error) {
	c := sesClient(e)
	obs := servetest.Observed{}
	set, list := aws.String(sesRowSet), aws.String(sesRowList)

	return obs, errors.Join(
		awsGet(ctx, obs, "set", c.GetConfigurationSet, &sesv2.GetConfigurationSetInput{ConfigurationSetName: set}),
		awsGet(ctx, obs, "destinations", c.GetConfigurationSetEventDestinations,
			&sesv2.GetConfigurationSetEventDestinationsInput{ConfigurationSetName: set}),
		awsGet(ctx, obs, "identity", c.GetEmailIdentity, &sesv2.GetEmailIdentityInput{EmailIdentity: aws.String(sesRowIdentity)}),
		awsGet(ctx, obs, "template", c.GetEmailTemplate, &sesv2.GetEmailTemplateInput{TemplateName: aws.String(sesRowTemplate)}),
		awsGet(ctx, obs, "list", c.GetContactList, &sesv2.GetContactListInput{ContactListName: list}),
		awsGet(ctx, obs, "contact", c.GetContact, &sesv2.GetContactInput{ContactListName: list, EmailAddress: aws.String(sesRowContact)}),
		awsGet(ctx, obs, "suppressed", c.GetSuppressedDestination,
			&sesv2.GetSuppressedDestinationInput{EmailAddress: aws.String("bounce@rt.example.com")}),
	)
}

const (
	ebRowBus     = "rt-bus"
	ebRowPattern = `{"source":["rt.orders"]}`
	ebRowRule    = "rt-rule"
)

func eventBridgeClient(e *servetest.Env) *eventbridge.Client {
	return eventbridge.NewFromConfig(rowConfig(e))
}

func eventBridgeCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := eventBridgeClient(e)
	name := aws.String(ebRowBus)
	tags := []ebtypes.Tag{{Key: aws.String("env"), Value: aws.String("prod")}}

	bus, err := c.CreateEventBus(ctx, &eventbridge.CreateEventBusInput{
		Name: name, Description: aws.String("round trip bus"), Tags: tags,
	})
	if err != nil {
		return nil, err
	}

	rule, err := c.PutRule(ctx, &eventbridge.PutRuleInput{
		Name: aws.String(ebRowRule), EventBusName: name, EventPattern: aws.String(ebRowPattern),
		Description: aws.String("round trip rule"), State: ebtypes.RuleStateDisabled, Tags: tags,
	})
	if err != nil {
		return nil, err
	}

	if _, err = c.PutTargets(ctx, &eventbridge.PutTargetsInput{Rule: aws.String(ebRowRule), EventBusName: name, Targets: []ebtypes.Target{{
		Id: aws.String("t1"), Arn: aws.String(rowQueue), RoleArn: aws.String(rowRoleARN),
		InputTransformer: &ebtypes.InputTransformer{
			InputPathsMap: map[string]string{"id": "$.detail.id"}, InputTemplate: aws.String(`{"order":"<id>"}`),
		},
		RetryPolicy:      &ebtypes.RetryPolicy{MaximumRetryAttempts: aws.Int32(3), MaximumEventAgeInSeconds: aws.Int32(120)},
		DeadLetterConfig: &ebtypes.DeadLetterConfig{Arn: aws.String(rowQueue + "-dlq")},
	}}}); err != nil {
		return nil, err
	}

	if _, err = c.CreateArchive(ctx, &eventbridge.CreateArchiveInput{
		ArchiveName: aws.String("rt-archive"), EventSourceArn: bus.EventBusArn, Description: aws.String("round trip archive"),
		EventPattern: aws.String(ebRowPattern), RetentionDays: aws.Int32(7),
	}); err != nil {
		return nil, err
	}

	if _, err = c.PutPermission(ctx, &eventbridge.PutPermissionInput{
		EventBusName: name, Action: aws.String("events:PutEvents"), Principal: aws.String("111122223333"), StatementId: aws.String("rt"),
	}); err != nil {
		return nil, err
	}

	conn, err := c.CreateConnection(ctx, &eventbridge.CreateConnectionInput{
		Name: aws.String("rt-connection"), AuthorizationType: ebtypes.ConnectionAuthorizationTypeApiKey,
		AuthParameters: &ebtypes.CreateConnectionAuthRequestParameters{ApiKeyAuthParameters: &ebtypes.CreateConnectionApiKeyAuthRequestParameters{
			ApiKeyName: aws.String("x-api-key"), ApiKeyValue: aws.String("rt-secret"),
		}},
	})
	if err != nil {
		return nil, err
	}

	_, err = c.CreateApiDestination(ctx, &eventbridge.CreateApiDestinationInput{
		Name: aws.String("rt-destination"), ConnectionArn: conn.ConnectionArn, HttpMethod: ebtypes.ApiDestinationHttpMethodPost,
		InvocationEndpoint: aws.String("https://rt.example.com/hook"), InvocationRateLimitPerSecond: aws.Int32(5),
	})

	return servetest.Ref{"rule": aws.ToString(rule.RuleArn)}, err
}

func eventBridgeWant() servetest.Observed {
	return servetest.Observed{
		"archive.Description":   `"round trip archive"`,
		"archive.EventPattern":  quoted(ebRowPattern),
		"archive.RetentionDays": `7`,
		"bus.Description":       `"round trip bus"`,
		"connection.AuthParameters.ApiKeyAuthParameters.ApiKeyName": `"x-api-key"`,
		"destination.InvocationRateLimitPerSecond":                  `5`,
		"rule.Description":                       `"round trip rule"`,
		"rule.EventPattern":                      quoted(ebRowPattern),
		"rule.State":                             `"DISABLED"`,
		"tags.Tags.0.Value":                      `"prod"`,
		"targets.Targets.0.DeadLetterConfig.Arn": quoted(rowQueue + "-dlq"),
		"targets.Targets.0.InputTransformer.InputPathsMap.id":    `"$.detail.id"`,
		"targets.Targets.0.InputTransformer.InputTemplate":       quoted(`{"order":"<id>"}`),
		"targets.Targets.0.RetryPolicy.MaximumEventAgeInSeconds": `120`,
		"targets.Targets.0.RetryPolicy.MaximumRetryAttempts":     `3`,
		"targets.Targets.0.RoleArn":                              quoted(rowRoleARN),
	}
}

func eventBridgeRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := eventBridgeClient(e)
	obs := servetest.Observed{}
	bus, rule := aws.String(ebRowBus), aws.String(ebRowRule)

	return obs, errors.Join(
		awsGet(ctx, obs, "bus", c.DescribeEventBus, &eventbridge.DescribeEventBusInput{Name: bus}),
		awsGet(ctx, obs, "rule", c.DescribeRule, &eventbridge.DescribeRuleInput{Name: rule, EventBusName: bus}),
		awsGet(ctx, obs, "tags", c.ListTagsForResource, &eventbridge.ListTagsForResourceInput{ResourceARN: aws.String(r["rule"])}),
		awsGet(ctx, obs, "targets", c.ListTargetsByRule, &eventbridge.ListTargetsByRuleInput{Rule: rule, EventBusName: bus}),
		awsGet(ctx, obs, "archive", c.DescribeArchive, &eventbridge.DescribeArchiveInput{ArchiveName: aws.String("rt-archive")}),
		awsGet(ctx, obs, "connection", c.DescribeConnection, &eventbridge.DescribeConnectionInput{Name: aws.String("rt-connection")}),
		awsGet(ctx, obs, "destination", c.DescribeApiDestination,
			&eventbridge.DescribeApiDestinationInput{Name: aws.String("rt-destination")}),
	)
}

const (
	schedRowGroup = "rt-group"
	schedRowName  = "rt-schedule"
)

func awsSchedulerCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := scheduler.NewFromConfig(rowConfig(e))

	group, err := c.CreateScheduleGroup(ctx, &scheduler.CreateScheduleGroupInput{
		Name: aws.String(schedRowGroup), Tags: []schedtypes.Tag{{Key: aws.String("env"), Value: aws.String("prod")}},
	})
	if err != nil {
		return nil, err
	}

	_, err = c.CreateSchedule(ctx, &scheduler.CreateScheduleInput{
		Name: aws.String(schedRowName), GroupName: aws.String(schedRowGroup), Description: aws.String("round trip schedule"),
		ScheduleExpression: aws.String("cron(0 12 * * ? *)"), ScheduleExpressionTimezone: aws.String("Europe/Berlin"),
		State:              schedtypes.ScheduleStateDisabled,
		FlexibleTimeWindow: &schedtypes.FlexibleTimeWindow{Mode: schedtypes.FlexibleTimeWindowModeFlexible, MaximumWindowInMinutes: aws.Int32(15)},
		EndDate:            aws.Time(time.Date(2040, 1, 2, 3, 4, 5, 0, time.UTC)),
		Target: &schedtypes.Target{
			Arn: aws.String(rowQueue), RoleArn: aws.String(rowRoleARN), Input: aws.String(`{"k":"v"}`),
			RetryPolicy:      &schedtypes.RetryPolicy{MaximumRetryAttempts: aws.Int32(2), MaximumEventAgeInSeconds: aws.Int32(300)},
			DeadLetterConfig: &schedtypes.DeadLetterConfig{Arn: aws.String(rowQueue + "-dlq")},
		},
	})

	return servetest.Ref{"group": aws.ToString(group.ScheduleGroupArn)}, err
}

func awsSchedulerWant() servetest.Observed {
	return servetest.Observed{
		"group.Name":           quoted(schedRowGroup),
		"schedule.Description": `"round trip schedule"`,
		"schedule.EndDate":     `"2040-01-02T03:04:05Z"`,
		"schedule.FlexibleTimeWindow.MaximumWindowInMinutes": `15`,
		"schedule.ScheduleExpressionTimezone":                `"Europe/Berlin"`,
		"schedule.State":                                     `"DISABLED"`,
		"schedule.Target.DeadLetterConfig.Arn":               quoted(rowQueue + "-dlq"),
		"schedule.Target.Input":                              quoted(`{"k":"v"}`),
		"schedule.Target.RetryPolicy.MaximumRetryAttempts":   `2`,
		"tags.Tags.0.Value":                                  `"prod"`,
	}
}

func awsSchedulerRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := scheduler.NewFromConfig(rowConfig(e))
	obs := servetest.Observed{}
	group := aws.String(schedRowGroup)

	return obs, errors.Join(
		awsGet(ctx, obs, "group", c.GetScheduleGroup, &scheduler.GetScheduleGroupInput{Name: group}),
		awsGet(ctx, obs, "tags", c.ListTagsForResource, &scheduler.ListTagsForResourceInput{ResourceArn: aws.String(r["group"])}),
		awsGet(ctx, obs, "schedule", c.GetSchedule, &scheduler.GetScheduleInput{Name: aws.String(schedRowName), GroupName: group}),
	)
}

const sfnRowDefinition = `{"StartAt":"Greet","States":{"Greet":{"Type":"Pass","Result":{"greeting":"kept"},"End":true}}}`

func sfnClient(e *servetest.Env) *sfn.Client {
	return sfn.NewFromConfig(rowConfig(e))
}

func sfnCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := sfnClient(e)

	sm, err := c.CreateStateMachine(ctx, &sfn.CreateStateMachineInput{
		Name: aws.String("rt-machine"), RoleArn: aws.String(rowRoleARN), Definition: aws.String(sfnRowDefinition),
		Publish:              true,
		TracingConfiguration: &sfntypes.TracingConfiguration{Enabled: true},
		LoggingConfiguration: &sfntypes.LoggingConfiguration{
			Level: sfntypes.LogLevelAll, IncludeExecutionData: true,
			Destinations: []sfntypes.LogDestination{{CloudWatchLogsLogGroup: &sfntypes.CloudWatchLogsLogGroup{
				LogGroupArn: aws.String("arn:aws:logs:" + awsRegion + ":" + rowAccount + ":log-group:/rt/sfn:*"),
			}}},
		},
		Tags: []sfntypes.Tag{{Key: aws.String("env"), Value: aws.String("prod")}},
	})
	if err != nil {
		return nil, err
	}

	alias, err := c.CreateStateMachineAlias(ctx, &sfn.CreateStateMachineAliasInput{
		Name: aws.String("live"), Description: aws.String("live alias"),
		RoutingConfiguration: []sfntypes.RoutingConfigurationListItem{{StateMachineVersionArn: sm.StateMachineVersionArn, Weight: 100}},
	})
	if err != nil {
		return nil, err
	}

	act, err := c.CreateActivity(ctx, &sfn.CreateActivityInput{Name: aws.String("rt-activity")})
	if err != nil {
		return nil, err
	}

	ex, err := c.StartExecution(ctx, &sfn.StartExecutionInput{
		StateMachineArn: sm.StateMachineArn, Name: aws.String("rt-run"), Input: aws.String(`{"in":1}`),
	})
	if err != nil {
		return nil, err
	}

	return servetest.Ref{
		"machine": aws.ToString(sm.StateMachineArn), "version": aws.ToString(sm.StateMachineVersionArn), "alias": aws.ToString(alias.StateMachineAliasArn), "activity": aws.ToString(act.ActivityArn),
		"execution": aws.ToString(ex.ExecutionArn),
	}, sfnWait(ctx, c, ex.ExecutionArn)
}

// sfnWait waits for the execution to finish, so its history no longer grows.
func sfnWait(ctx context.Context, c *sfn.Client, arn *string) error {
	const poll, tries = 50 * time.Millisecond, 200

	for range tries {
		out, err := c.DescribeExecution(ctx, &sfn.DescribeExecutionInput{ExecutionArn: arn})
		if err != nil {
			return err
		}

		if out.Status == sfntypes.ExecutionStatusSucceeded {
			return nil
		}

		time.Sleep(poll)
	}

	return fmt.Errorf("%w: execution %s did not succeed", errUnexpected, aws.ToString(arn))
}

func sfnWant() servetest.Observed {
	return servetest.Observed{
		"activity.Name":                        `"rt-activity"`,
		"alias.Description":                    `"live alias"`,
		"execution.Input":                      quoted(`{"in":1}`),
		"execution.Output":                     quoted(`{"greeting":"kept"}`),
		"execution.Status":                     `"SUCCEEDED"`,
		"history.Events.0.Type":                `"ExecutionStarted"`,
		"machine.Definition":                   quoted(sfnRowDefinition),
		"machine.LoggingConfiguration.Level":   `"ALL"`,
		"machine.TracingConfiguration.Enabled": `true`,
		"tags.Tags.0.Value":                    `"prod"`,
		"version.Definition":                   quoted(sfnRowDefinition),
		"version.LoggingConfiguration.Level":   `"ALL"`,
	}
}

func sfnRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := sfnClient(e)
	obs := servetest.Observed{}
	machine, execution := aws.String(r["machine"]), aws.String(r["execution"])

	return obs, errors.Join(
		awsGet(ctx, obs, "machine", c.DescribeStateMachine, &sfn.DescribeStateMachineInput{StateMachineArn: machine}),
		awsGet(ctx, obs, "version", c.DescribeStateMachine, &sfn.DescribeStateMachineInput{StateMachineArn: aws.String(r["version"])}),
		awsGet(ctx, obs, "versions", c.ListStateMachineVersions, &sfn.ListStateMachineVersionsInput{StateMachineArn: machine}),
		awsGet(ctx, obs, "tags", c.ListTagsForResource, &sfn.ListTagsForResourceInput{ResourceArn: machine}),
		awsGet(ctx, obs, "alias", c.DescribeStateMachineAlias,
			&sfn.DescribeStateMachineAliasInput{StateMachineAliasArn: aws.String(r["alias"])}),
		awsGet(ctx, obs, "activity", c.DescribeActivity, &sfn.DescribeActivityInput{ActivityArn: aws.String(r["activity"])}),
		awsGet(ctx, obs, "execution", c.DescribeExecution, &sfn.DescribeExecutionInput{ExecutionArn: execution}),
		awsGet(ctx, obs, "history", c.GetExecutionHistory,
			&sfn.GetExecutionHistoryInput{ExecutionArn: execution, IncludeExecutionData: aws.Bool(true)}),
	)
}

// sfnCheckStart runs the machine again: a second execution under the name of
// the finished one with another input must be refused, and a new one runs.
func sfnCheckStart(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	c := sfnClient(e)
	machine := aws.String(r["machine"])

	_, err := c.StartExecution(ctx, &sfn.StartExecutionInput{
		StateMachineArn: machine, Name: aws.String("rt-run"), Input: aws.String(`{"in":2}`),
	})
	if apiCodeOf(err) != "ExecutionAlreadyExists" {
		return fmt.Errorf("%w: reused execution name: %v, want ExecutionAlreadyExists", errUnexpected, err)
	}

	ex, err := c.StartExecution(ctx, &sfn.StartExecutionInput{StateMachineArn: machine})
	if err != nil {
		return err
	}

	return sfnWait(ctx, c, ex.ExecutionArn)
}

func mwaaCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := mwaa.NewFromConfig(rowConfig(e))

	_, err := c.CreateEnvironment(ctx, &mwaa.CreateEnvironmentInput{
		Name: aws.String("rt-airflow"), DagS3Path: aws.String("dags"), ExecutionRoleArn: aws.String(rowRoleARN),
		SourceBucketArn: aws.String("arn:aws:s3:::rt-airflow-dags"), AirflowVersion: aws.String("2.10.1"),
		EnvironmentClass: aws.String("mw1.medium"), MaxWorkers: aws.Int32(7), MinWorkers: aws.Int32(2), Schedulers: aws.Int32(3),
		NetworkConfiguration: &mwaatypes.NetworkConfiguration{
			SecurityGroupIds: []string{"sg-airflow"}, SubnetIds: []string{"subnet-a", "subnet-b"},
		},
		LoggingConfiguration: &mwaatypes.LoggingConfigurationInput{
			TaskLogs: &mwaatypes.ModuleLoggingConfigurationInput{Enabled: aws.Bool(true), LogLevel: mwaatypes.LoggingLevelWarning},
		},
		AirflowConfigurationOptions:  map[string]string{"core.default_timezone": "utc"},
		WebserverAccessMode:          mwaatypes.WebserverAccessModePublicOnly,
		WeeklyMaintenanceWindowStart: aws.String("SUN:03:30"),
		Tags:                         map[string]string{"env": "prod"},
	})

	return servetest.Ref{"environment": "rt-airflow"}, err
}

func mwaaWant() servetest.Observed {
	return servetest.Observed{
		"environment.Environment.AirflowConfigurationOptions.core.default_timezone": `"utc"`,
		"environment.Environment.EnvironmentClass":                                  `"mw1.medium"`,
		"environment.Environment.LoggingConfiguration.TaskLogs.LogLevel":            `"WARNING"`,
		"environment.Environment.MaxWorkers":                                        `7`,
		"environment.Environment.NetworkConfiguration.SubnetIds.1":                  `"subnet-b"`,
		"environment.Environment.Schedulers":                                        `3`,
		"environment.Environment.Tags.env":                                          `"prod"`,
		"environment.Environment.WebserverAccessMode":                               `"PUBLIC_ONLY"`,
		"environment.Environment.WeeklyMaintenanceWindowStart":                      `"SUN:03:30"`,
	}
}

func mwaaRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := mwaa.NewFromConfig(rowConfig(e))
	obs := servetest.Observed{}

	return obs, awsGet(ctx, obs, "environment", c.GetEnvironment, &mwaa.GetEnvironmentInput{Name: aws.String(r["environment"])})
}

const transferRowKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIEKvcm91bmR0cmlwLWtleS1mb3ItdGVzdHMtb25seSEh rt@example"

func transferCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := transfer.NewFromConfig(rowConfig(e))
	tags := []transfertypes.Tag{{Key: aws.String("env"), Value: aws.String("prod")}}

	srv, err := c.CreateServer(ctx, &transfer.CreateServerInput{
		Domain: transfertypes.DomainS3, EndpointType: transfertypes.EndpointTypePublic,
		IdentityProviderType: transfertypes.IdentityProviderTypeServiceManaged, LoggingRole: aws.String(rowRoleARN),
		Protocols:          []transfertypes.Protocol{transfertypes.ProtocolSftp},
		SecurityPolicyName: aws.String("TransferSecurityPolicy-2024-01"), Tags: tags,
		PreAuthenticationLoginBanner: aws.String("before login"), PostAuthenticationLoginBanner: aws.String("after login"),
	})
	if err != nil {
		return nil, err
	}

	if _, err = c.CreateUser(ctx, &transfer.CreateUserInput{
		ServerId: srv.ServerId, UserName: aws.String("rt-user"), Role: aws.String(rowRoleARN), Tags: tags,
		HomeDirectoryType:     transfertypes.HomeDirectoryTypeLogical,
		HomeDirectoryMappings: []transfertypes.HomeDirectoryMapEntry{{Entry: aws.String("/"), Target: aws.String("/rt-bucket/home")}},
		PosixProfile:          &transfertypes.PosixProfile{Uid: aws.Int64(1000), Gid: aws.Int64(1001), SecondaryGids: []int64{7}},
	}); err != nil {
		return nil, err
	}

	key, err := c.ImportSshPublicKey(ctx, &transfer.ImportSshPublicKeyInput{
		ServerId: srv.ServerId, UserName: aws.String("rt-user"), SshPublicKeyBody: aws.String(transferRowKey),
	})
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"server": aws.ToString(srv.ServerId), "user": "rt-user", "key": aws.ToString(key.SshPublicKeyId)}, nil
}

func transferWant() servetest.Observed {
	return servetest.Observed{
		"server.Server.LoggingRole":                   quoted(rowRoleARN),
		"server.Server.PreAuthenticationLoginBanner":  `"before login"`,
		"server.Server.PostAuthenticationLoginBanner": `"after login"`,
		"server.Server.SecurityPolicyName":            `"TransferSecurityPolicy-2024-01"`,
		"server.Server.Tags.0.Value":                  `"prod"`,
		"server.Server.UserCount":                     `1`,
		"user.User.HomeDirectoryMappings.0.Target":    `"/rt-bucket/home"`,
		"user.User.PosixProfile.Gid":                  `1001`,
		"user.User.SshPublicKeys.0.SshPublicKeyBody":  quoted(transferRowKey),
		"user.User.Tags.0.Value":                      `"prod"`,
	}
}

func transferRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := transfer.NewFromConfig(rowConfig(e))
	obs := servetest.Observed{}
	server := aws.String(r["server"])

	return obs, errors.Join(
		awsGet(ctx, obs, "server", c.DescribeServer, &transfer.DescribeServerInput{ServerId: server}),
		awsGet(ctx, obs, "user", c.DescribeUser, &transfer.DescribeUserInput{ServerId: server, UserName: aws.String(r["user"])}),
	)
}

const ecsRowCluster = "rt-ecs"

func ecsCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := ecs.NewFromConfig(rowConfig(e))
	tags := []ecstypes.Tag{{Key: aws.String("env"), Value: aws.String("prod")}}

	if _, err := c.CreateCluster(ctx, &ecs.CreateClusterInput{
		ClusterName: aws.String(ecsRowCluster), Tags: tags,
		Settings: []ecstypes.ClusterSetting{{Name: ecstypes.ClusterSettingNameContainerInsights, Value: aws.String("enabled")}},
	}); err != nil {
		return nil, err
	}

	td, err := c.RegisterTaskDefinition(ctx, &ecs.RegisterTaskDefinitionInput{
		Family: aws.String("rt-task"), Cpu: aws.String("256"), Memory: aws.String("512"), NetworkMode: ecstypes.NetworkModeAwsvpc,
		RequiresCompatibilities: []ecstypes.Compatibility{ecstypes.CompatibilityFargate}, ExecutionRoleArn: aws.String(rowRoleARN),
		ContainerDefinitions: []ecstypes.ContainerDefinition{{
			Name: aws.String("web"), Image: aws.String("nginx:1.27"), Essential: aws.Bool(true),
			PortMappings: []ecstypes.PortMapping{{ContainerPort: aws.Int32(8080), Protocol: ecstypes.TransportProtocolTcp}},
			Environment:  []ecstypes.KeyValuePair{{Name: aws.String("MODE"), Value: aws.String("prod")}},
			HealthCheck:  &ecstypes.HealthCheck{Command: []string{"CMD-SHELL", "true"}, Interval: aws.Int32(20)},
		}},
		Volumes: []ecstypes.Volume{{Name: aws.String("data"), EfsVolumeConfiguration: &ecstypes.EFSVolumeConfiguration{
			FileSystemId: aws.String("fs-12345678"), RootDirectory: aws.String("/rt"),
		}}},
		Tags: tags,
	})
	if err != nil {
		return nil, err
	}

	svc, err := c.CreateService(ctx, &ecs.CreateServiceInput{
		Cluster: aws.String(ecsRowCluster), ServiceName: aws.String("rt-service"), TaskDefinition: td.TaskDefinition.TaskDefinitionArn,
		DesiredCount: aws.Int32(2), LaunchType: ecstypes.LaunchTypeFargate, EnableExecuteCommand: true, Tags: tags,
		PropagateTags: ecstypes.PropagateTagsService,
		DeploymentConfiguration: &ecstypes.DeploymentConfiguration{
			MaximumPercent: aws.Int32(150), MinimumHealthyPercent: aws.Int32(50),
			DeploymentCircuitBreaker: &ecstypes.DeploymentCircuitBreaker{Enable: true, Rollback: true},
		},
		NetworkConfiguration: &ecstypes.NetworkConfiguration{AwsvpcConfiguration: &ecstypes.AwsVpcConfiguration{
			Subnets: []string{"subnet-ecs"}, SecurityGroups: []string{"sg-ecs"}, AssignPublicIp: ecstypes.AssignPublicIpEnabled,
		}},
	})
	if err != nil {
		return nil, err
	}

	return servetest.Ref{
		"service": aws.ToString(svc.Service.ServiceArn), "task": aws.ToString(td.TaskDefinition.TaskDefinitionArn),
	}, ecsSettle(ctx, c, aws.ToString(svc.Service.ServiceArn))
}

// ecsSettle waits until the service runs its desired count, so the counts and
// events a read reports no longer move.
func ecsSettle(ctx context.Context, c *ecs.Client, service string) error {
	return ecs.NewServicesStableWaiter(c, func(o *ecs.ServicesStableWaiterOptions) {
		o.MinDelay, o.MaxDelay = 50*time.Millisecond, time.Second
	}).Wait(ctx, &ecs.DescribeServicesInput{Cluster: aws.String(ecsRowCluster), Services: []string{service}}, time.Minute)
}

func ecsWant() servetest.Observed {
	return servetest.Observed{
		"cluster.Clusters.0.Settings.0.Value":                                          `"enabled"`,
		"cluster.Clusters.0.Tags.0.Value":                                              `"prod"`,
		"service.Services.0.DeploymentConfiguration.DeploymentCircuitBreaker.Rollback": `true`,
		"service.Services.0.DeploymentConfiguration.MaximumPercent":                    `150`,
		"service.Services.0.DesiredCount":                                              `2`,
		"service.Services.0.EnableExecuteCommand":                                      `true`,
		"service.Services.0.NetworkConfiguration.AwsvpcConfiguration.SecurityGroups.0": `"sg-ecs"`,
		"service.Services.0.RunningCount":                                              `2`,
		"service.Services.0.Tags.0.Value":                                              `"prod"`,
		"task.Tags.0.Value":                                                            `"prod"`,
		"task.TaskDefinition.ContainerDefinitions.0.Environment.0.Value":               `"prod"`,
		"task.TaskDefinition.ContainerDefinitions.0.HealthCheck.Interval":              `20`,
		"task.TaskDefinition.Volumes.0.EfsVolumeConfiguration.RootDirectory":           `"/rt"`,
	}
}

func ecsRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := ecs.NewFromConfig(rowConfig(e))
	obs := servetest.Observed{}

	err := errors.Join(
		awsGet(ctx, obs, "service", c.DescribeServices, &ecs.DescribeServicesInput{
			Cluster: aws.String(ecsRowCluster), Services: []string{r["service"]}, Include: []ecstypes.ServiceField{ecstypes.ServiceFieldTags},
		}),
		awsGet(ctx, obs, "task", c.DescribeTaskDefinition, &ecs.DescribeTaskDefinitionInput{
			TaskDefinition: aws.String(r["task"]), Include: []ecstypes.TaskDefinitionField{ecstypes.TaskDefinitionFieldTags},
		}),
		awsGet(ctx, obs, "cluster", c.DescribeClusters, &ecs.DescribeClustersInput{
			Clusters: []string{ecsRowCluster}, Include: []ecstypes.ClusterField{ecstypes.ClusterFieldSettings, ecstypes.ClusterFieldTags},
		}),
	)
	if err != nil {
		return nil, err
	}

	tasks, err := c.ListTasks(ctx, &ecs.ListTasksInput{Cluster: aws.String(ecsRowCluster)})
	if err != nil {
		return nil, err
	}

	slices.Sort(tasks.TaskArns)

	return obs, awsGet(ctx, obs, "tasks", c.DescribeTasks, &ecs.DescribeTasksInput{
		Cluster: aws.String(ecsRowCluster), Tasks: tasks.TaskArns,
	})
}
