// Package emr implements the in-memory AWS EMR control plane.
package emr

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/emr/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// Cluster lifecycle states (a subset of the EMR ClusterState enum). RunJobFlow
// creates a driver.Cluster that is immediately WAITING (up, healthy and ready to run
// steps); TerminateJobFlows moves it to TERMINATED. The emulator runs steps
// instantly, so a live driver.Cluster is always WAITING (idle) rather than lingering
// in RUNNING.
const (
	stateWaiting     = "WAITING"
	stateTerminating = "TERMINATING"
	stateTerminated  = "TERMINATED"
)

// Step states. Submitted steps execute instantly and land in COMPLETED;
// CancelSteps moves a still-PENDING/RUNNING driver.Step to the canceled state.
const (
	stepPending   = "PENDING"
	stepRunning   = "RUNNING"
	stepCompleted = "COMPLETED"
	stepCancelled = "CANCELLED" //nolint:misspell // EMR StepState wire value is spelled CANCELLED
)

// Instance-group / driver.Instance states. Groups and instances come up RUNNING (the
// driver.Cluster is up) and stay there until the driver.Cluster is terminated.
const (
	igStateRunning       = "RUNNING"
	instanceStateRunning = "RUNNING"
	marketOnDemand       = "ON_DEMAND"
)

// cancelSubmitted / cancelFailed are the CancelStepsInfo request-status values.
const (
	cancelSubmitted = "SUBMITTED"
	cancelFailed    = "FAILED"
)

const (
	// idHexWidth is the width of the uppercase-hex suffix in a generated
	// driver.Cluster/driver.Step id (j-XXXXXXXXXXXXX), matching EMR's 13-character shape.
	idHexWidth = 13
	// reasonUserRequest is the StateChangeReason code EMR reports when a driver.Cluster
	// is terminated by TerminateJobFlows.
	reasonUserRequest = "USER_REQUEST"
)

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
}

// New returns an empty EMR backend. A nil clock falls back to the real clock.
func New(opts *config.Options) *Mock {
	accountID, region, clock := opts.AccountID, opts.Region, opts.Clock
	if clock == nil {
		clock = config.RealClock{}
	}

	return &Mock{
		clock:      clock,
		accountID:  accountID,
		region:     region,
		clusters:   memstore.New[*driver.Cluster](),
		groups:     memstore.New[*driver.InstanceGroup](),
		secConfig:  memstore.New[*driver.SecurityConfig](),
		lastSample: map[string]time.Time{},
	}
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

// RunJobFlow creates a driver.Cluster in WAITING and returns it. Steps carried in the
// request execute instantly. Bad input is rejected before an id is used.
func (s *Mock) RunJobFlow(_ context.Context, in *driver.RunJobFlowInput) (*driver.Cluster, error) {
	if in == nil {
		return nil, validationErrorf("1 validation error detected: Value null at 'name' failed to satisfy constraint: " +
			"Member must not be null")
	}

	if err := validateRunJobFlow(in); err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.clock.Now().UTC()
	id := s.newID("j-")

	c := &driver.Cluster{
		ID:                       id,
		Name:                     deref(in.Name),
		ARN:                      idgen.AWSARN("elasticmapreduce", s.region, s.accountID, "cluster/"+id),
		ReleaseLabel:             deref(in.ReleaseLabel),
		LogURI:                   deref(in.LogURI),
		ServiceRole:              deref(in.ServiceRole),
		JobFlowRole:              deref(in.JobFlowRole),
		SecurityConfiguration:    deref(in.SecurityConfiguration),
		State:                    stateWaiting,
		StateChangeMessage:       "Cluster ready to run steps.",
		Creation:                 now,
		Ready:                    now,
		VisibleToAll:             derefBool(in.VisibleToAllUsers, true),
		UnhealthyNodeReplacement: derefBool(in.UnhealthyNodeReplacement, false),
		StepConcurrency:          1,
		Configurations:           copyConfigurations(in.Configurations),
	}

	if in.StepConcurrencyLevel != nil {
		c.StepConcurrency = *in.StepConcurrencyLevel
	}

	if p := in.AutoTerminationPolicy; p != nil && p.IdleTimeout != nil {
		t := *p.IdleTimeout
		c.IdleTimeout = &t
	}

	applyInstances(c, in.Instances)
	c.AutoTerminate = !c.KeepAlive
	s.buildInstanceGroups(c, in.Instances, now)
	c.MasterPublicDNS = masterPublicDNS(c)
	recordBootstrap(c, in.BootstrapActions)

	for _, a := range in.Applications {
		c.Applications = append(c.Applications,
			driver.Application{Name: deref(a.Name), Version: deref(a.Version), Args: slices.Clone(a.Args)})
	}

	for _, t := range in.Tags {
		c.Tags = append(c.Tags, driver.Tag{Key: deref(t.Key), Value: deref(t.Value)})
	}

	for _, sc := range in.Steps {
		c.Steps = append(c.Steps, s.newStep(sc, now))
	}

	s.clusters.Set(id, c)
	s.order = append(s.order, id)

	return copyCluster(c), nil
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
}

// newStep builds a driver.Step in the COMPLETED state (instant execution).
func (s *Mock) newStep(sc driver.StepConfig, now time.Time) *driver.Step {
	st := &driver.Step{
		ID:              s.newID("s-"),
		Name:            deref(sc.Name),
		ActionOnFailure: sc.ActionOnFailure,
		State:           stepCompleted,
		Submitted:       now,
	}

	if h := sc.HadoopJarStep; h != nil {
		st.Jar = deref(h.Jar)
		st.MainClass = deref(h.MainClass)
		st.Args = slices.Clone(h.Args)

		for _, p := range h.Properties {
			st.Properties = append(st.Properties, driver.KeyValue{Key: deref(p.Key), Value: deref(p.Value)})
		}
	}

	return st
}

// AddJobFlowSteps appends steps to a live driver.Cluster and returns their ids.
func (s *Mock) AddJobFlowSteps(_ context.Context, clusterID string, steps []driver.StepConfig) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	c, ok := s.clusterCopy(clusterID)
	if !ok {
		return nil, notFound(clusterID)
	}

	if isTerminal(c.State) {
		return nil, cerrors.Newf(cerrors.FailedPrecondition, "Cluster '%s' is terminated.", clusterID)
	}

	now := s.clock.Now().UTC()
	ids := make([]string, 0, len(steps))

	for _, sc := range steps {
		st := s.newStep(sc, now)
		c.Steps = append(c.Steps, st)
		ids = append(ids, st.ID)
	}

	s.saveCluster(c)

	return ids, nil
}

