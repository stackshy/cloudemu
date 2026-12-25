package cloudformation

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	cfn "github.com/stackshy/cloudemu/v2/services/cloudformation"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// mockSnapshot is the full serialized state of the CloudFormation mock: every
// stack keyed by name, with the provisioning bookkeeping needed to tear it down
// or update it after a restore. The registry of provisioners is wiring, not
// state, so it is not captured. The restored mock reuses the live one.
type mockSnapshot struct {
	Stacks map[string]*stackSnapshot `json:"stacks"`
}

type stackSnapshot struct {
	Stack          cfn.Stack                       `json:"stack"`
	ProvisionOrder []string                        `json:"provisionOrder,omitempty"`
	Resolved       map[string]cfn.ResolvedResource `json:"resolved,omitempty"`
	DeleteIDs      map[string]string               `json:"deleteIds,omitempty"`
	Props          map[string]map[string]any       `json:"props,omitempty"`
	RollbackFailed []string                        `json:"rollbackFailed,omitempty"`
	ChangeSets     []changeSetRecord               `json:"changeSets,omitempty"`
	Retained       []retainedResource              `json:"retained,omitempty"`
	Imports        []string                        `json:"imports,omitempty"`
	Policies       map[string]resourcePolicy       `json:"policies,omitempty"`
	StackPolicy    string                          `json:"stackPolicy,omitempty"`
	Pending        *pendingOp                      `json:"pending,omitempty"`
	Tokens         map[string]string               `json:"tokens,omitempty"`
	OpToken        string                          `json:"opToken,omitempty"`
	Stable         *storedPrior                    `json:"stable,omitempty"`
}

// Snapshot captures every stack's state under its own name so a restore
// preserves stack ids, resource mappings, outputs, and events. Each stack
// is read under its operation lock, so a phase still running is captured
// before or after it, never halfway.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	snap := mockSnapshot{Stacks: map[string]*stackSnapshot{}}

	for name, seen := range m.stacks.All() {
		unlock := m.ref(seen).lockOp()
		sd, ok := m.stacks.Get(name)

		unlock()

		if ok {
			snap.Stacks[name] = sd.toSnapshot()
		}
	}

	return snapshot.Encoded(snap)
}

func (sd *stackData) toSnapshot() *stackSnapshot {
	ss := &stackSnapshot{
		Stack:          sd.stack,
		ProvisionOrder: sd.provisionOrder,
		Resolved:       sd.resolved,
		DeleteIDs:      sd.deleteIDs,
		Props:          sd.props,
		RollbackFailed: sd.rollbackFailed,
		Retained:       sd.retained,
		Imports:        sd.imports,
		Policies:       sd.policies,
		StackPolicy:    sd.stackPolicy,
		Pending:        sd.pending,
		Tokens:         sd.tokens,
		OpToken:        sd.opToken,
		Stable:         sd.stable,
	}

	for _, rec := range sd.changeSets {
		ss.ChangeSets = append(ss.ChangeSets, *rec)
	}

	return ss
}

// Restore rebuilds the mock's stacks under their original names and identities.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap mockSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("cloudformation: parse snapshot: %w", err)
	}

	for name, ss := range snap.Stacks {
		sd := &stackData{
			stack:          ss.Stack,
			provisionOrder: ss.ProvisionOrder,
			resolved:       ss.Resolved,
			deleteIDs:      ss.DeleteIDs,
			props:          ss.Props,
			rollbackFailed: ss.RollbackFailed,
			retained:       ss.Retained,
			imports:        ss.Imports,
			policies:       ss.Policies,
			stackPolicy:    ss.StackPolicy,
			pending:        ss.Pending,
			tokens:         ss.Tokens,
			opToken:        ss.OpToken,
			stable:         ss.Stable,
		}

		for i := range ss.ChangeSets {
			sd.changeSets = append(sd.changeSets, &ss.ChangeSets[i])
		}

		if sd.resolved == nil {
			sd.resolved = map[string]cfn.ResolvedResource{}
		}

		if sd.deleteIDs == nil {
			sd.deleteIDs = map[string]string{}
		}

		if sd.props == nil {
			sd.props = map[string]map[string]any{}
		}

		m.stacks.Set(name, sd)
	}

	return nil
}
