package kafka_test

import (
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awskafka "github.com/aws/aws-sdk-go-v2/service/kafka"
	kafkatypes "github.com/aws/aws-sdk-go-v2/service/kafka/types"
)

// TestSDKDescribeClusterV2ProvisionedBlock: DescribeClusterV2 answers client
// authentication, logging and open monitoring in the provisioned block.
func TestSDKDescribeClusterV2ProvisionedBlock(t *testing.T) {
	c := newKafkaClient(t)

	created, err := c.CreateClusterV2(t.Context(), &awskafka.CreateClusterV2Input{
		ClusterName: aws.String("auth"),
		Provisioned: &kafkatypes.ProvisionedRequest{
			KafkaVersion: aws.String("3.6.0"), NumberOfBrokerNodes: aws.Int32(3),
			BrokerNodeGroupInfo: &kafkatypes.BrokerNodeGroupInfo{
				ClientSubnets: []string{"subnet-a", "subnet-b", "subnet-c"}, InstanceType: aws.String("kafka.m5.large"),
			},
			ClientAuthentication: &kafkatypes.ClientAuthentication{Sasl: &kafkatypes.Sasl{Iam: &kafkatypes.Iam{Enabled: aws.Bool(true)}}},
			LoggingInfo: &kafkatypes.LoggingInfo{BrokerLogs: &kafkatypes.BrokerLogs{
				CloudWatchLogs: &kafkatypes.CloudWatchLogs{Enabled: aws.Bool(true), LogGroup: aws.String("msk")},
			}},
			OpenMonitoring: &kafkatypes.OpenMonitoringInfo{Prometheus: &kafkatypes.PrometheusInfo{
				JmxExporter: &kafkatypes.JmxExporterInfo{EnabledInBroker: aws.Bool(true)},
			}},
		},
	})
	if err != nil {
		t.Fatalf("CreateClusterV2: %v", err)
	}

	out, err := c.DescribeClusterV2(t.Context(), &awskafka.DescribeClusterV2Input{ClusterArn: created.ClusterArn})
	if err != nil {
		t.Fatalf("DescribeClusterV2: %v", err)
	}

	p := out.ClusterInfo.Provisioned
	if p.ClientAuthentication == nil || p.ClientAuthentication.Sasl == nil || !aws.ToBool(p.ClientAuthentication.Sasl.Iam.Enabled) {
		t.Errorf("clientAuthentication = %+v, want SASL/IAM on", p.ClientAuthentication)
	}

	if p.LoggingInfo == nil || aws.ToString(p.LoggingInfo.BrokerLogs.CloudWatchLogs.LogGroup) != "msk" {
		t.Errorf("loggingInfo = %+v, want the log group", p.LoggingInfo)
	}

	if p.OpenMonitoring == nil || !aws.ToBool(p.OpenMonitoring.Prometheus.JmxExporter.EnabledInBroker) {
		t.Errorf("openMonitoring = %+v, want the JMX exporter on", p.OpenMonitoring)
	}
}
