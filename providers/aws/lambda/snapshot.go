package lambda

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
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
// and code identity (CodeSHA256), not the raw deployment-package bytes, which
// the mock does not retain, so republished code is still identified after a
// restore; aliases are captured by name.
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
	// URLConfig is the legacy single-URL shape a snapshot taken before Function
	// URLs gained qualifier scoping used ("urlConfig", singular). Never written
	// (snapshotFunc only populates URLConfigs), but still read on restore so an
	// old on-disk snapshot's Function URL config isn't silently dropped. See
	// restoreFunc.
	URLConfig *driver.FunctionURLConfig `json:"urlConfig,omitempty"`
	AWSConfig driver.AWSFunctionConfig  `json:"awsConfig"`
	// EventInvokeConfigs is the async-invoke config per qualifier (retries,
	// event age, OnSuccess/OnFailure destinations).
	EventInvokeConfigs map[string]driver.EventInvokeConfig `json:"eventInvokeConfigs,omitempty"`
	// ProvisionedConcurrencyConfigs is the provisioned-concurrency config per
	// qualifier (a published version or alias name).
	ProvisionedConcurrencyConfigs map[string]driver.ProvisionedConcurrencyConfig `json:"provisionedConcurrencyConfigs,omitempty"`
	// CodeSigningConfigARN is the attached code signing config, if any.
	CodeSigningConfigARN string `json:"codeSigningConfigArn,omitempty"`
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
	// size, description and AWS-only settings. A snapshot taken before they
	// were tracked restores them empty.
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
	// Content is each version's zip bytes, keyed by version number. Like S3
	// object bodies it is kept only when the snapshot includes assets.
	Content map[string][]byte `json:"content,omitempty"`
}

// layerVersionPolicySnapshot mirrors layerVersionPolicy.
type layerVersionPolicySnapshot struct {
	Statements map[string]driver.LayerPermissionStatement `json:"statements,omitempty"`
	RevisionID string                                     `json:"revisionId,omitempty"`
}

// Snapshot captures the mock's entire state as JSON. Published function versions retain only their
// code identity (CodeSHA256) and config, not raw deployment-package bytes. includeAssets gates the
// only bulk bodies the mock keeps: layer version zips.
func (m *Mock) Snapshot(_ context.Context, includeAssets bool) (json.RawMessage, error) {
	// Held through the final Marshal: the snapshot shares funcData's policy and
	// config maps, which writers edit under mu.
	m.mu.Lock()
	defer m.mu.Unlock()

	snap := lambdaSnapshot{}

	if m.funcs.Len() > 0 {
		snap.Funcs = make(map[string]*funcSnapshot, m.funcs.Len())

		for _, name := range m.funcs.Keys() {
			fd, ok := m.funcs.Get(name)
			if !ok {
				continue
			}

			snap.Funcs[name] = snapshotFunc(&fd, m.drainingKeys(name))
		}
	}

	if m.layers.Len() > 0 {
		snap.Layers = make(map[string]*layerSnapshot, m.layers.Len())

		for name, ld := range m.layers.All() {
			vers, err := ld.versions.Snapshot()
			if err != nil {
				return nil, fmt.Errorf("lambda: snapshot layer versions: %w", err)
			}

			snap.Layers[name] = &layerSnapshot{
				Versions: vers, NextVer: ld.nextVer, Permissions: snapshotLayerPermissions(ld),
				Content: snapshotLayerContent(ld, includeAssets),
			}
		}
	}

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

	return json.Marshal(snap)
}

// snapshotLayerPermissions captures ld's per-version resource policies, keyed
// by version number as a string.
func snapshotLayerPermissions(ld *layerData) map[string]*layerVersionPolicySnapshot {
	ld.mu.Lock()
	defer ld.mu.Unlock()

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

func snapshotLayerContent(ld *layerData, includeAssets bool) map[string][]byte {
	if !includeAssets {
		return nil
	}

	ld.mu.Lock()
	defer ld.mu.Unlock()

	if len(ld.content) == 0 {
		return nil
	}

	out := make(map[string][]byte, len(ld.content))
	for ver, b := range ld.content {
		out[strconv.Itoa(ver)] = bytes.Clone(b)
	}

	return out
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
			fs.Aliases[k] = ad.alias
		}
	}

	return fs
}

