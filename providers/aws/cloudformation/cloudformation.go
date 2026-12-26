// Package cloudformation is the AWS CloudFormation stack-store mock: it owns the
// stack lifecycle state and orchestrates provisioning by driving a registry of
// Provisioners (one per resource type) that call the existing AWS service
// drivers: S3, DynamoDB, SQS, SNS, Lambda, IAM, Secrets Manager, SSM. It holds
// no copy of those resources; a stack's resources live in their own service
// backends and are queryable through those services' own SDK surfaces.
package cloudformation

import (
	"context"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/settle"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	cfn "github.com/stackshy/cloudemu/v2/services/cloudformation"
)

// Mock is the in-memory CloudFormation stack store and orchestrator.
type Mock struct {
	stacks    *memstore.Store[*stackData]
	registry  cfn.Registry
	clock     config.Clock
	accountID string
	region    string
	// fetchTemplate reads a TemplateURL object from the emulated S3.
	fetchTemplate TemplateFetcher
	// readParameter reads Parameter Store for SSM parameter types.
	readParameter ParameterReader
	// exportMu serializes the export checks of different stacks, so two
	// stacks cannot claim one export name and an export cannot lose its
	// last guard while a stack starts importing it.
	exportMu sync.Mutex
	// stackLocks orders the operations of each stack, by stack ID. stackLocksMu
	// guards the map and the running and before fields of its values.
	stackLocks   map[string]*stackLock
	stackLocksMu sync.Mutex
	// settleWindow is how long a stack operation stays *_IN_PROGRESS under
	// AsyncSettle. Zero runs every operation to its end at once.
	settleWindow time.Duration
}

// stackData is the stored state of one stack. A stackRef edits it.
type stackData struct {
	stack cfn.Stack
	// provisionOrder is the order resources were created, so teardown and
	// rollback delete them in reverse.
	provisionOrder []string
	// resolved maps a logical ID to its Ref value + GetAtt attributes, for
	// resolving references during an update.
	//clonegen:share
	resolved map[string]cfn.ResolvedResource
	// deleteIDs maps a logical ID to the identifier its provisioner's Delete
	// needs, when that differs from the physical id (SNS/Secrets delete by name
	// but expose an ARN as the physical id).
	//clonegen:share
	deleteIDs map[string]string
	// props maps a logical ID to the resolved properties it was last created
	// or updated with. The update diff compares new properties against it.
	//clonegen:share
	props map[string]map[string]any
	// rollbackFailed lists the resources a failed update rollback could not
	// restore. It is set only while the stack is UPDATE_ROLLBACK_FAILED.
	rollbackFailed []string
	// changeSets holds the stack's change sets in creation order.
	changeSets []*changeSetRecord
	// retained holds the old physical resources of replacements made by a
	// failed update that was not rolled back. The next successful update
	// deletes them in its cleanup phase, and DeleteStack deletes them.
	retained []retainedResource
	// imports lists the export names the stack imports with
	// Fn::ImportValue. An export in the list cannot be changed or deleted.
	imports []string
	// policies maps a logical ID to the DeletionPolicy and
	// UpdateReplacePolicy it was last applied with.
	policies map[string]resourcePolicy
	// stackPolicy is the stack policy body, "" when none was set.
	stackPolicy string
	// pending is the last phase of an operation that runs under
	// AsyncSettle. It completes once the settle window has passed.
	pending *pendingOp
	// cursor is when the next event of an asynchronous operation is
	// stamped, so its events arrive one after another. Zero stamps events
	// with the current time.
	cursor time.Time
	// tokens maps each ClientRequestToken used on the stack to the action
	// that used it, and opToken is the token of the running operation.
	tokens  map[string]string
	opToken string
	// stable is the stack's state before an update that failed without a
	// rollback, which RollbackStack goes back to.
	stable *storedPrior
}

// stackRef addresses one stack in the store. An operation calls other
// services between its steps, so it holds a ref and reads and edits the
// stack as it is at each step.
type stackRef struct {
	m        *Mock
	name, id string
}

func (m *Mock) ref(sd *stackData) *stackRef {
	return &stackRef{m: m, name: sd.stack.Name, id: sd.stack.ID}
}

