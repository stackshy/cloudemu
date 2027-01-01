package functions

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

var _ snapshot.Versioned = (*Mock)(nil)

// functionsSnapshot is the full serialized state of the Azure Functions mock.
// The funcs store holds an unexported funcData whose payload (function info,
// published versions carrying their deployment-package config, and aliases)
// lives in unexported fields, so it is promoted to an exported form keyed by
// function name; layers is promoted likewise for its nested version store. The
// mappings/plans/sites stores hold fully-exported types and round-trip through
// the generic memstore helper. The registered in-process handler funcs and the
// wired opts/monitoring are NOT serialized: the host process registers them, and
// a restored function runs the handler registered under its name, if any.
type functionsSnapshot struct {
	Funcs    map[string]*funcSnapshot  `json:"funcs,omitempty"`
	Layers   map[string]*layerSnapshot `json:"layers,omitempty"`
	Mappings json.RawMessage           `json:"mappings,omitempty"`
	Plans    json.RawMessage           `json:"plans,omitempty"`
	Sites    json.RawMessage           `json:"sites,omitempty"`
}

// funcSnapshot mirrors funcData. A published version keeps the identity of its
// code (CodeSHA256), not the package. Aliases are captured by name.
type funcSnapshot struct {
	Info         driver.FunctionInfo       `json:"info"`
	EngineBacked bool                      `json:"engineBacked,omitempty"`
	Versions     []*versionSnapshot        `json:"versions,omitempty"`
	NextVersion  int                       `json:"nextVersion,omitempty"`
	Aliases      map[string]driver.Alias   `json:"aliases,omitempty"`
	Concurrency  *driver.ConcurrencyConfig `json:"concurrency,omitempty"`
	// Code is the deployed package, only in a snapshot that includes bodies.
	Code *snapshot.BodyRef `json:"code,omitempty"`
}

// versionSnapshot mirrors versionData (all fields unexported).
type versionSnapshot struct {
	Config    driver.FunctionConfig `json:"config"`
	Version   string                `json:"version"`
	CodeSHA   string                `json:"codeSha,omitempty"`
	CreatedAt string                `json:"createdAt,omitempty"`
}

// layerSnapshot mirrors layerData; its version store holds a fully-exported
// *driver.LayerVersion and round-trips through the generic helper.
type layerSnapshot struct {
	Versions json.RawMessage `json:"versions,omitempty"`
	NextVer  int             `json:"nextVer,omitempty"`
}

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot captures the mock's entire state as JSON. The deployed packages are
// bodies; the configuration of a function is always captured.
func (m *Mock) Snapshot(_ context.Context, o snapshot.Options) (snapshot.Frozen, error) {
	snap := functionsSnapshot{}
	code := map[string]memstore.Body{}

	if m.funcs.Len() > 0 {
		snap.Funcs = make(map[string]*funcSnapshot, m.funcs.Len())

		for _, name := range m.funcs.Keys() {
			fd, ok := m.funcs.Get(name)
			if !ok {
				continue
			}

			snap.Funcs[name], code[name] = snapshotFunc(&fd), fd.code
		}
	}

	if err := m.snapshotLayers(&snap); err != nil {
		return nil, err
	}

	if err := m.snapshotGenericStores(&snap); err != nil {
		return nil, err
	}

	// Another write may change a stored map while the state is encoded.
	snap, _ = memstore.CloneTree(snap).(functionsSnapshot)
	bodies := &snapshot.Bodies{Options: o}

	for name, b := range code {
		if b.Len() > 0 {
			snap.Funcs[name].Code = bodies.Kept(b)
		}
	}

	return bodies.Frozen(snap), nil
}

func (m *Mock) snapshotLayers(snap *functionsSnapshot) error {
	if m.layers.Len() == 0 {
		return nil
	}

	snap.Layers = make(map[string]*layerSnapshot, m.layers.Len())

	for _, name := range m.layers.Keys() {
		ld, ok := m.layers.Get(name)
		if !ok {
			continue
		}

		vers, err := ld.versions.Snapshot()
		if err != nil {
			return fmt.Errorf("functions: snapshot layer versions: %w", err)
		}

		snap.Layers[name] = &layerSnapshot{Versions: vers, NextVer: ld.nextVer}
	}

	return nil
}

func (m *Mock) snapshotGenericStores(snap *functionsSnapshot) error {
	dumps := []struct {
		dst *json.RawMessage
		fn  func() ([]byte, error)
	}{
		{&snap.Mappings, m.mappings.Snapshot},
		{&snap.Plans, m.plans.Snapshot},
		{&snap.Sites, m.sites.Snapshot},
	}

	for _, d := range dumps {
		b, err := d.fn()
		if err != nil {
			return fmt.Errorf("functions: snapshot store: %w", err)
		}

		*d.dst = b
	}

	return nil
}

