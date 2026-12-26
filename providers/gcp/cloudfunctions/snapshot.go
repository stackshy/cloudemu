package cloudfunctions

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// funcsSnapshot is the full serialized state of the Cloud Functions mock. The
// funcs and layers stores hold unexported value types (funcData/layerData) whose
// fields (the function info, its published versions, its aliases (a nested store
// of unexported aliasData), and its layer versions) are all unexported and
// invisible to json.Marshal, so both are promoted to exported forms keyed by
// their resource name. The mappings store holds a fully-exported
// *EventSourceMappingInfo and round-trips through the generic memstore helper.
// The registered Go handlers (m.handlers), the wired
// monitoring/opts deps, and the mutex are intentionally not serialized: a
// restored function reports its stored config and versions, and a Go handler is
// re-registered by the host process. The deployment package of a function is an
// asset: a metadata-only snapshot leaves it out.
type funcsSnapshot struct {
	Funcs    map[string]*funcSnapshot  `json:"funcs,omitempty"`
	Layers   map[string]*layerSnapshot `json:"layers,omitempty"`
	Mappings json.RawMessage           `json:"mappings,omitempty"`
	// Documents are the API resources kept alongside the functions.
	Documents json.RawMessage `json:"documents,omitempty"`
}

// funcSnapshot mirrors funcData, promoting its unexported info/versions/aliases
// and concurrency.
type funcSnapshot struct {
	Info         driver.FunctionInfo       `json:"info"`
	EngineBacked bool                      `json:"engineBacked,omitempty"`
	Versions     []*versionSnapshot        `json:"versions,omitempty"`
	NextVersion  int                       `json:"nextVersion,omitempty"`
	Aliases      map[string]*aliasSnapshot `json:"aliases,omitempty"`
	Concurrency  *driver.ConcurrencyConfig `json:"concurrency,omitempty"`
	Source       []byte                    `json:"source,omitempty"`
}

// versionSnapshot mirrors versionData (all fields unexported).
type versionSnapshot struct {
	Config    driver.FunctionConfig `json:"config"`
	Version   string                `json:"version"`
	CodeSHA   string                `json:"codeSHA,omitempty"`
	CreatedAt string                `json:"createdAt,omitempty"`
}

// aliasSnapshot mirrors aliasData (whose single field is unexported).
type aliasSnapshot struct {
	Alias driver.Alias `json:"alias"`
}

// layerSnapshot mirrors layerData: NextVer plus the nested versions store, which
// holds a fully-exported *driver.LayerVersion and round-trips through the generic
// helper.
type layerSnapshot struct {
	Versions json.RawMessage `json:"versions,omitempty"`
	NextVer  int             `json:"nextVer,omitempty"`
}

// Snapshot captures every function, layer, and mapping as JSON. includeAssets
// adds the deployment packages.
func (m *Mock) Snapshot(_ context.Context, includeAssets bool) (json.RawMessage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	snap := funcsSnapshot{Funcs: m.snapshotFuncs(includeAssets), Layers: m.snapshotLayers()}

	mappings, err := m.mappings.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("cloudfunctions: snapshot mappings: %w", err)
	}

	snap.Mappings = mappings

	if snap.Documents, err = m.docs.Snapshot(); err != nil {
		return nil, fmt.Errorf("cloudfunctions: snapshot documents: %w", err)
	}

	return json.Marshal(snap)
}

// snapshotFuncs promotes every funcData into its exported form. The caller holds
// m.mu.
func (m *Mock) snapshotFuncs(includeAssets bool) map[string]*funcSnapshot {
	if m.funcs.Len() == 0 {
		return nil
	}

	out := make(map[string]*funcSnapshot, m.funcs.Len())

	for _, name := range m.funcs.Keys() {
		fd, ok := m.funcs.Get(name)
		if !ok {
			continue
		}

		fs := &funcSnapshot{
			Info: fd.info, EngineBacked: fd.engineBacked,
			NextVersion: fd.nextVersion, Concurrency: fd.concurrency,
		}

		if includeAssets {
			fs.Source = fd.source
		}

		for _, v := range fd.versions {
			fs.Versions = append(fs.Versions, &versionSnapshot{
				Config: v.config, Version: v.version, CodeSHA: v.codeSHA, CreatedAt: v.createdAt,
			})
		}

		if fd.aliases != nil && fd.aliases.Len() > 0 {
			fs.Aliases = make(map[string]*aliasSnapshot, fd.aliases.Len())
			for an, ad := range fd.aliases.All() {
				fs.Aliases[an] = &aliasSnapshot{Alias: ad.alias}
			}
		}

		out[name] = fs
	}

	return out
}