// activeRef is activeStack for an operation that changes the stack.
func (m *Mock) activeRef(nameOrID string) (*stackRef, error) {
	sd, err := m.activeStack(nameOrID)
	if err != nil {
		return nil, err
	}

	return m.ref(sd), nil
}

// stackLock orders the operations of one stack. mu is held from the start of an
// operation, or of its last phase, until that has returned. That includes the
// calls it makes to other services and through them to real engines, which can
// take seconds, so a read or a snapshot never waits for it.
type stackLock struct {
	mu sync.Mutex

	// running is set while an operation holds mu, and before is then the
	// stack as it was when the operation started, nil for a create.
	running bool
	before  *stackData
}

// lockOp waits until no other operation of the stack runs, starts one and
// returns the function that ends it.
func (sd *stackRef) lockOp(ctx context.Context) (unlock func()) {
	op := sd.op()

	if !op.mu.TryLock() {
		resume := snapshot.Park(ctx)

		op.mu.Lock()
		resume()
	}

	return sd.startOp(op)
}

// tryLockOp is lockOp for a caller that does not wait: ok is false while
// another operation runs.
func (sd *stackRef) tryLockOp() (unlock func(), ok bool) {
	op := sd.op()
	if !op.mu.TryLock() {
		return nil, false
	}

	return sd.startOp(op), true
}

func (sd *stackRef) op() *stackLock {
	sd.m.stackLocksMu.Lock()
	defer sd.m.stackLocksMu.Unlock()

	op, ok := sd.m.stackLocks[sd.id]
	if !ok {
		op = &stackLock{}
		sd.m.stackLocks[sd.id] = op
	}

	return op
}

// startOp records the stack as it is before the operation. The caller holds
// op.mu.
func (sd *stackRef) startOp(op *stackLock) (unlock func()) {
	sd.m.stackLocksMu.Lock()
	defer sd.m.stackLocksMu.Unlock()

	op.running = true
	if cur, ok := sd.m.stacks.Get(sd.name); ok && cur.stack.ID == sd.id {
		op.before = cur
	}

	return func() {
		sd.m.stackLocksMu.Lock()
		op.running, op.before = false, nil
		sd.m.stackLocksMu.Unlock()

		op.mu.Unlock()
	}
}

// wholeStack returns the stack called name in a state an operation can go on
// from, never halfway through one: while an operation runs, the stack as it
// was before it. A stack still being created has no such state, so it is
// returned as a create that failed, and a DeleteStack removes what it made.
func (m *Mock) wholeStack(name string) (*stackData, bool) {
	m.stackLocksMu.Lock()
	defer m.stackLocksMu.Unlock()

	sd, ok := m.stacks.Get(name)
	if !ok {
		return nil, false
	}

	op := m.stackLocks[sd.stack.ID]

	switch {
	case op == nil || !op.running || sd.pending != nil: // pending: only its last phase is left
		return sd, true
	case op.before != nil:
		return op.before, true
	}

	next, stranded := strandedOutcome(sd.stack.Status)
	if !stranded {
		return sd, true
	}

	cut := sd.Clone()
	cut.stack.Status, cut.stack.StatusReason = next, reasonInterrupted

	return cut, true
}

// read returns the stack as stored. A stored value is never changed in
// place, so all of it is one consistent state. A stack that is gone, because
// a new one took its name, reads as a deleted one.
func (sd *stackRef) read() *stackData {
	if cur, ok := sd.m.stacks.Get(sd.name); ok && cur.stack.ID == sd.id {
		return cur
	}

	return &stackData{stack: cfn.Stack{ID: sd.id, Name: sd.name, Status: cfn.StatusDeleteComplete}}
}

// edit changes the stack in one step. fn runs under the store lock, so it
// makes no calls to a service or the store. A stack that is gone stays gone.
func (sd *stackRef) edit(fn func(cur *stackData)) {
	_ = sd.tryEdit(func(cur *stackData) error {
		fn(cur)

		return nil
	})
}

// tryEdit is edit for a change that can be refused: an error from fn leaves
// the stack as it was.
func (sd *stackRef) tryEdit(fn func(cur *stackData) error) error {
	gone := cerrors.Newf(cerrors.NotFound, "Stack with id %s does not exist", sd.name)

	found, err := sd.m.stacks.Mutate(sd.name, func(p **stackData) error {
		if (*p).stack.ID != sd.id {
			return gone
		}

		return fn(*p)
	})
	if !found {
		return gone
	}

	return err
}

