package bedrockagent

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

var _ snapshot.Versioned = (*Mock)(nil)

// bedrockAgentSnapshot is the full serialized state of the AWS Bedrock Agent
// mock. Every store holds a fully-exported *driver type (or, for tags, a plain
// map keyed by resource ARN), so each round-trips through the generic memstore
// helper. The wired opts
// are intentionally not serialized.
type bedrockAgentSnapshot struct {
	Agents      json.RawMessage `json:"agents,omitempty"`
	Aliases     json.RawMessage `json:"aliases,omitempty"`
	Knowledge   json.RawMessage `json:"knowledge,omitempty"`
	DataSources json.RawMessage `json:"dataSources,omitempty"`
	Jobs        json.RawMessage `json:"jobs,omitempty"`
	Flows       json.RawMessage `json:"flows,omitempty"`
	Prompts     json.RawMessage `json:"prompts,omitempty"`
	Tags        json.RawMessage `json:"tags,omitempty"`

	AgentVersions  json.RawMessage `json:"agentVersions,omitempty"`
	ActionGroups   json.RawMessage `json:"actionGroups,omitempty"`
	AgentKBs       json.RawMessage `json:"agentKnowledgeBases,omitempty"`
	Collaborators  json.RawMessage `json:"collaborators,omitempty"`
	FlowVersions   json.RawMessage `json:"flowVersions,omitempty"`
	FlowAliases    json.RawMessage `json:"flowAliases,omitempty"`
	PromptVersions json.RawMessage `json:"promptVersions,omitempty"`
	Documents      json.RawMessage `json:"documents,omitempty"`
	Policies       json.RawMessage `json:"resourcePolicies,omitempty"`
	VersionSeq     json.RawMessage `json:"versionSeq,omitempty"`
}

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot captures the mock's entire state as JSON. IncludeBodies is unused. Bedrock Agent holds
// resource metadata, not bulk object bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	var snap bedrockAgentSnapshot

	dumps := []struct {
		dst *json.RawMessage
		fn  func() ([]byte, error)
	}{
		{&snap.Agents, m.agents.Snapshot},
		{&snap.Aliases, m.aliases.Snapshot},
		{&snap.Knowledge, m.knowledge.Snapshot},
		{&snap.DataSources, m.dataSource.Snapshot},
		{&snap.Jobs, m.jobs.Snapshot},
		{&snap.Flows, m.flows.Snapshot},
		{&snap.Prompts, m.prompts.Snapshot},
		{&snap.Tags, m.tags.Snapshot},
		{&snap.AgentVersions, m.agentVersions.Snapshot},
		{&snap.ActionGroups, m.actionGroups.Snapshot},
		{&snap.AgentKBs, m.agentKBs.Snapshot},
		{&snap.Collaborators, m.collaborators.Snapshot},
		{&snap.FlowVersions, m.flowVersions.Snapshot},
		{&snap.FlowAliases, m.flowAliases.Snapshot},
		{&snap.PromptVersions, m.promptVersions.Snapshot},
		{&snap.Documents, m.documents.Snapshot},
		{&snap.Policies, m.policies.Snapshot},
		{&snap.VersionSeq, m.versionSeq.Snapshot},
	}

	for _, d := range dumps {
		b, err := d.fn()
		if err != nil {
			return nil, fmt.Errorf("bedrockagent: snapshot store: %w", err)
		}

		*d.dst = b
	}

	return snapshot.Encoded(snap)
}

// Restore rebuilds the mock's state under the original identities: every agent,
// alias, version, action group, knowledge base (and association), collaborator,
// data source, document, ingestion job, flow (and alias), prompt and policy is
// preserved, as is each resource's last version number, so cross-references (e.g. a data source's knowledge-base id, or a
// tag entry's ARN) resolve.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap bedrockAgentSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("bedrockagent: parse snapshot: %w", err)
	}

	loads := []struct {
		src json.RawMessage
		fn  func([]byte) error
	}{
		{snap.Agents, m.agents.LoadSnapshot},
		{snap.Aliases, m.aliases.LoadSnapshot},
		{snap.Knowledge, m.knowledge.LoadSnapshot},
		{snap.DataSources, m.dataSource.LoadSnapshot},
		{snap.Jobs, m.jobs.LoadSnapshot},
		{snap.Flows, m.flows.LoadSnapshot},
		{snap.Prompts, m.prompts.LoadSnapshot},
		{snap.Tags, m.tags.LoadSnapshot},
		{snap.AgentVersions, m.agentVersions.LoadSnapshot},
		{snap.ActionGroups, m.actionGroups.LoadSnapshot},
		{snap.AgentKBs, m.agentKBs.LoadSnapshot},
		{snap.Collaborators, m.collaborators.LoadSnapshot},
		{snap.FlowVersions, m.flowVersions.LoadSnapshot},
		{snap.FlowAliases, m.flowAliases.LoadSnapshot},
		{snap.PromptVersions, m.promptVersions.LoadSnapshot},
		{snap.Documents, m.documents.LoadSnapshot},
		{snap.Policies, m.policies.LoadSnapshot},
		{snap.VersionSeq, m.versionSeq.LoadSnapshot},
	}

	for _, l := range loads {
		if len(l.src) == 0 {
			continue
		}

		if err := l.fn(l.src); err != nil {
			return fmt.Errorf("bedrockagent: restore store: %w", err)
		}
	}

	return nil
}
