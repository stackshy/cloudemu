package lambda

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/reconcile"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// lambdaSnapshot is the full serialized state of the AWS Lambda mock. The funcs
// store holds an unexported funcData whose payload (function info, published
// versions carrying their deployment-package config, aliases, resource policies,
// concurrency, URL and AWS-only config) lives in unexported fields, so it is
// promoted to an exported form keyed by function name. The layers store holds an
// unexported *layerData with a nested version store, also promoted; mappings
// holds a fully-exported *driver type and round-trips through the generic
// memstore helper. The live in-process handler funcs (funcData.handler and the
// handlers registry) and the wired opts/monitoring are NOT serialized. They are
// re-registered by the host process, not persistable state. On restore a
// function's handler is re-linked from the handlers registry if one is present.
type lambdaSnapshot struct {
	Funcs    map[string]*funcSnapshot  `json:"funcs,omitempty"`
	Layers   map[string]*layerSnapshot `json:"layers,omitempty"`
	Mappings json.RawMessage           `json:"mappings,omitempty"`
	// CodeSigningConfigs is the code signing config store, keyed by ARN.
	CodeSigningConfigs json.RawMessage `json:"codeSigningConfigs,omitempty"`
}

// funcSnapshot mirrors funcData. Versions carry each published version's config
// and code identity (CodeSHA256), not its zip, which the mock does not retain;
// aliases are captured by name.
type funcSnapshot struct {
	Info         driver.FunctionInfo `json:"info"`
	EngineBacked bool                `json:"engineBacked,omitempty"`
	// EngineName is the engine key the function's current code is deployed under
	// when it is not the function name (a code update under AsyncSettle).
	EngineName  string                                           `json:"engineName,omitempty"`
	Versions    []*versionSnapshot                               `json:"versions,omitempty"`
	NextVersion int                                              `json:"nextVersion,omitempty"`
	Aliases     map[string]driver.Alias                          `json:"aliases,omitempty"`
	Concurrency *driver.ConcurrencyConfig                        `json:"concurrency,omitempty"`
	Policies    map[string]map[string]driver.PermissionStatement `json:"policies,omitempty"`

	// RetiredEngineNames are engine keys the function still holds a deployment
	// under but no longer serves (see funcData.retired). The prior revision's
	// key and those still draining are folded in, since neither is persisted.
	// They are removed at the next code update or on delete.
	RetiredEngineNames []string `json:"retiredEngineNames,omitempty"`

	// URLConfigs is the Function URL config per qualifier (see funcData.urlConfigs).
	URLConfigs map[string]*driver.FunctionURLConfig `json:"urlConfigs,omitempty"`
	AWSConfig  driver.AWSFunctionConfig             `json:"awsConfig"`
	// EventInvokeConfigs is the async-invoke config per qualifier (retries,
	// event age, OnSuccess/OnFailure destinations).
	EventInvokeConfigs map[string]driver.EventInvokeConfig `json:"eventInvokeConfigs,omitempty"`
	// ProvisionedConcurrencyConfigs is the provisioned-concurrency config per
	// qualifier (a published version or alias name).
	ProvisionedConcurrencyConfigs map[string]driver.ProvisionedConcurrencyConfig `json:"provisionedConcurrencyConfigs,omitempty"`
	// CodeSigningConfigARN is the attached code signing config, if any.
	CodeSigningConfigARN string `json:"codeSigningConfigArn,omitempty"`
	// Code is the function's own zip and LayerContents the zips of the layers
	// it imports, in the order of AWSConfig.Layers. They are kept only when the
	// snapshot includes bodies.
	Code          *snapshot.BodyRef   `json:"code,omitempty"`
	LayerContents []*snapshot.BodyRef `json:"layerContents,omitempty"`
}

// versionSnapshot mirrors versionData (all fields unexported). Config carries the
// published version's configuration and its code identity (CodeSHA256), not the
// raw deployment-package bytes.
type versionSnapshot struct {
	Config     driver.FunctionConfig `json:"config"`
	Version    string                `json:"version"`
	CodeSHA    string                `json:"codeSha,omitempty"`
	RevisionID string                `json:"revisionId,omitempty"`
	CreatedAt  string                `json:"createdAt,omitempty"`
	// CodeSize, Description and AWSConfig are the version's frozen package
	// size, description and AWS-only settings.
	CodeSize    int64                     `json:"codeSize,omitempty"`
	Description string                    `json:"description,omitempty"`
	AWSConfig   *driver.AWSFunctionConfig `json:"awsConfig,omitempty"`
}