// with returns a copy of in with id set to v. The maps of a stack that
// copies of it share are changed only this way.
func with[V any](in map[string]V, id string, v V) map[string]V {
	out := make(map[string]V, len(in)+1)
	maps.Copy(out, in)
	out[id] = v

	return out
}

// without returns a copy of in that lacks id.
func without[V any](in map[string]V, id string) map[string]V {
	out := maps.Clone(in)
	delete(out, id)

	return out
}

// resourcePolicy is the effective DeletionPolicy and UpdateReplacePolicy of
// a provisioned resource.
type resourcePolicy struct {
	Deletion string `json:"deletion,omitempty"`
	Replace  string `json:"replace,omitempty"`
}

// policyOf returns the policies CloudFormation applies to rdef.
func policyOf(rdef *cfn.ResourceDef) resourcePolicy {
	return resourcePolicy{Deletion: rdef.EffectiveDeletionPolicy(), Replace: rdef.EffectiveReplacePolicy()}
}

// policy returns the policies a resource was applied with.
func (sd *stackData) policy(id string) resourcePolicy {
	return sd.policies[id]
}

func (sd *stackRef) setPolicy(id string, p resourcePolicy) {
	sd.edit(func(cur *stackData) {
		if cur.policies == nil {
			cur.policies = map[string]resourcePolicy{}
		}

		cur.policies[id] = p
	})
}

// retainedResource is the old physical resource of a replacement that is
// waiting for cleanup.
type retainedResource struct {
	LogicalID string               `json:"logicalId"`
	Type      string               `json:"type"`
	Resolved  cfn.ResolvedResource `json:"resolved"`
	Props     map[string]any       `json:"props,omitempty"` //clonegen:share
	DeleteID  string               `json:"deleteId"`
	// ReplacePolicy is the UpdateReplacePolicy the cleanup applies.
	ReplacePolicy string `json:"replacePolicy,omitempty"`
	// Reclaimed marks a replacement whose new resource was taken back from
	// the retained old resources.
	Reclaimed bool `json:"reclaimed,omitempty"`
}

func (r *retainedResource) replacement() replacement {
	return replacement{id: r.LogicalID, policy: r.ReplacePolicy, reclaimed: r.Reclaimed, old: liveResource{
		typ: r.Type, resolved: r.Resolved, props: r.Props, deleteID: r.DeleteID,
	}}
}

// retain records the old resources of replacements a failed update keeps.
func (sd *stackRef) retain(replaced []replacement) {
	sd.edit(func(cur *stackData) {
		for i := range replaced {
			old := &replaced[i].old
			cur.retained = append(cur.retained, retainedResource{
				LogicalID: replaced[i].id, Type: old.typ, Resolved: old.resolved, Props: old.props, DeleteID: old.deleteID,
				ReplacePolicy: replaced[i].policy,
			})
		}
	})
}

// pendingRetained returns the retained old resources a cleanup deletes. A
// retained resource whose physical id a live resource of the stack now holds
// again is forgotten, not deleted. The others stay recorded until their
// delete succeeds, so a cleanup that stops halfway loses none of them.
func (sd *stackRef) pendingRetained() []replacement {
	var out []replacement

	sd.edit(func(cur *stackData) {
		live := make(map[string]bool, len(cur.resolved))
		for _, rr := range cur.resolved {
			live[rr.RefValue] = true
		}

		cur.retained = slices.DeleteFunc(cur.retained, func(r retainedResource) bool { return live[r.Resolved.RefValue] })
		out = replacements(cur.retained)
	})

	return out
}

// trackRetained records the old resources of replacements as retained
// before a cleanup deletes them. One already recorded is not added again.
func (sd *stackRef) trackRetained(replaced []replacement) {
	sd.edit(func(cur *stackData) {
		for i := range replaced {
			if cur.retainedIndex(&replaced[i]) < 0 {
				cur.retained = append(cur.retained, toRetained(replaced[i:i+1])...)
			}
		}
	})
}

