package backup

import (
	"context"
	"strings"

	"github.com/stackshy/cloudemu/v2/services/backup/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// AWS/Backup metrics count jobs and recovery points by the state they enter, on
// the resource type and vault name dimensions.
const (
	metricsNamespace = "AWS/Backup"
	unitCount        = "Count"
	dimResourceType  = "ResourceType"
	dimVaultName     = "BackupVaultName"
)

// metricPoint is one count of a metric.
type metricPoint struct {
	name, resourceType, vault string
}

// SetMonitoring wires the CloudWatch backend that receives the AWS/Backup
// metrics. Nil-safe: with no backend wired nothing is published.
func (m *Mock) SetMonitoring(mon mondriver.Monitoring) { m.monitoring = mon }

// title turns a state such as COMPLETED into its metric name suffix, Completed.
func title(state string) string { return state[:1] + strings.ToLower(state[1:]) }

func pointMetric(p *driver.RecoveryPoint, suffix string) metricPoint {
	return metricPoint{name: "NumberOfRecoveryPoints" + suffix, resourceType: p.ResourceType, vault: p.BackupVaultName}
}

func (m *Mock) publishMetric(ctx context.Context, p metricPoint) {
	if m.monitoring == nil || p.name == "" {
		return
	}

	_ = m.monitoring.PutMetricData(ctx, []mondriver.MetricDatum{{
		Namespace: metricsNamespace, MetricName: p.name, Value: 1, Unit: unitCount, Timestamp: m.now(),
		Dimensions: map[string]string{dimResourceType: p.resourceType, dimVaultName: p.vault},
	}})
}
