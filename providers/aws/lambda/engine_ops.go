package lambda

import (
	"context"
	"errors"
	"slices"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
	"github.com/stackshy/cloudemu/v2/services/serverless/funcengine"
)

// Function-engine calls (Deploy on create and code update, Remove on delete)
// can take seconds with a real engine, so they never run under m.mu. Each one
// reserves the function name in m.engineOps first, calls the engine unlocked,
// then applies its result to the entry as it is after the call. The release
// is deferred right after reserving, so an engine call that panics cannot
// leave the name reserved.
//
// While a name is reserved for a code update, UpdateFunctionCode,
// UpdateFunctionConfiguration, PublishVersion and TagResource are refused
// with ResourceConflictException, as real Lambda does while LastUpdateStatus
// is InProgress. DeleteFunction is allowed and wins: the update's finalize
// finds the entry gone and removes its deployment.
//
// The reservation of a code update ends when its result is applied, in the same
// critical section. Removing the deployments the update retired comes after
// that and needs no reservation (see drain.go).

// reserve marks name as having an engine call in flight and returns the
// reservation's token. Callers hold m.mu.
func (m *Mock) reserve(name string) uint64 {
	m.engineSeq++
	m.engineOps[name] = m.engineSeq

	return m.engineSeq
}

// engineBusy reports whether name has an engine call in flight. Callers hold
// m.mu.
func (m *Mock) engineBusy(name string) bool {
	_, ok := m.engineOps[name]

	return ok
}

// release drops name's reservation if it is still the one token made: the
// reservation may have ended with its result, and a later call may own the name.
func (m *Mock) release(name string, token uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.releaseLocked(name, token)
}

// releaseLocked is release for a caller that holds m.mu.
func (m *Mock) releaseLocked(name string, token uint64) {
	if m.engineOps[name] == token {
		delete(m.engineOps, name)
	}
}

// updateInProgress is the ResourceConflictException Lambda returns for a
// change to a function whose previous update has not finished.
func updateInProgress(arn string) error {
	return cerrors.Newf(cerrors.AlreadyExists,
		"The operation cannot be performed at this time. An update is in progress for resource: %s", arn)
}

// deployNewFunction reserves cfg.Name, deploys it to the engine unlocked and
// stores the new function. If a Restore put an entry under the name while
// the deploy ran, that entry is kept and the deployment is removed. The engine
// key is the function name, or a fresh key while a deployment an earlier
// function of that name left under it is still being removed.
//
//nolint:gocritic // hugeParam: info is copied into the entry.
func (m *Mock) deployNewFunction(
	ctx context.Context, cfg *driver.FunctionConfig, info driver.FunctionInfo, layers *layerImports,
) (*driver.FunctionInfo, error) {
	pkg := deploymentPackage{}.with(cfg.Code, layers)

	m.mu.Lock()

	if _, ok := m.funcs.Get(cfg.Name); ok || m.engineBusy(cfg.Name) {
		m.mu.Unlock()
		return nil, cerrors.Newf(cerrors.AlreadyExists, "function %s already exists", cfg.Name)
	}

	token := m.reserve(cfg.Name)
	deploy := *cfg

	if m.isDraining(cfg.Name) {
		deploy.Name = freshEngineKey(cfg.Name)
	}

	m.mu.Unlock()

	defer m.release(cfg.Name, token)

	backed, err := m.deployPackage(ctx, &deploy, pkg)
	if err != nil {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "deploy function %s: %s", cfg.Name, cerrors.Message(err))
	}

	m.mu.Lock()

	var stale []string

	_, appeared := m.funcs.Get(cfg.Name)
	if !appeared {
		fd := newFuncData(info, pkg, backed)
		if layers != nil {
			fd.awsConfig.Layers = layers.refs
		}

		if backed {
			fd.engineName = engineNameFor(cfg.Name, deploy.Name)
		}

		m.funcs.Set(cfg.Name, fd)
		m.beginCreateSettle(cfg.Name)
	} else if backed {
		stale = m.beginDrain(cfg.Name, []string{deploy.Name})
	}

	m.mu.Unlock()

	if appeared {
		m.drainDeployments(ctx, stale)

		return nil, cerrors.Newf(cerrors.AlreadyExists, "function %s already exists", cfg.Name)
	}

	result := info
	m.observe(&result)

	return &result, nil
}

