// Package settle models AWS asynchronous resource-state transitions
// (pending->running, creating->available, PENDING_VALIDATION->ISSUED, ...) as a
// lazy, read-time overlay driven purely by a clock.
//
// A resource stores its FINAL settled state (what the logical state machine and
// internal consumers expect) plus a Window recording an intermediate state and
// the instant it settles. Describe/Get emits Window.Observe(clock.Now(), final):
// the intermediate value until readyAt, then the final value. Observe never
// mutates, so it composes with a provider's existing read lock with no
// escalation, and it uses no goroutines or timers: advancing a FakeClock (in
// tests) or wall-clock (under `cloudemu serve`) is what moves the observed
// state. The zero-value Window is inactive: Observe returns the final state
// unconditionally, which preserves the synchronous behavior callers had before
// any settling was configured.
package settle

import (
	"sync"
	"time"
)

// Default settle durations per resource type. They are deliberately small so a
// real SDK waiter (whose minimum poll delay is 15-30s) succeeds on its first
// poll, while an immediate Describe still observes the intermediate state.
const (
	DefaultInstanceSettle    = 2 * time.Second // EC2 instance pending->running
	DefaultVolumeSettle      = 1 * time.Second // EBS volume creating->available
	DefaultDBInstanceSettle  = 3 * time.Second // RDS instance creating->available
	DefaultDBSnapshotSettle  = 2 * time.Second // RDS snapshot creating->available
	DefaultDBRebootSettle    = 1 * time.Second // RDS available->rebooting->available
	DefaultCertificateSettle = 2 * time.Second // ACM PENDING_VALIDATION->ISSUED
	DefaultExecutionSettle   = 1 * time.Second // SFN RUNNING->SUCCEEDED
	DefaultLBSettle          = 2 * time.Second // ELBv2 provisioning->active

	DefaultExperimentInitiateSettle = 1 * time.Second // FIS experiment initiating->running

	DefaultCommandDeliverySettle = 1 * time.Second // SSM Run Command invocation Pending->InProgress
	DefaultCommandRunSettle      = 5 * time.Second // SSM Run Command invocation InProgress->Success

	DefaultCacheSettle       = 2 * time.Second // ElastiCache/Redis/Memorystore creating->available
	DefaultCacheModifySettle = 1 * time.Second // cache modifying->available
	DefaultAssociationSettle = 2 * time.Second // AppSync domain API association PROCESSING->SUCCESS
	DefaultClusterSettle     = 3 * time.Second // Redshift/MemoryDB/Bigtable creating->available
	DefaultWarehouseResize   = 2 * time.Second // Redshift resizing->available
	DefaultCloudSQLSettle    = 3 * time.Second // Cloud SQL PENDING_CREATE->RUNNABLE
	DefaultAzureDBSettle     = 3 * time.Second // Azure SQL/flex Creating->Succeeded/Ready
	DefaultKeyspacesSettle   = 2 * time.Second // Keyspaces table CREATING->ACTIVE
	DefaultPrometheusSettle  = 2 * time.Second // APS workspace, scraper, ... CREATING/UPDATING->ACTIVE

	DefaultGKEClusterSettle   = 3 * time.Second // GKE cluster PROVISIONING->RUNNING
	DefaultGKENodePoolSettle  = 2 * time.Second // GKE node pool PROVISIONING->RUNNING
	DefaultGKEReconcileSettle = 1 * time.Second // GKE node pool RECONCILING->RUNNING (resize/mutate)
	DefaultECSTaskStartSettle = 2 * time.Second // ECS task PROVISIONING/PENDING->RUNNING
	DefaultECSTaskStopSettle  = 1 * time.Second // ECS task STOPPING/DEPROVISIONING->STOPPED

	DefaultECSDeploymentSettle = 3 * time.Second // ECS service deployment IN_PROGRESS->SUCCESSFUL

	DefaultTargetHealthSettle = 2 * time.Second // ELBv2 target initial->healthy
	DefaultTargetDrainSettle  = 2 * time.Second // ELBv2 target draining->removed

	DefaultStackSettle = 5 * time.Second // CloudFormation stack *_IN_PROGRESS->*_COMPLETE

	DefaultEndpointSettle       = 2 * time.Second // SageMaker endpoint Creating->InService
	DefaultEndpointUpdateSettle = 1 * time.Second // SageMaker endpoint Updating->InService
	DefaultEndpointDeleteSettle = 1 * time.Second // SageMaker endpoint Deleting->gone
	DefaultNotebookUpdateSettle = 2 * time.Second // SageMaker notebook instance Updating->Stopped
	DefaultJobStageSettle       = 1 * time.Second // SageMaker job: time spent in each stage (Starting, Training, ...)
	DefaultJobStopSettle        = 1 * time.Second // SageMaker job Stopping->Stopped
	DefaultProjectSettle        = 3 * time.Second // SageMaker project CreateInProgress->CreateCompleted
	DefaultScheduleSettle       = 3 * time.Second // SageMaker monitoring schedule Pending->Scheduled
	DefaultWorkforceSettle      = 3 * time.Second // SageMaker workforce Initializing/Updating->Active

	DefaultLatticeSettle = 2 * time.Second // VPC Lattice resource CREATE_IN_PROGRESS->ACTIVE

	DefaultEventBridgeEndpointSettle = 2 * time.Second // EventBridge global endpoint CREATING/UPDATING->ACTIVE

	DefaultBedrockFlowExecutionSettle = 2 * time.Second // Bedrock flow execution Running->Succeeded

	DefaultBedrockIngestionSettle = 2 * time.Second // Bedrock KB ingestion job IN_PROGRESS->COMPLETE

	DefaultFlowOperationSettle = 2 * time.Second // Network Firewall flow operation IN_PROGRESS->COMPLETED

	// DefaultFlowRunSettle is how long an AppFlow run stays InProgress. It is long
	// enough for a real CLI or SDK client to call CancelFlowExecutions on it.
	DefaultFlowRunSettle    = 5 * time.Second
	DefaultFlowCancelSettle = 1 * time.Second // AppFlow run CancelStarted->Canceled

	DefaultExportTaskPendingSettle = 1 * time.Second // CloudWatch Logs export task PENDING->RUNNING
	DefaultExportTaskRunSettle     = 2 * time.Second // CloudWatch Logs export task RUNNING->COMPLETED

	// S3 RestoreObject ongoing-request="true"->"false", by retrieval tier.
	DefaultRestoreExpeditedSettle = 1 * time.Second
	DefaultRestoreStandardSettle  = 3 * time.Second
	DefaultRestoreBulkSettle      = 5 * time.Second

	// DefaultBatchJobPhase is how long an AWS Batch job dwells in SUBMITTED,
	// RUNNABLE and STARTING before moving on; RUNNING lasts
	// DefaultBatchJobRunDwell.
	DefaultBatchJobPhase = 1 * time.Second

	// DefaultBatchJobRunDwell is how long an AWS Batch job stays RUNNING. It is
	// longer than the other phases so a real CLI or SDK client can observe a
	// running job and call TerminateJob on it before it finishes.
	DefaultBatchJobRunDwell = 5 * time.Second

	// DefaultEMRPhase is how long an EMR cluster dwells in STARTING,
	// BOOTSTRAPPING and TERMINATING, a canceled running step in CANCEL_PENDING
	// and a notebook execution in each of its phases.
	DefaultEMRPhase = 1 * time.Second

	// DefaultEMRStepRun is how long an EMR step stays RUNNING. Like
	// DefaultBatchJobRunDwell it leaves a client time to cancel it.
	DefaultEMRStepRun = 5 * time.Second

	DefaultImageScanSettle        = 2 * time.Second // ECR image scan IN_PROGRESS->COMPLETE
	DefaultLifecyclePreviewSettle = 1 * time.Second // ECR lifecycle policy preview IN_PROGRESS->COMPLETE

	DefaultLambdaCreateSettle = 1 * time.Second // Lambda function State Pending->Active
	DefaultLambdaUpdateSettle = 1 * time.Second // Lambda LastUpdateStatus InProgress->Successful

	DefaultKeyStateSettle = 1 * time.Second // OCI Vault key ENABLING->ENABLED, DISABLING->DISABLED

	DefaultDistributionSettle = 2 * time.Second // CloudFront distribution InProgress->Deployed
	DefaultInvalidationSettle = 1 * time.Second // CloudFront invalidation InProgress->Completed

	DefaultGrafanaWorkspaceSettle = 2 * time.Second // Managed Grafana workspace CREATING/UPDATING/DELETING->settled
	DefaultQuotaReviewSettle      = 3 * time.Second // Service Quotas increase request PENDING->APPROVED

	DefaultResourceIndexSettle = 2 * time.Second // Resource Explorer index CREATING/UPDATING->ACTIVE
)

