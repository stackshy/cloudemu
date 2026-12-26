package lambda

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/regionctx"
	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

// maxLayerFileBytes caps a single overlaid file, matching the engine's per-entry
// unzip limit, so a crafted layer zip can't expand without bound during merge.
const maxLayerFileBytes = 64 << 20 // 64 MiB

// PublishLayerVersion publishes a new version of a layer. Version numbers are
// monotonically increasing per layer name and are never reused, even after
// DeleteLayerVersion removes the highest version. The next publish continues
// from where the counter left off.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) PublishLayerVersion(ctx context.Context, cfg driver.LayerConfig) (*driver.LayerVersion, error) {
	// Of two concurrent first publishes one creates the layer and both go on
	// with it.
	m.layers.SetIfAbsent(cfg.Name, &layerData{nextVer: initialVersion})

	content := memstore.NewBody(cfg.Content)
	lv := &driver.LayerVersion{
		Name:                    cfg.Name,
		Description:             cfg.Description,
		ContentSHA256:           codeHash(cfg.Content),
		ContentSize:             int64(len(cfg.Content)),
		CompatibleRuntimes:      cfg.CompatibleRuntimes,
		CompatibleArchitectures: cfg.CompatibleArchitectures,
		LicenseInfo:             cfg.LicenseInfo,
		CreatedAt:               m.opts.Clock.Now().UTC().Format(time.RFC3339),
	}
	region := regionctx.RegionOr(ctx, m.opts.Region)

	if found, _ := m.layers.Mutate(cfg.Name, func(p **layerData) error {
		(*p).publish(lv, content, region, m.opts.AccountID)

		return nil
	}); !found {
		return nil, cerrors.Newf(cerrors.NotFound, "layer %s not found", cfg.Name)
	}

	result := *lv
	result.Location = m.layerLocation(ctx, &result)

	return &result, nil
}

// publish gives lv the next version number and its ARN, and adds it with its
// zip.
func (ld *layerData) publish(lv *driver.LayerVersion, content memstore.Body, region, accountID string) {
	lv.Version = ld.nextVer
	ld.nextVer++

	ver := strconv.Itoa(lv.Version)
	lv.ARN = idgen.AWSARN("lambda", region, accountID, "layer:"+lv.Name+":"+ver)

	if ld.versions == nil {
		ld.versions = make(map[string]*driver.LayerVersion)
	}

	ld.versions[ver] = lv

	if content.Len() == 0 {
		return
	}

	if ld.content == nil {
		ld.content = make(map[int]memstore.Body)
	}

	ld.content[lv.Version] = content
}

// GetLayerVersion retrieves a specific version of a layer.
func (m *Mock) GetLayerVersion(ctx context.Context, name string, version int) (*driver.LayerVersion, error) {
	lv, _, err := m.layerVersion(name, version)
	if err != nil {
		return nil, err
	}

	lv.Location = m.layerLocation(ctx, lv)

	return lv, nil
}

// layerVersion returns a copy of a layer version and its zip.
func (m *Mock) layerVersion(name string, version int) (*driver.LayerVersion, memstore.Body, error) {
	ld, ok := m.layers.Get(name)
	if !ok {
		return nil, memstore.Body{}, cerrors.Newf(cerrors.NotFound, "layer %s not found", name)
	}

	lv, ok := ld.versions[strconv.Itoa(version)]
	if !ok {
		return nil, memstore.Body{}, cerrors.Newf(cerrors.NotFound, "layer %s version %d not found", name, version)
	}

	result := *lv

	return &result, ld.content[version], nil
}

// ListLayerVersions returns all versions of a layer in descending version order
// (latest first), matching the AWS Lambda ListLayerVersions response.
func (m *Mock) ListLayerVersions(_ context.Context, name string) ([]driver.LayerVersion, error) {
	ld, ok := m.layers.Get(name)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "layer %s not found", name)
	}

	result := make([]driver.LayerVersion, 0, len(ld.versions))

	for _, lv := range ld.versions {
		result = append(result, *lv)
	}

	sort.Slice(result, func(i, j int) bool {
		return result[i].Version > result[j].Version
	})

	return result, nil
}

// DeleteLayerVersion removes a specific version of a layer.
func (m *Mock) DeleteLayerVersion(_ context.Context, name string, version int) error {
	found, err := m.layers.Mutate(name, func(p **layerData) error {
		ld, ver := *p, strconv.Itoa(version)
		if _, ok := ld.versions[ver]; !ok {
			return cerrors.Newf(cerrors.NotFound, "layer %s version %d not found", name, version)
		}

		delete(ld.versions, ver)

		// Drop the deleted version's resource policy along with it. A future
		// publish never reuses this version number, so the policy can never be
		// referenced again.
		delete(ld.permissions, version)
		delete(ld.content, version)

		return nil
	})
	if !found {
		return cerrors.Newf(cerrors.NotFound, "layer %s not found", name)
	}

	return err
}

// GetLayerVersionContent returns a copy of the zip of a layer version.
func (m *Mock) GetLayerVersionContent(_ context.Context, name string, version int) ([]byte, error) {
	_, content, err := m.layerVersion(name, version)
	if err != nil {
		return nil, err
	}

	return content.Bytes(), nil
}

// ListLayers returns the latest version of each layer.
func (m *Mock) ListLayers(_ context.Context) ([]driver.LayerVersion, error) {
	all := m.layers.All()
	result := make([]driver.LayerVersion, 0, len(all))

	for _, ld := range all {
		latest := findLatestLayerVersion(ld)
		if latest != nil {
			result = append(result, *latest)
		}
	}

	return result, nil
}