// DeleteFunction removes the function and its qualifier state, then tears
// down its engine deployment outside m.mu with the name still reserved, so a
// CreateFunction of the same name cannot deploy while the old one is removed.
// During an in-flight code update the delete wins and the update's finalize
// removes the deployment instead. A deployment that fails to be removed does not
// stop the others from being removed.
func (m *Mock) DeleteFunction(ctx context.Context, name string) error {
	m.mu.Lock()

	fd, ok := m.funcs.Get(name)
	if !ok {
		m.mu.Unlock()
		return m.errFunctionNotFound(name, "")
	}

	m.funcs.Delete(name)
	m.clearSettle(name)

	if m.engineBusy(name) || !fd.engineBacked {
		m.mu.Unlock()
		return nil
	}

	token := m.reserve(name)
	m.mu.Unlock()

	defer m.release(name, token)

	// Besides the live deployment, a function updated under AsyncSettle may
	// hold its prior revision's and retired deployments.
	var errs []error

	for _, key := range fd.engineKeys() {
		errs = append(errs, funcengine.Remove(ctx, m.opts.FunctionEngine, key))
	}

	if err := errors.Join(errs...); err != nil {
		return cerrors.Newf(cerrors.Internal, "remove function %s: %v", name, err)
	}

	return nil
}

//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) UpdateFunction(ctx context.Context, name string, cfg driver.FunctionConfig) (*driver.FunctionInfo, error) {
	layers, err := m.importLayers(cfg.Layers)
	if err != nil {
		return nil, err
	}

	plan, info, err := m.startUpdate(name, cfg, layers)
	if err != nil || plan == nil {
		return info, err
	}

	defer m.release(name, plan.token)

	// The engine gets the post-merge runtime and handler, so the function runs
	// the new code and layers, not the stale deployment.
	backed, err := m.deployPackage(ctx, &driver.FunctionConfig{
		Name: plan.key, Runtime: plan.info.Runtime, Handler: plan.info.Handler,
		Environment: plan.info.Environment, Timeout: plan.info.Timeout,
	}, plan.pkg)

	info, stale, err := m.finalizeCodeUpdate(name, cfg, plan, backed, err)

	m.drainDeployments(ctx, stale)

	return info, err
}

// startUpdate commits an update the engine does not see and returns the updated
// function. For new code, or other layers of a function that runs in the
// engine, it reserves the function instead and returns the plan to deploy.
//
//nolint:gocritic // hugeParam: cfg is the by-value driver config.
func (m *Mock) startUpdate(
	name string, cfg driver.FunctionConfig, layers *layerImports,
) (*codeUpdatePlan, *driver.FunctionInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	fd, ok := m.funcs.Get(name)
	if !ok {
		return nil, nil, m.errFunctionNotFound(name, "")
	}

	if len(cfg.Code) == 0 && (layers == nil || !fd.engineBacked || fd.pkg.code.Len() == 0) {
		info, err := m.commitUpdate(name, cfg, layers, nil)

		return nil, info, err
	}

	plan, err := m.reserveCodeUpdate(&fd, cfg, layers)

	return plan, nil, err
}

// deployPackage deploys pkg under fn's name and settings, and reports whether
// the function is engine-backed. The merged zip is built only when an engine
// runs it.
func (m *Mock) deployPackage(ctx context.Context, fn *driver.FunctionConfig, pkg deploymentPackage) (bool, error) {
	if m.opts.FunctionEngine == nil {
		return false, nil
	}

	code, err := pkg.engineZip()
	if err != nil {
		return false, err
	}

	deploy := *fn
	deploy.Code = code

	return funcengine.Deploy(ctx, m.opts.FunctionEngine, &deploy)
}

