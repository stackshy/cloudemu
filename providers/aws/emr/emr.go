// Package emr implements the in-memory AWS EMR control plane.
package emr

import (
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/awsevents"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/settle"
	"github.com/stackshy/cloudemu/v2/services/emr/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// Cluster lifecycle states (the EMR ClusterState enum without
// TERMINATED_WITH_ERRORS, which the emulator never reaches because nothing
// fails). See lifecycle.go for how a cluster moves between them.
const (
	stateStarting      = "STARTING"
	stateBootstrapping = "BOOTSTRAPPING"
	stateRunning       = "RUNNING"
	stateWaiting       = "WAITING"
	stateTerminating   = "TERMINATING"
	stateTerminated    = "TERMINATED"
)

// Step states.
const (
	stepPending       = "PENDING"
	stepRunning       = "RUNNING"
	stepCompleted     = "COMPLETED"
	stepCancelPending = "CANCEL_PENDING"
	stepCancelled     = "CANCELLED" //nolint:misspell // EMR StepState wire value is spelled CANCELLED
)

// Instance-group, instance-fleet and instance states. Nodes follow their
// cluster: they provision and bootstrap with it, run while it is up and end
// with it.
const (
	nodeProvisioning  = "PROVISIONING"
	nodeBootstrapping = "BOOTSTRAPPING"
	nodeRunning       = "RUNNING"
	nodeTerminating   = "TERMINATING"
	nodeTerminated    = "TERMINATED"
)

const (
	marketOnDemand = "ON_DEMAND"
	marketSpot     = "SPOT"

	roleMaster = "MASTER"
	roleCore   = "CORE"
	roleTask   = "TASK"

	collectionGroup = "INSTANCE_GROUP"
	collectionFleet = "INSTANCE_FLEET"
)

// idHexWidth is the width of the uppercase-hex suffix in a generated
// cluster/step id (j-XXXXXXXXXXXXX), matching EMR's 13-character shape.
const idHexWidth = 13

// Mock is the in-memory EMR backend. The mutex protects compound operations
// across clusters and instance-group indexes.
type Mock struct {
	mu         sync.RWMutex
	clock      config.Clock
	accountID  string
	region     string
	clusters   *memstore.Store[*driver.Cluster]
	order      []string                                // cluster ids in creation order (ListClusters returns newest first)
	groups     *memstore.Store[*driver.InstanceGroup]  // instance-group id -> group, for ModifyInstanceGroups lookup
	secConfig  *memstore.Store[*driver.SecurityConfig] // security-configuration name -> config
	secOrder   []string                                // security-configuration names in creation order
	nextID     int64
	sampleMu   sync.Mutex
	monitoring mondriver.Monitoring
	lastSample map[string]time.Time

	events awsevents.Emitter
	outbox []clusterEvent // events of the current operation, published after mu is released

	phaseDuration time.Duration
	stepDuration  time.Duration

	blockPublicAccess *driver.BlockPublicAccess
	studios           []*driver.Studio
	sessionMappings   []*driver.StudioSessionMapping
	notebooks         []*driver.NotebookExecution
}

// New returns an empty EMR backend. A nil clock falls back to the real clock.
func New(opts *config.Options) *Mock {
	accountID, region, clock := opts.AccountID, opts.Region, opts.Clock
	if clock == nil {
		clock = config.RealClock{}
	}

	s := &Mock{
		clock:      clock,
		accountID:  accountID,
		region:     region,
		clusters:   memstore.New[*driver.Cluster](),
		groups:     memstore.New[*driver.InstanceGroup](),
		secConfig:  memstore.New[*driver.SecurityConfig](),
		lastSample: map[string]time.Time{},

		phaseDuration: opts.SettleDuration(settle.DefaultEMRPhase),
		stepDuration:  opts.SettleDuration(settle.DefaultEMRStepRun),
	}
	s.blockPublicAccess = s.defaultBlockPublicAccess()

	return s
}

// newID returns the next monotonic id with the given prefix (j- for clusters,
// s- for steps). The shared counter keeps every id unique across both kinds.
func (s *Mock) newID(prefix string) string {
	s.nextID++

	return fmt.Sprintf("%s%0*X", prefix, idHexWidth, s.nextID)
}

// isTerminal reports whether a driver.Cluster state is a final (post-termination) one.
func isTerminal(state string) bool {
	return state == stateTerminating || state == stateTerminated
}

// RunJobFlow creates a cluster and returns it. By default the cluster is ready
// and its steps have run by the time the call returns, though a transient one
// is still RUNNING (see lifecycle.go); with asynchronous settling it starts in
// STARTING. Bad input is rejected before an id is used.
func (s *Mock) RunJobFlow(in *driver.RunJobFlowInput) (*driver.Cluster, error) {
	if in == nil {
		return nil, nullMember(memberName)
	}

	if err := validateRunJobFlow(in); err != nil {
		return nil, err
	}

	now, done := s.begin()
	defer done()

	c := s.newCluster(in, now)

	applyInstances(c, in.Instances)
	c.AutoTerminate = !c.KeepAlive
	s.buildNodes(c, in.Instances, now)
	c.MasterPublicDNS = masterPublicDNS(c)
	recordBootstrap(c, in.BootstrapActions)

	for _, a := range in.Applications {
		c.Applications = append(c.Applications,
			driver.Application{Name: deref(a.Name), Version: deref(a.Version), Args: slices.Clone(a.Args)})
	}

	for _, t := range in.Tags {
		c.Tags = append(c.Tags, driver.Tag{Key: deref(t.Key), Value: deref(t.Value)})
	}

	s.enqueueClusterEvent(c, now)

	for _, sc := range in.Steps {
		sc.ExecutionRoleArn = deref(in.StepExecutionRoleArn)
		c.Steps = append(c.Steps, s.newStep(c, &sc, now))
	}

	s.advance(c, now)
	s.saveCluster(c)
	s.order = append(s.order, c.ID)

	return viewCluster(c, now), nil
}

// newCluster builds the STARTING cluster record of a RunJobFlow request.
func (s *Mock) newCluster(in *driver.RunJobFlowInput, now time.Time) *driver.Cluster {
	id := s.newID("j-")
	due := now.Add(s.phaseDuration)

	c := &driver.Cluster{
		ID:                       id,
		Name:                     deref(in.Name),
		ARN:                      idgen.AWSARN("elasticmapreduce", s.region, s.accountID, "cluster/"+id),
		ReleaseLabel:             deref(in.ReleaseLabel),
		LogURI:                   deref(in.LogURI),
		ServiceRole:              deref(in.ServiceRole),
		JobFlowRole:              deref(in.JobFlowRole),
		SecurityConfiguration:    deref(in.SecurityConfiguration),
		State:                    stateStarting,
		Creation:                 now,
		VisibleToAll:             derefBool(in.VisibleToAllUsers, true),
		UnhealthyNodeReplacement: derefBool(in.UnhealthyNodeReplacement, false),
		StepConcurrency:          1,
		IdleTimeout:              idleTimeout(in.AutoTerminationPolicy),
		ClusterOptions:           clusterOptions(in),
		InstanceCollectionType:   collectionGroup,
		ManagedScaling:           clonePtr(in.ManagedScalingPolicy),
		PhaseDuration:            s.phaseDuration,
		StepDuration:             s.stepDuration,
		DueAt:                    &due,
	}

	if in.StepConcurrencyLevel != nil {
		c.StepConcurrency = *in.StepConcurrencyLevel
	}

	return c
}

// applyInstances copies the EC2/driver.Instance shape of a RunJobFlow request onto c.
func applyInstances(c *driver.Cluster, in *driver.JobFlowInstancesConfig) {
	if in == nil {
		return
	}

	c.Ec2SubnetID = deref(in.Ec2SubnetID)
	c.Ec2KeyName = deref(in.Ec2KeyName)
	c.MasterInstanceType = deref(in.MasterInstanceType)
	c.InstanceCount = derefInt32(in.InstanceCount)
	c.KeepAlive = derefBool(in.KeepJobFlowAliveWhenNoSteps, false)
	c.TerminationProtected = derefBool(in.TerminationProtected, false)
	c.UnhealthyNodeReplacement = derefBool(in.UnhealthyNodeReplacement, c.UnhealthyNodeReplacement)
	applyPlacement(c, in)
}

// DescribeCluster returns a copy of a driver.Cluster. Reporting a transient
// cluster as RUNNING lets it end once its steps are done. ListClusters does not
// count, so a dashboard that lists clusters cannot end one that another client is
// about to wait for.
func (s *Mock) DescribeCluster(id string) (*driver.Cluster, error) {
	now, done := s.begin()
	defer done()

	c, ok := s.clusters.Get(id)
	if !ok {
		return nil, notFound(id)
	}

	s.observe(c, now)

	return viewCluster(c, now), nil
}

// ListClusters returns driver.Cluster summaries newest-first, filtered by state and
// creation window.
func (s *Mock) ListClusters(f driver.ClusterFilter) []*driver.Cluster {
	now, done := s.begin()
	defer done()

	out := make([]*driver.Cluster, 0, len(s.order))

	for i := len(s.order) - 1; i >= 0; i-- {
		c, ok := s.clusters.Get(s.order[i])
		if !ok || c == nil {
			continue
		}

		if matchesCluster(f, c) {
			out = append(out, viewCluster(c, now))
		}
	}

	return out
}

// notFound builds the InvalidRequestException EMR returns for an unknown driver.Cluster.
func notFound(clusterID string) error {
	return cerrors.Newf(cerrors.InvalidArgument, "Cluster id '%s' is not valid.", clusterID)
}

func (s *Mock) setClusterFlag(ids []string, apply func(*driver.Cluster)) error {
	now, done := s.begin()
	defer done()

	for _, id := range ids {
		if _, ok := s.clusters.Get(id); !ok {
			return notFound(id)
		}
	}

	for _, id := range ids {
		if c, _ := s.clusterCopy(id); !isTerminal(c.State) {
			apply(c)
			s.schedule(c, now) // KeepAlive decides where a RUNNING cluster goes next
			s.saveCluster(c)
		}
	}

	return nil
}

// SetTerminationProtection sets TerminationProtected on every live cluster in ids.
func (s *Mock) SetTerminationProtection(ids []string, protected bool) error {
	return s.setClusterFlag(ids, func(c *driver.Cluster) {
		c.TerminationProtected = protected
	})
}

// SetVisibleToAllUsers sets VisibleToAll on every live cluster in ids.
func (s *Mock) SetVisibleToAllUsers(ids []string, visible bool) error {
	return s.setClusterFlag(ids, func(c *driver.Cluster) {
		c.VisibleToAll = visible
	})
}

// SetKeepJobFlowAliveWhenNoSteps sets KeepAlive (and AutoTerminate) on every live cluster in ids.
func (s *Mock) SetKeepJobFlowAliveWhenNoSteps(ids []string, keepAlive bool) error {
	return s.setClusterFlag(ids, func(c *driver.Cluster) {
		c.KeepAlive = keepAlive
		c.AutoTerminate = !keepAlive
	})
}

// SetUnhealthyNodeReplacement sets UnhealthyNodeReplacement on every live cluster in ids.
func (s *Mock) SetUnhealthyNodeReplacement(ids []string, replace bool) error {
	return s.setClusterFlag(ids, func(c *driver.Cluster) {
		c.UnhealthyNodeReplacement = replace
	})
}