// Window is a read-time overlay describing a resource still settling into its
// final state. The zero value is inactive.
type Window struct {
	// Intermediate is the state observed before the window elapses (e.g.
	// "pending", "creating", "PENDING_VALIDATION", "RUNNING", "rebooting").
	Intermediate string
	// ReadyAt is when the final state becomes observable.
	ReadyAt time.Time
	active  bool
}

// Pending builds a window that shows intermediate until createdAt+d, then the
// final state. A non-positive d yields an inactive (zero-equivalent) window, so
// a single call site cleanly expresses "async disabled".
func Pending(intermediate string, createdAt time.Time, d time.Duration) Window {
	if d <= 0 {
		return Window{}
	}

	return Window{Intermediate: intermediate, ReadyAt: createdAt.Add(d), active: true}
}

// Observe returns the state to report at now: the intermediate value while the
// window is active and unelapsed, otherwise final.
func (w Window) Observe(now time.Time, final string) string {
	if w.active && now.Before(w.ReadyAt) {
		return w.Intermediate
	}

	return final
}

// Settled reports whether the window has elapsed (or was never active). Useful
// for progress fields such as RDS snapshot PercentProgress (0 while unsettled,
// 100 once settled).
func (w Window) Settled(now time.Time) bool {
	return !(w.active && now.Before(w.ReadyAt))
}

