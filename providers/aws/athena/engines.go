package athena

import (
	"context"

	"github.com/stackshy/cloudemu/v2/services/athena/driver"
)

// ListEngineVersions lists the engine versions a workgroup can select: AUTO and
// the Athena engine version it resolves to.
func (*Mock) ListEngineVersions(_ context.Context, page driver.Pagination) ([]driver.EngineVersion, string, error) {
	return paginate([]driver.EngineVersion{
		resolveEngineVersion(driver.EngineVersion{}),
		{SelectedEngineVersion: driver.DefaultEffectiveEngineVersion, EffectiveEngineVersion: driver.DefaultEffectiveEngineVersion},
	}, page)
}

// ListExecutors lists a Spark session's executors. Sessions are not emulated,
// so no session id resolves.
func (*Mock) ListExecutors(_ context.Context, _ string, _ driver.Pagination) ([]driver.ExecutorSummary, string, error) {
	return nil, "", resourceNotFound("The requested resource was not found.")
}