// layerSnapshot mirrors layerData; its version store holds a fully-exported
// *driver.LayerVersion and round-trips through the generic helper. Permissions
// mirrors the layerVersionPolicy map, keyed by version number (as a string,
// since JSON object keys must be strings).
type layerSnapshot struct {
	Versions    json.RawMessage                        `json:"versions,omitempty"`
	NextVer     int                                    `json:"nextVer,omitempty"`
	Permissions map[string]*layerVersionPolicySnapshot `json:"permissions,omitempty"`
	// Content is each version's zip, keyed by version number. It is kept only
	// when the snapshot includes bodies.
	Content map[string]*snapshot.BodyRef `json:"content,omitempty"`
}

// layerVersionPolicySnapshot mirrors layerVersionPolicy.
type layerVersionPolicySnapshot struct {
	Statements map[string]driver.LayerPermissionStatement `json:"statements,omitempty"`
	RevisionID string                                     `json:"revisionId,omitempty"`
}

// Snapshot captures the mock's entire state. Published function versions retain only their
// code identity (CodeSHA256) and config, not raw deployment-package bytes. IncludeBodies gates the
// bulk bodies the mock keeps: function and layer version zips.
func (m *Mock) Snapshot(_ context.Context, o snapshot.Options) (snapshot.Frozen, error) {
	// Held until the state is copied: funcData's policy and config maps are
	// edited in place under mu.
	m.mu.Lock()
	defer m.mu.Unlock()

	snap := lambdaSnapshot{Funcs: make(map[string]*funcSnapshot, m.funcs.Len())}

	for _, name := range m.funcs.Keys() {
		if fd, ok := m.funcs.Get(name); ok {
			snap.Funcs[name] = snapshotFunc(&fd, m.drainingKeys(name))
		}
	}

	layers, contents, err := m.snapshotLayers()
	if err != nil {
		return nil, err
	}

	snap.Layers = layers

	mappings, err := m.mappings.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("lambda: snapshot mappings: %w", err)
	}

	snap.Mappings = mappings

	if m.cscs.Len() > 0 {
		cscs, err := m.cscs.Snapshot()
		if err != nil {
			return nil, fmt.Errorf("lambda: snapshot code signing configs: %w", err)
		}

		snap.CodeSigningConfigs = cscs
	}

	snap, _ = memstore.CloneTree(snap).(lambdaSnapshot)
	bodies := &snapshot.Bodies{Options: o}

	if o.IncludeBodies {
		m.snapshotZips(&snap, contents, bodies)
	}

	return bodies.Frozen(snap), nil
}

// snapshotLayers captures every layer without its zips, and returns the zips
// of each layer by version beside them. The caller holds mu.
func (m *Mock) snapshotLayers() (layers map[string]*layerSnapshot, contents map[string]map[int]memstore.Body, err error) {
	if m.layers.Len() == 0 {
		return nil, nil, nil
	}

	layers = make(map[string]*layerSnapshot, m.layers.Len())
	contents = make(map[string]map[int]memstore.Body, m.layers.Len())

	for name, ld := range m.layers.All() {
		if layers[name], err = snapshotLayer(ld); err != nil {
			return nil, nil, err
		}

		contents[name] = ld.content
	}

	return layers, contents, nil
}

// snapshotZips adds the layer and function zips to snap. The caller holds mu.
func (m *Mock) snapshotZips(snap *lambdaSnapshot, contents map[string]map[int]memstore.Body, bodies *snapshot.Bodies) {
	for name, ls := range snap.Layers {
		ls.Content = snapshotLayerContent(contents[name], bodies)
	}

	for name, fs := range snap.Funcs {
		if fd, ok := m.funcs.Get(name); ok {
			fs.Code, fs.LayerContents = snapshotPackage(fd.pkg, bodies)
		}
	}
}

// snapshotLayer captures one layer without the zips of its versions.
func snapshotLayer(ld *layerData) (*layerSnapshot, error) {
	vers, err := json.Marshal(ld.versions)
	if err != nil {
		return nil, fmt.Errorf("lambda: snapshot layer versions: %w", err)
	}

	return &layerSnapshot{Versions: vers, NextVer: ld.nextVer, Permissions: snapshotLayerPermissions(ld)}, nil
}

// snapshotLayerPermissions captures ld's per-version resource policies, keyed
// by version number as a string.
func snapshotLayerPermissions(ld *layerData) map[string]*layerVersionPolicySnapshot {
	if len(ld.permissions) == 0 {
		return nil
	}

	out := make(map[string]*layerVersionPolicySnapshot, len(ld.permissions))
	for ver, pol := range ld.permissions {
		out[strconv.Itoa(ver)] = &layerVersionPolicySnapshot{
			Statements: maps.Clone(pol.statements),
			RevisionID: pol.revisionID,
		}
	}

	return out
}