func snapshotFunc(fd *funcData) *funcSnapshot {
	fs := &funcSnapshot{
		Info: fd.info, EngineBacked: fd.engineBacked,
		NextVersion: fd.nextVersion, Concurrency: fd.concurrency,
	}

	for _, v := range fd.versions {
		fs.Versions = append(fs.Versions, &versionSnapshot{
			Config: v.config, Version: v.version, CodeSHA: v.codeSHA, CreatedAt: v.createdAt,
		})
	}

	if fd.aliases != nil && fd.aliases.Len() > 0 {
		fs.Aliases = make(map[string]driver.Alias, fd.aliases.Len())
		for k, ad := range fd.aliases.All() {
			fs.Aliases[k] = ad.alias
		}
	}

	return fs
}

// Restore rebuilds the mock's state under the original identities: every function
// name, layer name, event-source-mapping UUID, App Service plan and site key is
// preserved so a client's identifiers still resolve.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap functionsSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("functions: parse snapshot: %w", err)
	}

	for name, fs := range snap.Funcs {
		fd := restoreFunc(fs, memstore.WithCounter(m.writes))

		if fs.Code != nil {
			code, _, err := seg.Body(*fs.Code)
			if err != nil {
				return fmt.Errorf("functions: restore function %s: %w", name, err)
			}

			fd.code = code
		}

		m.funcs.Set(name, fd)
	}

	for name, ls := range snap.Layers {
		ld := &layerData{versions: memstore.New[*driver.LayerVersion](memstore.WithCounter(m.writes)), nextVer: ls.NextVer}
		if len(ls.Versions) > 0 {
			if err := ld.versions.LoadSnapshot(ls.Versions); err != nil {
				return fmt.Errorf("functions: restore layer versions: %w", err)
			}
		}

		m.layers.Set(name, ld)
	}

	return m.restoreGenericStores(&snap)
}

func (m *Mock) restoreGenericStores(snap *functionsSnapshot) error {
	loads := []struct {
		src json.RawMessage
		fn  func([]byte) error
	}{
		{snap.Mappings, m.mappings.LoadSnapshot},
		{snap.Plans, m.plans.LoadSnapshot},
		{snap.Sites, m.sites.LoadSnapshot},
	}

	for _, l := range loads {
		if len(l.src) == 0 {
			continue
		}

		if err := l.fn(l.src); err != nil {
			return fmt.Errorf("functions: restore store: %w", err)
		}
	}

	for _, name := range m.sites.Keys() {
		_, _ = m.sites.Mutate(name, func(meta **driver.SiteMeta) error {
			fillSite(*meta)

			return nil
		})
	}

	return m.fillReserved(snap.Plans)
}

func restoreFunc(fs *funcSnapshot, counted memstore.Option) funcData {
	fd := funcData{
		info: fs.Info, engineBacked: fs.EngineBacked, nextVersion: fs.NextVersion,
		aliases: memstore.New[*aliasData](counted), concurrency: fs.Concurrency,
	}

	for _, v := range fs.Versions {
		fd.versions = append(fd.versions, &versionData{
			config: v.Config, version: v.Version, codeSHA: v.CodeSHA, createdAt: v.CreatedAt,
		})
	}

	for k, a := range fs.Aliases {
		fd.aliases.Set(k, &aliasData{alias: a})
	}

	return fd
}

// ReconcileEngines deploys the stored code of every function that ran in the
// function engine.
func (m *Mock) ReconcileEngines(ctx context.Context) error {
	if m.opts.FunctionEngine == nil {
		return nil
	}

	return reconcile.Each("function", m.funcs.Keys(), func(name string) error {
		release := m.engineOps.HoldKeys(ctx, name)
		defer release()

		fd, ok := m.funcs.Get(name)
		if !ok || !fd.engineBacked {
			return nil
		}

		if fd.code.Len() == 0 {
			return cerrors.New(cerrors.FailedPrecondition, "the snapshot has no code to deploy")
		}

		_, err := funcengine.Deploy(ctx, m.opts.FunctionEngine, &driver.FunctionConfig{
			Name: name, Runtime: fd.info.Runtime, Handler: fd.info.Handler,
			Code: fd.code.Bytes(), Environment: fd.info.Environment, Timeout: fd.info.Timeout,
		})

		return err
	})
}