// Restore rebuilds the mock's state under the original identities: every
// function name (and the ARNs/versions/aliases it carries), layer name, and
// event-source-mapping UUID is preserved so a client's identifiers still resolve.
func (m *Mock) Restore(_ context.Context, data json.RawMessage) error {
	var snap lambdaSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return fmt.Errorf("lambda: parse snapshot: %w", err)
	}

	m.mu.Lock()
	// In-flight engine calls belong to the replaced state: their finalize sees
	// its reservation gone and does not write over a restored entry.
	clear(m.engineOps)

	for name, fs := range snap.Funcs {
		m.funcs.Set(name, m.restoreFunc(name, fs))
		// Settle windows are not persisted: a restored function reports its
		// terminal state.
		m.clearSettle(name)
	}
	m.mu.Unlock()

	for name, ls := range snap.Layers {
		ld, err := restoreLayerData(ls)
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

// restoreLayerData rebuilds one layer's *layerData from its snapshot: the
// version store, the monotonic version counter, and any per-version resource
// policies (skipping a policy entry whose key isn't a valid version number,
// snapshot JSON tampered with out of band, never produced by Snapshot itself).
func restoreLayerData(ls *layerSnapshot) (*layerData, error) {
	ld := &layerData{versions: memstore.New[*driver.LayerVersion](), nextVer: ls.NextVer}

	if len(ls.Versions) > 0 {
		if err := ld.versions.LoadSnapshot(ls.Versions); err != nil {
			return nil, fmt.Errorf("lambda: restore layer versions: %w", err)
		}
	}

	ld.content = restoreLayerContent(ls.Content)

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

func restoreLayerContent(in map[string][]byte) map[int][]byte {
	if len(in) == 0 {
		return nil
	}

	out := make(map[int][]byte, len(in))

	for verStr, b := range in {
		ver, err := strconv.Atoi(verStr)
		if err != nil {
			continue
		}

		out[ver] = b
	}

	return out
}

func (m *Mock) restoreFunc(name string, fs *funcSnapshot) funcData {
	fd := funcData{
		info: fs.Info, engineBacked: fs.EngineBacked, engineName: fs.EngineName, nextVersion: fs.NextVersion,
		retired: slices.Clone(fs.RetiredEngineNames),
		aliases: memstore.New[*aliasData](), concurrency: fs.Concurrency,
		policies: fs.Policies, urlConfigs: legacyURLConfigs(fs), awsConfig: fs.AWSConfig,
		eventInvokeConfigs:            fs.EventInvokeConfigs,
		provisionedConcurrencyConfigs: fs.ProvisionedConcurrencyConfigs,
		codeSigningConfigARN:          fs.CodeSigningConfigARN,
	}

	// Re-link the live handler if the host process has registered one for this
	// function; a freshly built mock has none, matching a cold process start.
	m.handlersMu.RLock()
	fd.handler = m.handlers[name]
	m.handlersMu.RUnlock()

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

	return fd
}

// legacyURLConfigs returns fs.URLConfigs, migrating a pre-qualifier-scoping
// snapshot's legacy singular "urlConfig" field (fs.URLConfig) into the new
// per-qualifier map when the snapshot predates it; otherwise a Function URL
// config in an old on-disk snapshot would silently vanish on restore, since
// the new map field isn't present in that JSON.
func legacyURLConfigs(fs *funcSnapshot) map[string]*driver.FunctionURLConfig {
	if len(fs.URLConfigs) > 0 || fs.URLConfig == nil {
		return fs.URLConfigs
	}

	return map[string]*driver.FunctionURLConfig{policyKey(fs.URLConfig.Qualifier): fs.URLConfig}
}