func snapshotLayerContent(content map[int]memstore.Body, bodies *snapshot.Bodies) map[string]*snapshot.BodyRef {
	if len(content) == 0 {
		return nil
	}

	out := make(map[string]*snapshot.BodyRef, len(content))
	for ver, b := range content {
		out[strconv.Itoa(ver)] = bodies.Ref(b)
	}

	return out
}

func snapshotPackage(p deploymentPackage, bodies *snapshot.Bodies) (code *snapshot.BodyRef, layers []*snapshot.BodyRef) {
	if p.code.Len() > 0 {
		code = bodies.Ref(p.code)
	}

	for _, l := range p.layers {
		layers = append(layers, bodies.Ref(l))
	}

	return code, layers
}

func snapshotFunc(fd *funcData, draining []string) *funcSnapshot {
	fs := &funcSnapshot{
		Info: fd.info, EngineBacked: fd.engineBacked, EngineName: fd.engineName, NextVersion: fd.nextVersion,
		Concurrency: fd.concurrency, Policies: fd.policies, URLConfigs: fd.urlConfigs,
		AWSConfig: fd.awsConfig, EventInvokeConfigs: fd.eventInvokeConfigs,
		ProvisionedConcurrencyConfigs: fd.provisionedConcurrencyConfigs,
		CodeSigningConfigARN:          fd.codeSigningConfigARN,
		RetiredEngineNames:            fd.retiredForSnapshot(draining),
	}

	for _, v := range fd.versions {
		awsCfg := cloneAWSConfig(&v.awsConfig)
		fs.Versions = append(fs.Versions, &versionSnapshot{
			Config: v.config, Version: v.version, CodeSHA: v.codeSHA,
			RevisionID: v.revisionID, CreatedAt: v.createdAt,
			CodeSize: v.codeSize, Description: v.description, AWSConfig: &awsCfg,
		})
	}

	if fd.aliases != nil && fd.aliases.Len() > 0 {
		fs.Aliases = make(map[string]driver.Alias, fd.aliases.Len())
		for k, ad := range fd.aliases.All() {
			fs.Aliases[k] = ad.Clone().alias
		}
	}

	return fs
}

// Restore rebuilds the mock's state under the original identities: every
// function name (and the ARNs/versions/aliases it carries), layer name, and
// event-source-mapping UUID is preserved so a client's identifiers still resolve.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap lambdaSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("lambda: parse snapshot: %w", err)
	}

	funcs := make(map[string]funcData, len(snap.Funcs))

	for name, fs := range snap.Funcs {
		fd, err := restoreFunc(seg, name, fs)
		if err != nil {
			return err
		}

		funcs[name] = fd
	}

	m.replaceFuncs(funcs)

	for name, ls := range snap.Layers {
		ld, err := restoreLayerData(seg, ls)
		if err != nil {
			return err
		}

		m.layers.Set(name, ld)
	}

	if len(snap.Mappings) > 0 {
		if err := m.mappings.LoadSnapshot(snap.Mappings); err != nil {
			return fmt.Errorf("lambda: restore mappings: %w", err)
		}
	}

	if len(snap.CodeSigningConfigs) > 0 {
		if err := m.cscs.LoadSnapshot(snap.CodeSigningConfigs); err != nil {
			return fmt.Errorf("lambda: restore code signing configs: %w", err)
		}
	}

	return nil
}

// replaceFuncs stores the restored functions.
func (m *Mock) replaceFuncs(funcs map[string]funcData) {
	m.mu.Lock()
	defer m.mu.Unlock()

	for name := range funcs {
		m.funcs.Set(name, funcs[name])
		// Settle windows are not persisted: a restored function reports its
		// terminal state.
		m.clearSettle(name)
	}
}

// restoreLayerData rebuilds one layer's *layerData from its snapshot: the
// versions, the monotonic version counter, and any per-version resource
// policies (skipping a policy entry whose key isn't a valid version number,
// snapshot JSON tampered with out of band, never produced by Snapshot itself).
func restoreLayerData(seg snapshot.Segment, ls *layerSnapshot) (*layerData, error) {
	ld := &layerData{nextVer: ls.NextVer}

	if len(ls.Versions) > 0 {
		if err := json.Unmarshal(ls.Versions, &ld.versions); err != nil {
			return nil, fmt.Errorf("lambda: restore layer versions: %w", err)
		}
	}

	content, err := restoreLayerContent(seg, ls.Content)
	if err != nil {
		return nil, err
	}

	ld.content = content

	if len(ls.Permissions) == 0 {
		return ld, nil
	}

	ld.permissions = make(map[int]*layerVersionPolicy, len(ls.Permissions))

	for verStr, ps := range ls.Permissions {
		ver, err := strconv.Atoi(verStr)
		if err != nil {
			continue
		}

		ld.permissions[ver] = &layerVersionPolicy{statements: ps.Statements, revisionID: ps.RevisionID}
	}

	return ld, nil
}

