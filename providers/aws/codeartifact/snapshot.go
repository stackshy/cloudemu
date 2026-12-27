package codeartifact

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/codeartifact/driver"
)

var _ snapshot.Versioned = (*Mock)(nil)

// codeartifactSnapshot is the full serialized state of the CodeArtifact mock.
// The wired opts and event publisher are not serialized. Asset bytes are
// included only when the snapshot asks for bodies; without them package
// versions keep their assets' names, sizes and hashes but the content is gone.
type codeartifactSnapshot struct {
	Domains        map[string]driver.Domain         `json:"domains,omitempty"`
	Repositories   map[string]driver.Repository     `json:"repositories,omitempty"`
	DomainPolicies map[string]driver.ResourcePolicy `json:"domainPolicies,omitempty"`
	RepoPolicies   map[string]driver.ResourcePolicy `json:"repoPolicies,omitempty"`
	Packages       map[string]*packageSnapshot      `json:"packages,omitempty"`
	Groups         map[string]*groupRecord          `json:"groups,omitempty"`
}

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot captures the mock's entire state. IncludeBodies selects
// whether asset bytes are part of it.
func (m *Mock) Snapshot(_ context.Context, o snapshot.Options) (snapshot.Frozen, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	snap := codeartifactSnapshot{}

	if m.domains.Len() > 0 {
		snap.Domains = m.domains.All()
	}

	if m.repos.Len() > 0 {
		snap.Repositories = m.repos.All()
	}

	if m.domainPolicies.Len() > 0 {
		snap.DomainPolicies = m.domainPolicies.All()
	}

	if m.repoPolicies.Len() > 0 {
		snap.RepoPolicies = m.repoPolicies.All()
	}

	if m.groups.Len() > 0 {
		snap.Groups = m.groups.All()
	}

	// The state is encoded after mu is released, so it must not share the maps
	// writers edit in place.
	snap, _ = memstore.CloneTree(snap).(codeartifactSnapshot)
	bodies := &snapshot.Bodies{Options: o}

	if m.packages.Len() > 0 {
		snap.Packages = make(map[string]*packageSnapshot, m.packages.Len())
		for key, p := range m.packages.All() {
			snap.Packages[key] = snapshotPackage(p, bodies)
		}
	}

	return bodies.Frozen(snap), nil
}

// packageSnapshot is a packageRecord with its assets in saved form.
type packageSnapshot struct {
	packageRecord
	Versions map[string]*versionSnapshot `json:"versions,omitempty"`
}

type versionSnapshot struct {
	versionRecord
	Assets map[string]*assetSnapshot `json:"assets,omitempty"`
}

type assetSnapshot struct {
	assetRecord
	// Body is nil when the asset's bytes were gone already.
	Body *snapshot.BodyRef `json:"body,omitempty"`
}

func snapshotPackage(p *packageRecord, bodies *snapshot.Bodies) *packageSnapshot {
	ps := &packageSnapshot{packageRecord: *p, Versions: make(map[string]*versionSnapshot, len(p.Versions))}

	for name, v := range p.Versions {
		vs := &versionSnapshot{versionRecord: *v, Assets: make(map[string]*assetSnapshot, len(v.Assets))}

		for an, a := range v.Assets {
			as := &assetSnapshot{assetRecord: *a}
			if a.Stored {
				as.Body = bodies.Ref(a.Content)
			}

			vs.Assets[an] = as
		}

		ps.Versions[name] = vs
	}

	return ps
}

func restorePackage(seg snapshot.Segment, ps *packageSnapshot) (*packageRecord, error) {
	p := ps.packageRecord
	p.Versions = make(map[string]*versionRecord, len(ps.Versions))

	for name, vs := range ps.Versions {
		v := vs.versionRecord
		v.Assets = make(map[string]*assetRecord, len(vs.Assets))

		for an, as := range vs.Assets {
			a := as.assetRecord

			if as.Body != nil {
				body, omitted, err := seg.Body(*as.Body)
				if err != nil {
					return nil, fmt.Errorf("asset %s of version %s: %w", an, name, err)
				}

				a.Content, a.Stored = body, !omitted
			}

			v.Assets[an] = &a
		}

		p.Versions[name] = &v
	}

	return &p, nil
}

// Restore rebuilds the mock's state under the original identities: every domain
// name, repository key, package, group and policy (and the ARN and computed
// fields derived from them) is preserved, so a restore is transparent to
// clients.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap codeartifactSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("codeartifact: parse snapshot: %w", err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	for name := range snap.Domains {
		m.domains.Set(name, snap.Domains[name])
	}

	for key := range snap.Repositories {
		m.repos.Set(key, snap.Repositories[key])
	}

	for key := range snap.DomainPolicies {
		m.domainPolicies.Set(key, snap.DomainPolicies[key])
	}

	for key := range snap.RepoPolicies {
		m.repoPolicies.Set(key, snap.RepoPolicies[key])
	}

	for key, ps := range snap.Packages {
		p, err := restorePackage(seg, ps)
		if err != nil {
			return fmt.Errorf("codeartifact: package %s: %w", key, err)
		}

		m.packages.Set(key, p)
	}

	for key, g := range snap.Groups {
		m.groups.Set(key, g)
	}

	return nil
}