// CancelSteps requests cancellation of the named steps on a driver.Cluster. A
// PENDING/RUNNING driver.Step is canceled (request SUBMITTED); a driver.Step already in a
// terminal state (steps run instantly, so COMPLETED) reports FAILED with a
// not-cancelable reason, matching real EMR.
func (s *Mock) CancelSteps(_ context.Context, clusterID string, stepIDs []string) ([]driver.CancelStepsInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	c, ok := s.clusterCopy(clusterID)
	if !ok {
		return nil, notFound(clusterID)
	}
	defer s.saveCluster(c)

	out := make([]driver.CancelStepsInfo, 0, len(stepIDs))
	for _, id := range stepIDs {
		out = append(out, cancelStep(c, id))
	}

	return out, nil
}

// cancelStep applies a cancellation request to one driver.Step and returns its outcome.
func cancelStep(c *driver.Cluster, id string) driver.CancelStepsInfo {
	for _, st := range c.Steps {
		if st.ID != id {
			continue
		}

		if st.State == stepPending || st.State == stepRunning {
			st.State = stepCancelled

			return driver.CancelStepsInfo{StepID: id, Status: cancelSubmitted}
		}

		return driver.CancelStepsInfo{
			StepID: id, Status: cancelFailed,
			Reason: "Step is in " + st.State + " state and cannot be canceled.",
		}
	}

	return driver.CancelStepsInfo{StepID: id, Status: cancelFailed, Reason: "Step does not exist."}
}

// TerminateJobFlows moves each named live driver.Cluster to TERMINATED. Unknown or
// already-terminated ids are ignored, matching TerminateJobFlows' idempotency.
func (s *Mock) TerminateJobFlows(_ context.Context, ids []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Real EMR refuses the whole call when any live target is protected, so
	// nothing is terminated in that case.
	for _, id := range ids {
		if c, ok := s.clusters.Get(id); ok && !isTerminal(c.State) && c.TerminationProtected {
			return validationErrorf("Could not shut down one or more job flows since they are termination protected.")
		}
	}

	now := s.clock.Now().UTC()

	for _, id := range ids {
		c, ok := s.clusterCopy(id)
		if !ok || isTerminal(c.State) {
			continue
		}

		end := now
		c.State = stateTerminated
		c.StateChangeCode = reasonUserRequest
		c.StateChangeMessage = "Terminated by user request"
		c.End = &end
		s.saveCluster(c)
	}

	return nil
}

