package memorystore

import (
	"context"
	"regexp"
	"slices"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/cache/driver"
)

var _ driver.RedisLocations = (*Mock)(nil)

// regionPattern matches a region name such as us-central1.
var regionPattern = regexp.MustCompile(`^[a-z]+-[a-z]+[0-9]+$`)

// ListRedisLocations returns the regions the emulator lists for Memorystore,
// the mock's own among them. Each has the zones a, b and c.
func (m *Mock) ListRedisLocations(_ context.Context) ([]driver.RedisLocation, error) {
	regions := []string{
		"asia-east1", "asia-northeast1", "asia-south1", "asia-southeast1", "australia-southeast1",
		"europe-north1", "europe-west1", "europe-west2", "europe-west3", "northamerica-northeast1",
		"southamerica-east1", "us-central1", "us-east1", "us-east4", "us-west1",
	}

	if own := m.opts.Region; regionPattern.MatchString(own) && !slices.Contains(regions, own) {
		regions = append(regions, own)
	}

	slices.Sort(regions)

	out := make([]driver.RedisLocation, len(regions))
	for i, region := range regions {
		out[i] = driver.RedisLocation{ID: region, Zones: []string{region + "-a", region + "-b", region + "-c"}}
	}

	return out, nil
}

// GetRedisLocation returns one of the listed regions.
func (m *Mock) GetRedisLocation(ctx context.Context, id string) (*driver.RedisLocation, error) {
	all, err := m.ListRedisLocations(ctx)
	if err != nil {
		return nil, err
	}

	for i := range all {
		if all[i].ID == id {
			return &all[i], nil
		}
	}

	return nil, errors.Newf(errors.NotFound, "location %s not found", id)
}
