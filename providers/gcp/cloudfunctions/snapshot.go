package cloudfunctions

import (
	"context"
	"encoding/json"
	"fmt"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/reconcile"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
	"github.com/stackshy/cloudemu/v2/services/serverless/funcengine"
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
// re-registered by the host process. The bytes of a deployed package are not
// kept only for a function that runs in the configured FunctionEngine, to deploy
// it again, and for a source upload no create has used yet. Of any other
// function its configuration and per-version CodeSHA survive.
type funcsSnapshot struct {
	Funcs    map[string]*funcSnapshot  `json:"funcs,omitempty"`
	Layers   map[string]*layerSnapshot `json:"layers,omitempty"`
	Mappings json.RawMessage           `json:"mappings,omitempty"`
	// Gen1 and Gen2 hold what the API reports of a function besides Funcs, by
	// resource name.
	Gen1 json.RawMessage `json:"gen1,omitempty"`
	Gen2 json.RawMessage `json:"gen2,omitempty"`
	// Uploads are the open source upload slots, oldest first.
	Uploads []uploadSnapshot `json:"uploads,omitempty"`
}

// funcSnapshot mirrors funcData, promoting its unexported info/versions/aliases
// and concurrency. The live handler func is intentionally omitted.
type funcSnapshot struct {
	Info         driver.FunctionInfo `json:"info"`
	EngineBacked bool                `json:"engineBacked,omitempty"`
	Refused      bool                `json:"refused,omitempty"`
	// CleanupPending is a leftover in the engine that a delete has to remove.
	CleanupPending bool                      `json:"cleanupPending,omitempty"`
	Versions       []*versionSnapshot        `json:"versions,omitempty"`
	NextVersion    int                       `json:"nextVersion,omitempty"`
	Aliases        map[string]*aliasSnapshot `json:"aliases,omitempty"`
	Concurrency    *driver.ConcurrencyConfig `json:"concurrency,omitempty"`
	Framework      string                    `json:"framework,omitempty"`
	// Code is the package in the function engine, only in a snapshot that
	// includes bodies.
	Code *snapshot.BodyRef `json:"code,omitempty"`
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

// Snapshot captures every function, layer, mapping and open source upload.
func (m *Mock) Snapshot(_ context.Context, o snapshot.Options) (snapshot.Frozen, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	snap := funcsSnapshot{Funcs: m.snapshotFuncs(), Layers: m.snapshotLayers()}

	mappings, err := m.mappings.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("cloudfunctions: snapshot mappings: %w", err)
	}

	snap.Mappings = mappings

	if snap.Gen1, err = m.gen1.Snapshot(); err != nil {
		return nil, fmt.Errorf("cloudfunctions: snapshot gen1 metadata: %w", err)
	}

	if snap.Gen2, err = m.gen2.Snapshot(); err != nil {
		return nil, fmt.Errorf("cloudfunctions: snapshot gen2 functions: %w", err)
	}

	// The state is encoded after mu is released, so it must not share the maps
	// of a stored function.
	snap, _ = memstore.CloneTree(snap).(funcsSnapshot)
	bodies := &snapshot.Bodies{Options: o}
	snap.Uploads = m.uploads.snapshot(bodies)

	for name, fs := range snap.Funcs {
		if fd, ok := m.funcs.Get(name); ok && fd.code.Len() > 0 {
			fs.Code = bodies.Kept(fd.code)
		}
	}

	return bodies.Frozen(snap), nil
}

// snapshotFuncs promotes every funcData into its exported form. The caller holds
// m.mu.
func (m *Mock) snapshotFuncs() map[string]*funcSnapshot {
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
			Info: fd.info, EngineBacked: fd.engineBacked, Refused: fd.refused,
			CleanupPending: fd.cleanupPending,
			NextVersion:    fd.nextVersion, Concurrency: fd.concurrency, Framework: fd.framework,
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
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap funcsSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("cloudfunctions: parse snapshot: %w", err)
	}

	uploads, err := restoreUploads(seg, snap.Uploads)
	if err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	for _, u := range uploads {
		m.uploads.put(u)
	}

	if err := m.restoreFuncs(seg, snap.Funcs); err != nil {
		return err
	}

	m.restoreLayers(snap.Layers)

	return m.restoreStores(&snap)
}

// restoreStores reinstates the gen1 metadata, the gen2 functions and the event
// source mappings.
func (m *Mock) restoreStores(snap *funcsSnapshot) error {
	if len(snap.Gen1) > 0 {
		if err := m.gen1.LoadSnapshot(snap.Gen1); err != nil {
			return fmt.Errorf("cloudfunctions: restore gen1 metadata: %w", err)
		}
	}

	if len(snap.Gen2) > 0 {
		if err := m.gen2.LoadSnapshot(snap.Gen2); err != nil {
			return fmt.Errorf("cloudfunctions: restore gen2 functions: %w", err)
		}
	}

	if len(snap.Mappings) > 0 {
		if err := m.mappings.LoadSnapshot(snap.Mappings); err != nil {
			return fmt.Errorf("cloudfunctions: restore mappings: %w", err)
		}
	}

	return nil
}

// restoreUploads returns the saved upload slots. One whose bytes were left out
// of the snapshot is open and empty, so the client can upload again.
func restoreUploads(seg snapshot.Segment, saved []uploadSnapshot) ([]sourceUpload, error) {
	out := make([]sourceUpload, 0, len(saved))

	for _, u := range saved {
		code, _, err := seg.Body(*u.Code)
		if err != nil {
			return nil, fmt.Errorf("cloudfunctions: restore source upload: %w", err)
		}

		out = append(out, sourceUpload{token: u.Token, code: code, project: u.Project})
	}

	return out, nil
}

// restoreFuncs reinstates each promoted funcData. The handler stays nil until the
// host re-registers it. The caller holds m.mu.
func (m *Mock) restoreFuncs(seg snapshot.Segment, funcs map[string]*funcSnapshot) error {
	for name, fs := range funcs {
		fd := funcData{
			info: fs.Info, engineBacked: fs.EngineBacked, refused: fs.Refused,
			cleanupPending: fs.CleanupPending,
			nextVersion:    fs.NextVersion, concurrency: fs.Concurrency, framework: fs.Framework,
			aliases: memstore.New[*aliasData](),
		}

		if fs.Code != nil {
			code, _, err := seg.Body(*fs.Code)
			if err != nil {
				return fmt.Errorf("cloudfunctions: restore function %s: %w", name, err)
			}

			fd.code = code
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

	return nil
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

// ReconcileEngines deploys the stored code of every function that ran in the
// function engine.
func (m *Mock) ReconcileEngines(ctx context.Context) error {
	if m.opts.FunctionEngine == nil {
		return nil
	}

	return reconcile.Each("function", m.funcs.Keys(), func(name string) error {
		fd, ok := m.funcs.Get(name)
		if !ok || !fd.engineBacked {
			return nil
		}

		if fd.code.Len() == 0 {
			return cerrors.New(cerrors.FailedPrecondition, "the snapshot has no code to deploy")
		}

		if _, err := funcengine.Deploy(ctx, m.opts.FunctionEngine, &driver.FunctionConfig{
			Name: name, Runtime: fd.info.Runtime, Handler: fd.info.Handler, Framework: fd.framework,
			Code: fd.code.Bytes(), Environment: fd.info.Environment, Timeout: fd.info.Timeout,
		}); err != nil {
			return err
		}

		if !m.funcs.Has(name) {
			// Deleted meanwhile: nobody would remove this deployment.
			return funcengine.Remove(ctx, m.opts.FunctionEngine, name)
		}

		return nil
	})
}