// untrackRetained forgets the old resource of r once it is gone.
func (sd *stackRef) untrackRetained(r *replacement) {
	sd.edit(func(cur *stackData) {
		if i := cur.retainedIndex(r); i >= 0 {
			cur.retained = append(cur.retained[:i:i], cur.retained[i+1:]...)
		}
	})
}

// retainedIndex finds r among the retained resources.
func (sd *stackData) retainedIndex(r *replacement) int {
	for i := range sd.retained {
		if sd.retained[i].LogicalID == r.id && sd.retained[i].Resolved.RefValue == r.old.resolved.RefValue {
			return i
		}
	}

	return -1
}

// takeRetained removes and returns the retained old resource of id whose
// custom name property is name.
func (sd *stackRef) takeRetained(id, rtype, nameProp, name string) (old liveResource, ok bool) {
	if name == "" {
		return liveResource{}, false
	}

	sd.edit(func(cur *stackData) {
		i := slices.IndexFunc(cur.retained, func(r retainedResource) bool {
			return r.LogicalID == id && r.Type == rtype && cfn.PropString(r.Props, nameProp) == name
		})
		if i < 0 {
			return
		}

		old, ok = cur.retained[i].replacement().old, true
		cur.retained = slices.Delete(cur.retained, i, i+1)
	})

	return old, ok
}

// New builds a CloudFormation mock with an empty provisioner registry. Callers
// (the provider factory) wire the AWS registry with SetRegistry.
func New(opts *config.Options) *Mock {
	return &Mock{
		stacks:     memstore.New[*stackData](),
		stackLocks: map[string]*stackLock{},
		registry:   cfn.Registry{},
		clock:      opts.Clock,
		accountID:  opts.AccountID,
		region:     opts.Region,

		settleWindow: opts.SettleDuration(settle.DefaultStackSettle),
	}
}

// SetRegistry installs the resource-type provisioner registry. The provider
// factory calls it with provisioners built from the live service drivers.
func (m *Mock) SetRegistry(r cfn.Registry) {
	m.registry = r
}

// activeStack returns the stored stackData for an active (not deleted) stack by
// name or stack ID, or a NotFound error. A DELETE_COMPLETE stack is treated as
// absent, the way DescribeStacks-by-name behaves in real CloudFormation.
func (m *Mock) activeStack(nameOrID string) (*stackData, error) {
	sd, _, ok := m.findStack(nameOrID)
	if !ok || sd.stack.Status == cfn.StatusDeleteComplete {
		return nil, cerrors.Newf(cerrors.NotFound, "Stack with id %s does not exist", nameOrID)
	}

	return sd, nil
}

// findStack resolves a StackName that is either a stack name or a stack ID
// (the stack ARN). byID reports the ID form. An ID only matches the stack it
// was minted for, not a later stack that reused the name.
func (m *Mock) findStack(nameOrID string) (sd *stackData, byID, ok bool) {
	name := nameOrID

	if rest, isARN := strings.CutPrefix(nameOrID, "arn:"); isARN {
		_, after, found := strings.Cut(rest, ":stack/")
		if !found {
			return nil, true, false
		}

		name, _, _ = strings.Cut(after, "/")
		byID = true
	}

	sd, ok = m.stacks.Get(name)
	if ok && byID && sd.stack.ID != nameOrID {
		return nil, true, false
	}

	return sd, byID, ok
}

// DescribeStacks returns the named stack, or every active stack when name is "".
// A stack ID also finds a deleted stack, as in real CloudFormation.
func (m *Mock) DescribeStacks(ctx context.Context, name string) ([]cfn.Stack, error) {
	m.settle(ctx)

	if name != "" {
		sd, byID, ok := m.findStack(name)
		if !ok || (!byID && sd.stack.Status == cfn.StatusDeleteComplete) {
			return nil, cerrors.Newf(cerrors.NotFound, "Stack with id %s does not exist", name)
		}

		return []cfn.Stack{sd.snapshotStack()}, nil
	}

	var out []cfn.Stack

	for _, sd := range m.sortedStacks() {
		if sd.stack.Status == cfn.StatusDeleteComplete {
			continue
		}

		out = append(out, sd.snapshotStack())
	}

	return out, nil
}