// Set is a keyed collection of settle Windows, one per resource id. A provider
// holds one Set per resource kind whose stored struct is a SHARED driver type
// (so a per-struct settle field is unavailable): the RDS instSettle/snapSettle
// pattern, generalized. All methods are safe for concurrent use; the zero value
// is not usable, so construct with NewSet. Set wraps the proven Window primitive
// and imports only "sync" and "time"; callers pass now (from config.Clock) so
// settle stays dependency-free.
type Set struct {
	mu sync.RWMutex
	m  map[string]Window
}

// NewSet returns an empty, ready-to-use Set.
func NewSet() *Set {
	return &Set{m: map[string]Window{}}
}

// Begin records that id is settling from intermediate to its (stored) final
// state over createdAt+d. A non-positive d clears any window for id, i.e. the
// resource is immediately observed as final. This is the single opt-in call:
// set.Begin(id, StateCreating, now, m.opts.SettleDuration(settle.DefaultX)).
func (s *Set) Begin(id, intermediate string, createdAt time.Time, d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if d <= 0 {
		delete(s.m, id)

		return
	}

	s.m[id] = Pending(intermediate, createdAt, d)
}

// State overlays id's window onto final: the intermediate value while the
// window is active and unelapsed, else final. Absent id -> final. This is the
// read-path call that replaces a bare final on Describe/List/Get.
func (s *Set) State(id string, now time.Time, final string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if w, ok := s.m[id]; ok {
		return w.Observe(now, final)
	}

	return final
}

// Settled reports whether id's window has elapsed (or none exists). For
// progress fields and LRO done-flags (snapshot PercentProgress, Bigtable
// operation.done).
func (s *Set) Settled(id string, now time.Time) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if w, ok := s.m[id]; ok {
		return w.Settled(now)
	}

	return true
}

// Window returns id's window, or the inactive zero Window when id has none. It
// lets a dependent resource share the exact deadline of the window it is tied to
// (for example a Lambda version cut during an update settles with that update).
func (s *Set) Window(id string) Window {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.m[id]
}

// Clear drops id's window (on delete, or when a terminal state is reached and
// the window is no longer needed). Idempotent.
func (s *Set) Clear(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	delete(s.m, id)
}
