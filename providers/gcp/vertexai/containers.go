package vertexai

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Purge implements scope.Purger: it deletes the datasets, models, endpoints, jobs and stores of the project.
func (m *Mock) Purge(_ context.Context, in scope.Scope) error {
	containers.DeleteProjectKeys(in.Project,
		m.datasets, m.models, m.evaluations, m.endpoints,
		m.customJobs, m.batchJobs, m.hpoJobs, m.trainPipes,
		m.pipelineJobs, m.tuningJobs, m.cachedContent, m.featurestores,
		m.entityTypes, m.entityRecords, m.featureGroups, m.features,
		m.onlineStores, m.featureViews, m.indexes, m.indexEndpoints,
		m.metadataStores, m.tensorboards, m.schedules, m.nbTemplates,
		m.nbRuntimes, m.cacheConfigs, m.ragConfigs,
	)

	return nil
}