// finalizeCodeUpdate applies a code update's deploy result to the function as
// it is now, under m.mu, and ends the update's reservation in the same critical
// section: a DeleteFunction then either runs before it and leaves the engine
// cleanup to this call, or runs after it and removes the deployments itself.
//
// It returns the updated function and the engine keys to pass to
// drainDeployments once m.mu is released: the deployments the function retired,
// or, when DeleteFunction ran during the deploy, every deployment the deleted
// function held plus the new one.
//
//nolint:gocritic // hugeParam: cfg is the by-value driver config.
func (m *Mock) finalizeCodeUpdate(
	name string, cfg driver.FunctionConfig, plan *codeUpdatePlan, backed bool, deployErr error,
) (*driver.FunctionInfo, []string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	defer m.releaseLocked(name, plan.token)

	if _, ok := m.funcs.Get(name); !ok {
		// DeleteFunction ran during the deploy and left the engine cleanup
		// to this call.
		stale := plan.held
		if !slices.Contains(stale, plan.key) {
			stale = append(slices.Clone(stale), plan.key)
		}

		return nil, m.beginDrain(name, stale), m.errFunctionNotFound(name, "")
	}

	if deployErr != nil {
		// A failed deploy to a fresh AsyncSettle key may have left a partial
		// deployment; one to the live key is the function's current code.
		var partial []string
		if !slices.Contains(plan.held, plan.key) {
			partial = []string{plan.key}
		}

		return nil, m.beginDrain(name, partial), cerrors.Newf(cerrors.InvalidArgument,
			"deploy function %s: %s", name, cerrors.Message(deployErr))
	}

	info, err := m.commitUpdate(name, cfg, plan.layers, &codeDeploy{backed: backed, key: plan.key})
	if err != nil {
		return nil, nil, err
	}

	return info, m.beginDrain(name, m.takeRetired(name)), nil
}

// takeRetired clears and returns function name's retired engine keys, which the
// caller hands to beginDrain. Callers hold m.mu.
func (m *Mock) takeRetired(name string) []string {
	fd, ok := m.funcs.Get(name)
	if !ok || len(fd.retired) == 0 {
		return nil
	}

	retired := fd.retired
	fd.retired = nil
	m.funcs.Set(name, fd)

	return retired
}

// codeUpdatePlan is a reserved code update: the merged configuration to deploy,
// the package and the engine key to deploy it to, the new layers (nil:
// unchanged), the engine keys the function held when it was reserved, and the
// reservation token.
type codeUpdatePlan struct {
	info   driver.FunctionInfo
	pkg    deploymentPackage
	layers *layerImports
	key    string
	held   []string
	token  uint64
}

// reserveCodeUpdate validates an update of code or layers against fd, the
// current function, and reserves the function for the engine deploy. Callers
// hold m.mu.
//
//nolint:gocritic // hugeParam: cfg is the by-value driver config.
func (m *Mock) reserveCodeUpdate(fd *funcData, cfg driver.FunctionConfig, layers *layerImports) (*codeUpdatePlan, error) {
	// Refused while Pending creation or while an update (an AsyncSettle window
	// or an engine deploy) is InProgress.
	if err := m.checkUpdatable(fd); err != nil {
		return nil, err
	}

	info, err := m.mergeUpdate(fd.info, cfg)
	if err != nil {
		return nil, err
	}

	return &codeUpdatePlan{
		info: info, pkg: fd.pkg.with(cfg.Code, layers), layers: layers,
		key: m.updateEngineKey(fd), held: fd.engineKeys(), token: m.reserve(info.Name),
	}, nil
}

// engineSettings are the settings an invocation of executedVersion runs with:
// the function's current configuration for $LATEST, and for a published version
// the configuration it was published with.
func (fd *funcData) engineSettings(executedVersion string) config.FunctionSettings {
	settings := funcengine.Settings(&fd.info)

	i := slices.IndexFunc(fd.versions, func(vd *versionData) bool { return vd.version == executedVersion })
	if i < 0 {
		return settings
	}

	vd := fd.versions[i]
	settings.Env = vd.config.Environment
	settings.Timeout = vd.config.Timeout

	// The engine only holds the function's latest code. When that is not the
	// code the version was published with, the version's handler and runtime
	// may not fit it.
	if vd.codeSHA == fd.info.CodeSHA256 {
		settings.Handler = vd.config.Handler
		settings.Runtime = vd.config.Runtime
	}

	return settings
}
