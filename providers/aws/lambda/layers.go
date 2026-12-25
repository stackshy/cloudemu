package lambda

import (
	"context"
	"crypto/sha256"
	"fmt"
	"sort"
	"strconv"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/regionctx"
	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

// PublishLayerVersion publishes a new version of a layer. Version numbers are
// monotonically increasing per layer name and are never reused, even after
// DeleteLayerVersion removes the highest version. The next publish continues
// from where the counter left off.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) PublishLayerVersion(ctx context.Context, cfg driver.LayerConfig) (*driver.LayerVersion, error) {
	ld, ok := m.layers.Get(cfg.Name)
	if !ok {
		newLd := &layerData{versions: memstore.New[*driver.LayerVersion](), nextVer: initialVersion}
		// Two concurrent first-publish calls for the same new layer name would
		// otherwise both see !ok and race to Set, losing whichever layerData (and
		// its independent version counter) writes second. SetIfAbsent makes the
		// creation atomic; the loser re-fetches the winner's layerData.
		if m.layers.SetIfAbsent(cfg.Name, newLd) {
			ld = newLd
		} else {
			ld, _ = m.layers.Get(cfg.Name)
		}
	}

	var ver int

	if found, _ := m.layers.Mutate(cfg.Name, func(p **layerData) error {
		cur := *p
		ver = cur.nextVer
		cur.nextVer++

		if len(cfg.Content) > 0 {
			if cur.content == nil {
				cur.content = make(map[int]memstore.Body)
			}

			cur.content[ver] = memstore.NewBody(cfg.Content)
		}

		return nil
	}); !found {
		return nil, cerrors.Newf(cerrors.NotFound, "layer %s not found", cfg.Name)
	}

	ld, _ = m.layers.Get(cfg.Name)

	hash := sha256.Sum256(cfg.Content)
	shaStr := fmt.Sprintf("%x", hash)

	arn := idgen.AWSARN(
		"lambda", regionctx.RegionOr(ctx, m.opts.Region), m.opts.AccountID,
		"layer:"+cfg.Name+":"+strconv.Itoa(ver),
	)

	lv := &driver.LayerVersion{
		Name:                    cfg.Name,
		Version:                 ver,
		Description:             cfg.Description,
		ContentSHA256:           shaStr,
		ContentSize:             int64(len(cfg.Content)),
		CompatibleRuntimes:      cfg.CompatibleRuntimes,
		CompatibleArchitectures: cfg.CompatibleArchitectures,
		LicenseInfo:             cfg.LicenseInfo,
		CreatedAt:               m.opts.Clock.Now().UTC().Format(time.RFC3339),
		ARN:                     arn,
	}

	ld.versions.Set(strconv.Itoa(ver), lv)

	result := *lv

	return &result, nil
}

// GetLayerVersion retrieves a specific version of a layer.
func (m *Mock) GetLayerVersion(_ context.Context, name string, version int) (*driver.LayerVersion, error) {
	ld, ok := m.layers.Get(name)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "layer %s not found", name)
	}

	lv, ok := ld.versions.Get(strconv.Itoa(version))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "layer %s version %d not found", name, version)
	}

	result := *lv

	return &result, nil
}

// ListLayerVersions returns all versions of a layer in descending version order
// (latest first), matching the AWS Lambda ListLayerVersions response.
func (m *Mock) ListLayerVersions(_ context.Context, name string) ([]driver.LayerVersion, error) {
	ld, ok := m.layers.Get(name)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "layer %s not found", name)
	}

	all := ld.versions.All()
	result := make([]driver.LayerVersion, 0, len(all))

	for _, lv := range all {
		result = append(result, *lv)
	}

	sort.Slice(result, func(i, j int) bool {
		return result[i].Version > result[j].Version
	})

	return result, nil
}

// DeleteLayerVersion removes a specific version of a layer.
func (m *Mock) DeleteLayerVersion(_ context.Context, name string, version int) error {
	ld, ok := m.layers.Get(name)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "layer %s not found", name)
	}

	verStr := strconv.Itoa(version)
	if !ld.versions.Has(verStr) {
		return cerrors.Newf(cerrors.NotFound, "layer %s version %d not found", name, version)
	}

	ld.versions.Delete(verStr)

	// Drop the deleted version's resource policy along with it. A future
	// publish never reuses this version number, so the policy can never be
	// referenced again.
	_, _ = m.layers.Mutate(name, func(p **layerData) error {
		delete((*p).permissions, version)
		delete((*p).content, version)

		return nil
	})

	return nil
}

// LayerVersionContent returns a copy of a published layer version's zip
// bytes, or nil when the version is unknown or was published without content.
func (m *Mock) LayerVersionContent(name string, version int) []byte {
	ld, ok := m.layers.Get(name)
	if !ok {
		return nil
	}

	body, ok := ld.content[version]
	if !ok {
		return nil
	}

	return body.Bytes()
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
	all := ld.versions.All()

	var latest *driver.LayerVersion

	for _, lv := range all {
		if latest == nil || lv.Version > latest.Version {
			latest = lv
		}
	}

	return latest
}