// snapshotLayers promotes every layerData, dumping its nested versions store
// through the generic helper. The caller holds m.mu.
func (m *Mock) snapshotLayers() map[string]*layerSnapshot {
	if m.layers.Len() == 0 {
		return nil
	}

	out := make(map[string]*layerSnapshot, m.layers.Len())

	for name, ld := range m.layers.All() {
		ls := &layerSnapshot{NextVer: ld.nextVer}
		if b, err := ld.versions.Snapshot(); err == nil {
			ls.Versions = b
		}

		out[name] = ls
	}

	return out
}

// Restore rebuilds every function, layer, and mapping under its original name, so
// aliases and versions survive unchanged.
func (m *Mock) Restore(_ context.Context, data json.RawMessage) error {
	var snap funcsSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return fmt.Errorf("cloudfunctions: parse snapshot: %w", err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	// The documents come first: they name the functions of an older snapshot.
	if len(snap.Documents) > 0 {
		if err := m.docs.LoadSnapshot(snap.Documents); err != nil {
			return fmt.Errorf("cloudfunctions: restore documents: %w", err)
		}
	}

	m.restoreFuncs(snap.Funcs)
	m.restoreLayers(snap.Layers)

	if len(snap.Mappings) > 0 {
		if err := m.mappings.LoadSnapshot(snap.Mappings); err != nil {
			return fmt.Errorf("cloudfunctions: restore mappings: %w", err)
		}
	}

	return nil
}

// restoreFuncs reinstates each promoted funcData. Its Go handler is back once the
// host re-registers it. The caller holds m.mu.
func (m *Mock) restoreFuncs(funcs map[string]*funcSnapshot) {
	for key, fs := range funcs {
		name := m.restoredName(key)
		if name != key {
			fs.Info.ARN = name
		}

		fd := funcData{
			info: fs.Info, engineBacked: fs.EngineBacked,
			nextVersion: fs.NextVersion, concurrency: fs.Concurrency,
			aliases: memstore.New[*aliasData](),
			source:  fs.Source,
		}

		for _, v := range fs.Versions {
			fd.versions = append(fd.versions, &versionData{
				config: v.Config, version: v.Version, codeSHA: v.CodeSHA, createdAt: v.CreatedAt,
			})
		}

		for an, as := range fs.Aliases {
			fd.aliases.Set(an, &aliasData{alias: as.Alias})
		}

		m.funcs.Set(name, fd)
	}
}

// restoreLayers reinstates each promoted layerData and its nested versions store.
// The caller holds m.mu.
func (m *Mock) restoreLayers(layers map[string]*layerSnapshot) {
	for name, ls := range layers {
		ld := &layerData{versions: memstore.New[*driver.LayerVersion](), nextVer: ls.NextVer}
		if len(ls.Versions) > 0 {
			_ = ld.versions.LoadSnapshot(ls.Versions)
		}

		m.layers.Set(name, ld)
	}
}

// restoredName is the key of a function in a snapshot. Older snapshots keyed
// every function by its id; the document of one the REST API created holds its
// resource name.
func (m *Mock) restoredName(key string) string {
	if functionID(key) != key {
		return key
	}

	name := key

	for _, doc := range m.docs.Keys() {
		_, resource, _ := strings.Cut(doc, "/")
		if resource == name || !functionResourcePattern.MatchString(resource) || functionID(resource) != key {
			continue
		}

		if name != key {
			return key
		}

		name = resource
	}

	return name
}