func restoreLayerContent(seg snapshot.Segment, in map[string]*snapshot.BodyRef) (map[int]memstore.Body, error) {
	if len(in) == 0 {
		return nil, nil
	}

	out := make(map[int]memstore.Body, len(in))

	for verStr, ref := range in {
		ver, err := strconv.Atoi(verStr)
		if err != nil {
			continue
		}

		body, _, err := seg.Body(*ref)
		if err != nil {
			return nil, fmt.Errorf("lambda: restore layer version %d: %w", ver, err)
		}

		out[ver] = body
	}

	return out, nil
}

func restorePackage(seg snapshot.Segment, fs *funcSnapshot) (deploymentPackage, error) {
	var p deploymentPackage

	if fs.Code != nil {
		code, _, err := seg.Body(*fs.Code)
		if err != nil {
			return p, fmt.Errorf("code: %w", err)
		}

		p.code = code
	}

	for _, ref := range fs.LayerContents {
		content, _, err := seg.Body(*ref)
		if err != nil {
			return p, fmt.Errorf("layers: %w", err)
		}

		p.layers = append(p.layers, content)
	}

	return p, nil
}

func restoreFunc(seg snapshot.Segment, name string, fs *funcSnapshot) (funcData, error) {
	pkg, err := restorePackage(seg, fs)
	if err != nil {
		return funcData{}, fmt.Errorf("lambda: restore function %s: %w", name, err)
	}

	fd := funcData{
		pkg: pkg, info: fs.Info, engineBacked: fs.EngineBacked, engineName: fs.EngineName, nextVersion: fs.NextVersion,
		retired: slices.Clone(fs.RetiredEngineNames),
		aliases: memstore.New[*aliasData](), concurrency: fs.Concurrency,
		policies: fs.Policies, urlConfigs: fs.URLConfigs, awsConfig: fs.AWSConfig,
		eventInvokeConfigs:            fs.EventInvokeConfigs,
		provisionedConcurrencyConfigs: fs.ProvisionedConcurrencyConfigs,
		codeSigningConfigARN:          fs.CodeSigningConfigARN,
	}

	for _, v := range fs.Versions {
		vd := &versionData{
			config: v.Config, version: v.Version, codeSHA: v.CodeSHA,
			revisionID: v.RevisionID, createdAt: v.CreatedAt,
			codeSize: v.CodeSize, description: v.Description,
		}
		if v.AWSConfig != nil {
			vd.awsConfig = cloneAWSConfig(v.AWSConfig)
		}

		fd.versions = append(fd.versions, vd)
	}

	for k, a := range fs.Aliases {
		fd.aliases.Set(k, &aliasData{alias: a})
	}

	return fd, nil
}

// ReconcileEngines deploys the stored code of every function that ran in the
// function engine, under the function name.
func (m *Mock) ReconcileEngines(ctx context.Context) error {
	if m.opts.FunctionEngine == nil {
		return nil
	}

	return reconcile.Each("function", m.funcs.Keys(), func(name string) error { return m.redeploy(ctx, name) })
}

func (m *Mock) redeploy(ctx context.Context, name string) error {
	m.mu.Lock()

	fd, ok := m.funcs.Get(name)
	if !ok || !fd.engineBacked || m.engineBusy(name) {
		m.mu.Unlock()
		return nil
	}

	token := m.reserve(name)
	m.mu.Unlock()

	defer m.release(name, token)

	if fd.pkg.code.Len() == 0 {
		return cerrors.New(cerrors.FailedPrecondition, "the snapshot has no code to deploy")
	}

	if _, err := m.deployPackage(ctx, &driver.FunctionConfig{
		Name: name, Runtime: fd.info.Runtime, Handler: fd.info.Handler,
		Environment: fd.info.Environment, Timeout: fd.info.Timeout,
	}, fd.pkg); err != nil {
		return err
	}

	m.drainDeployments(ctx, m.commitRedeploy(name))

	return nil
}

// commitRedeploy records that the function runs under its own name, or returns
// the deployment to remove when a delete ran meanwhile and left it to this call.
func (m *Mock) commitRedeploy(name string) (stale []string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	fd, ok := m.funcs.Get(name)
	if !ok {
		return m.beginDrain(name, []string{name})
	}

	// The engine holds only this deployment, not the ones of earlier updates.
	fd.engineName, fd.retired = "", nil
	m.funcs.Set(name, fd)

	return nil
}