// DescribeCluster returns a copy of a driver.Cluster.
func (s *Mock) DescribeCluster(_ context.Context, id string) (*driver.Cluster, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	c, ok := s.clusters.Get(id)
	if !ok {
		return nil, notFound(id)
	}

	return copyCluster(c), nil
}

// ListClusters returns driver.Cluster summaries newest-first, filtered by state and
// creation window.
func (s *Mock) ListClusters(_ context.Context, f driver.ClusterFilter) ([]*driver.Cluster, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]*driver.Cluster, 0, len(s.order))

	for i := len(s.order) - 1; i >= 0; i-- {
		c, ok := s.clusters.Get(s.order[i])
		if !ok || c == nil {
			continue
		}

		if matchesCluster(f, c) {
			out = append(out, copyCluster(c))
		}
	}

	return out, nil
}

// ListSteps returns driver.Step summaries for a driver.Cluster newest-first, filtered by state
// and id.
func (s *Mock) ListSteps(_ context.Context, clusterID string, f driver.StepFilter) ([]*driver.Step, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	c, ok := s.clusters.Get(clusterID)
	if !ok {
		return nil, notFound(clusterID)
	}

	out := make([]*driver.Step, 0, len(c.Steps))

	for i := len(c.Steps) - 1; i >= 0; i-- {
		st := c.Steps[i]
		if matchesStep(f, st) {
			out = append(out, copyStep(st))
		}
	}

	return out, nil
}

// DescribeStep returns a copy of a single driver.Step on a driver.Cluster.
func (s *Mock) DescribeStep(_ context.Context, clusterID, stepID string) (*driver.Step, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	c, ok := s.clusters.Get(clusterID)
	if !ok {
		return nil, notFound(clusterID)
	}

	for _, st := range c.Steps {
		if st.ID == stepID {
			return copyStep(st), nil
		}
	}

	return nil, cerrors.Newf(cerrors.InvalidArgument, "Step id '%s' is not valid.", stepID)
}

// notFound builds the InvalidRequestException EMR returns for an unknown driver.Cluster.
func notFound(clusterID string) error {
	return cerrors.Newf(cerrors.InvalidArgument, "Cluster id '%s' is not valid.", clusterID)
}

func (s *Mock) setClusterFlag(ids []string, apply func(*driver.Cluster)) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, id := range ids {
		if _, ok := s.clusters.Get(id); !ok {
			return notFound(id)
		}
	}

	for _, id := range ids {
		if c, _ := s.clusterCopy(id); !isTerminal(c.State) {
			apply(c)
			s.saveCluster(c)
		}
	}

	return nil
}

// SetTerminationProtection sets TerminationProtected on every live cluster in ids.
func (s *Mock) SetTerminationProtection(_ context.Context, ids []string, protected bool) error {
	return s.setClusterFlag(ids, func(c *driver.Cluster) {
		c.TerminationProtected = protected
	})
}

// SetVisibleToAllUsers sets VisibleToAll on every live cluster in ids.
func (s *Mock) SetVisibleToAllUsers(_ context.Context, ids []string, visible bool) error {
	return s.setClusterFlag(ids, func(c *driver.Cluster) {
		c.VisibleToAll = visible
	})
}

// SetKeepJobFlowAliveWhenNoSteps sets KeepAlive (and AutoTerminate) on every live cluster in ids.
func (s *Mock) SetKeepJobFlowAliveWhenNoSteps(_ context.Context, ids []string, keepAlive bool) error {
	return s.setClusterFlag(ids, func(c *driver.Cluster) {
		c.KeepAlive = keepAlive
		c.AutoTerminate = !keepAlive
	})
}

// SetUnhealthyNodeReplacement sets UnhealthyNodeReplacement on every live cluster in ids.
func (s *Mock) SetUnhealthyNodeReplacement(_ context.Context, ids []string, replace bool) error {
	return s.setClusterFlag(ids, func(c *driver.Cluster) {
		c.UnhealthyNodeReplacement = replace
	})
}
