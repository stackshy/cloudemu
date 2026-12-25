package efs

import (
	"context"
	"sort"
	"time"

	"github.com/stackshy/cloudemu/v2/services/efs/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// AWS/EFS CloudWatch metrics
// (https://docs.aws.amazon.com/efs/latest/ug/efs-metrics.html).
//
// Real EFS pushes its metrics on a schedule, not per request: "Amazon EFS metric
// data is automatically sent to CloudWatch at 1-minute periods, unless noted"
// (https://docs.aws.amazon.com/efs/latest/ug/monitoring-cloudwatch.html), and
// StorageBytes "is emitted to CloudWatch every 15 minutes". Tick does the same
// on the shared serve scheduler.
//
// Only metrics whose values cloudemu actually knows are published:
//
//   - StorageBytes (Bytes) on FileSystemId + StorageClass, for the Total,
//     Standard and IA classes, from the file system's stored SizeInBytes. The
//     Archive, IASizeOverhead and ArchiveSizeOverhead classes are not modeled.
//   - PermittedThroughput (Bytes/Second) on FileSystemId. Provisioned: the
//     provisioned amount. Bursting: cloudemu never drains burst credits, so the
//     balance is always positive and the value is the documented burst rate
//     (see burstPermittedThroughput). Elastic: the regional elastic write quota
//     (see elasticPermittedThroughput).
//
// The I/O metrics (TotalIOBytes, DataReadIOBytes, MeteredIOBytes, ...),
// ClientConnections, PercentIOLimit and BurstCreditBalance describe NFS traffic
// and credit accounting that cloudemu does not serve, and TimeSinceLastSync
// needs real replication, so none of them is published.
const (
	metricsNamespace = "AWS/EFS"

	dimFileSystemID = "FileSystemId"
	dimStorageClass = "StorageClass"

	metricStorageBytes        = "StorageBytes"
	metricPermittedThroughput = "PermittedThroughput"

	unitBytes          = "Bytes"
	unitBytesPerSecond = "Bytes/Second"

	bytesPerMiB = 1 << 20

	// throughputInterval is how often the 1-minute metrics are published.
	throughputInterval = time.Minute
	// storageInterval is how often StorageBytes is published.
	storageInterval = 15 * time.Minute
)

// SetMonitoring wires the CloudWatch backend that receives the AWS/EFS metrics.
// Nil-safe: with no backend wired nothing is published.
func (m *Mock) SetMonitoring(mon mondriver.Monitoring) {
	m.monitoring = mon
}

// Tick finishes the lifecycle transitions whose windows have elapsed (a
// "deleting" file system or mount target is removed) and publishes the AWS/EFS
// metrics that are due at now for every available file system. It reports
// whether it changed state: a reap, or published metrics (the datapoints land
// in CloudWatch's persisted state and the sample times in EFS's). It has the
// config.Tickable signature of the shared serve scheduler; library mode never
// calls it, so tests drive it with a FakeClock. Each file system is sampled in
// its own store write and everything is published after the writes.
func (m *Mock) Tick(_ context.Context, now time.Time) bool {
	var (
		data    []mondriver.MetricDatum
		changed bool
	)

	ids := m.fileSystems.Keys()
	sort.Strings(ids)

	for _, id := range ids {
		fd, ok, reaped := m.settleFS(id)
		changed = changed || reaped

		if !ok || m.monitoring == nil {
			continue
		}

		data = append(data, m.dueMetrics(fd, now)...)
	}

	if len(data) > 0 {
		_ = m.monitoring.PutMetricData(context.Background(), data)

		changed = true
	}

	return changed
}

// dueMetrics samples fd's metrics that are due at now and records the sample
// times. A file system that is still creating or already deleting reports
// nothing.
func (m *Mock) dueMetrics(fd *fsData, now time.Time) []mondriver.MetricDatum {
	var data []mondriver.MetricDatum

	_ = m.editFS(fd.fs.FileSystemID, func(cur *fsData) error {
		data = m.sampleMetrics(cur, now)

		return nil
	})

	return data
}

// sampleMetrics returns fd's metrics that are due at now and records the
// sample times on fd, a copy being edited.
func (m *Mock) sampleMetrics(fd *fsData, now time.Time) []mondriver.MetricDatum {
	if m.fsStateLocked(fd) != driver.StateAvailable {
		return nil
	}

	id := fd.fs.FileSystemID

	var data []mondriver.MetricDatum

	if due(fd.storageSampleAt, now, storageInterval) {
		fd.storageSampleAt = now

		for _, c := range []struct {
			class string
			value int64
		}{
			{"Total", fd.fs.SizeInBytes.Value},
			{"Standard", fd.fs.SizeInBytes.ValueInStandard},
			{"IA", fd.fs.SizeInBytes.ValueInIA},
		} {
			data = append(data, mondriver.MetricDatum{
				Namespace: metricsNamespace, MetricName: metricStorageBytes,
				Value: float64(c.value), Unit: unitBytes, Timestamp: now,
				Dimensions: map[string]string{dimFileSystemID: id, dimStorageClass: c.class},
			})
		}
	}

	if due(fd.throughputSampleAt, now, throughputInterval) {
		fd.throughputSampleAt = now

		data = append(data, mondriver.MetricDatum{
			Namespace: metricsNamespace, MetricName: metricPermittedThroughput,
			Value: m.permittedThroughput(&fd.fs), Unit: unitBytesPerSecond, Timestamp: now,
			Dimensions: map[string]string{dimFileSystemID: id},
		})
	}

	return data
}

// due reports whether a metric last sampled at last is due again at now.
func due(last, now time.Time, interval time.Duration) bool {
	return last.IsZero() || now.Sub(last) >= interval
}

const (
	bytesPerTiB = 1 << 40
	bytesPerGiB = 1 << 30

	// burstMiBpsPerTiB and burstMinMiBps: "When burst credits are available, a
	// file system can drive throughput up to 100 MiBps per TiB in Standard
	// storage ..., up to the AWS Region limit, with a minimum of 100 MiBps"
	// (https://docs.aws.amazon.com/efs/latest/ug/performance.html).
	burstMiBpsPerTiB = 100
	burstMinMiBps    = 100

	// Regional write quotas in GiBps; the higher-quota regions are listed in
	// burstHighRegion and elasticHighRegion, every other region gets the lower
	// value. https://docs.aws.amazon.com/efs/latest/ug/limits.html
	// Bursting, "Maximum write throughput": 3 GiBps in us-east-1, us-east-2,
	// us-west-2, ap-southeast-2, eu-west-1; 1 GiBps in all other regions.
	burstWriteHighGiBps = 3
	burstWriteLowGiBps  = 1
	// Elastic, "Maximum write throughput (metered throughput)": 5 GiBps in
	// us-east-1, us-east-2, us-west-2, ap-south-1, ap-northeast-2,
	// ap-southeast-1, ap-southeast-2, ap-northeast-1, eu-central-1, eu-west-1,
	// eu-west-2; 1 GiBps in all other regions.
	elasticWriteHighGiBps = 5
	elasticWriteLowGiBps  = 1
)

// burstHighRegion and elasticHighRegion report whether a region is on the higher
// quota row of each table. The five bursting regions are also on the elastic row.
func burstHighRegion(region string) bool {
	switch region {
	case "us-east-1", "us-east-2", "us-west-2", "ap-southeast-2", "eu-west-1":
		return true
	}

	return false
}

func elasticHighRegion(region string) bool {
	switch region {
	case "ap-south-1", "ap-northeast-2", "ap-southeast-1", "ap-northeast-1", "eu-central-1", "eu-west-2":
		return true
	}

	return burstHighRegion(region)
}

// permittedThroughput is the PermittedThroughput value (bytes/second) for a file
// system: "the maximum amount of throughput that a file system can drive"
// (https://docs.aws.amazon.com/efs/latest/ug/efs-metrics.html).
func (m *Mock) permittedThroughput(fs *driver.FileSystem) float64 {
	switch fs.ThroughputMode {
	case driver.ThroughputProvisioned:
		return fs.ProvisionedThroughputInMibps * bytesPerMiB
	case driver.ThroughputElastic:
		return m.elasticPermittedThroughput()
	default:
		return m.burstPermittedThroughput(fs.SizeInBytes.ValueInStandard)
	}
}

// burstPermittedThroughput is the bursting value. The metric is "a function of
// the file system size and BurstCreditBalance"; cloudemu has no credit drain, so
// credits are always available and the burst rate applies: 100 MiBps per TiB of
// Standard storage, minimum 100 MiBps, capped at the regional bursting write
// limit. Using the write limit as the cap (rather than the read limit) is an
// inference: the metric is a single number and the elastic definition uses write.
func (m *Mock) burstPermittedThroughput(standardBytes int64) float64 {
	rate := float64(standardBytes) / bytesPerTiB * burstMiBpsPerTiB
	if rate < burstMinMiBps {
		rate = burstMinMiBps
	}

	limit := float64(burstWriteLowGiBps)
	if burstHighRegion(m.opts.Region) {
		limit = burstWriteHighGiBps
	}

	return min(rate*bytesPerMiB, limit*bytesPerGiB)
}

// elasticPermittedThroughput is the elastic value: "For file systems using
// Elastic throughput, this value reflects the maximum write throughput of the
// file system". The regional elastic write quota stands in as the per-file-system
// maximum (the quota table is per file system, for Regional file systems; One
// Zone file systems use the same figure).
func (m *Mock) elasticPermittedThroughput() float64 {
	if elasticHighRegion(m.opts.Region) {
		return elasticWriteHighGiBps * bytesPerGiB
	}

	return elasticWriteLowGiBps * bytesPerGiB
}
