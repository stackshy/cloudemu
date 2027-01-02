package aws_test

import (
	"slices"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/aws"
)

// TestTickOrder checks the serve ticker reaches the region's own time-driven
// services, so queue gauges, service metrics, due alarms, parameter policies,
// quota requests under review, settling stack operations and Batch and Backup
// state-change events run without a read. The metric producers come before
// CloudWatch, so alarms see the metrics published in the same tick. SSM,
// CloudFormation and Batch come after them, and Config last, so it records what
// the others changed.
func TestTickOrder(t *testing.T) {
	p := aws.New()

	got := p.Tickables()
	want := []config.Tickable{
		p.ELB, p.SQS, p.RDS, p.Redshift, p.EMR, p.EFS, p.OpenSearch, p.AppFlow, p.Backup, p.Kafka, p.ServiceQuotas,
		p.Athena,
		p.CloudWatch,
		p.SSM, p.Batch, p.CloudFormation,
		p.Config,
	}

	if !slices.Equal(got, want) {
		t.Fatalf("Tickables() = %T, want %T", got, want)
	}
}
