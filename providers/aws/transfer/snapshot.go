package transfer

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/transfer/driver"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// transferSnapshot is the full serialized state of the Transfer mock. The
// stores hold plain driver values keyed by their resource id (users by the
// composite serverId/userName key), so each map lifts straight out.
type transferSnapshot struct {
	Servers   map[string]driver.Server     `json:"servers,omitempty"`
	Users     map[string]driver.User       `json:"users,omitempty"`
	Accesses  map[string]driver.Access     `json:"accesses,omitempty"`
	Workflows map[string]driver.Workflow   `json:"workflows,omitempty"`
	Tags      map[string]map[string]string `json:"tags,omitempty"`
}

// Snapshot captures the mock's entire state as JSON. IncludeBodies is unused. Transfer holds no
// bulk object bodies (this is a control-plane emulator).
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	snap := transferSnapshot{
		Servers:   deepCopyMap(m.servers.All(), copyServer),
		Users:     deepCopyMap(m.users.All(), copyUser),
		Accesses:  deepCopyMap(m.accesses.All(), copyAccess),
		Workflows: deepCopyMap(m.workflows.All(), copyWorkflow),
	}

	m.tagsMu.RLock()
	snap.Tags = deepCopyTags(m.tags)
	m.tagsMu.RUnlock()

	return snapshot.Encoded(snap)
}

// Restore rebuilds the mock's state under the original identities.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap transferSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("transfer: parse snapshot: %w", err)
	}

	m.servers.Clear()
	m.users.Clear()
	m.accesses.Clear()
	m.workflows.Clear()

	for k := range snap.Servers {
		m.servers.Set(k, copyServer(snap.Servers[k]))
	}

	for k := range snap.Users {
		m.users.Set(k, copyUser(snap.Users[k]))
	}

	for k := range snap.Accesses {
		m.accesses.Set(k, copyAccess(snap.Accesses[k]))
	}

	for k := range snap.Workflows {
		m.workflows.Set(k, copyWorkflow(snap.Workflows[k]))
	}

	m.tagsMu.Lock()
	m.tags = deepCopyTags(snap.Tags)

	if m.tags == nil {
		m.tags = map[string]map[string]string{}
	}
	m.tagsMu.Unlock()

	return nil
}

// deepCopyTags copies a nested ARN->tags map.
func deepCopyTags(in map[string]map[string]string) map[string]map[string]string {
	if len(in) == 0 {
		return nil
	}

	out := make(map[string]map[string]string, len(in))
	for k, v := range in {
		out[k] = copyStringMap(v)
	}

	return out
}

// deepCopyMap returns a copy of in with each value passed through cp.
func deepCopyMap[V any](in map[string]V, cp func(V) V) map[string]V {
	if len(in) == 0 {
		return nil
	}

	out := make(map[string]V, len(in))
	for k, v := range in {
		out[k] = cp(v)
	}

	return out
}
