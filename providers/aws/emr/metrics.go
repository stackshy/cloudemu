package emr

import (
	"context"
	"time"

	"github.com/stackshy/cloudemu/v2/services/emr/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// AWS/ElasticMapReduce CloudWatch metrics for running clusters
// (https://docs.aws.amazon.com/emr/latest/ManagementGuide/UsingEMR_ViewingMetrics.html).
//
// Real EMR pushes cluster metrics to CloudWatch under AWS/ElasticMapReduce on
// the JobFlowId dimension at a 5-minute interval. Tick does the same on the
// serve scheduler for every non-terminal cluster.
//
// Only metrics whose values follow directly from the cluster, step, and
// instance-group state modeled here are emitted:
//   - IsIdle (1 when no step is RUNNING, 0 otherwise)
//   - AppsPending, AppsRunning, AppsCompleted
//   - ContainerAllocated (running steps) and ContainerPending (pending steps)
//   - CoreNodesRunning, CoreNodesPending (only when a CORE group exists)
//   - TotalNodesRunning, TotalNodesRequested (only when an auto-termination policy is enabled)
//
// Hadoop-1-only metrics (JobsRunning, TaskNodesRunning, TaskNodesPending) are
// omitted because cloudemu models release-label (YARN / Hadoop 2.x+) clusters
// rather than legacy AMI 2.x clusters, and managed scaling is not modeled.
// HDFS storage/I/O metrics (HDFSUtilization, HDFSBytesRead, MissingBlocks),
// YARN memory host telemetry (MemoryTotalMB, ...), and S3 throughput metrics are
// omitted because cloudemu models the EMR control plane rather than running
// HDFS or YARN workloads.
const (
	metricsNamespace = "AWS/ElasticMapReduce"
	dimJobFlowID     = "JobFlowId"
	unitCount        = "Count"

	// metricInterval is EMR's documented 5-minute CloudWatch emission period.
	metricInterval = 5 * time.Minute

	groupTypeCore = "CORE"
)

type clusterMetricSummary struct {
	id                 string
	appsPending        int
	appsRunning        int
	appsCompleted      int
	hasAutoTermination bool
	totalRunning       int
	totalReq           int
	hasCore            bool
	coreRunning        int
	corePending        int
}

// SetMonitoring wires the CloudWatch backend that receives AWS/ElasticMapReduce
// metrics. Nil-safe: with no backend wired nothing is published.
func (s *Mock) SetMonitoring(mon mondriver.Monitoring) {
	s.sampleMu.Lock()
	s.monitoring = mon
	s.sampleMu.Unlock()
}

// Tick publishes AWS/ElasticMapReduce metrics for every live cluster whose last
// sample is at least 5 minutes old (or has not yet been sampled). It satisfies
// config.Tickable for the serve scheduler; library mode drives it directly.
func (s *Mock) Tick(_ context.Context, now time.Time) bool {
	s.sampleMu.Lock()
	mon := s.monitoring
	s.sampleMu.Unlock()

	if mon == nil {
		return false
	}

	if now.IsZero() {
		now = s.clock.Now()
	}

	now = now.UTC()

	live, summaries := s.collectLiveSummaries()
	data := s.sampleDueMetrics(live, summaries, now)

	if len(data) == 0 {
		return false
	}

	_ = mon.PutMetricData(context.Background(), data)

	return true
}

func (s *Mock) collectLiveSummaries() (live map[string]struct{}, summaries []clusterMetricSummary) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	live = make(map[string]struct{}, len(s.order))
	summaries = make([]clusterMetricSummary, 0, len(s.order))

	for _, id := range s.order {
		c, ok := s.clusters.Get(id)
		if !ok || c == nil || isTerminal(c.State) {
			continue
		}

		live[id] = struct{}{}

		summaries = append(summaries, summarizeClusterMetrics(c))
	}

	return live, summaries
}

func (s *Mock) sampleDueMetrics(
	live map[string]struct{}, summaries []clusterMetricSummary, now time.Time,
) []mondriver.MetricDatum {
	s.sampleMu.Lock()
	defer s.sampleMu.Unlock()

	for id := range s.lastSample {
		if _, ok := live[id]; !ok {
			delete(s.lastSample, id)
		}
	}

	var data []mondriver.MetricDatum

	for i := range summaries {
		sum := &summaries[i]
		if last, ok := s.lastSample[sum.id]; ok && now.Sub(last) < metricInterval {
			continue
		}

		s.lastSample[sum.id] = now
		data = append(data, clusterMetricData(sum, now)...)
	}

	return data
}

func summarizeClusterMetrics(c *driver.Cluster) clusterMetricSummary {
	sum := clusterMetricSummary{
		id:                 c.ID,
		hasAutoTermination: c.IdleTimeout != nil,
	}

	for _, st := range c.Steps {
		switch st.State {
		case stepPending:
			sum.appsPending++
		case stepRunning:
			sum.appsRunning++
		case stepCompleted:
			sum.appsCompleted++
		}
	}

	for _, g := range c.InstanceGroups {
		running := int(g.Running)
		requested := int(g.Requested)
		pending := max(0, requested-running)
		sum.totalRunning += running
		sum.totalReq += requested

		if g.GroupType == groupTypeCore {
			sum.hasCore = true
			sum.coreRunning += running
			sum.corePending += pending
		}
	}

	return sum
}

func clusterMetricData(sum *clusterMetricSummary, now time.Time) []mondriver.MetricDatum {
	dims := map[string]string{dimJobFlowID: sum.id}
	datum := func(name string, value float64) mondriver.MetricDatum {
		return mondriver.MetricDatum{
			Namespace:  metricsNamespace,
			MetricName: name,
			Value:      value,
			Unit:       unitCount,
			Dimensions: dims,
			Timestamp:  now,
		}
	}

	isIdle := 1.0
	if sum.appsRunning > 0 {
		isIdle = 0
	}

	data := []mondriver.MetricDatum{
		datum("IsIdle", isIdle),
		datum("AppsPending", float64(sum.appsPending)),
		datum("AppsRunning", float64(sum.appsRunning)),
		datum("AppsCompleted", float64(sum.appsCompleted)),
		datum("ContainerAllocated", float64(sum.appsRunning)),
		datum("ContainerPending", float64(sum.appsPending)),
	}

	if sum.hasAutoTermination {
		data = append(data,
			datum("TotalNodesRunning", float64(sum.totalRunning)),
			datum("TotalNodesRequested", float64(sum.totalReq)),
		)
	}

	if sum.hasCore {
		data = append(data,
			datum("CoreNodesRunning", float64(sum.coreRunning)),
			datum("CoreNodesPending", float64(sum.corePending)),
		)
	}

	return data
}