// DescribeStackEvents returns the named stack's events, newest first.
// Under AsyncSettle an event is listed once its time has come.
func (m *Mock) DescribeStackEvents(ctx context.Context, name string) ([]cfn.StackEvent, error) {
	m.settle(ctx)

	sd, err := m.stackAnyState(name)
	if err != nil {
		return nil, err
	}

	now := m.clock.Now()

	out := make([]cfn.StackEvent, 0, len(sd.stack.Events))

	for i := len(sd.stack.Events) - 1; i >= 0; i-- {
		if e := sd.stack.Events[i]; !e.Timestamp.After(now) {
			out = append(out, e)
		}
	}

	return out, nil
}

// ListStacks returns a summary of every stack, optionally filtered by status.
func (m *Mock) ListStacks(ctx context.Context, statusFilter []string) ([]cfn.StackSummary, error) {
	m.settle(ctx)

	want := map[string]bool{}
	for _, s := range statusFilter {
		want[s] = true
	}

	var out []cfn.StackSummary

	for _, sd := range m.sortedStacks() {
		s := sd.stack

		if len(want) > 0 && !want[s.Status] {
			continue
		}

		out = append(out, cfn.StackSummary{
			ID: s.ID, Name: s.Name, Status: s.Status, StatusReason: s.StatusReason,
			TemplateDescription: s.Description, CreationTime: s.CreationTime,
			LastUpdated: s.LastUpdated, DeletionTime: s.DeletionTime,
		})
	}

	return out, nil
}

// DescribeStackResources returns the resources of an active stack. While
// an asynchronous operation runs, each resource shows what its events so
// far report.
func (m *Mock) DescribeStackResources(ctx context.Context, name string) ([]cfn.StackResource, error) {
	m.settle(ctx)

	sd, err := m.activeStack(name)
	if err != nil {
		return nil, err
	}

	return sd.visibleResources(m.clock.Now()), nil
}

// ListStackResources is DescribeStackResources' summary form; it returns the
// same resource set.
func (m *Mock) ListStackResources(ctx context.Context, name string) ([]cfn.StackResource, error) {
	return m.DescribeStackResources(ctx, name)
}

// GetTemplate returns the template body an active stack was deployed with.
func (m *Mock) GetTemplate(ctx context.Context, name string) (string, error) {
	m.settle(ctx)

	sd, err := m.stackAnyState(name)
	if err != nil {
		return "", err
	}

	return sd.stack.TemplateBody, nil
}

// stackAnyState resolves a stack by name regardless of status (used by reads
// that remain valid after deletion, like GetTemplate and DescribeStackEvents).
func (m *Mock) stackAnyState(name string) (*stackData, error) {
	sd, _, ok := m.findStack(name)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "Stack with id %s does not exist", name)
	}

	return sd, nil
}

func (m *Mock) sortedStacks() []*stackData {
	all := m.stacks.All()

	names := make([]string, 0, len(all))
	for n := range all {
		names = append(names, n)
	}

	sort.Strings(names)

	out := make([]*stackData, 0, len(names))
	for _, n := range names {
		out = append(out, all[n])
	}

	return out
}

// snapshotStack returns a deep-enough copy of the stack for a reader: the struct
// plus fresh copies of its slices, so a caller cannot mutate stored state.
func (sd *stackData) snapshotStack() cfn.Stack {
	s := sd.stack
	s.Parameters = maskParameters(sd.stack.Parameters)
	s.Outputs = append([]cfn.Output(nil), sd.stack.Outputs...)
	s.Resources = append([]cfn.StackResource(nil), sd.stack.Resources...)
	s.Capabilities = append([]string(nil), sd.stack.Capabilities...)
	s.NotificationARNs = append([]string(nil), sd.stack.NotificationARNs...)
	s.Events = append([]cfn.StackEvent(nil), sd.stack.Events...)

	if sd.stack.Tags != nil {
		s.Tags = make(map[string]string, len(sd.stack.Tags))
		for k, v := range sd.stack.Tags {
			s.Tags[k] = v
		}
	}

	return s
}

// newStackID mints the ARN-shaped stack id CloudFormation assigns.
func (m *Mock) newStackID(name string) string {
	return idgen.AWSARN("cloudformation", m.region, m.accountID, "stack/"+name+"/"+idgen.UUID())
}
