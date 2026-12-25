package eventgrid

import (
	"encoding/json"
	"fmt"
)

// persistedEventGrid is the exported form of the state this handler owns: the
// system topics, domains and scope-bound event subscriptions, which have no
// event-bus topic behind them, and the key-rotation counters. Topics and their
// subscriptions live in the event-bus driver and persist with it.
type persistedEventGrid struct {
	SystemTopics []persistedSystemTopic `json:"systemTopics,omitempty"`
	Domains      []persistedDomain      `json:"domains,omitempty"`
	ScopedSubs   []persistedScopedSub   `json:"scopedSubs,omitempty"`
	KeyGens      map[string][2]int      `json:"keyGens,omitempty"`
}

type persistedSystemTopic struct {
	Key           string                     `json:"key"`
	Name          string                     `json:"name"`
	Location      string                     `json:"location"`
	Source        string                     `json:"source"`
	TopicType     string                     `json:"topicType"`
	Sub           string                     `json:"sub"`
	RG            string                     `json:"rg"`
	Tags          map[string]string          `json:"tags,omitempty"`
	Subscriptions map[string]json.RawMessage `json:"subscriptions,omitempty"`
}

type persistedDomain struct {
	Key                 string            `json:"key"`
	Name                string            `json:"name"`
	Location            string            `json:"location"`
	Sub                 string            `json:"sub"`
	RG                  string            `json:"rg"`
	Tags                map[string]string `json:"tags,omitempty"`
	Key1                string            `json:"key1"`
	Key2                string            `json:"key2"`
	InputSchema         string            `json:"inputSchema"`
	PublicNetworkAccess string            `json:"publicNetworkAccess"`
	Topics              []string          `json:"topics,omitempty"`
}

type persistedScopedSub struct {
	Key           string          `json:"key"`
	Scope         string          `json:"scope"`
	Name          string          `json:"name"`
	Subscription  string          `json:"subscription"`
	ResourceGroup string          `json:"resourceGroup"`
	Properties    json.RawMessage `json:"properties,omitempty"`
}

// ExportState captures the handler-owned Event Grid state for a snapshot.
func (h *Handler) ExportState(_ bool) (json.RawMessage, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()

	out := persistedEventGrid{KeyGens: make(map[string][2]int, len(h.topicKeyGens))}

	for k, r := range h.systemTopics {
		out.SystemTopics = append(out.SystemTopics, persistedSystemTopic{
			Key: k, Name: r.name, Location: r.location, Source: r.source, TopicType: r.topicType,
			Sub: r.sub, RG: r.rg, Tags: r.tags, Subscriptions: r.subscriptions,
		})
	}

	for k, r := range h.domains {
		d := persistedDomain{
			Key: k, Name: r.name, Location: r.location, Sub: r.sub, RG: r.rg, Tags: r.tags, Key1: r.key1, Key2: r.key2,
			InputSchema: r.inputSchema, PublicNetworkAccess: r.publicNetworkAccess,
		}

		for t := range r.topics {
			d.Topics = append(d.Topics, t)
		}

		out.Domains = append(out.Domains, d)
	}

	for k, r := range h.scopedSubs {
		out.ScopedSubs = append(out.ScopedSubs, persistedScopedSub{
			Key: k, Scope: r.scope, Name: r.name, Subscription: r.subscription, ResourceGroup: r.resourceGroup,
			Properties: r.properties,
		})
	}

	for k, g := range h.topicKeyGens {
		out.KeyGens[k] = [2]int{g.key1Gen, g.key2Gen}
	}

	raw, err := json.Marshal(out)
	if err != nil {
		return nil, fmt.Errorf("eventgrid: export handler state: %w", err)
	}

	return raw, nil
}

// ImportState replaces the handler-owned Event Grid state with the exported set.
func (h *Handler) ImportState(raw json.RawMessage) error {
	var in persistedEventGrid
	if err := json.Unmarshal(raw, &in); err != nil {
		return fmt.Errorf("eventgrid: import handler state: %w", err)
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	h.systemTopics = make(map[string]*systemTopicRecord, len(in.SystemTopics))
	h.domains = make(map[string]*domainRecord, len(in.Domains))
	h.scopedSubs = make(map[string]*scopedSubRecord, len(in.ScopedSubs))
	h.topicKeyGens = make(map[string]*topicKeyGens, len(in.KeyGens))

	for i := range in.SystemTopics {
		s := &in.SystemTopics[i]
		if s.Subscriptions == nil {
			s.Subscriptions = map[string]json.RawMessage{}
		}

		h.systemTopics[s.Key] = &systemTopicRecord{
			name: s.Name, location: s.Location, source: s.Source, topicType: s.TopicType,
			sub: s.Sub, rg: s.RG, tags: s.Tags, subscriptions: s.Subscriptions,
		}
	}

	for i := range in.Domains {
		d := &in.Domains[i]
		topics := make(map[string]struct{}, len(d.Topics))

		for _, t := range d.Topics {
			topics[t] = struct{}{}
		}

		h.domains[d.Key] = &domainRecord{
			name: d.Name, location: d.Location, sub: d.Sub, rg: d.RG, tags: d.Tags, key1: d.Key1, key2: d.Key2,
			inputSchema: d.InputSchema, publicNetworkAccess: d.PublicNetworkAccess, topics: topics,
		}
	}

	for i := range in.ScopedSubs {
		s := &in.ScopedSubs[i]
		h.scopedSubs[s.Key] = &scopedSubRecord{
			scope: s.Scope, name: s.Name, subscription: s.Subscription, resourceGroup: s.ResourceGroup, properties: s.Properties,
		}
	}

	for k, g := range in.KeyGens {
		h.topicKeyGens[k] = &topicKeyGens{key1Gen: g[0], key2Gen: g[1]}
	}

	return nil
}
