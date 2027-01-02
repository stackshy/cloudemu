package cloudfunctions

import (
	"context"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

// PutGen1Metadata implements driver.GCPFunctions.
//
//cloudemu:operation lro
//nolint:gocritic // hugeParam: the metadata is a value like every other driver input.
func (m *Mock) PutGen1Metadata(ctx context.Context, name string, meta driver.Gen1Metadata) error {
	id, err := parseFunctionID(name)
	if err != nil {
		return err
	}

	if err := checkGen1Deploy(&meta); err != nil {
		return err
	}

	release := m.holdGen1Write(ctx, name, id.function)
	defer release()

	stored := meta.Clone()
	stored.Timeout = canonicalTimeout(stored.Timeout)
	m.gen1.Set(name, firstGen1(stored, name, id.project))

	return nil
}

// BumpGen1Metadata implements driver.GCPFunctions. A function without metadata
// counts as deployed once, so its first bump is version 2.
//
//cloudemu:operation lro
//nolint:gocritic // hugeParam: the metadata is a value like every other driver input.
func (m *Mock) BumpGen1Metadata(ctx context.Context, name string, meta driver.Gen1Metadata, mask []string) error {
	id, err := parseFunctionID(name)
	if err != nil {
		return err
	}

	patch := meta.Clone()

	// No other write of the metadata runs between the check and the writes.
	release := m.holdGen1Write(ctx, name, id.function)
	defer release()

	// A refused patch writes nothing, not even the metadata of a first version.
	if _, err = m.mergedGen1(ctx, name, &patch, newUpdateMask(mask)); err != nil {
		return err
	}

	// The archive of the previous source is not the one of a repository source.
	// It goes first, so a failed cleanup leaves the metadata as it was.
	if writesRepository(&patch, newUpdateMask(mask)) {
		if err = m.dropSource(ctx, name); err != nil {
			return err
		}
	}

	m.gen1.SetIfAbsent(name, firstGen1(driver.Gen1Metadata{}, name, id.project))

	// The merge reads and writes in one step, so a concurrent patch is not lost.
	_, err = m.gen1.Mutate(name, func(cur *driver.Gen1Metadata) error {
		merged, mergeErr := mergeAndCheckGen1(cur, &patch, newUpdateMask(mask))
		if mergeErr != nil {
			return mergeErr
		}

		merged.Name, merged.Version, merged.BuildID = name, cur.Version+1, newBuildID()
		*cur = merged

		return nil
	})

	return err
}

// writesRepository reports whether a patch makes a repository the source.
func writesRepository(patch *driver.Gen1Metadata, mask updateMask) bool {
	repo := maskedSource(patch, mask).SourceRepository

	return repo != nil && repo.URL != ""
}

// mergedGen1 is the metadata a patch leaves a function with, once the rules
// accept it.
func (m *Mock) mergedGen1(
	ctx context.Context, name string, patch *driver.Gen1Metadata, mask updateMask,
) (driver.Gen1Metadata, error) {
	stored, err := m.Gen1Metadata(ctx, name)
	if err != nil {
		return driver.Gen1Metadata{}, err
	}

	return mergeAndCheckGen1(stored, patch, mask)
}

// mergeAndCheckGen1 applies patch to a copy of stored and checks the result.
func mergeAndCheckGen1(stored, patch *driver.Gen1Metadata, mask updateMask) (driver.Gen1Metadata, error) {
	if err := checkGen1Timeout(patch.Timeout); err != nil {
		return driver.Gen1Metadata{}, err
	}

	merged := stored.Clone()
	mergeGen1(&merged, patch, mask)
	merged.Timeout = canonicalTimeout(merged.Timeout)

	if err := checkGen1Limits(gen1Limits{minInstances: merged.MinInstances, maxInstances: merged.MaxInstances}); err != nil {
		return driver.Gen1Metadata{}, err
	}

	if patchesTrigger(patch.EventTrigger, mask) && merged.EventTrigger != nil {
		if err := ValidateGen1Trigger(driver.Gen1Trigger{Event: merged.EventTrigger}); err != nil {
			return driver.Gen1Metadata{}, err
		}
	}

	return merged, nil
}

// HoldGen1Function implements driver.GCPFunctions. A patch is checked, deployed
// and recorded in three calls; holding the function makes them one step. The
// calls of that patch take the returned context; every other write of the
// function's metadata waits.
//
//cloudemu:nointercept serializes the patches of one function; no Cloud Functions operation
func (m *Mock) HoldGen1Function(ctx context.Context, name string) (held context.Context, release func()) {
	release = m.gen1Patches.HoldKeys(ctx, name)

	return context.WithValue(ctx, gen1Hold{mock: m, name: name}, true), release
}

// gen1Hold marks the context of the caller that holds a function.
type gen1Hold struct {
	mock *Mock
	name string
}

// holdGen1 holds the function unless ctx already does.
func (m *Mock) holdGen1(ctx context.Context, name string) (held context.Context, release func()) {
	if ctx.Value(gen1Hold{mock: m, name: name}) != nil {
		return ctx, func() {}
	}

	return m.HoldGen1Function(ctx, name)
}

// holdGen1Write holds the function against patches and deploys, in the order a
// patch takes the two.
func (m *Mock) holdGen1Write(ctx context.Context, name, function string) (release func()) {
	_, patches := m.holdGen1(ctx, name)
	deploys := m.deploys.HoldKeys(ctx, function)

	return func() {
		deploys()
		patches()
	}
}

// PrepareGen1Update implements driver.GCPFunctions.
//
//cloudemu:nointercept a check before the intercepted update; no Cloud Functions operation
func (m *Mock) PrepareGen1Update(
	ctx context.Context, name string, cfg *driver.FunctionConfig, meta *driver.Gen1Metadata, paths []string,
) error {
	if _, err := m.GetFunction(ctx, name); err != nil {
		return err
	}

	mask := newUpdateMask(paths)
	if err := m.checkGen1Patch(ctx, name, cfg, meta, mask); err != nil {
		return err
	}

	patch := meta.Clone()

	merged, err := m.mergedGen1(ctx, name, &patch, mask)
	if err != nil {
		return err
	}

	cfg.DropSource = writesRepository(meta, mask)

	// A patch of the source leaves the function with exactly one.
	if mask.explicit() && mask.coversSource() {
		return checkGen1Source(&merged)
	}

	return nil
}

// checkGen1Patch reduces a v1 patch to its mask and checks what it writes.
func (m *Mock) checkGen1Patch(
	ctx context.Context, name string, cfg *driver.FunctionConfig, meta *driver.Gen1Metadata, mask updateMask,
) error {
	// A patch may leave the source as it is, but not set two.
	if len(gen1Sources(meta)) > 1 {
		if err := checkGen1Source(meta); err != nil {
			return err
		}
	}

	if mask.explicit() {
		if err := m.maskGen1Patch(ctx, name, cfg, meta, mask); err != nil {
			return err
		}
	}

	if cfg.Runtime != "" || mask.names("runtime") {
		if err := m.validateRuntime("function.runtime", cfg.Runtime, EnvironmentGen1); err != nil {
			return err
		}
	}

	return checkGen1Config(cfg)
}

// coversSource reports whether the mask covers one of the v1 source fields.
func (u updateMask) coversSource() bool {
	return u.covers(fieldSourceArchive) || u.covers(fieldSourceUpload) || u.covers(fieldSourceRepository)
}

// maskGen1Patch reduces a v1 patch to what its mask names. A field outside the
// mask is dropped, and a named one the patch leaves out takes the value a
// function created without it has.
func (m *Mock) maskGen1Patch(
	ctx context.Context, name string, cfg *driver.FunctionConfig, meta *driver.Gen1Metadata, mask updateMask,
) error {
	id, err := parseFunctionID(name)
	if err != nil {
		return err
	}

	cfg.Name = name
	if err := m.NewGen1Deployment(ctx, cfg); err != nil {
		return err
	}

	defaults := firstGen1(*meta, name, id.project)
	meta.ServiceAccountEmail, meta.IngressSettings = defaults.ServiceAccountEmail, defaults.IngressSettings
	meta.DockerRegistry = defaults.DockerRegistry

	unmasked := func(field string, value *string) {
		if !mask.covers(field) {
			*value = ""
		}
	}
	unmasked("runtime", &cfg.Runtime)
	unmasked("entryPoint", &cfg.Handler)
	unmasked("serviceAccountEmail", &meta.ServiceAccountEmail)
	unmasked("ingressSettings", &meta.IngressSettings)
	unmasked("dockerRegistry", &meta.DockerRegistry)
	unmasked("timeout", &meta.Timeout)
	unmasked(fieldSourceArchive, &meta.SourceArchiveURL)
	unmasked(fieldSourceUpload, &meta.SourceUploadURL)

	if !mask.covers("timeout") {
		cfg.Timeout = 0
	}

	if !mask.covers("availableMemoryMb") {
		cfg.Memory = 0
	}

	cfg.Tags = maskedMap(mask, "labels", cfg.Tags)
	cfg.Environment = maskedMap(mask, "environmentVariables", cfg.Environment)

	if !mask.covers(fieldSourceRepository) && !mask.reachesInto(fieldSourceRepository) {
		meta.SourceRepository = nil
	}

	return nil
}

// maskedMap returns nil for a map outside the mask, which an update leaves
// alone, and an empty one for a map to clear.
func maskedMap(mask updateMask, field string, value map[string]string) map[string]string {
	switch {
	case !mask.covers(field):
		return nil
	case value == nil:
		return map[string]string{}
	default:
		return value
	}
}

// DeleteGen1Metadata implements driver.GCPFunctions.
//
//cloudemu:operation lro
func (m *Mock) DeleteGen1Metadata(_ context.Context, name string) error {
	m.gen1.Delete(name)

	return nil
}

// Gen1Metadata implements driver.GCPFunctions.
func (m *Mock) Gen1Metadata(_ context.Context, name string) (*driver.Gen1Metadata, error) {
	id, err := parseFunctionID(name)
	if err != nil {
		return nil, err
	}

	meta, ok := m.gen1.Get(name)
	if !ok {
		meta = firstGen1(driver.Gen1Metadata{}, name, id.project)
	}

	meta = meta.Clone()

	return &meta, nil
}

// ListGen1Metadata implements driver.GCPFunctions.
func (m *Mock) ListGen1Metadata(_ context.Context) ([]driver.Gen1Metadata, error) {
	out := m.gen1.SortedValues()
	for i := range out {
		out[i] = out[i].Clone()
	}

	return out, nil
}

// firstGen1 is meta as the first deploy of a function in project stores it.
//
//nolint:gocritic // hugeParam: works on its own copy.
func firstGen1(meta driver.Gen1Metadata, name, project string) driver.Gen1Metadata {
	meta.Name, meta.Version, meta.BuildID = name, 1, newBuildID()

	// 1st gen functions run as the App Engine default service account.
	setDefault(&meta.ServiceAccountEmail, project+"@appspot.gserviceaccount.com")
	setDefault(&meta.IngressSettings, defaultIngress)
	setDefault(&meta.DockerRegistry, defaultDockerRegistry)

	return meta
}

func newBuildID() string { return "build-" + randomToken() }

// fractionGroup is the number of digits a Duration fraction is written in: 3, 6
// or 9.
const fractionGroup = 3

// canonicalTimeout writes a timeout as the protobuf JSON mapping writes a
// Duration, and "" for none.
func canonicalTimeout(timeout string) string {
	number := strings.TrimSuffix(timeout, "s")
	if seconds, err := strconv.ParseFloat(number, 64); err != nil || seconds == 0 {
		return ""
	}

	whole, fraction, _ := strings.Cut(number, ".")

	if whole = strings.TrimLeft(whole, "0"); whole == "" {
		whole = "0"
	}

	if fraction = strings.TrimRight(fraction, "0"); fraction == "" {
		return whole + "s"
	}

	for len(fraction)%fractionGroup != 0 {
		fraction += "0"
	}

	return whole + "." + fraction + "s"
}