// findLatestLayerVersion returns the layer version with the highest version number.
func findLatestLayerVersion(ld *layerData) *driver.LayerVersion {
	var latest *driver.LayerVersion

	for _, lv := range ld.versions {
		if latest == nil || lv.Version > latest.Version {
			latest = lv
		}
	}

	return latest
}

// deploymentPackage is what a function runs: its own zip and the zips of the
// layers it imports, in the order of awsConfig.Layers. They are kept apart, so
// CodeSize and CodeSha256 describe the function's zip alone. The layer zips are
// the function's own references: like on real Lambda, a function keeps a layer
// whose version is deleted later. A deploymentPackage is never edited in place.
type deploymentPackage struct {
	code   memstore.Body
	layers []memstore.Body
}

// layerImports are the resolved layers of a create or update: what the
// function configuration reports, and their zips.
type layerImports struct {
	refs     []driver.FunctionLayer
	contents []memstore.Body
}

// importLayers resolves layer version ARNs. nil gives nil, which leaves the
// layers of an updated function as they are.
func (m *Mock) importLayers(arns []string) (*layerImports, error) {
	if arns == nil {
		return nil, nil
	}

	in := &layerImports{}

	for _, arn := range arns {
		name, version, ok := driver.ParseLayerVersionARN(arn)
		if !ok {
			return nil, cerrors.Newf(cerrors.InvalidArgument, "Layer version %s is not a valid layer version ARN", arn)
		}

		lv, content, err := m.layerVersion(name, version)
		if err != nil {
			return nil, cerrors.Newf(cerrors.InvalidArgument, "Layer version %s does not exist", arn)
		}

		in.refs = append(in.refs, driver.FunctionLayer{ARN: arn, CodeSize: lv.ContentSize})
		in.contents = append(in.contents, content)
	}

	return in, nil
}

// with returns the package after an update that carries code (empty: none) and
// layers (nil: none).
func (p deploymentPackage) with(code []byte, layers *layerImports) deploymentPackage {
	if len(code) > 0 {
		p.code = memstore.NewBody(code)
	}

	if layers != nil {
		p.layers = layers.contents
	}

	return p
}

// engineZip returns the one zip a FunctionEngine runs: the function's zip with
// the files of its layers. Real Lambda extracts layers under /opt; the engine
// runs a function from a single directory, so layer files go next to the
// function's code. Without layer files it is the function's zip, untouched.
func (p deploymentPackage) engineZip() ([]byte, error) {
	layers := slices.DeleteFunc(slices.Clone(p.layers), func(b memstore.Body) bool { return b.Len() == 0 })
	if p.code.Len() == 0 || len(layers) == 0 {
		return p.code.Bytes(), nil
	}

	zips := make([][]byte, 0, len(layers))
	for _, l := range layers {
		zips = append(zips, l.Bytes())
	}

	return mergeZips(p.code.Bytes(), zips)
}

// mergeZips overlays each layer zip's entries onto the function zip, returning a
// new zip. The first writer of a given path wins, so function entries take
// precedence over layers and earlier layers over later ones.
func mergeZips(code []byte, layers [][]byte) ([]byte, error) {
	var buf bytes.Buffer

	zw := zip.NewWriter(&buf)
	seen := make(map[string]bool)

	if err := copyZipInto(zw, code, seen, false); err != nil {
		return nil, err
	}

	for _, layer := range layers {
		if err := copyZipInto(zw, layer, seen, true); err != nil {
			return nil, err
		}
	}

	if err := zw.Close(); err != nil {
		return nil, cerrors.Newf(cerrors.Internal, "finalize deployment package: %v", err)
	}

	return buf.Bytes(), nil
}

// copyZipInto copies every file entry of src into zw, skipping directories and
// paths already written. When stripPrefix is set, a runtime-specific layer root
// is trimmed so the file lands where imports resolve.
func copyZipInto(zw *zip.Writer, src []byte, seen map[string]bool, stripPrefix bool) error {
	zr, err := zip.NewReader(bytes.NewReader(src), int64(len(src)))
	if err != nil {
		return cerrors.Newf(cerrors.InvalidArgument, "read deployment package: %v", err)
	}

	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}

		name := f.Name
		if stripPrefix {
			name = stripLayerPrefix(name)
		}

		if name == "" || seen[name] {
			continue
		}

		seen[name] = true

		if err := copyZipFile(zw, f, name); err != nil {
			return err
		}
	}

	return nil
}

// copyZipFile writes one archive entry into zw under name.
func copyZipFile(zw *zip.Writer, f *zip.File, name string) error {
	rc, err := f.Open()
	if err != nil {
		return cerrors.Newf(cerrors.Internal, "open archive entry %q: %v", f.Name, err)
	}

	defer func() { _ = rc.Close() }()

	dst, err := zw.Create(name)
	if err != nil {
		return cerrors.Newf(cerrors.Internal, "write archive entry %q: %v", name, err)
	}

	if _, err := io.Copy(dst, io.LimitReader(rc, maxLayerFileBytes)); err != nil {
		return cerrors.Newf(cerrors.Internal, "copy archive entry %q: %v", name, err)
	}

	return nil
}

// stripLayerPrefix trims a runtime-specific layer root so overlaid modules land
// alongside the function code where the subprocess engine can import them.
// Only the language root is stripped, NOT "nodejs/node_modules/". A real Node
// layer entry "nodejs/node_modules/express/index.js" must land at
// "node_modules/express/index.js" so Node's own resolver finds it from the
// function dir (the engine sets cmd.Dir but no NODE_PATH). Python "python/…"
// lands at the function-dir root, which is already on sys.path.
func stripLayerPrefix(name string) string {
	for _, p := range []string{"python/", "nodejs/"} {
		if strings.HasPrefix(name, p) {
			return strings.TrimPrefix(name, p)
		}
	}

	return name
}
