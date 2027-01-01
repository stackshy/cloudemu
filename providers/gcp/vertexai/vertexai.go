// Package vertexai provides an in-memory mock implementation of Google Cloud
// Vertex AI (aiplatform.googleapis.com): datasets, the model registry,
// endpoints and online prediction, custom/training/tuning/batch jobs,
// pipelines, the Gemini generateContent runtime, Feature Store, Vector Search,
// Tensorboard, ML metadata, schedules and notebook runtimes.
//
// Control-plane mutations return an already-done Operation so SDK pollers
// terminate on the first poll. Job-family resources are created synchronously
// and driven straight to a terminal success state, mirroring how the real API
// returns the resource from create and exposes progress via a state field.
package vertexai

import (
	"context"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	"github.com/stackshy/cloudemu/v2/services/vertexai/driver"
)

// Dimensions of the metrics this package emits.
const (
	dimLocation = "location"
	dimEndpoint = "endpoint"
	dimModel    = "model"
)

// Compile-time check that Mock implements the full Vertex AI surface.
var _ driver.VertexAI = (*Mock)(nil)

// defaultLocation is used when a resource name carries no parseable location.
const defaultLocation = "us-central1"

// Mock is an in-memory mock implementation of Vertex AI.
type Mock struct {
	opts *config.Options

	datasets    *memstore.Store[*driver.Dataset]
	models      *memstore.Store[*driver.Model]
	evaluations *memstore.Store[*driver.ModelEvaluation]
	endpoints   *memstore.Store[*driver.Endpoint]

	customJobs    *memstore.Store[*driver.CustomJob]
	batchJobs     *memstore.Store[*driver.BatchPredictionJob]
	hpoJobs       *memstore.Store[*driver.HyperparameterTuningJob]
	trainPipes    *memstore.Store[*driver.TrainingPipeline]
	pipelineJobs  *memstore.Store[*driver.PipelineJob]
	tuningJobs    *memstore.Store[*driver.TuningJob]
	cachedContent *memstore.Store[*driver.CachedContent]

	featurestores *memstore.Store[*driver.Featurestore]
	entityTypes   *memstore.Store[*driver.EntityType]
	entityRecords *memstore.Store[[]driver.FeatureNameValue] // keyed by entityType\x00entityID
	featureGroups *memstore.Store[*driver.FeatureGroup]
	features      *memstore.Store[*driver.Feature]
	onlineStores  *memstore.Store[*driver.FeatureOnlineStore]
	featureViews  *memstore.Store[*driver.FeatureView]

	indexes        *memstore.Store[*driver.Index]
	indexEndpoints *memstore.Store[*driver.IndexEndpoint]

	metadataStores *memstore.Store[*driver.MetadataStore]
	tensorboards   *memstore.Store[*driver.Tensorboard]
	schedules      *memstore.Store[*driver.Schedule]
	nbTemplates    *memstore.Store[*driver.NotebookRuntimeTemplate]
	nbRuntimes     *memstore.Store[*driver.NotebookRuntime]

	cacheConfigs *memstore.Store[driver.CacheConfig]     // set ones, by name
	ragConfigs   *memstore.Store[driver.RAGEngineConfig] // set ones, by name

	// ops holds the operations the mutating calls return.
	ops opdriver.Store

	monitoring mondriver.Monitoring

	writes *memstore.Counter // of the whole state, for Generation
}

// New creates a new Vertex AI mock. The operations it returns are recorded in
// ops and read back from it.
func New(opts *config.Options, ops opdriver.Store) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes:         writes,
		opts:           opts,
		datasets:       memstore.New[*driver.Dataset](counted),
		cacheConfigs:   memstore.New[driver.CacheConfig](counted),
		ragConfigs:     memstore.New[driver.RAGEngineConfig](counted),
		models:         memstore.New[*driver.Model](counted),
		evaluations:    memstore.New[*driver.ModelEvaluation](counted),
		endpoints:      memstore.New[*driver.Endpoint](counted),
		customJobs:     memstore.New[*driver.CustomJob](counted),
		batchJobs:      memstore.New[*driver.BatchPredictionJob](counted),
		hpoJobs:        memstore.New[*driver.HyperparameterTuningJob](counted),
		trainPipes:     memstore.New[*driver.TrainingPipeline](counted),
		pipelineJobs:   memstore.New[*driver.PipelineJob](counted),
		tuningJobs:     memstore.New[*driver.TuningJob](counted),
		cachedContent:  memstore.New[*driver.CachedContent](counted),
		featurestores:  memstore.New[*driver.Featurestore](counted),
		entityTypes:    memstore.New[*driver.EntityType](counted),
		entityRecords:  memstore.New[[]driver.FeatureNameValue](counted),
		featureGroups:  memstore.New[*driver.FeatureGroup](counted),
		features:       memstore.New[*driver.Feature](counted),
		onlineStores:   memstore.New[*driver.FeatureOnlineStore](counted),
		featureViews:   memstore.New[*driver.FeatureView](counted),
		indexes:        memstore.New[*driver.Index](counted),
		indexEndpoints: memstore.New[*driver.IndexEndpoint](counted),
		metadataStores: memstore.New[*driver.MetadataStore](counted),
		tensorboards:   memstore.New[*driver.Tensorboard](counted),
		schedules:      memstore.New[*driver.Schedule](counted),
		nbTemplates:    memstore.New[*driver.NotebookRuntimeTemplate](counted),
		nbRuntimes:     memstore.New[*driver.NotebookRuntime](counted),
		ops:            ops,
	}
}

// SetMonitoring sets the monitoring backend for auto-metric generation.
func (m *Mock) SetMonitoring(mon mondriver.Monitoring) {
	m.monitoring = mon
}

func (m *Mock) now() string {
	return m.opts.Clock.Now().UTC().Format(time.RFC3339)
}

// resName builds a Vertex resource name under the given location and collection.
func (m *Mock) resName(location, collection, id string) string {
	return m.projectResName("", location, collection, id)
}

// projectResName builds a Vertex resource name under project, falling back to
// the mock's configured project when project is empty.
func (m *Mock) projectResName(project, location, collection, id string) string {
	return "projects/" + m.projectOr(project) + "/locations/" + orLocation(location) + "/" + collection + "/" + id
}

func (m *Mock) projectOr(project string) string {
	if project == "" {
		return m.opts.ProjectID
	}

	return project
}

func orLocation(loc string) string {
	if loc == "" {
		return defaultLocation
	}

	return loc
}

func (*Mock) newID() string {
	return idgen.GenerateID("")
}

// newEtag returns a fresh opaque etag. Real Vertex resources return an etag that
// changes on every mutation; the emulator does not enforce it as a
// concurrency precondition but surfaces one so computed etag attributes populate.
func (*Mock) newEtag() string {
	return idgen.GenerateID("")
}

// emitMetric pushes an auto-metric to the wired monitoring backend (no-op when
// monitoring is not set). Failures never affect the control plane.
func (m *Mock) emitMetric(ctx context.Context, metricName string, value float64, dims map[string]string) {
	if m.monitoring == nil {
		return
	}

	_ = m.monitoring.PutMetricData(ctx, []mondriver.MetricDatum{{
		Namespace: "aiplatform.googleapis.com", MetricName: metricName, Value: value,
		Unit: "1", Dimensions: dims, Timestamp: m.opts.Clock.Now(),
	}})
}
